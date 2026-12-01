package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type claudeTraceMessage struct {
	traceBilling
	ID         string          `json:"id"`
	Model      string          `json:"model"`
	StopReason string          `json:"stop_reason"`
	Content    json.RawMessage `json:"content"`
	Usage      struct {
		traceBilling
		Input         *int64 `json:"input_tokens"`
		Output        *int64 `json:"output_tokens"`
		Cached        *int64 `json:"cache_read_input_tokens"`
		CacheWrite    *int64 `json:"cache_creation_input_tokens"`
		Reasoning     *int64 `json:"reasoning_tokens"`
		CacheCreation struct {
			Short *int64 `json:"ephemeral_5m_input_tokens"`
			Long  *int64 `json:"ephemeral_1h_input_tokens"`
		} `json:"cache_creation"`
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
	if l.Cwd != "" {
		e.cwd = l.Cwd
	} else {
		e.cwd = b.Header.Cwd
	}
	if l.Subtype != "" {
		b.recordSubtype(e.Source.Line, l.Type+"."+l.Subtype)
	}
	switch l.Type {
	case "user", "assistant":
		var m claudeTraceMessage
		if json.Unmarshal(l.Message, &m) != nil {
			return
		}
		e.Injected = l.Meta || l.CompactSummary || (l.UserType != "" && l.UserType != "external")
		e.Model = m.Model
		e.billing = m.Usage.traceBilling.withFallback(m.traceBilling).withFallback(l.traceBilling)
		e.Settings = b.claudeSettings(l, e, m.Model)
		e.Kind = "input"
		if l.Type == "assistant" {
			e.Kind = "output"
			e.ThinkingDurationMS, e.ToolInputStreamMS = l.ThinkingDurationMS, l.ToolInputStreamMS
			e.StopReason = m.StopReason
			e.requestRef = l.RequestRef
			if e.requestRef == "" {
				e.requestRef = l.RequestID
			}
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
		before := len(b.entries)
		if s, ok := traceString(m.Content); ok {
			if l.Type == "user" && l.Meta && b.claudeImageNoteFor(l, e, s) {
				return
			}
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
					event.ToolInputStreamMS = nil
					if block.Tokens == nil {
						block.Tokens = m.Usage.OutputDetails.Thinking
					}
					b.thinking(event, status, block.Thinking, block.Tokens)
				case "tool_use", "server_tool_use":
					event.ThinkingDurationMS = nil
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
					if d := l.PermissionDecision; d != nil {
						decision := TracePermissionDecision{Decision: d.Decision, Source: d.Source, ReasonType: d.ReasonType}
						if decision != (TracePermissionDecision{}) {
							event.PermissionDecision = &decision
						}
					}
					if l.SourceToolUseID == "" || l.SourceToolUseID == block.ToolUseID {
						event.bashEdits = claudeBashEdits(l.ToolUseResult)
					}
					b.result(event, block.ToolUseID, output, failed)
					if last := &b.results[len(b.results)-1]; len(last.images) != 0 {
						claudeImageFile(last.images, l.ToolUseResult)
						if l.UUID != "" {
							b.imageResults[l.UUID] = block.ToolUseID
						}
					}
					if counts := claudeWriteCounts(l.ToolUseResult); counts != nil && block.ToolUseID != "" {
						b.completions[block.ToolUseID] = traceCompletion{lineCounts: counts}
					}
				case "image":
					var fields map[string]json.RawMessage
					_ = json.Unmarshal(raw, &fields)
					if img, ok := traceImageBlock(fields); ok {
						event.Images = []TraceImage{img}
						event.Summary = "Picture"
						if size := img.Size(); size != "" {
							event.Summary += " " + size
						}
						b.emit(event)
						break
					}
					event.Kind, event.Text = "other", "A picture in a format recap does not read."
					b.emit(event)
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
			usage := TraceTokens{Input: t.Input, Output: t.Output, Cached: t.Cached, CacheWrite: t.CacheWrite,
				CacheWriteShort: t.CacheCreation.Short, CacheWriteLong: t.CacheCreation.Long, Reasoning: t.Reasoning}
			usage.fillCacheWrite()
			if before == len(b.entries) && (m.StopReason != "" || usage != (TraceTokens{}) || e.requestRef != "") {
				e.Summary = "Model response · no content recorded"
				b.emit(e)
			}
			b.tokenEvent(e, e.responseKey, usage)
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
		e.Settings = b.claudeSettings(l, e, "")
		b.claudeContext(l, e)
	case "api-request":
		b.claudeRequest(l, e)
	case "queue-operation":
		e.Kind, e.queueOperation = "queue", l.Operation
		b.recordSubtype(e.Source.Line, l.Type+"."+l.Operation)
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
	case "cost-state":
		if !b.claudeCost(l.raw, e.Source.Line) {
			e.Kind, e.Text = "other", "Claude Code saved its cost record in a shape recap does not read."
			b.emit(e)
		}
	case "progress", "file-history-snapshot", "custom-title",
		"api-request-blob", "api-request-shape", "atis-latch", "last-prompt", "tools-used":
		// Bookkeeping can repeat the same tool payload many times.
	default:
		e.Kind = "other"
		b.emit(e)
	}
}

type codexTracePayload struct {
	codexTraceSettings
	ThreadSettings codexTraceSettings `json:"thread_settings"`
	Effort         string             `json:"effort"`
	CLIVersion     string             `json:"cli_version"`
	Git            struct {
		Branch string `json:"branch"`
	} `json:"git"`
	TurnID     string `json:"turn_id"`
	RootTurnID string `json:"root_turn_id"`
	Metadata   struct {
		TurnID       string   `json:"turn_id"`
		ContentKinds []string `json:"content_item_kinds"`
	} `json:"internal_chat_message_metadata_passthrough"`
	TurnStartedAt      *int64          `json:"started_at"`
	TurnCompletedAt    *int64          `json:"completed_at"`
	TurnDurationMS     *int64          `json:"duration_ms"`
	FirstTokenMS       *int64          `json:"time_to_first_token_ms"`
	AbortReason        string          `json:"reason"`
	TerminalError      json.RawMessage `json:"error"`
	ModelContextWindow *int64          `json:"model_context_window"`
	RateLimits         json.RawMessage `json:"rate_limits"`
	Tools              []struct {
		Name string `json:"name"`
	} `json:"tools"`
	Type             string          `json:"type"`
	ID               string          `json:"id"`
	SessionID        string          `json:"session_id"`
	ThreadID         string          `json:"thread_id"`
	AgentID          string          `json:"agent_id"`
	ResponseID       string          `json:"response_id"`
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
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		CallID    string          `json:"call_id"`
		ProcessID string          `json:"process_id"`
		Cwd       string          `json:"cwd"`
		Command   json.RawMessage `json:"command"`
		Output    json.RawMessage `json:"aggregated_output"`
		ExitCode  *int64          `json:"exit_code"`
		Status    string          `json:"status"`
		Changes   json.RawMessage `json:"changes"`
		Stdout    string          `json:"stdout"`
		Stderr    string          `json:"stderr"`
	} `json:"item"`
	Changes     map[string]codexPatchChange `json:"changes"`
	ThreadUsage codexTraceTokens            `json:"thread_token_usage"`
	Usage       codexTraceTokens            `json:"usage"`
	Info        *struct {
		ModelContextWindow *int64           `json:"model_context_window"`
		Last               codexTraceTokens `json:"last_token_usage"`
		Total              codexTraceTokens `json:"total_token_usage"`
	} `json:"info"`
}

type codexTraceTokens struct {
	traceBilling
	InputDetails struct {
		Cached       *int64 `json:"cached_tokens"`
		CacheWrite   *int64 `json:"cache_write_tokens"`
		WriteDetails struct {
			Short *int64 `json:"ttl_30m_tokens"`
			Long  *int64 `json:"ttl_12h_tokens"`
		} `json:"cache_write_tokens_details"`
	} `json:"input_tokens_details"`
	Input      *int64 `json:"input_tokens"`
	Output     *int64 `json:"output_tokens"`
	Cached     *int64 `json:"cached_input_tokens"`
	CacheWrite *int64 `json:"cache_write_input_tokens"`
	Reasoning  *int64 `json:"reasoning_output_tokens"`
	Total      *int64 `json:"total_tokens"`
}

func (t codexTraceTokens) normalized() TraceTokens {
	if t.Cached == nil {
		t.Cached = t.InputDetails.Cached
	}
	if t.CacheWrite == nil {
		t.CacheWrite = t.InputDetails.CacheWrite
	}
	usage := TraceTokens{Input: t.Input, Output: t.Output, Cached: t.Cached, CacheWrite: t.CacheWrite, Reasoning: t.Reasoning, Total: t.Total,
		CacheWriteShort: t.InputDetails.WriteDetails.Short, CacheWriteLong: t.InputDetails.WriteDetails.Long}
	usage.fillCacheWrite()
	return usage
}

func (t codexTraceTokens) key() string {
	usage := t.normalized()
	values := []string{}
	for _, n := range []*int64{usage.Input, usage.Output, usage.Cached, usage.CacheWrite, usage.Reasoning, usage.Total} {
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
	e.TurnID, e.RootTurnID = p.TurnID, p.RootTurnID
	if e.TurnID == "" {
		e.TurnID = p.Metadata.TurnID
	}
	e.Model = b.model
	if model, ok := b.settings[e.Agent]["model"].(string); ok {
		e.Model = model
	}
	e.billing = p.codexTraceSettings.billing().withFallback(traceBillingFromSettings(b.settings[e.Agent]))
	if p.Model != "" {
		e.Model, e.modelRecorded = p.Model, true
	}
	if p.Type != "" {
		b.recordNames[p.Type] = true
		e.RecordType += "." + p.Type
	}
	if p.ID != "" {
		e.Source.RecordID = redact(p.ID)
		e.nativeID = p.ID
	}
	if p.ResponseID != "" {
		e.responseID = p.ResponseID
		e.Source.ItemID = redact(p.ResponseID)
	}
	if p.CallID != "" {
		e.Source.ItemID = redact(p.CallID)
	}
	b.recordSubtype(e.Source.Line, e.RecordType)
	if p.Item.Type != "" {
		b.recordSubtype(e.Source.Line, e.RecordType+"."+p.Item.Type)
		b.recordNames[p.Item.Type] = true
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
		values := p.codexTraceSettings.normalized(p.Effort, b.Header.Redacted)
		values.set("cli_version", p.CLIVersion)
		values.set("git_branch", p.Git.Branch)
		b.observeSettings(e, values)
		e.Kind = "session_start"
		b.hasSessionStart = true
		b.emit(e)
		if s := traceDisplay(p.Instruction, b.Header.Redacted); s != "" {
			e.Kind, e.Injected, e.RecordType = "input", true, "session_meta.base_instructions"
			e.Source.Part = "base_instructions"
			if text := codexBaseInstructions(p.Instruction); text != "" {
				s = text
			}
			b.codexSetup(e, "Base instructions", s)
		}
	case "turn_context":
		e.Settings = p.codexTraceSettings.normalized(p.Effort, b.Header.Redacted)
		b.observeSettings(e, e.Settings)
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
		e.billing = p.Usage.traceBilling.withFallback(e.billing)
		e.ModelContextWindow = b.capacities[e.Agent]
		key := p.ResponseID
		if key != "" {
			key = e.Agent + "\x00response\x00" + key
		}
		if usage := b.tokenEvent(e, key, p.Usage.normalized()); usage != nil && p.ThreadUsage != (codexTraceTokens{}) {
			if b.responses[e.Agent] == nil {
				b.responses[e.Agent] = make(map[string]*traceEntry)
			}
			b.responses[e.Agent][p.ThreadUsage.key()] = usage
		}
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
		parts := traceBlockParts(p.Content, b.Header.Redacted)
		if e.Kind == "input" {
			b.codexMessage(e, p.Role, p.Metadata.ContentKinds, parts)
		} else {
			b.messageParts(e, parts)
		}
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
		if p.ExitCode != nil {
			b.results[len(b.results)-1].exitCode = p.ExitCode
		}
	case "additional_tools":
		e.Kind, e.ContextLabel, e.Setup = "context", "tool list change", true
		e.Summary = "Available tools listed"
		if len(p.Tools) != 0 {
			e.Summary = fmt.Sprintf("Tools listed: %d", len(p.Tools))
			var names []string
			for _, tool := range p.Tools {
				if tool.Name != "" {
					names = append(names, tool.Name)
				}
			}
			e.Text = strings.Join(names, "\n")
		}
		b.emit(e)
	case "compaction", "context_compaction":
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
		b.codexQuota(e, p.RateLimits)
		if p.Info != nil {
			e.billing = p.Info.Last.traceBilling.withFallback(e.billing)
			if p.Info.ModelContextWindow != nil {
				b.capacities[e.Agent] = p.Info.ModelContextWindow
			}
			e.ModelContextWindow = b.capacities[e.Agent]
			e.capacityRecorded = p.Info.ModelContextWindow != nil
			key := ""
			if p.Info.Total != (codexTraceTokens{}) {
				e.usageKey = p.Info.Total.key()
				key = e.Agent + "\x00total\x00" + e.usageKey
			}
			if b.tokenEvent(e, key, p.Info.Last.normalized()) == nil && p.Info.ModelContextWindow != nil {
				e.Kind, e.Summary = "turn_context", "Model context capacity recorded"
				b.emit(e)
			}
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
			result: traceResult{event: e, id: p.CallID, output: output, exitCode: p.ExitCode, failed: codexError(p, "")},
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
		if e.Kind == "turn_start" || e.Kind == "turn_end" {
			b.codexTurn(e, p)
		} else {
			b.emit(e)
		}
	case "thread_settings_applied":
		settings := p.ThreadSettings.normalized("", b.Header.Redacted)
		if model, ok := settings["model"].(string); ok && e.Agent == "main" {
			b.model = model
		}
		b.observeSettings(e, settings)
		if len(settings) != 0 {
			b.foldRecord(e.Source.Line)
		}
	// User/assistant display events mirror response_item in saved rollouts.
	case "user_message", "agent_message", "agent_reasoning", "agent_reasoning_raw_content",
		"agent_message_delta", "agent_reasoning_delta", "agent_reasoning_raw_content_delta",
		"exec_command_begin", "patch_apply_begin", "exec_command_output_delta", "terminal_interaction",
		"item_started":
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
		if i.ID != "" && (i.Type == "AgentMessage" || i.Type == "Reasoning") {
			b.codexItemTimes[i.ID] = traceItemTime{codexMillis(p.StartedMS), codexMillis(p.CompletedMS), e.Source.Line}
		}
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
	if cwd := traceRuntimeCwd(i.Cwd); cwd != "" {
		begin.cwd = cwd
	}
	call := b.tool(begin, id, name, input)
	call.processID = i.ProcessID
	call.runtimeCallID = i.CallID
	call.Call.ExitCode = i.ExitCode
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

var injectedPrefixes = []string{
	// Claude Code
	"<system_instruction>",
	"<system-reminder>",
	"<command-name>",
	"<local-command-stdout>",
	"<bash-stdout>",
	"<bash-stderr>",
	"<bash-input>",
	"<task-notification>",
	"<user-prompt-submit-hook>",
	"[Request interrupted",
	"This session is being continued from a previous conversation",
	"Caveat: The messages below were generated",
	// Codex
	"<environment_context>",
	"<user_instructions>",
	"<permissions instructions>",
	"<turn_aborted>",
	"<recommended_plugins>",
	"<external_codex_apps_open_page>",
	"<send_user_message_question_reply>",
	"# AGENTS.md instructions",
	"<skills_instructions>",
	"<multi_agent_role>",
	"<multi_agent_mode>",
	"<tools>",
	"<collaboration_mode>",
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
	text, images := traceResultContent(output, b.Header.Redacted)
	b.results = append(b.results, traceResult{
		event: e, id: id, output: text, images: images, failed: failed,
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
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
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

// traceResultContent separates pictures from the text of a tool result, so their
// bytes never show as text.
func traceResultContent(raw json.RawMessage, redacted bool) (string, []TraceImage) {
	var blocks []map[string]json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil || len(blocks) == 0 {
		return traceResultDisplay(raw, redacted), nil
	}
	var images []TraceImage
	rest := make([]json.RawMessage, 0, len(blocks))
	var items []json.RawMessage
	_ = json.Unmarshal(raw, &items)
	for i, block := range blocks {
		if img, ok := traceImageBlock(block); ok {
			images = append(images, img)
			continue
		}
		rest = append(rest, items[i])
	}
	if len(images) == 0 {
		return traceResultDisplay(raw, redacted), nil
	}
	if len(rest) == 0 {
		return "", images
	}
	joined, _ := json.Marshal(rest)
	return traceResultDisplay(joined, redacted), images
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
