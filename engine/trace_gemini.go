package engine

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

func (b *traceBuilder) gemini(s *geminiSession, initial geminiMetadata) {
	b.Header.Tool = "gemini"
	b.Header.SessionID = s.SessionID
	b.Header.ProjectHash = s.ProjectHash
	if b.Header.Redacted {
		// This typed identifier is itself a SHA-256 digest of the project path.
		if digest, err := hex.DecodeString(s.ProjectHash); err != nil || len(digest) != 32 {
			b.Header.ProjectHash = redact(s.ProjectHash)
		}
	}
	b.Header.BlankLines, b.Header.MalformedLines = s.blank, s.malformed

	lines := make([]int, 0, len(s.records))
	for line, record := range s.records {
		b.records[line] = traceRecord{kind: record.kind, folded: record.folded}
		b.recordNames[record.kind] = true
		lines = append(lines, line)
	}
	sort.Ints(lines)

	agent := "main"
	if s.Kind == "subagent" {
		agent = "subagent"
	}
	start := traceTime(s.StartTime)
	b.observe(start)
	b.observe(traceTime(s.LastUpdated))
	b.hasSessionStart = true
	b.emit(traceEntry{TraceEvent: TraceEvent{
		Kind: "session_start", Agent: agent, RecordType: "session", Timestamp: start,
		Text: s.Summary, Source: geminiSource(s.headerLine, s.SessionID, "session"),
	}, order: s.headerLine, anchor: b.start})

	directories := initial.Directories
	if initial.Directories != nil {
		b.Header.RunSettings["workspace_directories"] = b.geminiDirectories(initial.Directories)
	}
	for _, line := range lines {
		record := s.records[line]
		if record.notice == "" && record.directories == nil {
			continue
		}
		when := traceTime(record.timestamp)
		e := traceEntry{TraceEvent: TraceEvent{
			Agent: agent, RecordType: record.kind, Timestamp: when,
			Source: TraceSource{Line: line, Part: "history", Fingerprint: record.fingerprint},
		}, order: line, anchor: b.start}
		if when != nil {
			e.anchor = *when
		}
		if record.notice != "" {
			e.Kind, e.Text = "notice", record.notice
		} else {
			e.Kind, e.Settings = "settings", TraceSettings{"workspace_directories": b.geminiDirectories(record.directories)}
			if len(directories) == 0 {
				directories = record.directories
			}
		}
		b.emit(e)
	}

	embedded := make(map[string]bool)
	for _, id := range s.ids {
		for _, call := range s.messages[id].ToolCalls {
			if geminiHasResult(call.Result) {
				embedded[call.ID] = true
			}
		}
	}

	b.last = b.start
	for order, id := range s.ids {
		m := s.messages[id]
		when := traceTime(m.Timestamp)
		b.observe(when)
		if when != nil {
			b.last = *when
		}
		e := traceEntry{TraceEvent: TraceEvent{
			Agent: agent, RecordType: m.Type, Timestamp: when, Model: m.Model,
			Source: geminiSource(m.line, m.ID, "message"),
		}, order: order + 1, anchor: b.last, cwd: b.Header.Cwd}
		switch m.Type {
		case "user":
			b.geminiUser(e, m, embedded)
		case "gemini":
			b.geminiResponse(e, m)
		case "info", "warning", "error":
			e.Kind, e.Text = "notice", traceWords(m.Type)
			if text := geminiVisibleText(m.Content); text != "" {
				e.Text += " · " + text
			}
			b.emit(e)
		default:
			e.Kind, e.Text = "other", geminiVisibleText(m.Content)
			b.emit(e)
		}
	}
	// Use the fallback for display without changing existing write note anchors.
	if b.Header.Cwd == "" && len(directories) > 0 {
		b.Header.Cwd = directories[0]
	}
}

func geminiSource(line int, id, part string) TraceSource {
	return TraceSource{Line: line, Part: part, RecordID: redact(id), Fingerprint: traceFingerprint([]byte(id))}
}

func (b *traceBuilder) geminiDirectories(paths []string) []string {
	directories := append([]string{}, paths...)
	if b.Header.Redacted {
		for i, dir := range directories {
			directories[i] = redact(dir)
		}
	}
	return directories
}

func geminiVisibleText(raw json.RawMessage) string {
	var text strings.Builder
	for _, part := range geminiParts(raw) {
		if !part.Thought {
			text.WriteString(part.Text)
		}
		if attachment := part.attachment(); attachment != "" {
			if text.Len() > 0 {
				text.WriteByte('\n')
			}
			text.WriteString(attachment)
		}
	}
	return text.String()
}

func (p geminiPart) attachment() string {
	var mime string
	if p.InlineData != nil {
		mime = p.InlineData.MIMEType
	}
	if p.FileData != nil {
		mime = p.FileData.MIMEType
	}
	if p.InlineData == nil && p.FileData == nil {
		return ""
	}
	if mime == "" {
		return "Attachment"
	}
	return "Attachment · " + mime
}

func (b *traceBuilder) geminiUser(e traceEntry, m *geminiMessage, embedded map[string]bool) {
	e.Kind = "input"
	if text := geminiVisibleText(m.Content); geminiInjected(text) {
		e.Kind, e.ContextLabel, e.Text = "context", "Session context", text
		if strings.HasPrefix(strings.TrimSpace(text), "<hook_context>") {
			e.ContextLabel = "Hook context"
		}
		e.Summary, e.ContextRendered = e.ContextLabel, true
		b.emit(e)
	} else {
		if display := geminiVisibleText(m.DisplayContent); display != "" {
			text = display
		}
		b.message(e, text)
	}
	for i, p := range geminiParts(m.Content) {
		response := p.FunctionResponse
		if response == nil {
			continue
		}
		if response.ID != "" && embedded[response.ID] {
			b.foldRecord(e.Source.Line)
			continue
		}
		result := e
		result.Source.Part = "result:" + strconv.Itoa(i)
		result.Source.ItemID = redact(response.ID)
		output, failed := geminiFunctionOutput(response.Response, b.Header.Redacted)
		b.results = append(b.results, traceResult{event: result, id: response.ID, output: output, failed: failed, unknownStart: true})
	}
}

func (b *traceBuilder) geminiResponse(e traceEntry, m *geminiMessage) {
	e.responseKey = m.ID
	settings := TraceSettings{}
	settings.set("model", m.Model)
	b.observeSettings(e, settings)
	for i, thought := range m.Thoughts {
		thinking := e
		thinking.Source.Part = "thought:" + strconv.Itoa(i)
		if timestamp := traceTime(thought.Timestamp); timestamp != nil {
			thinking.Timestamp, thinking.anchor = timestamp, *timestamp
		}
		text := strings.TrimSpace(strings.Join([]string{thought.Subject, thought.Description}, "\n\n"))
		status := "summary"
		if text == "" {
			status = "empty"
		}
		b.thinking(thinking, status, text, nil)
	}
	for i, part := range geminiParts(m.Content) {
		if part.Thought && part.Text != "" {
			thinking := e
			thinking.Source.Part = "thought-part:" + strconv.Itoa(i)
			b.thinking(thinking, "text", part.Text, nil)
		}
	}
	if text := geminiVisibleText(m.Content); text != "" {
		output := e
		output.Kind = "output"
		b.message(output, text)
	}
	for i, call := range m.ToolCalls {
		tool := e
		tool.Source.Part = "call:" + traceFingerprint([]byte(call.ID))
		if call.ID == "" {
			tool.Source.Part = "call-index:" + strconv.Itoa(i)
		}
		b.geminiTool(tool, call)
	}
	t := m.Tokens
	b.tokenEvent(e, "", TraceTokens{
		Input: t.Input, Output: t.Output, Cached: t.Cached, Reasoning: t.Thoughts, Tool: t.Tool, Total: t.Total,
	})
}

func (b *traceBuilder) geminiTool(e traceEntry, call geminiCall) {
	start, finish := traceTime(call.started), traceTime(call.Timestamp)
	if start != nil {
		e.Timestamp, e.anchor = start, *start
	} else if finish != nil {
		e.Timestamp, e.anchor = finish, *finish
	}
	tool := b.tool(e, call.ID, call.Name, call.Args)
	tool.Call.Status = call.Status
	output, failed := b.geminiToolOutput(call.Result)
	if output == "" {
		if display, ok := traceString(call.ResultDisplay); ok {
			output = display
		}
	}
	if call.Name == "run_shell_command" {
		if match := codexExitCode.FindStringSubmatch(output); match != nil {
			if code, err := strconv.ParseInt(match[1], 10, 64); err == nil {
				tool.Call.ExitCode = &code
			}
		}
	}
	switch {
	case call.Status == "error" || call.Status == "cancelled":
		failed = traceBool(true)
	case tool.Call.ExitCode != nil && *tool.Call.ExitCode != 0:
		failed = traceBool(true)
	case call.Status == "success" && failed == nil:
		failed = traceBool(false)
	}
	tool.Call.Error = failed
	if failed != nil || geminiHasResult(call.Result) {
		tool.Call.ResultAt = finish
		b.observe(finish)
		if start != nil && finish != nil && !finish.Before(*start) {
			tool.Call.DurationMS = traceNumber(finish.Sub(*start).Milliseconds())
		}
	}
	if output != "" || geminiHasResult(call.Result) {
		result := e
		result.Timestamp = finish
		if finish != nil {
			result.anchor = *finish
		}
		b.results = append(b.results, traceResult{event: result, call: tool, id: call.ID, output: output, failed: failed, unknownStart: start == nil})
	}
	switch call.Name {
	case "run_shell_command":
		b.writes[tool] = shellWrites(traceCommand(call.Args))
	case "write_file", "replace":
		if failed == nil && !geminiHasResult(call.Result) {
			return // The CLI may have saved the call before approval or execution.
		}
		if write := geminiFileWrite(call); write != nil {
			b.writes[tool] = []TraceWrite{*write}
		}
	}
}

func geminiHasResult(raw json.RawMessage) bool {
	return len(raw) != 0 && !bytes.Equal(raw, []byte("null"))
}

func (b *traceBuilder) geminiToolOutput(raw json.RawMessage) (string, *bool) {
	var parts []string
	var failed *bool
	for _, p := range geminiParts(raw) {
		if p.FunctionResponse != nil {
			text, err := geminiFunctionOutput(p.FunctionResponse.Response, b.Header.Redacted)
			parts = append(parts, text)
			if err != nil {
				failed = err
			}
		} else if p.Text != "" {
			parts = append(parts, p.Text)
		} else if attachment := p.attachment(); attachment != "" {
			parts = append(parts, attachment)
		}
	}
	return strings.Join(parts, "\n"), failed
}

func geminiFunctionOutput(raw json.RawMessage, redacted bool) (string, *bool) {
	var response map[string]json.RawMessage
	if json.Unmarshal(raw, &response) == nil {
		if problem := response["error"]; geminiHasResult(problem) && string(problem) != "false" && string(problem) != `""` {
			return traceDisplay(raw, redacted), traceBool(true)
		}
		if output, ok := response["output"]; ok && len(response) == 1 {
			return traceDisplay(output, redacted), nil
		}
	}
	return traceDisplay(raw, redacted), nil
}

func geminiFileWrite(call geminiCall) *TraceWrite {
	var display struct {
		Path     string  `json:"filePath"`
		Diff     string  `json:"fileDiff"`
		Original *string `json:"originalContent"`
		Content  *string `json:"newContent"`
		IsNew    bool    `json:"isNewFile"`
	}
	_ = json.Unmarshal(call.ResultDisplay, &display)
	if display.Path == "" && display.Diff == "" && display.Original == nil && display.Content == nil {
		name := "Write"
		if call.Name == "replace" {
			name = "Edit"
		}
		if writes := claudeWrites(name, call.Args); len(writes) != 0 {
			return &writes[0]
		}
		return nil
	}
	w := &TraceWrite{Path: display.Path, Certainty: "recorded", Operation: "write"}
	if w.Path == "" {
		var args struct {
			Path string `json:"file_path"`
		}
		_ = json.Unmarshal(call.Args, &args)
		w.Path = args.Path
	}
	if call.Name == "replace" {
		w.Operation = "edit"
	}
	if display.IsNew {
		w.Operation = "add"
	}
	if display.Original != nil {
		w.original = *display.Original
	}
	if display.Content != nil {
		w.Content = *display.Content
	}
	w.Diff = display.Diff
	// jsdiff prefixes its unified diff with "Index:" and a separator.
	if strings.HasPrefix(w.Diff, "Index: ") {
		if _, unified, ok := strings.Cut(w.Diff, "\n--- "); ok {
			w.Diff = "--- " + unified
		}
	}
	if old, rest, ok := strings.Cut(w.Diff, "\n"); ok && strings.HasPrefix(old, "--- ") {
		if proposed, hunks, _ := strings.Cut(rest, "\n"); strings.HasPrefix(proposed, "+++ ") {
			w.Diff = hunks
		}
	}
	if w.Diff != "" {
		var added, removed int64
		for _, line := range parseTraceDiff(w.Diff) {
			switch line.Kind {
			case "add":
				added++
			case "remove":
				removed++
			}
		}
		w.LinesAdded, w.LinesRemoved = traceNumber(added), traceNumber(removed)
	} else if display.Content != nil && (display.Original != nil || display.IsNew) {
		old, new := claudeChangedLines(w.original, w.Content)
		w.Diff = "@@\n" + prefixedTraceLines("-", strings.Join(old, "\n")) + prefixedTraceLines("+", strings.Join(new, "\n"))
		w.LinesAdded, w.LinesRemoved = traceNumber(int64(len(new))), traceNumber(int64(len(old)))
	}
	return w
}
