package engine

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type geminiMetadata struct {
	SessionID   string            `json:"sessionId"`
	ProjectHash string            `json:"projectHash"`
	StartTime   string            `json:"startTime"`
	LastUpdated string            `json:"lastUpdated"`
	Kind        string            `json:"kind"`
	Directories []string          `json:"directories"`
	Summary     string            `json:"summary"`
	Messages    []json.RawMessage `json:"messages"`
}

type geminiMessage struct {
	ID             string          `json:"id"`
	Type           string          `json:"type"`
	Timestamp      string          `json:"timestamp"`
	Content        json.RawMessage `json:"content"`
	DisplayContent json.RawMessage `json:"displayContent"`
	Model          string          `json:"model"`
	Thoughts       []struct {
		Subject     string `json:"subject"`
		Description string `json:"description"`
		Timestamp   string `json:"timestamp"`
	} `json:"thoughts"`
	Tokens struct {
		Input    *int64 `json:"input"`
		Output   *int64 `json:"output"`
		Cached   *int64 `json:"cached"`
		Thoughts *int64 `json:"thoughts"`
		Tool     *int64 `json:"tool"`
		Total    *int64 `json:"total"`
	} `json:"tokens"`
	ToolCalls []geminiCall `json:"toolCalls"`
	line      int
}

type geminiCall struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Args          json.RawMessage `json:"args"`
	Status        string          `json:"status"`
	Timestamp     string          `json:"timestamp"`
	Result        json.RawMessage `json:"result"`
	ResultDisplay json.RawMessage `json:"resultDisplay"`
	started       string
}

type geminiMessagePatch struct {
	ID        string          `json:"id"`
	Content   json.RawMessage `json:"content"`
	ToolCalls []struct {
		ID     string          `json:"id"`
		Result json.RawMessage `json:"result"`
	} `json:"toolCalls"`
}

type geminiRecord struct {
	kind        string
	folded      bool
	timestamp   string
	directories []string
	notice      string
	fingerprint string
}

type geminiSession struct {
	geminiMetadata
	messages         map[string]*geminiMessage
	ids              []string
	records          map[int]geminiRecord
	headerLine       int
	blank, malformed int
}

type geminiHeader struct {
	geminiMetadata
	firstLine, lastLine int
}

// probeGemini reads the first JSON value as a document. On a miss it returns
// the untouched stream, including malformed or blank leading JSONL records.
func probeGemini(r io.Reader) (geminiHeader, io.Reader) {
	var read bytes.Buffer
	d := json.NewDecoder(io.TeeReader(r, &read))
	var raw json.RawMessage
	var meta geminiMetadata
	if d.Decode(&raw) == nil && json.Unmarshal(raw, &meta) == nil && meta.SessionID != "" && meta.ProjectHash != "" {
		leading := read.Bytes()[:int(d.InputOffset())-len(raw)]
		first := bytes.Count(leading, []byte{'\n'}) + 1
		last := first + bytes.Count(raw, []byte{'\n'})
		return geminiHeader{meta, first, last}, io.MultiReader(d.Buffered(), r)
	}
	return geminiHeader{}, io.MultiReader(bytes.NewReader(read.Bytes()), r)
}

func readGeminiSession(header geminiHeader, rest io.Reader) (*geminiSession, error) {
	s := &geminiSession{
		geminiMetadata: header.geminiMetadata, messages: make(map[string]*geminiMessage),
		records: make(map[int]geminiRecord), headerLine: header.firstLine, blank: header.firstLine - 1,
	}
	s.Messages = nil
	reader := bufio.NewReader(rest)
	// The probe stopped just after the header object. Consume its end of line.
	tail, err := reader.ReadBytes('\n')
	if len(bytes.TrimSpace(tail)) != 0 {
		return nil, fmt.Errorf("invalid Gemini CLI session header")
	}
	line := header.lastLine
	if header.Messages != nil {
		// Legacy JSON uses a single object. Some JSONL logs start with a
		// metadata record containing messages and append later records to it.
		var next []byte
		for err == nil {
			line++
			next, err = reader.ReadBytes('\n')
			if len(bytes.TrimSpace(next)) != 0 {
				break
			}
		}
		if err == io.EOF && len(bytes.TrimSpace(next)) == 0 {
			s.headerLine, s.blank = 1, 0
			s.records[1] = geminiRecord{kind: "session"}
			for i, raw := range header.Messages {
				s.addMessage(raw, i+2, true)
			}
			return s, nil
		}
		s.blank += line - header.lastLine - 1
		for _, raw := range header.Messages {
			s.addMessage(raw, s.headerLine, false)
		}
		if len(bytes.TrimSpace(next)) != 0 {
			s.readRecord(next, line)
		}
	}
	s.records[s.headerLine] = geminiRecord{kind: "session"}
	for err == nil {
		line++
		var raw []byte
		raw, err = reader.ReadBytes('\n')
		switch {
		case len(bytes.TrimSpace(raw)) != 0:
			s.readRecord(raw, line)
		case len(raw) != 0:
			s.blank++
		}
	}
	if err != io.EOF {
		return nil, err
	}
	return s, nil
}

func (s *geminiSession) readRecord(raw []byte, line int) {
	var record struct {
		ID    string          `json:"id"`
		Set   json.RawMessage `json:"$set"`
		Patch *struct {
			geminiMessagePatch
			Updates   []geminiMessagePatch `json:"updates"`
			RemoveIDs []string             `json:"removeIds"`
			OrderIDs  []string             `json:"orderIds"`
		} `json:"$patch"`
		Rewind *string `json:"$rewindTo"`
	}
	if json.Unmarshal(raw, &record) != nil {
		s.malformed++
		return
	}
	switch {
	case record.Rewind != nil:
		s.records[line] = geminiRecord{kind: "$rewindTo", timestamp: s.LastUpdated, notice: "Session history rewound",
			fingerprint: traceFingerprint(bytes.TrimSpace(raw))}
		cut := 0
		for i, id := range s.ids {
			if id == *record.Rewind {
				cut = i
				break
			}
		}
		for _, id := range s.ids[cut:] {
			delete(s.messages, id)
		}
		s.ids = s.ids[:cut]
	case record.Patch != nil:
		s.records[line] = geminiRecord{kind: "$patch", folded: true}
		p := record.Patch
		s.patchMessage(p.geminiMessagePatch)
		for _, update := range p.Updates {
			s.patchMessage(update)
		}
		for _, id := range p.RemoveIDs {
			delete(s.messages, id)
		}
		if len(p.RemoveIDs) > 0 || len(p.OrderIDs) > 0 {
			s.orderMessages(p.OrderIDs)
		}
	case record.ID != "":
		s.addMessage(raw, line, true)
	case record.Set != nil:
		s.records[line] = geminiRecord{kind: "$set", folded: true}
		// Unmarshal onto the existing metadata so absent fields keep their values.
		if json.Unmarshal(record.Set, &s.geminiMetadata) != nil {
			s.records[line] = geminiRecord{kind: "$set"}
		} else if s.Messages != nil {
			previous := s.messages
			s.ids = nil
			s.messages = make(map[string]*geminiMessage)
			for _, message := range s.Messages {
				if current := s.addMessage(message, line, false); current != nil {
					current.keepCallStarts(previous[current.ID])
				}
			}
			s.Messages = nil
		}
		var fields struct {
			Directories []string `json:"directories"`
		}
		if json.Unmarshal(record.Set, &fields) == nil && fields.Directories != nil {
			s.records[line] = geminiRecord{kind: "$set", folded: true, timestamp: s.LastUpdated,
				directories: fields.Directories, fingerprint: traceFingerprint(bytes.TrimSpace(raw))}
		}
	default:
		s.records[line] = geminiRecord{kind: "unknown"}
	}
}

func (s *geminiSession) addMessage(raw json.RawMessage, line int, ownRecord bool) *geminiMessage {
	var m geminiMessage
	if json.Unmarshal(raw, &m) != nil || m.ID == "" || m.Type == "" {
		if ownRecord {
			s.malformed++
		}
		return nil
	}
	if ownRecord {
		s.records[line] = geminiRecord{kind: m.Type}
	}
	previous := s.messages[m.ID]
	if previous != nil {
		record := s.records[previous.line]
		record.folded = true
		s.records[previous.line] = record
	} else {
		s.ids = append(s.ids, m.ID)
	}
	m.keepCallStarts(previous)
	m.line = line
	s.messages[m.ID] = &m
	return &m
}

func (m *geminiMessage) keepCallStarts(previous *geminiMessage) {
	for i := range m.ToolCalls {
		call := &m.ToolCalls[i]
		if previous != nil {
			for _, old := range previous.ToolCalls {
				if old.ID == call.ID {
					call.started = old.started
					break
				}
			}
		}
		if call.started == "" && (call.Status == "scheduled" || call.Status == "executing") {
			call.started = call.Timestamp
		}
	}
}

func (s *geminiSession) patchMessage(p geminiMessagePatch) {
	if m := s.messages[p.ID]; m != nil {
		if p.Content != nil {
			m.Content = p.Content
		}
		for i := range m.ToolCalls {
			for _, update := range p.ToolCalls {
				if update.ID == m.ToolCalls[i].ID && update.Result != nil {
					m.ToolCalls[i].Result = update.Result
				}
			}
		}
	}
}

func (s *geminiSession) orderMessages(order []string) {
	listed := make(map[string]bool)
	var suffix []string
	for _, id := range order {
		if s.messages[id] != nil && !listed[id] {
			suffix = append(suffix, id)
			listed[id] = true
		}
	}
	prefix := s.ids[:0]
	for _, id := range s.ids {
		if s.messages[id] != nil && !listed[id] {
			prefix = append(prefix, id)
		}
	}
	s.ids = append(prefix, suffix...)
}

type geminiPart struct {
	Text             string `json:"text"`
	Thought          bool   `json:"thought"`
	FunctionResponse *struct {
		ID       string          `json:"id"`
		Response json.RawMessage `json:"response"`
	} `json:"functionResponse"`
	InlineData *struct {
		MIMEType string `json:"mimeType"`
	} `json:"inlineData"`
	FileData *struct {
		MIMEType string `json:"mimeType"`
	} `json:"fileData"`
}

func geminiParts(raw json.RawMessage) []geminiPart {
	if text, ok := traceString(raw); ok {
		return []geminiPart{{Text: text}}
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		items = []json.RawMessage{raw}
	}
	parts := make([]geminiPart, 0, len(items))
	for _, item := range items {
		var p geminiPart
		if text, ok := traceString(item); ok {
			p.Text = text
		} else if json.Unmarshal(item, &p) != nil {
			continue
		}
		parts = append(parts, p)
	}
	return parts
}

func geminiText(raw json.RawMessage) string {
	var text strings.Builder
	for _, p := range geminiParts(raw) {
		if !p.Thought {
			text.WriteString(p.Text)
		}
	}
	return text.String()
}

func geminiInjected(text string) bool {
	text = strings.TrimSpace(text)
	return strings.HasPrefix(text, "<session_context>") || strings.HasPrefix(text, "<hook_context>")
}

func geminiProjectDir(path string) string {
	// Modern storage writes the project path in a marker next to chats.
	dir := filepath.Dir(path)
	if filepath.Base(dir) != "chats" {
		dir = filepath.Dir(dir) // a standalone subagent recording
	}
	if filepath.Base(dir) != "chats" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(dir), ".project_root"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func parseGeminiFile(path string) ([]Pair, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	header, rest := probeGemini(f)
	if header.firstLine == 0 {
		return nil, fmt.Errorf("unrecognized Gemini CLI transcript")
	}
	s, err := readGeminiSession(header, rest)
	if err != nil {
		return nil, err
	}
	if s.Kind == "subagent" {
		return nil, nil
	}
	p := pairer{tool: "gemini", session: s.SessionID, cwd: geminiProjectDir(path)}
	for _, id := range s.ids {
		m := s.messages[id]
		text := geminiText(m.Content)
		switch m.Type {
		case "user":
			if geminiInjected(text) {
				continue
			}
			if display := geminiText(m.DisplayContent); display != "" {
				text = display
			}
			if text = cleanUserText(text); text != "" {
				ts, _ := time.Parse(time.RFC3339Nano, m.Timestamp)
				p.startUser(text, ts)
			}
		case "gemini":
			p.addAssistant(text)
		}
	}
	p.flush()
	return p.pairs, nil
}
