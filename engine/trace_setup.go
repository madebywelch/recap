package engine

import (
	"encoding/json"
	"strconv"
	"strings"
)

func (b *traceBuilder) codexSetup(e traceEntry, label, text string) {
	e.Kind, e.ContextLabel, e.Summary, e.Text = "context", strings.ToLower(label), label, text
	e.Setup, e.ContextRendered, e.Injected = true, true, true
	e.FoldedSources = append(e.FoldedSources, TraceEventSource{e.Source, "input"})
	b.emit(e)
}

func codexBaseInstructions(raw json.RawMessage) string {
	var base struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &base)
	return base.Text
}

func codexSetupLabel(role, kind, text string) string {
	switch kind {
	case "model.base_instructions":
		return "Base instructions"
	case "host_skills.instructions":
		return "Skills available"
	case "environments.environment_context":
		return "Working environment"
	case "permissions.instructions":
		return "Tool permissions"
	case "collaboration_mode.instructions", "multi_agent.mode_instructions":
		return "Working mode"
	case "multi_agent.role_instructions":
		return "Agent role"
	case "tools.deferred_namespaces":
		return "Available tools"
	}
	text = strings.TrimSpace(text)
	for _, item := range []struct{ prefix, label string }{
		{"<skills_instructions>", "Skills available"}, {"<environment_context>", "Working environment"},
		{"<multi_agent_role>", "Agent role"}, {"<multi_agent_mode>", "Working mode"},
		{"<collaboration_mode>", "Working mode"}, {"<tools>", "Available tools"},
		{"<permissions instructions>", "Tool permissions"}, {"# AGENTS.md instructions", "Project instructions"},
		{"<user_instructions>", "Project instructions"}, {"<recommended_plugins>", "Suggested plugins"},
	} {
		if strings.HasPrefix(text, item.prefix) {
			return item.label
		}
	}
	if role != "user" || traceInjected(text) {
		return "Instructions from the session"
	}
	return ""
}

func (b *traceBuilder) codexMessage(e traceEntry, role string, kinds []string, parts []traceMessagePart) {
	var prompt []traceMessagePart
	flush := func() {
		b.messageParts(e, prompt)
		prompt = nil
	}
	for _, part := range parts {
		kind := ""
		if part.index < len(kinds) {
			kind = kinds[part.index]
		}
		label := codexSetupLabel(role, kind, part.text)
		if label == "" {
			prompt = append(prompt, part)
			continue
		}
		flush()
		item := e
		item.Source.Part = "block:" + strconv.Itoa(part.index)
		b.codexSetup(item, label, part.text)
	}
	flush()
}

func (b *traceBuilder) foldClaudeBookkeeping() {
	type agentID struct{ agent, id string }
	calls := map[agentID]*traceEntry{}
	for _, e := range b.entries {
		if e.Call != nil && e.Call.ID != "" {
			calls[agentID{e.Agent, e.Call.ID}] = e
		}
	}
	type queuePair struct{ enqueue, dequeue *traceEntry }
	type promptKey struct{ agent, text string }
	queues := map[promptKey][]*queuePair{}
	pending := map[string][]*queuePair{}
	fold := map[*traceEntry]bool{}
	attach := func(from, into *traceEntry) {
		fold[from] = true
		b.foldRecord(from.Source.Line)
		into.FoldedSources = append(into.FoldedSources, TraceEventSource{from.Source, from.Kind})
	}
	for _, e := range b.entries {
		switch {
		case len(e.savedInputIDs) != 0:
			for i, id := range e.savedInputIDs {
				if call := calls[agentID{e.Agent, id}]; call != nil {
					call.Call.SavedInputs = append(call.Call.SavedInputs, e.savedInputs[i])
					attach(e, call)
				}
			}
		case e.Kind == "queue":
			key := promptKey{e.Agent, strings.TrimSpace(e.Text)}
			switch e.queueOperation {
			case "enqueue":
				q := &queuePair{enqueue: e}
				queues[key] = append(queues[key], q)
				pending[e.Agent] = append(pending[e.Agent], q)
			case "dequeue", "remove", "pop":
				list := queues[key]
				if key.text == "" {
					list = pending[e.Agent]
				}
				for _, queue := range list {
					if queue.dequeue == nil {
						queue.dequeue = e
						break
					}
				}
			}
		case e.Kind == "input" && !e.Injected:
			key := promptKey{e.Agent, strings.TrimSpace(e.Text)}
			for _, queue := range queues[key] {
				if queue.dequeue == nil || queue.dequeue.queueOperation != "dequeue" || fold[queue.enqueue] {
					continue
				}
				e.QueueWaitMS = traceElapsed(queue.enqueue.Timestamp, queue.dequeue.Timestamp)
				attach(queue.enqueue, e)
				attach(queue.dequeue, e)
				break
			}
		}
	}
	entries := b.entries[:0]
	for _, e := range b.entries {
		if !fold[e] {
			entries = append(entries, e)
		}
	}
	b.entries = entries
}

func (b *traceBuilder) recordSubtype(line int, subtype string) {
	record := b.records[line]
	if subtype != "" && subtype != record.kind {
		record.subtype = subtype
		b.records[line] = record
	}
}

func traceRecordReason(kind string) string {
	switch {
	case kind == "world_state":
		return "Internal snapshot of tools, permissions, environment and other session settings. Recorded setup is shown separately."
	case strings.Contains(kind, "delta") && strings.HasPrefix(kind, "event_msg."):
		return "Partial text or output of an event shown whole elsewhere."
	case strings.HasPrefix(kind, "event_msg.item_completed.") || strings.HasPrefix(kind, "event_msg.item_started.") ||
		kind == "event_msg.user_message" || kind == "event_msg.agent_message" || strings.HasPrefix(kind, "event_msg.agent_reasoning"):
		return "Display copy of a message or work recorded elsewhere."
	case kind == "event_msg.token_count":
		return "No new token usage or quota values were recorded."
	case kind == "event_msg.exec_command_begin" || kind == "event_msg.patch_apply_begin" || kind == "event_msg.item_started":
		return "Start marker for an operation described by its call or completion."
	case kind == "event_msg.terminal_interaction":
		return "Internal terminal activity. Command calls and results are shown separately."
	case kind == "event_msg.exec_command_end" || kind == "event_msg.patch_apply_end":
		return "Completion with no matching tool call."
	case kind == "progress" || kind == "api-request-blob" || kind == "api-request-shape" || kind == "last-prompt" || kind == "tools-used":
		return "Bookkeeping that can repeat a prompt or tool result shown elsewhere."
	case kind == "file-history-snapshot":
		return "Internal snapshot of files tracked for undo."
	case kind == "custom-title" || kind == "atis-latch":
		return "Session bookkeeping with no timeline activity."
	case kind == "event_msg" || kind == "response_item" || kind == "attachment" || kind == "queue-operation" || kind == "system":
		return "See the record subtypes for details."
	default:
		return "No displayable details were found in this record."
	}
}
