package engine

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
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
	briefs := make(map[string]string)
	for _, e := range trace.Events {
		if e.Write != nil {
			if short := traceRelativePath(trace.Header.Cwd, e.Write.Path); short != e.Write.Path {
				paths[e.Write.Path] = short
			}
		}
		if label := traceDisplayLabel(e, trace.Header.Cwd); len(label.Paths) != 0 {
			labels[e.ID] = label
		}
		if e.brief != "" {
			briefs[e.ID] = e.brief
		}
	}
	images := make(map[string][]string)
	for _, e := range trace.Events {
		for _, img := range e.Images {
			if uri := img.DataURI(); uri != "" {
				images[e.ID] = append(images[e.ID], uri)
			}
		}
	}
	data, err := json.Marshal(struct {
		Trace
		Images        map[string][]string        `json:"images"`
		ImagesOmitted bool                       `json:"images_omitted,omitempty"`
		Briefs        map[string]string          `json:"briefs"`
		Notes         []ResolvedTraceNote        `json:"notes"`
		API           *TraceNotesPage            `json:"notes_api,omitempty"`
		Clock         traceClockData             `json:"clock"`
		Diffs         map[string]traceDiff       `json:"diffs"`
		Paths         map[string]string          `json:"paths"`
		Labels        map[string]traceEventLabel `json:"event_labels"`
	}{
		Trace: trace, Images: images, ImagesOmitted: trace.Header.ImagesOmitted, Briefs: briefs,
		Notes: append([]ResolvedTraceNote{}, trace.Notes...), API: api,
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
	if (e.Call == nil && e.Write == nil) || (e.Write != nil && e.Group != "") {
		return label
	}
	if e.Call != nil {
		if e.Call.Command != "" || codexShellTool(e.Call.Name) || codexToolSummary(&traceEntry{TraceEvent: e}) != "" {
			return label
		}
		e.Summary = ""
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

// traceCallBrief is a call's summary for the page's Summary column: what it ran or
// touched, without the tool name, result and duration that have columns of their own.
// preset is a summary the source parser chose, such as a Codex program's commands.
func traceCallBrief(e TraceEvent, preset string, showPath func(string) string) string {
	call := e.Call
	if e.Kind != "tool" || call == nil {
		return ""
	}
	var s string
	switch {
	case preset != "":
		s = strings.TrimPrefix(preset, call.Name+" · ")
	case call.Command != "":
		s = traceCommandSummary(call.Command)
	default:
		s = traceToolKey(call, showPath)
		var args struct {
			Pattern string `json:"pattern"`
			Path    string `json:"path"`
		}
		if json.Unmarshal([]byte(call.Input), &args) == nil && args.Pattern != "" {
			s = traceFirstLine(args.Pattern)
			if args.Path != "" && showPath != nil {
				if where := showPath(args.Path); where != "." && where != "" {
					s += " in " + where
				}
			}
		}
	}
	if pictures := traceImageSummary(e.Images); pictures != "" {
		if s != "" {
			s += " · "
		}
		s += pictures
	}
	if detail := traceMoreFiles(call.MoreFiles); detail != "" {
		if s != "" {
			s += " · "
		}
		s += detail
	}
	return s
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
		return "Record this version of recap does not read"
	case "session_start":
		return "Session started"
	case "turn_context":
		if e.Summary != "" {
			return e.Summary
		}
		if e.Model != "" {
			return "Turn settings for " + e.Model
		}
		return "Turn context"
	case "turn_start":
		return "Model work started"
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
			s := "Thought"
			if e.ThinkingDurationMS != nil {
				s += fmt.Sprintf(" for %g s", float64(*e.ThinkingDurationMS)/1000)
			}
			if e.Tokens != nil && e.Tokens.Reasoning != nil {
				s += fmt.Sprintf(", %d tokens", *e.Tokens.Reasoning)
			}
			if e.Thinking == "encrypted" {
				return s + " (text encrypted)"
			}
			return s + " (text not recorded)"
		}
		if e.Thinking == "summary" {
			return "Summary · " + traceFirstLine(e.Text)
		}
	case "tool":
		call := e.Call
		s := e.Summary
		if s == "" {
			s = call.Name
			if call.Command != "" {
				s += " · " + traceCommandSummary(call.Command)
			} else if key := traceToolKey(call, showPath); key != "" {
				s += " · " + key
			}
		}
		if pictures := traceImageSummary(e.Images); pictures != "" {
			s += " · " + pictures
		}
		if call.ExitCode != nil && *call.ExitCode != 0 {
			s += fmt.Sprintf(" · exit %d", *call.ExitCode)
		} else if call.Status == "failed" && !strings.Contains(s, "failed") {
			s += " · failed"
		} else if call.Status == "running" {
			s += " · still running"
		}
		if call.Background && call.Status != "running" {
			s += " · ran in background"
		}
		if call.DurationMS != nil {
			s += " · " + traceDuration(call.DurationMS)
		}
		if detail := traceMoreFiles(call.MoreFiles); detail != "" {
			s += " · " + detail
		}
		return s
	case "commit":
		return e.Commit.Hash + " · " + traceFirstLine(e.Commit.Subject)
	case "write":
		if e.Group != "" && e.Summary != "" {
			return e.Summary
		}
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
		if w.Cause == "git" && len(w.SeenInGit) != 0 && w.Certainty == "possible" {
			return s + " · seen in Git"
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
		s := traceMessageSummary(e.Text)
		if s == "" {
			s = traceKindSummary(e.Kind)
		}
		if e.QueueWaitMS != nil {
			s += fmt.Sprintf(" · waited %d ms in the queue", *e.QueueWaitMS)
		}
		return s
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
		if call.Name == "apply_patch" && len(args) != 0 {
			keys := make([]string, 0, len(args))
			for file := range args {
				if showPath != nil {
					file = showPath(file)
				}
				keys = append(keys, file)
			}
			sort.Strings(keys)
			return strings.Join(keys, ", ")
		}
		return ""
	}
	if strings.HasPrefix(strings.TrimSpace(input), "[") {
		if s := traceCommand(json.RawMessage(input)); s != "" {
			return traceFirstLine(s)
		}
	}
	if call.Name == "apply_patch" && strings.Contains(input, "*** Begin Patch") {
		var files []string
		for _, write := range codexPatch(input) {
			file := write.Path
			if showPath != nil {
				file = showPath(file)
			}
			files = append(files, file)
		}
		return limitTraceRunes(strings.Join(files, ", "), 180)
	}
	if strings.Contains(strings.TrimSpace(input), "\n") {
		return traceCommandSummary(input)
	}
	if strings.HasPrefix(input, "<") || input == "{" || input == "}" || input == "[" || input == "]" || input == "null" {
		return ""
	}
	return traceFirstLine(input)
}

func traceMessageSummary(text string) string {
	for _, line := range strings.Split(text, "\n") {
		s := traceFirstLine(line)
		if s == "" || s == "{" || s == "}" || s == "[" || s == "]" ||
			(strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") && !strings.ContainsAny(s, " \t")) {
			continue
		}
		return s
	}
	return ""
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
		for _, part := range []*string{&c.ID, &c.Name, &c.Input, &c.Command, c.Output} {
			if part != nil {
				*part = redact(*part)
			}
		}
	}
	if c := e.Commit; c != nil {
		c.Subject = redact(c.Subject)
		for i := range c.Files {
			c.Files[i] = redact(c.Files[i])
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
	"write": "WRITE", "commit": "COMMIT", "usage": "USAGE", "session_start": "START", "compaction": "COMPACT",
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
	fmt.Fprintf(out, "%d %s · %d %s · %d %s (%d failed)\n",
		h.Prompts, traceNoun(h.Prompts, "prompt"), h.Responses, traceNoun(h.Responses, "response"),
		h.CommandsRun, traceNoun(h.CommandsRun, "command"), h.CommandsFailed)
	fmt.Fprintf(out, "%d %s written · %d possible %s · %d malformed %s skipped\n",
		h.FilesWritten, traceNoun(h.FilesWritten, "file"),
		h.PossibleFiles, traceNoun(h.PossibleFiles, "file"), h.MalformedLines, traceNoun(h.MalformedLines, "line"))
	if h.ScratchFiles != 0 || h.Commits != 0 {
		fmt.Fprintf(out, "%d scratch %s · %d %s\n", h.ScratchFiles, traceNoun(h.ScratchFiles, "file"), h.Commits, traceNoun(h.Commits, "commit"))
	}
	if h.Time.ModelMS != nil {
		fmt.Fprintf(out, "Time · %s waiting for model · %s running commands · %s other\n",
			traceDuration(h.Time.ModelMS), traceDuration(h.Time.CommandsMS), traceDuration(h.Time.OtherMS))
	}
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
	if r := h.ReportedCost; r != nil {
		fmt.Fprintf(out, "%s reported %s\n", r.Source, traceAmount{Rat: new(big.Rat).SetFloat64(r.TotalUSD)}.dollars())
	}
	if line := h.CacheRebuilds.headline(); line != "" {
		fmt.Fprintln(out, line)
	}
	fmt.Fprintln(out)
	timed, attached := traceTimelineNotes(trace.Notes)
	eventGroups := map[string][]TraceEvent{}
	for _, e := range trace.Events {
		if e.Group != "" {
			eventGroups[e.Group] = append(eventGroups[e.Group], e)
		}
	}
	for _, e := range trace.Events {
		group := []TraceEvent{e}
		if e.Group != "" {
			group = eventGroups[e.Group]
			if group[0].ID != e.ID {
				continue
			}
		}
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
		if e.Injected && !e.Setup {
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
		if e.Kind == "context" && (len(group) > 1 || e.Setup) {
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
		if r := e.CacheRebuild; r != nil {
			mark := "[" + r.Label() + "]"
			if color {
				mark = "\x1b[33m" + mark + "\x1b[0m"
			}
			summary += " " + mark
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
			if e.CacheRebuild != nil {
				traceTextBody(out, "Cache rebuild · estimate at list prices", e.CacheRebuild.Sentence)
			}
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
			if e.Kind == "context" && len(group) > 1 {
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
				input := c.Input
				if c.Command != "" {
					input = c.Command
				}
				traceTextBody(out, "Input", input)
				if c.Command != "" && strings.HasPrefix(c.Input, "{") {
					traceTextBody(out, "Recorded arguments", c.Input)
				}
				if c.Status != "" {
					traceTextBody(out, "Status", c.Status)
				}
				if c.EndedAt != nil && c.Background {
					traceTextBody(out, "Command ended", clock.wallTime(c.EndedAt, true))
				}
				if c.OutputTruncated {
					traceTextBody(out, "Output cut short", traceOutputSize(c))
				}
				for _, input := range c.SavedInputs {
					traceTextBody(out, "Saved tool input", input)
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
			if e.Write != nil {
				for _, member := range group {
					writeTraceTextDiff(out, displayTraceDiff(member.Write), color)
				}
			}
			if e.Commit != nil {
				traceTextBody(out, "Commit", traceCommitDetails(e.Commit))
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

func traceOutputSize(c *TraceCall) string {
	var parts []string
	if c.OriginalOutputTokens != nil {
		parts = append(parts, fmt.Sprintf("%d original tokens", *c.OriginalOutputTokens))
	}
	if c.OriginalOutputLines != nil {
		parts = append(parts, fmt.Sprintf("%d original lines", *c.OriginalOutputLines))
	}
	if len(parts) == 0 {
		return "Original size unavailable"
	}
	return strings.Join(parts, ", ")
}

func traceCommitDetails(c *TraceCommit) string {
	var lines []string
	if c.FilesChanged != nil {
		lines = append(lines, fmt.Sprintf("%d %s changed", *c.FilesChanged, traceNoun(int(*c.FilesChanged), "file")))
	}
	if c.LinesAdded != nil && c.LinesRemoved != nil {
		lines = append(lines, fmt.Sprintf("%d lines added, %d removed", *c.LinesAdded, *c.LinesRemoved))
	}
	return strings.Join(append(lines, c.Files...), "\n")
}
