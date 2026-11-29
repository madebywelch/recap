package engine

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type claudeTraceMessage struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
	Usage   struct {
		Input         *int64 `json:"input_tokens"`
		Output        *int64 `json:"output_tokens"`
		Cached        *int64 `json:"cache_read_input_tokens"`
		CacheWrite    *int64 `json:"cache_creation_input_tokens"`
		Reasoning     *int64 `json:"reasoning_tokens"`
		OutputDetails struct {
			Thinking *int64 `json:"thinking_tokens"`
		} `json:"output_tokens_details"`
	} `json:"usage"`
}

type traceBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Tokens    *int64          `json:"reasoning_tokens"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   *bool           `json:"is_error"`
}

func (b *traceBuilder) claude(l traceLine, e traceEntry) {
	if b.Header.SessionID == "" {
		b.Header.SessionID = l.SessionID
	}
	if b.Header.Cwd == "" && !l.Sidechain {
		b.Header.Cwd = l.Cwd
	}
	switch {
	case l.AgentID != "":
		e.Agent = l.AgentID
	case l.Sidechain:
		e.Agent = b.agentByRecord[l.ParentUUID]
		if e.Agent == "" || e.Agent == "main" {
			e.Agent = "sidechain"
		}
	}
	if l.UUID != "" {
		b.agentByRecord[l.UUID] = e.Agent
	}
	switch l.Type {
	case "user", "assistant":
		var m claudeTraceMessage
		if json.Unmarshal(l.Message, &m) != nil {
			return
		}
		e.Injected = l.Meta || l.CompactSummary || (l.UserType != "" && l.UserType != "external")
		e.Model = m.Model
		e.Kind = "input"
		if l.Type == "assistant" {
			e.Kind = "output"
			key := m.ID
			if key == "" {
				key = l.RequestID
			}
			if key != "" {
				e.responseKey = e.Agent + "\x00" + key
			} else {
				e.responseKey = "\x00line:" + strconv.Itoa(e.order)
			}
		}
		if l.CompactSummary {
			e.Kind = "compaction"
		}
		if s, ok := traceString(m.Content); ok {
			b.message(e, s)
		} else {
			var rawBlocks []json.RawMessage
			_ = json.Unmarshal(m.Content, &rawBlocks)
			// Keep consecutive text blocks of the same message together.
			var parts []traceMessagePart
			flush := func() {
				if len(parts) != 0 {
					b.messageParts(e, parts)
					parts = nil
				}
			}
			for i, raw := range rawBlocks {
				var block traceBlock
				if json.Unmarshal(raw, &block) != nil {
					continue
				}
				if block.Type == "text" {
					parts = append(parts, traceMessagePart{i, block.Text})
					continue
				}
				flush()
				event := e
				event.Source.Part = "block:" + strconv.Itoa(i)
				event.RecordType += "." + block.Type
				b.recordNames[block.Type] = true
				event.Injected = false
				switch block.Type {
				case "thinking", "redacted_thinking":
					status := "empty"
					if block.Type == "redacted_thinking" {
						status = "encrypted"
						block.Thinking = ""
					} else if block.Thinking != "" {
						status = "text"
					}
					event.ThinkingDurationMS = l.ThinkingDurationMS
					if block.Tokens == nil {
						block.Tokens = m.Usage.OutputDetails.Thinking
					}
					b.thinking(event, status, block.Thinking, block.Tokens)
				case "tool_use", "server_tool_use":
					call := b.tool(event, block.ID, block.Name, block.Input)
					b.writes[call] = claudeWrites(block.Name, block.Input)
				case "tool_result":
					failed := block.IsError
					if failed == nil {
						failed = traceBool(false)
					}
					output := block.Content
					if len(output) == 0 {
						output = l.ToolUseResult
					}
					b.result(event, block.ToolUseID, output, failed)
					if counts := claudeWriteCounts(l.ToolUseResult); counts != nil && block.ToolUseID != "" {
						b.completions[block.ToolUseID] = traceCompletion{lineCounts: counts}
					}
				default:
					event.Kind, event.Text = "other", traceDisplay(raw, b.Header.Redacted)
					b.emit(event)
				}
			}
			flush()
		}
		if l.Type == "assistant" {
			t := m.Usage
			if t.Reasoning == nil {
				t.Reasoning = t.OutputDetails.Thinking
			}
			b.tokenEvent(e, e.responseKey, TraceTokens{Input: t.Input, Output: t.Output, Cached: t.Cached, CacheWrite: t.CacheWrite, Reasoning: t.Reasoning})
		}
	case "system":
		e.Kind = "other"
		if l.Subtype != "" {
			e.RecordType += "." + l.Subtype
		}
		if l.Subtype == "compact_boundary" || l.Subtype == "microcompact_boundary" {
			e.Kind = "compaction"
		}
		e.Text = traceDisplay(l.Content, b.Header.Redacted)
		b.emit(e)
	case "summary":
		e.Kind, e.Text = "compaction", l.Summary
		b.emit(e)
	case "attachment":
		b.claudeContext(l, e)
	case "queue-operation":
		e.Kind = "queue"
		e.Text = traceDisplay(l.Content, b.Header.Redacted)
		switch l.Operation {
		case "enqueue":
			e.Summary = traceContextPreview("Message queued", traceFirstLine(e.Text))
		case "dequeue":
			e.Summary = traceContextPreview("Message taken from queue", traceFirstLine(e.Text))
		case "remove", "pop":
			e.Summary = "Message removed from queue"
		default:
			e.Summary = traceContextPreview("Message queue updated", traceWords(l.Operation))
		}
		b.emit(e)
	case "progress", "file-history-snapshot", "custom-title",
		"api-request", "api-request-blob", "api-request-shape", "atis-latch", "last-prompt", "tools-used":
		// Bookkeeping can repeat the same tool payload many times.
	default:
		e.Kind = "other"
		b.emit(e)
	}
}

type codexTracePayload struct {
	Type             string          `json:"type"`
	ID               string          `json:"id"`
	SessionID        string          `json:"session_id"`
	ThreadID         string          `json:"thread_id"`
	AgentID          string          `json:"agent_id"`
	ResponseID       string          `json:"response_id"`
	Model            string          `json:"model"`
	Cwd              string          `json:"cwd"`
	Timestamp        string          `json:"timestamp"`
	Role             string          `json:"role"`
	Message          string          `json:"message"`
	Name             string          `json:"name"`
	CallID           string          `json:"call_id"`
	Status           string          `json:"status"`
	Content          json.RawMessage `json:"content"`
	Summary          json.RawMessage `json:"summary"`
	EncryptedContent string          `json:"encrypted_content"`
	ReasoningTokens  *int64          `json:"reasoning_tokens"`
	Output           json.RawMessage `json:"output"`
	Input            json.RawMessage `json:"input"`
	Arguments        json.RawMessage `json:"arguments"`
	IsError          *bool           `json:"is_error"`
	Success          *bool           `json:"success"`
	ExitCode         *int64          `json:"exit_code"`
	StartedMS        *int64          `json:"started_at_ms"`
	CompletedMS      *int64          `json:"completed_at_ms"`
	Stdout           string          `json:"stdout"`
	Stderr           string          `json:"stderr"`
	Instruction      json.RawMessage `json:"base_instructions"`
	Item             struct {
		Type     string          `json:"type"`
		ID       string          `json:"id"`
		Command  json.RawMessage `json:"command"`
		Output   json.RawMessage `json:"aggregated_output"`
		ExitCode *int64          `json:"exit_code"`
		Status   string          `json:"status"`
		Changes  json.RawMessage `json:"changes"`
		Stdout   string          `json:"stdout"`
		Stderr   string          `json:"stderr"`
	} `json:"item"`
	Changes     map[string]codexPatchChange `json:"changes"`
	ThreadUsage codexTraceTokens            `json:"thread_token_usage"`
	Usage       codexTraceTokens            `json:"usage"`
	Info        *struct {
		Last  codexTraceTokens `json:"last_token_usage"`
		Total codexTraceTokens `json:"total_token_usage"`
	} `json:"info"`
}

type codexTraceTokens struct {
	Input      *int64 `json:"input_tokens"`
	Output     *int64 `json:"output_tokens"`
	Cached     *int64 `json:"cached_input_tokens"`
	CacheWrite *int64 `json:"cache_write_input_tokens"`
	Reasoning  *int64 `json:"reasoning_output_tokens"`
	Total      *int64 `json:"total_tokens"`
}

func (t codexTraceTokens) normalized() TraceTokens {
	return TraceTokens{Input: t.Input, Output: t.Output, Cached: t.Cached, CacheWrite: t.CacheWrite, Reasoning: t.Reasoning, Total: t.Total}
}

func (t codexTraceTokens) key() string {
	values := []string{}
	for _, n := range []*int64{t.Input, t.Output, t.Cached, t.CacheWrite, t.Reasoning, t.Total} {
		if n == nil {
			values = append(values, "-")
		} else {
			values = append(values, strconv.FormatInt(*n, 10))
		}
	}
	return strings.Join(values, "/")
}

func (b *traceBuilder) codex(l traceLine, e traceEntry) {
	var p codexTracePayload
	if len(l.Payload) != 0 && json.Unmarshal(l.Payload, &p) != nil {
		return
	}
	thread := p.ThreadID
	if thread == "" {
		thread = l.ThreadID
	}
	if p.AgentID != "" {
		e.Agent = p.AgentID
	} else if thread != "" && b.rootThread != "" && thread != b.rootThread {
		e.Agent = thread
	}
	e.Model = b.model
	if p.Model != "" {
		e.Model = p.Model
	}
	if p.Type != "" {
		b.recordNames[p.Type] = true
		e.RecordType += "." + p.Type
	}
	if p.ID != "" {
		e.Source.RecordID = redact(p.ID)
	}
	if p.ResponseID != "" {
		e.responseID = p.ResponseID
		e.Source.ItemID = redact(p.ResponseID)
	}
	if p.CallID != "" {
		e.Source.ItemID = redact(p.CallID)
	}
	if p.Item.ID != "" {
		e.Source.ItemID = redact(p.Item.ID)
	}
	if p.Cwd != "" && (l.Type == "session_meta" || (l.Type == "turn_context" && e.Agent == "main")) {
		b.cwd = p.Cwd
	}
	e.cwd = b.cwd
	switch l.Type {
	case "session_meta":
		if b.Header.SessionID == "" {
			b.Header.SessionID = p.ID
			if b.Header.SessionID == "" {
				b.Header.SessionID = p.SessionID
			}
			b.rootThread = p.ID
			if thread != "" {
				b.rootThread = thread
			}
		}
		if b.Header.Cwd == "" {
			b.Header.Cwd = p.Cwd
		}
		if p.Model != "" {
			b.model = p.Model
		}
		if t := traceTime(p.Timestamp); t != nil {
			e.Timestamp, e.anchor = t, *t
		}
		e.Kind = "session_start"
		b.hasSessionStart = true
		b.emit(e)
		if s := traceDisplay(p.Instruction, b.Header.Redacted); s != "" {
			e.Kind, e.Injected, e.RecordType = "input", true, "session_meta.base_instructions"
			e.Source.Part = "base_instructions"
			b.message(e, s)
		}
	case "turn_context":
		if e.Agent == "main" {
			if p.Model != "" {
				b.model = p.Model
			}
			if b.Header.Cwd == "" {
				b.Header.Cwd = p.Cwd
			}
		}
		e.Kind = "turn_context"
		b.emit(e)
	case "compacted":
		e.Kind, e.Text = "compaction", p.Message
		b.emit(e)
	case "token_usage_record":
		if p.ThreadUsage != (codexTraceTokens{}) && p.Usage != (codexTraceTokens{}) {
			if b.responses[e.Agent] == nil {
				b.responses[e.Agent] = make(map[string]bool)
			}
			b.responses[e.Agent][p.ThreadUsage.key()] = true
		}
		key := p.ResponseID
		if key != "" {
			key = e.Agent + "\x00response\x00" + key
		}
		b.tokenEvent(e, key, p.Usage.normalized())
	case "response_item":
		b.codexItem(e, p)
	case "event_msg":
		b.codexEvent(e, p)
	case "world_state":
		// Internal state snapshots are often larger than the rest of the turn.
	default:
		e.Kind = "other"
		b.emit(e)
	}
}

func (b *traceBuilder) codexItem(e traceEntry, p codexTracePayload) {
	switch p.Type {
	case "message":
		e.Kind = "input"
		e.Injected = p.Role != "user"
		if p.Role == "assistant" {
			e.Kind, e.Injected = "output", false
		}
		b.messageParts(e, traceBlockParts(p.Content, b.Header.Redacted))
	case "reasoning":
		s := codexReasoningText(p.Content)
		summary := codexReasoningText(p.Summary)
		status := "empty"
		switch {
		case s != "":
			status = "text"
		case summary != "":
			status, s = "summary", summary
		case p.EncryptedContent != "":
			status = "encrypted"
		}
		b.thinking(e, status, s, p.ReasoningTokens)
	case "function_call", "custom_tool_call":
		input := p.Arguments
		if p.Type == "custom_tool_call" {
			input = p.Input
		}
		call := b.tool(e, p.CallID, p.Name, input)
		if p.Name == "apply_patch" {
			b.writes[call] = codexPatch(traceDisplay(input, false))
		} else if codexShellTool(p.Name) {
			b.writes[call] = shellWrites(traceCommand(input))
		}
	case "function_call_output", "custom_tool_call_output":
		b.result(e, p.CallID, p.Output, codexError(p, traceDisplay(p.Output, false)))
	case "compaction":
		e.Kind = "compaction"
		b.emit(e)
	default:
		e.Kind = "other"
		b.emit(e)
	}
}

func (b *traceBuilder) codexEvent(e traceEntry, p codexTracePayload) {
	switch p.Type {
	case "token_count":
		if p.Info != nil {
			key := ""
			if p.Info.Total != (codexTraceTokens{}) {
				e.usageKey = p.Info.Total.key()
				key = e.Agent + "\x00total\x00" + e.usageKey
			}
			b.tokenEvent(e, key, p.Info.Last.normalized())
		}
	case "item_completed":
		b.codexRuntime(e, p)
	case "exec_command_end", "patch_apply_end":
		if p.CallID == "" {
			return
		}
		if p.CompletedMS != nil && *p.CompletedMS > 0 {
			t := time.UnixMilli(*p.CompletedMS).UTC()
			e.Timestamp, e.anchor = &t, t
		}
		output := joinTraceOutput(p.Stdout, p.Stderr)
		b.completions[p.CallID] = traceCompletion{
			result: traceResult{event: e, id: p.CallID, output: output, failed: codexError(p, "")},
			writes: codexPatchChanges(p.Changes),
		}
	case "task_started", "turn_started", "task_complete", "turn_complete", "turn_aborted", "context_compacted", "error":
		e.Kind, e.Text = "other", p.Message
		switch p.Type {
		case "context_compacted":
			e.Kind = "compaction"
		case "task_started", "turn_started":
			e.Kind = "turn_start"
		case "task_complete", "turn_complete", "turn_aborted":
			e.Kind = "turn_end"
		}
		if p.Type == "error" {
			e.Kind = "notice"
		}
		b.emit(e)
	// User/assistant display events mirror response_item in saved rollouts.
	case "user_message", "agent_message", "agent_reasoning", "agent_reasoning_raw_content", "thread_settings_applied":
	default:
		e.Kind = "other"
		b.emit(e)
	}
}

// A JavaScript tool call may dispatch several shell commands or patches.
// Recent rollouts record their lifecycles as separate items.
func (b *traceBuilder) codexRuntime(e traceEntry, p codexTracePayload) {
	i := p.Item
	var name string
	var input, output json.RawMessage
	var writes []TraceWrite
	switch i.Type {
	case "CommandExecution", "commandExecution":
		name, input, output = "shell", i.Command, i.Output
		writes = shellWrites(traceCommand(input))
	case "FileChange", "fileChange":
		name, input = "apply_patch", i.Changes
		output, _ = json.Marshal(joinTraceOutput(i.Stdout, i.Stderr))
		var changes map[string]codexPatchChange
		if json.Unmarshal(i.Changes, &changes) == nil {
			writes = codexPatchChanges(changes)
		}
	default:
		return // Message and reasoning items duplicate response_item.
	}
	begin := e
	if p.StartedMS != nil && *p.StartedMS > 0 {
		t := time.UnixMilli(*p.StartedMS).UTC()
		begin.Timestamp, begin.anchor = &t, t
	}
	if p.CompletedMS != nil && *p.CompletedMS > 0 {
		t := time.UnixMilli(*p.CompletedMS).UTC()
		e.Timestamp, e.anchor = &t, t
	}
	id := i.ID
	if id == "" {
		id = strconv.Itoa(e.order)
	}
	id = name + ":" + id
	call := b.tool(begin, id, name, input)
	b.writes[call] = writes
	b.result(e, id, output, codexError(codexTracePayload{ExitCode: i.ExitCode, Status: i.Status}, ""))
}

func joinTraceOutput(stdout, stderr string) string {
	if stderr == "" {
		return stdout
	}
	if stdout == "" {
		return stderr
	}
	return stdout + "\n" + stderr
}

func (b *traceBuilder) message(e traceEntry, s string) {
	if s == "" {
		return
	}
	e.Injected = e.Injected || (e.Kind == "input" && traceInjected(s))
	e.Text = s
	b.emit(e)
}

type traceMessagePart struct {
	index int
	text  string
}

func (b *traceBuilder) messageParts(e traceEntry, parts []traceMessagePart) {
	if len(parts) == 0 {
		return
	}
	text := make([]string, len(parts))
	for i, part := range parts {
		text[i] = part.text
	}
	emit := func(start, end int) {
		e.Source.Part = "block:" + strconv.Itoa(parts[start].index)
		b.message(e, strings.Join(text[start:end], "\n"))
	}
	if e.Kind != "input" || e.Injected {
		emit(0, len(parts))
		return
	}
	start := 0
	for i := 1; i < len(parts); i++ {
		if traceInjected(text[i]) != traceInjected(text[start]) {
			emit(start, i)
			start = i
		}
	}
	emit(start, len(parts))
}

func traceInjected(s string) bool {
	s = strings.TrimSpace(s)
	for _, prefix := range injectedPrefixes {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

func (b *traceBuilder) thinking(e traceEntry, status, s string, tokens *int64) {
	e.Kind, e.Thinking, e.Text = "thinking", status, s
	if tokens != nil {
		e.Tokens = &TraceTokens{Reasoning: tokens}
	}
	b.emit(e)
}

func (b *traceBuilder) tool(e traceEntry, id, name string, input json.RawMessage) *traceEntry {
	e.Kind = "tool"
	if e.Source.ItemID == "" && e.RecordType != "event_msg.item_completed" {
		e.Source.ItemID = redact(id)
	}
	e.Call = &TraceCall{ID: id, Name: name, Input: traceDisplay(input, b.Header.Redacted)}
	return b.emit(e)
}

func (b *traceBuilder) result(e traceEntry, id string, output json.RawMessage, failed *bool) {
	b.observe(e.Timestamp)
	if e.Source.ItemID == "" && e.RecordType != "event_msg.item_completed" {
		e.Source.ItemID = redact(id)
	}
	b.results = append(b.results, traceResult{
		event: e, id: id, output: traceResultDisplay(output, b.Header.Redacted), failed: failed,
	})
}

var codexExitCode = regexp.MustCompile(`(?mi)^(?:Process exited with code|Exit code):?\s*(-?[0-9]+)\b`)

func codexError(p codexTracePayload, output string) *bool {
	switch {
	case p.IsError != nil:
		return p.IsError
	case p.Success != nil:
		return traceBool(!*p.Success)
	case p.ExitCode != nil:
		return traceBool(*p.ExitCode != 0)
	case p.Status == "failed" || p.Status == "declined":
		return traceBool(true)
	case p.Status == "completed":
		return traceBool(false)
	}
	var nested struct {
		IsError  *bool  `json:"is_error"`
		ExitCode *int64 `json:"exit_code"`
	}
	if json.Unmarshal(p.Output, &nested) == nil {
		if nested.IsError != nil {
			return nested.IsError
		}
		if nested.ExitCode != nil {
			return traceBool(*nested.ExitCode != 0)
		}
	}
	if match := codexExitCode.FindStringSubmatch(output); match != nil {
		n, err := strconv.ParseInt(match[1], 10, 64)
		if err == nil {
			return traceBool(n != 0)
		}
	}
	return nil
}

func traceString(raw json.RawMessage) (string, bool) {
	var s string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

func codexReasoningText(raw json.RawMessage) string {
	if s, ok := traceString(raw); ok {
		return s
	}
	var blocks []claudeBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	return codexBlockText(blocks)
}

func traceBlockParts(raw json.RawMessage, redacted bool) []traceMessagePart {
	if s, ok := traceString(raw); ok {
		return []traceMessagePart{{0, s}}
	}
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return []traceMessagePart{{0, traceDisplay(raw, redacted)}}
	}
	var parts []traceMessagePart
	for i, item := range blocks {
		var b traceBlock
		if json.Unmarshal(item, &b) == nil && b.Text != "" {
			parts = append(parts, traceMessagePart{i, b.Text})
		} else {
			parts = append(parts, traceMessagePart{i, traceDisplay(item, redacted)})
		}
	}
	return parts
}

func traceDisplay(raw json.RawMessage, redacted bool) string {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	if s, ok := traceString(raw); ok {
		// Codex function arguments are usually a JSON object encoded as
		// a string. Decode for field-aware redaction without losing text.
		if inner := bytes.TrimSpace([]byte(s)); redacted && len(inner) > 0 && (inner[0] == '{' || inner[0] == '[') && json.Valid(inner) {
			return traceDisplay(inner, true)
		}
		return s
	}
	if redacted {
		var value any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if decoder.Decode(&value) == nil {
			if display, err := json.MarshalIndent(redactTraceValue(value, ""), "", "  "); err == nil {
				return string(display)
			}
		}
	}
	var formatted bytes.Buffer
	if json.Indent(&formatted, raw, "", "  ") == nil {
		return formatted.String()
	}
	return string(raw)
}

func redactTraceValue(value any, key string) any {
	switch v := value.(type) {
	case string:
		if key == "" {
			return redact(v)
		}
		prefix := key + ": "
		masked := redact(prefix + v)
		if strings.HasPrefix(masked, prefix) {
			return strings.TrimPrefix(masked, prefix)
		}
		return redact(v)
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[redact(k)] = redactTraceValue(item, k)
		}
		return out
	case []any:
		for i, item := range v {
			v[i] = redactTraceValue(item, key)
		}
	}
	return value
}

func traceResultDisplay(raw json.RawMessage, redacted bool) string {
	var blocks []map[string]json.RawMessage
	if json.Unmarshal(raw, &blocks) == nil && len(blocks) > 0 {
		texts := make([]string, 0, len(blocks))
		for _, block := range blocks {
			kind, _ := traceString(block["type"])
			value, ok := traceString(block["text"])
			if !ok || len(block) != 2 || (kind != "text" && kind != "input_text" && kind != "output_text") {
				return traceDisplay(raw, redacted)
			}
			texts = append(texts, value)
		}
		return strings.Join(texts, "\n")
	}
	return traceDisplay(raw, redacted)
}
