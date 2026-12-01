package engine

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"unicode"
)

type claudeAttachment struct {
	Type         string          `json:"type"`
	AddedNames   []string        `json:"addedNames"`
	RemovedNames []string        `json:"removedNames"`
	Filename     string          `json:"filename"`
	Content      string          `json:"content"`
	Text         string          `json:"text"`
	Snippet      string          `json:"snippet"`
	Date         string          `json:"date"`
	Names        []string        `json:"names"`
	Snapshot     json.RawMessage `json:"snapshot"`
	SkillCount   *int            `json:"skillCount"`
	Changes      []struct {
		Field string `json:"field"`
		From  string `json:"from"`
	} `json:"changes"`
	AddedTypes      []string          `json:"addedTypes"`
	RemovedTypes    []string          `json:"removedTypes"`
	SystemPrompt    []string          `json:"systemPrompt"`
	Tools           []json.RawMessage `json:"tools"`
	ToolInputCopies []json.RawMessage `json:"toolInputCopies"`
}

func (b *traceBuilder) claudeContext(l traceLine, e traceEntry) {
	var a claudeAttachment
	_ = json.Unmarshal(l.Attachment, &a)
	e.Kind = "context"
	if a.Type != "" {
		e.RecordType += "." + a.Type
		b.recordNames[a.Type] = true
		b.recordSubtype(e.Source.Line, e.RecordType)
	}
	if len(l.Rendered) != 0 {
		var parts []string
		for _, item := range l.Rendered {
			if item.Content != "" {
				parts = append(parts, item.Content)
			}
		}
		e.Text = strings.Join(parts, "\n\n")
		e.ContextRendered = e.Text != ""
	}
	if a.Type == "deferred_tools_record" {
		for _, raw := range a.ToolInputCopies {
			var copy struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(raw, &copy) == nil && copy.ID != "" {
				e.savedInputIDs = append(e.savedInputIDs, copy.ID)
				e.savedInputs = append(e.savedInputs, traceDisplay(raw, b.Header.Redacted))
			}
		}
	}
	var fallback string
	e.ContextLabel, e.Summary, fallback = a.describe(b.Header.Redacted)
	if e.Text == "" {
		e.Text = fallback
	}
	b.emit(e)
}

func (a claudeAttachment) describe(redacted bool) (label, summary, detail string) {
	text := a.Content
	if text == "" {
		text = a.Text
	}
	if text == "" {
		text = a.Snippet
	}
	preview := traceFirstLine(text)
	switch {
	case a.AddedNames != nil || a.RemovedNames != nil:
		return "tool list change", fmt.Sprintf("Tool list changed: %d added, %d removed", len(a.AddedNames), len(a.RemovedNames)),
			strings.TrimSpace("Added: " + strings.Join(a.AddedNames, ", ") + "\nRemoved: " + strings.Join(a.RemovedNames, ", "))
	case a.AddedTypes != nil || a.RemovedTypes != nil:
		return "agent list change", fmt.Sprintf("Agent types changed: %d added, %d removed", len(a.AddedTypes), len(a.RemovedTypes)),
			strings.TrimSpace("Added: " + strings.Join(a.AddedTypes, ", ") + "\nRemoved: " + strings.Join(a.RemovedTypes, ", "))
	case a.SystemPrompt != nil:
		summary := fmt.Sprintf("System prompt saved: %d %s", len(a.SystemPrompt), traceNoun(len(a.SystemPrompt), "part"))
		if len(a.Tools) != 0 {
			summary += fmt.Sprintf(", %d %s", len(a.Tools), traceNoun(len(a.Tools), "tool"))
		}
		return "system prompt", summary, strings.Join(a.SystemPrompt, "\n\n")
	case a.ToolInputCopies != nil:
		n := len(a.ToolInputCopies)
		return "saved tool input", fmt.Sprintf("Tool %s saved: %d", traceNoun(n, "input"), n),
			fmt.Sprintf("The CLI kept a copy of %d tool %s in this record.", n, traceNoun(n, "input"))
	case len(a.Names) != 0 && strings.Contains(a.Type, "tool"):
		return "tool list change", fmt.Sprintf("Tools listed: %d", len(a.Names)), strings.Join(a.Names, "\n")
	case a.Filename != "":
		return "file attachment", "File attached: " + path.Base(strings.ReplaceAll(a.Filename, "\\", "/")), strings.TrimSpace(a.Filename + "\n\n" + text)
	case a.SkillCount != nil:
		return "skill list", fmt.Sprintf("Skills listed: %d", *a.SkillCount), text
	case a.Snapshot != nil && string(a.Snapshot) != "null":
		return "environment snapshot", "Environment snapshot", traceDisplay(a.Snapshot, redacted)
	case a.Changes != nil:
		var changes []string
		for _, change := range a.Changes {
			changes = append(changes, strings.TrimSpace(change.Field+" "+change.From))
		}
		return "context change", fmt.Sprintf("Context changed: %d %s", len(changes), traceNoun(len(changes), "field")), strings.Join(changes, "\n")
	case strings.Contains(a.Type, "reminder") || (a.Type == "" && preview != ""):
		return "reminder", traceContextPreview("Reminder", preview), text
	}
	switch a.Type {
	case "hook_success", "hook_error":
		return "hook output", traceContextPreview("Hook output", preview), text
	case "plan_mode":
		return "plan mode update", traceContextPreview("Plan mode updated", preview), text
	case "diagnostics":
		return "diagnostic report", traceContextPreview("Diagnostics", preview), text
	case "date":
		return "date", traceContextPreview("Date given", a.Date), a.Date
	case "date_change":
		if a.Date != "" {
			return "date change", traceContextPreview("Date changed", a.Date), a.Date
		}
		return "date change", traceContextPreview("Date changed", preview), text
	case "model":
		return "model instructions", "Model instructions provided", text
	case "auto_mode":
		return "automatic mode", "Automatic mode enabled", text
	case "session_context":
		return "session details", "Session details provided", text
	case "command_permissions":
		return "command permissions", "Command permissions updated", text
	case "queued_command":
		return "queued message", traceContextPreview("Queued message delivered", preview), text
	}
	name := traceWords(a.Type)
	if name == "" {
		name = "Details unavailable"
	}
	return name, "Session supplied " + name, text
}

func traceContextPreview(label, preview string) string {
	if preview == "" {
		return label
	}
	return label + ": " + limitTraceRunes(preview, 90)
}

func traceWords(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '_' || r == '-' || unicode.IsSpace(r) })
	for i, part := range parts {
		if strings.ToLower(part) != part && strings.ToUpper(part) != part {
			var split []rune
			var previous rune
			for _, r := range part {
				if unicode.IsLower(previous) && unicode.IsUpper(r) {
					split = append(split, ' ')
				}
				split = append(split, r)
				previous = r
			}
			parts[i] = string(split)
		}
	}
	return strings.ToLower(strings.Join(parts, " "))
}

func groupTraceContext(entries []*traceEntry) {
	setup := map[string]*traceEntry{}
	for _, e := range entries {
		if e.Setup {
			if setup[e.Agent] == nil {
				setup[e.Agent] = e
			}
			e.Group = setup[e.Agent].ID
		}
	}
	seenPrompt := map[string]bool{}
	for _, e := range entries {
		if e.Kind == "input" {
			seenPrompt[e.Agent] = true
		}
		if group := setup[e.Agent]; group != nil && e.order >= group.order && !seenPrompt[e.Agent] &&
			(e.Kind == "turn_start" || e.Kind == "turn_context") {
			e.Group = group.ID
		}
	}
	for i := 0; i < len(entries); {
		first := entries[i]
		if first.Kind != "context" || first.Setup {
			i++
			continue
		}
		end := i + 1
		for end < len(entries) && entries[end].Kind == "context" && !entries[end].Setup && entries[end].Agent == first.Agent {
			end++
		}
		if end-i > 1 {
			for _, e := range entries[i:end] {
				e.Group = first.ID
			}
		}
		i = end
	}
}

func traceContextGroup(events []TraceEvent) string {
	if len(events) != 0 && events[0].Setup {
		return "Setup given to the model"
	}
	var labels []string
	counts := map[string]int{}
	for _, e := range events {
		if counts[e.ContextLabel] == 0 {
			labels = append(labels, e.ContextLabel)
		}
		counts[e.ContextLabel]++
	}
	var parts []string
	for _, label := range labels {
		if n := counts[label]; n > 1 {
			parts = append(parts, fmt.Sprintf("%d %s", n, traceNoun(n, label)))
		} else {
			parts = append(parts, label)
		}
	}
	return fmt.Sprintf("%d context additions: %s", len(events), strings.Join(parts, ", "))
}
