package engine

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
	"unicode"
)

//go:embed trace.html
var traceHTML string

// WriteTraceHTML writes a self-contained timeline. json.Marshal escapes '<',
// '>' and '&', so transcript text cannot close the data script element.
func WriteTraceHTML(w io.Writer, trace Trace) error {
	return (TraceClock{}).WriteHTML(w, trace)
}

// WriteHTML writes a timeline with the selected display clock.
func (c TraceClock) WriteHTML(w io.Writer, trace Trace) error {
	return c.WriteNotesHTML(w, trace, nil)
}

// TraceNotesPage tells the page where it can save and which revision it displays.
type TraceNotesPage struct {
	URL      string `json:"url"`
	Revision uint64 `json:"revision"`
}

func (c TraceClock) WriteNotesHTML(w io.Writer, trace Trace, api *TraceNotesPage) error {
	// Attach display labels without replacing transcript paths or summaries.
	paths := make(map[string]string)
	labels := make(map[string]traceEventLabel)
	for _, e := range trace.Events {
		if e.Write != nil {
			if short := traceRelativePath(trace.Header.Cwd, e.Write.Path); short != e.Write.Path {
				paths[e.Write.Path] = short
			}
		}
		if label := traceDisplayLabel(e, trace.Header.Cwd); len(label.Paths) != 0 {
			labels[e.ID] = label
		}
	}
	data, err := json.Marshal(struct {
		Trace
		Notes  []ResolvedTraceNote        `json:"notes"`
		API    *TraceNotesPage            `json:"notes_api,omitempty"`
		Clock  traceClockData             `json:"clock"`
		Diffs  map[string]traceDiff       `json:"diffs"`
		Paths  map[string]string          `json:"paths"`
		Labels map[string]traceEventLabel `json:"event_labels"`
	}{
		Trace: trace, Notes: append([]ResolvedTraceNote{}, trace.Notes...), API: api,
		Clock: c.withDefaults().pageClock(trace), Diffs: traceDiffs(trace), Paths: paths, Labels: labels,
	})
	if err != nil {
		return err
	}
	before, after, _ := strings.Cut(traceHTML, "<!-- TRACE_DATA -->")
	out := bufio.NewWriter(w)
	out.WriteString(before)
	out.Write(data)
	out.WriteString(after)
	return out.Flush()
}

func traceSummary(e TraceEvent) string {
	return traceSummaryWithPaths(e, nil)
}

type traceEventLabel struct {
	Summary string   `json:"summary"`
	Paths   []string `json:"paths"`
}

func traceDisplayLabel(e TraceEvent, cwd string) traceEventLabel {
	label := traceEventLabel{Summary: e.Summary}
	if e.Call == nil && e.Write == nil {
		return label
	}
	if e.Call != nil && (e.Call.Name == "Bash" || codexShellTool(e.Call.Name)) {
		return label
	}
	changed := false
	summary := traceSummaryWithPaths(e, func(file string) string {
		label.Paths = append(label.Paths, file)
		short := traceRelativePath(cwd, file)
		changed = changed || short != file
		return short
	})
	if changed {
		label.Summary = summary
	}
	return label
}

func traceSummaryWithPaths(e TraceEvent, showPath func(string) string) string {
	switch e.Kind {
	case "settings":
		if e.Summary != "" {
			return e.Summary
		}
		return "Settings changed"
	case "quota":
		return "Quota snapshot recorded"
	case "context", "queue":
		return traceFirstLine(e.Summary)
	case "other":
		return "Unrecognized record"
	case "session_start":
		return "Session started"
	case "turn_context":
		if e.Summary != "" {
			return e.Summary
		}
		if e.Model != "" {
			return "Model · " + e.Model
		}
		return "Turn context"
	case "turn_start":
		return "Turn started"
	case "turn_end":
		if e.StopLabel != "" {
			return e.StopLabel
		}
		return "Turn ended"
	case "compaction":
		if e.Text == "" {
			return "Context compacted"
		}
	case "thinking":
		if e.Thinking == "empty" || e.Thinking == "encrypted" {
			if e.Thinking == "empty" && e.ThinkingDurationMS != nil {
				s := fmt.Sprintf("Thought for %g s", float64(*e.ThinkingDurationMS)/1000)
				if e.Tokens != nil {
					s += fmt.Sprintf(", %d tokens", *e.Tokens.Reasoning)
				}
				return s + " (text not recorded)"
			}
			s := "No thinking text recorded"
			if e.Thinking == "encrypted" {
				s = "Encrypted reasoning · no readable text"
			}
			if e.Tokens != nil {
				s += fmt.Sprintf(" · %d reasoning tokens", *e.Tokens.Reasoning)
			}
			return s
		}
		if e.Thinking == "summary" {
			return "Summary · " + traceFirstLine(e.Text)
		}
	case "tool":
		call := e.Call
		key := traceToolKey(call, showPath)
		s := call.Name
		if key != "" {
			s += " · " + key
		}
		if call.ExitCode != nil && *call.ExitCode != 0 {
			s += fmt.Sprintf(" · Command exited with code %d", *call.ExitCode)
		} else if call.Error != nil && *call.Error {
			s += " · error"
		}
		if call.DurationMS != nil {
			s += " · " + traceDuration(call.DurationMS)
		}
		if detail := traceMoreFiles(call.MoreFiles); detail != "" {
			s += " · " + detail
		}
		return s
	case "write":
		w := e.Write
		s := w.Path
		if s == "" {
			s = "Path unavailable"
		} else if showPath != nil {
			s = showPath(s)
		}
		if w.FromPath != "" {
			from := w.FromPath
			if showPath != nil {
				from = showPath(from)
			}
			s = from + " → " + s
		}
		for _, side := range []struct {
			sign string
			n    *int64
		}{{"+", w.LinesAdded}, {"−", w.LinesRemoved}} {
			if side.n != nil {
				s += fmt.Sprintf(" %s%d", side.sign, *side.n)
			}
		}
		return s + " · " + w.Certainty
	case "usage":
		s := traceTokenSummary(*e.Tokens)
		if e.Model != "" {
			s = e.Model + " · " + s
		}
		return s
	}
	if e.Text != "" {
		return traceFirstLine(e.Text)
	}
	if e.Summary != "" {
		return traceFirstLine(e.Summary)
	}
	return traceKindSummary(e.Kind)
}

func traceKindSummary(kind string) string {
	switch kind {
	case "input":
		return "User input"
	case "output":
		return "Model response"
	case "thinking":
		return "Thinking"
	case "tool":
		return "Tool call"
	case "tool_result":
		return "Tool result"
	case "notice":
		return "Session notice"
	}
	return "Session event"
}

func traceMoreFiles(n *int64) string {
	if n == nil || *n <= 0 {
		return ""
	}
	if *n == 1 {
		return "1 more file changed than was recorded"
	}
	return fmt.Sprintf("%d more files changed than were recorded", *n)
}

func traceToolKey(call *TraceCall, showPath func(string) string) string {
	input := call.Input
	var args map[string]json.RawMessage
	if json.Unmarshal([]byte(input), &args) == nil {
		for _, key := range []string{"command", "cmd", "file_path", "notebook_path", "path", "pattern", "query", "url", "description"} {
			if showPath != nil && (key == "file_path" || key == "notebook_path" || key == "path") {
				if file, ok := traceString(args[key]); ok && file != "" {
					return traceFirstLine(showPath(file))
				}
			}
			if s := traceCommand(args[key]); s != "" {
				return traceFirstLine(s)
			}
		}
		if len(args) != 0 {
			keys := make([]string, 0, len(args))
			for key := range args {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			if showPath != nil && call.Name == "apply_patch" {
				for i, file := range keys {
					keys[i] = showPath(file)
				}
			}
			return strings.Join(keys, ", ")
		}
	}
	if strings.HasPrefix(strings.TrimSpace(input), "[") {
		if s := traceCommand(json.RawMessage(input)); s != "" {
			return traceFirstLine(s)
		}
	}
	if strings.HasPrefix(input, "*** Begin Patch\n") {
		input = strings.TrimPrefix(input, "*** Begin Patch\n")
	}
	if showPath != nil && call.Name == "apply_patch" {
		line, _, _ := strings.Cut(input, "\n")
		for _, prefix := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: "} {
			if file, ok := strings.CutPrefix(line, prefix); ok && file != "" {
				return traceFirstLine(prefix + showPath(file))
			}
		}
	}
	return traceFirstLine(input)
}

func traceFirstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return limitTraceRunes(strings.Join(strings.Fields(s), " "), 220)
}

func traceDuration(ms *int64) string {
	if ms == nil {
		return "?"
	}
	t := time.Duration(*ms) * time.Millisecond
	if t < time.Minute {
		return t.String()
	}
	return t.Round(time.Second).String()
}

func traceTokenSummary(tokens TraceTokens) string {
	var parts []string
	for _, item := range []struct {
		name string
		n    *int64
	}{
		{"input", tokens.Input}, {"output", tokens.Output}, {"cached", tokens.Cached},
		{"cache write", tokens.CacheWrite}, {"reasoning", tokens.Reasoning}, {"tool", tokens.Tool}, {"total", tokens.Total},
	} {
		if item.n != nil {
			parts = append(parts, fmt.Sprintf("%d %s", *item.n, item.name))
		}
	}
	if len(parts) == 0 {
		return "unavailable"
	}
	return strings.Join(parts, ", ")
}

func (b *traceBuilder) redactEvent(e *TraceEvent) {
	if !b.Header.Redacted {
		return
	}
	for _, part := range []*string{&e.Agent, &e.RecordType, &e.Model, &e.Text, &e.Summary, &e.StopReason, &e.StopLabel, &e.TurnID, &e.RootTurnID} {
		*part = redact(*part)
	}
	for k, v := range e.Settings {
		if value, ok := v.(string); ok {
			e.Settings[k] = redact(value)
		}
	}
	if e.Turn != nil {
		e.Turn.AbortReason = redact(e.Turn.AbortReason)
	}
	redactPermission := func(p *TracePermissionDecision) {
		if p != nil {
			p.Decision, p.Source, p.ReasonType = redact(p.Decision), redact(p.Source), redact(p.ReasonType)
		}
	}
	redactPermission(e.PermissionDecision)
	if c := e.Call; c != nil {
		redactPermission(c.PermissionDecision)
		c.PermissionMode = redact(c.PermissionMode)
		for _, part := range []*string{&c.ID, &c.Name, &c.Input, c.Output} {
			if part != nil {
				*part = redact(*part)
			}
		}
	}
	if w := e.Write; w != nil {
		for _, part := range []*string{&w.Path, &w.FromPath, &w.CallID, &w.Tool, &w.Operation, &w.Content, &w.Diff, &w.original} {
			*part = redact(*part)
		}
	}
}

var traceLabels = map[string]string{
	"input": "IN", "output": "OUT", "thinking": "THINK", "tool": "TOOL", "tool_result": "RESULT",
	"write": "WRITE", "usage": "USAGE", "session_start": "START", "compaction": "COMPACT",
	"turn_context": "CONTEXT", "turn_start": "TURN", "turn_end": "END", "other": "RECORD", "notice": "NOTICE", "context": "ADDED", "queue": "QUEUE", "settings": "SETUP", "quota": "QUOTA",
}
var traceColors = map[string]string{
	"input": "34", "output": "32", "thinking": "35", "tool": "36", "write": "33",
}

func WriteTraceText(w io.Writer, trace Trace, verbose, color bool) error {
	return (TraceClock{}).WriteText(w, trace, verbose, color)
}

// WriteText writes the timeline with the selected display clock.
func (clock TraceClock) WriteText(w io.Writer, trace Trace, verbose, color bool) error {
	return clock.WriteTextWithUsageRows(w, trace, verbose, color, false)
}

// WriteTextWithUsageRows optionally includes the standalone usage records.
func (clock TraceClock) WriteTextWithUsageRows(w io.Writer, trace Trace, verbose, color, usageRows bool) error {
	clock = clock.withDefaults()
	out := bufio.NewWriter(w)
	h := trace.Header
	prompt := "Codex"
	if h.Tool == "claude" {
		prompt = "Claude Code"
	} else if h.Tool == "gemini" {
		prompt = "Gemini CLI"
	}
	start := clock.wallTime(h.Start, true)
	models := strings.Join(h.Models, ", ")
	if models == "" {
		models = "unavailable"
	}
	cwd := h.Cwd
	if cwd == "" {
		cwd = "unavailable"
	}
	fmt.Fprintf(out, "recap trace · %s · %s\n", prompt, traceTerminal(models))
	fmt.Fprintf(out, "%s · %s · %s\n", traceTerminal(start), traceDuration(h.DurationMS), traceTerminal(cwd))
	fmt.Fprintf(out, "%d %s · %d %s written · %d possible %s · %d malformed %s skipped\n",
		h.Turns, traceNoun(h.Turns, "turn"), h.FilesWritten, traceNoun(h.FilesWritten, "file"),
		h.PossibleFiles, traceNoun(h.PossibleFiles, "file"), h.MalformedLines, traceNoun(h.MalformedLines, "line"))
	if settings := traceSettingsText(h.RunSettings, true); settings != "" {
		fmt.Fprintf(out, "Run settings · %s\n", traceTerminal(settings))
	}
	shown, folded, omitted := 0, 0, 0
	var omittedTypes []string
	for kind, count := range h.Records {
		shown += count.Shown
		folded += count.Folded
		omitted += count.NotShown
		if count.NotShown != 0 {
			omittedTypes = append(omittedTypes, fmt.Sprintf("%s ×%d", traceTerminal(kind), count.NotShown))
		}
	}
	if omitted > 0 || h.Tool == "gemini" {
		sort.Strings(omittedTypes)
		fmt.Fprintf(out, "Records in this file · %d shown · %d folded into events · %d not shown", shown, folded, omitted)
		if omitted > 0 {
			fmt.Fprintf(out, " (%s)", strings.Join(omittedTypes, ", "))
		}
		fmt.Fprintln(out)
	}
	if n := len(trace.Notes); n != 0 {
		fmt.Fprintf(out, "%d %s\n", n, traceNoun(n, "note"))
	}
	names := make([]string, 0, len(h.ToolCalls))
	for name := range h.ToolCalls {
		names = append(names, name)
	}
	sort.Strings(names)
	var tools []string
	for _, name := range names {
		tools = append(tools, fmt.Sprintf("%s ×%d", traceTerminal(name), h.ToolCalls[name]))
	}
	if len(tools) == 0 {
		tools = append(tools, "none")
	}
	fmt.Fprintf(out, "Tools  %s\nTokens %s\n", strings.Join(tools, " · "), traceTokenSummary(h.Tokens))
	if h.Cost != nil {
		if h.Cost.Responses > 0 {
			fmt.Fprintf(out, "Estimated cost %s · list prices in USD · %s", h.Cost.Total.dollars(), h.Cost.PriceListDate)
			if h.Cost.BasePriceDate != "" {
				fmt.Fprintf(out, " (base %s)", h.Cost.BasePriceDate)
			}
			fmt.Fprintln(out)
		}
		messages := make([]string, 0, len(h.Cost.Unpriced))
		for message, count := range h.Cost.Unpriced {
			messages = append(messages, fmt.Sprintf("%s (%d %s)", traceTerminal(message), count, traceNoun(count, "response")))
		}
		sort.Strings(messages)
		for _, message := range messages {
			fmt.Fprintln(out, message)
		}
	}
	fmt.Fprintln(out)
	timed, attached := traceTimelineNotes(trace.Notes)
	for i := 0; i < len(trace.Events); i++ {
		e := trace.Events[i]
		end := i + 1
		if e.Group != "" {
			for end < len(trace.Events) && trace.Events[end].Group == e.Group {
				end++
			}
		}
		group := trace.Events[i:end]
		i = end - 1
		for len(timed) != 0 && timed[0].OffsetMS != nil && e.OffsetMS != nil && *timed[0].OffsetMS <= *e.OffsetMS {
			writeTraceNoteText(out, timed[0], color)
			timed = timed[1:]
		}
		if e.Kind == "usage" && !usageRows && e.Cost == nil && e.CostUnavailable == "" {
			for _, note := range attached[e.ID] {
				writeTraceNoteText(out, note, color)
			}
			continue
		}
		label := fmt.Sprintf("%-7s", traceLabels[e.Kind])
		if color {
			if code := traceColors[e.Kind]; code != "" {
				label = "\x1b[" + code + "m" + label + "\x1b[0m"
			}
		}
		offset := "?"
		if e.OffsetMS != nil {
			offset = fmt.Sprintf("+%.3fs", float64(*e.OffsetMS)/1000)
		}
		var tags string
		if e.Injected {
			tags += "[injected] "
		}
		if e.Agent != "main" {
			tags += "[" + e.Agent + "] "
		}
		when := ""
		if verbose {
			when = traceTerminal(clock.wallTime(e.Timestamp, false)) + "  "
		}
		summary := traceDisplayLabel(e, h.Cwd).Summary
		if len(group) > 1 {
			summary = traceContextGroup(group)
		}
		moreFiles := ""
		if e.Call != nil {
			moreFiles = traceMoreFiles(e.Call.MoreFiles)
			if moreFiles != "" {
				summary = strings.TrimSuffix(summary, " · "+moreFiles)
			}
		}
		summary = traceTerminalSummary(tags + summary)
		if moreFiles != "" {
			summary += " · " + moreFiles
		}
		if e.Usage != nil {
			if line := traceUsageLine(*e.Usage, h.Tool); line != "" {
				summary += " · " + line
			}
		}
		if e.Cost != nil {
			summary += " · " + e.Cost.Total.dollars()
			if notes := e.Cost.RateNotes; !verbose && len(notes) > 0 && strings.HasPrefix(notes[0], "Rates ") {
				summary += " · " + traceTerminal(notes[0])
			}
		}
		if e.StopLabel != "" && e.Kind != "turn_end" {
			summary += " · " + traceTerminal(e.StopLabel)
		}
		if e.Kind == "settings" {
			summary += " · " + traceTerminal(strings.ReplaceAll(traceSettingsText(e.Settings, false), "\n", " · "))
		}
		if e.ModelContextWindow != nil && e.Usage != nil {
			if size := e.Usage.contextSize(h.Tool); size != nil && *e.ModelContextWindow > 0 {
				summary += fmt.Sprintf(" · %.1f%% full", float64(*size)*100/float64(*e.ModelContextWindow))
			}
		}
		fmt.Fprintf(out, "%11s  %s  %s%s\n", offset, label, when, summary)
		if verbose {
			writeTraceEventFacts(out, clock, e)
			if e.Cost != nil {
				traceTextBody(out, "Cost breakdown", e.Cost.details())
			}
			if carry := e.CarriedCost; carry != nil {
				text := fmt.Sprintf("Added about %s tokens, re-read %d %s", traceCompactTokens(carry.Tokens), carry.Reads, traceNoun(carry.Reads, "time"))
				label := "Estimated context added"
				if carry.Estimate != nil {
					label = "Estimated carried cost"
					text += ", " + traceAboutDollars(*carry.Estimate)
				}
				traceTextBody(out, label, text)
			}
			if e.Kind == "other" {
				traceTextBody(out, "Record type", e.RecordType)
			}
			if len(group) > 1 {
				for _, member := range group {
					traceTextBody(out, member.Summary, member.Text)
				}
			} else if e.Text != "" {
				traceTextBody(out, "", e.Text)
			}
			if e.Kind == "thinking" && e.Tokens != nil {
				traceTextBody(out, "Tokens", traceTokenSummary(*e.Tokens))
			}
			if e.Usage != nil {
				traceTextBody(out, "Token usage", traceUsageDetails(*e.Usage, h.Tool))
			}
			if c := e.Call; c != nil {
				traceTextBody(out, "Input", c.Input)
				if c.Status != "" {
					traceTextBody(out, "Tool call status recorded by Gemini CLI", strings.ReplaceAll(c.Status, "_", " "))
				}
				if c.Output == nil {
					traceTextBody(out, "Output", "No tool result recorded")
				} else {
					label := "Output"
					if c.ResultAt != nil {
						label += " · " + clock.wallTime(c.ResultAt, true)
					}
					traceTextBody(out, label, *c.Output)
				}
			}
			if w := e.Write; w != nil {
				writeTraceTextDiff(out, displayTraceDiff(w), color)
			}
		}
		for _, member := range group {
			for _, note := range attached[member.ID] {
				writeTraceNoteText(out, note, color)
			}
		}
	}
	for _, note := range timed {
		writeTraceNoteText(out, note, color)
	}
	return out.Flush()
}

func traceTimelineNotes(notes []ResolvedTraceNote) ([]ResolvedTraceNote, map[string][]ResolvedTraceNote) {
	if len(notes) == 0 {
		return nil, nil
	}
	var timed []ResolvedTraceNote
	attached := make(map[string][]ResolvedTraceNote)
	for _, note := range notes {
		if note.EventID != "" {
			attached[note.EventID] = append(attached[note.EventID], note)
		} else {
			timed = append(timed, note)
		}
	}
	sort.SliceStable(timed, func(i, j int) bool {
		a, b := timed[i].OffsetMS, timed[j].OffsetMS
		return a != nil && (b == nil || *a < *b)
	})
	return timed, attached
}

func WriteTraceNotesText(w io.Writer, notes []ResolvedTraceNote, color bool) error {
	out := bufio.NewWriter(w)
	for _, note := range notes {
		writeTraceNoteText(out, note, color)
	}
	return out.Flush()
}

func writeTraceNoteText(w io.Writer, note ResolvedTraceNote, color bool) {
	label := "NOTE   "
	if color {
		label = "\x1b[95m" + label + "\x1b[0m"
	}
	offset := "?"
	if note.OffsetMS != nil {
		offset = noteOffset(*note.OffsetMS)
	}
	target := ""
	switch {
	case note.Orphaned:
		target = " [orphaned event]"
	case note.EventID != "":
		target = " [event " + note.EventID + "]"
	case note.Anchor.EndMS != nil:
		target = " [through " + noteOffset(*note.Anchor.EndMS) + "]"
	}
	tags := ""
	if len(note.Tags) != 0 {
		tags = " [" + strings.Join(note.Tags, ", ") + "]"
	}
	first, rest, more := strings.Cut(note.Text, "\n")
	fmt.Fprintf(w, "%11s  %s  %s%s (%s)%s · %s\n", offset, label, traceTerminal(note.ID), target,
		traceTerminal(note.Author), traceTerminal(tags), traceTerminal(first))
	if more {
		traceTextBody(w, "", rest)
	}
}

func noteOffset(ms int64) string {
	return fmt.Sprintf("+%d.%03ds", ms/1000, ms%1000)
}

func traceNoun(count int, noun string) string {
	if count == 1 {
		return noun
	}
	return noun + "s"
}

func traceTextBody(w io.Writer, label, text string) {
	if label != "" {
		fmt.Fprintf(w, "%23s\n", traceTerminal(label))
	}
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			fmt.Fprintln(w)
			continue
		}
		fmt.Fprintf(w, "                        %s\n", traceTerminal(line))
	}
}

func traceTerminal(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\t' {
			return '�'
		}
		return r
	}, text)
}

func traceTerminalSummary(s string) string {
	return limitTraceRunes(traceTerminal(traceFirstLine(s)), 180)
}

func limitTraceRunes(text string, max int) string {
	n := 0
	for i := range text {
		if n == max {
			return text[:i] + "…"
		}
		n++
	}
	return text
}

func writeTraceEventFacts(out io.Writer, clock TraceClock, e TraceEvent) {
	field := func(label, text string) {
		if text != "" {
			traceTextBody(out, label, text)
		}
	}
	ms := func(label string, n *int64) {
		if n != nil {
			field(label, traceDuration(n))
		}
	}
	if len(e.Settings) != 0 {
		field("Settings", traceSettingsText(e.Settings, false))
	}
	field("Turn ID", e.TurnID)
	field("Root turn ID", e.RootTurnID)
	if t := e.Turn; t != nil {
		if t.StartedAt != nil {
			field("Stored turn start", clock.wallTime(t.StartedAt, true))
		}
		if t.CompletedAt != nil {
			field("Stored turn end", clock.wallTime(t.CompletedAt, true))
		}
		ms("Stored turn duration", t.DurationMS)
		ms("First token after turn start", t.FirstTokenMS)
		field("Turn abort reason", traceWords(t.AbortReason))
		field("Terminal error", traceDisplay(t.TerminalError, false))
	}
	if e.ModelContextWindow != nil {
		field("Model capacity", fmt.Sprintf("%d tokens", *e.ModelContextWindow))
	}
	field("Quota snapshot", traceDisplay(e.Quota, false))
	field("Permission decision", tracePermissionText(e.PermissionDecision))
	ms("Thinking duration", e.ThinkingDurationMS)
	ms("Tool input stream", e.ToolInputStreamMS)
	if c := e.Call; c != nil {
		field("Permission decision", tracePermissionText(c.PermissionDecision))
		field("Permission mode at result", c.PermissionMode)
		if c.Sandboxed != nil {
			field("Sandboxed", traceValue(*c.Sandboxed))
		}
	}
}
