package engine

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	traceOutputTokens = regexp.MustCompile(`(?mi)^Warning: truncated output \(original token count: ([0-9]+)\)`)
	traceOutputLines  = regexp.MustCompile(`(?mi)^Total output lines: ([0-9]+)`)
	traceJSONExit     = regexp.MustCompile(`(?m)^\s*\{[^\r\n]*?"exit_code"\s*:\s*(-?[0-9]+)\b`)
	traceSessionText  = regexp.MustCompile(`(?mi)^Process running with session ID\s+([0-9]+)\b`)
	traceSessionJSON  = regexp.MustCompile(`(?m)^\s*\{[^\r\n]*?"session_id"\s*:\s*"?([0-9]+)\b`)
	tracePollID       = regexp.MustCompile(`\bsession_id["']?\s*:\s*["']?([0-9]+)\b`)
	traceCellID       = regexp.MustCompile(`(?m)^Script running with cell ID\s+([^\s]+)`)
	traceJSLiteralCmd = regexp.MustCompile(`\b(?:cmd|command)\s*:\s*("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|` + "`[^`]*`" + `)`)
)

func traceMatchedNumber(pattern *regexp.Regexp, text string) *int64 {
	match := pattern.FindStringSubmatch(text)
	if match != nil {
		if n, err := strconv.ParseInt(match[1], 10, 64); err == nil {
			return &n
		}
	}
	return nil
}

func traceMatchedIDs(pattern *regexp.Regexp, text string) []string {
	var ids []string
	seen := map[string]bool{}
	for _, match := range pattern.FindAllStringSubmatch(text, -1) {
		if !seen[match[1]] {
			ids = append(ids, match[1])
			seen[match[1]] = true
		}
	}
	return ids
}

func traceToolName(name string) string {
	_, last, ok := strings.Cut(name, ".")
	if ok {
		return last
	}
	return name
}

func normalizeTraceCall(call *TraceCall, tool string) {
	switch {
	case codexShellTool(call.Name), call.Name == "Bash", call.Name == "run_shell_command":
		call.Command = traceCommand(json.RawMessage(call.Input))
		if call.Command == "" {
			call.Command = call.Input
		}
		call.Command = strings.TrimPrefix(call.Command, "set -o pipefail; ")
	}
	status := "unknown"
	switch call.Status {
	case "success", "completed":
		status = "ok"
	case "error", "cancelled", "failed", "declined":
		status = "failed"
	case "running", "executing", "in_progress":
		status = "running"
	}
	if call.Output != nil {
		output := *call.Output
		var metadata struct {
			ExitCode        *int64 `json:"exit_code"`
			Truncated       bool   `json:"truncated"`
			OutputTruncated bool   `json:"output_truncated"`
			OriginalTokens  *int64 `json:"original_token_count"`
		}
		_ = json.Unmarshal([]byte(output), &metadata)
		if call.ExitCode == nil && (call.Command != "" || traceToolName(call.Name) == "write_stdin") {
			call.ExitCode = traceMatchedNumber(codexExitCode, output)
			if call.ExitCode == nil && tool == "codex" {
				call.ExitCode = metadata.ExitCode
				if call.ExitCode == nil {
					call.ExitCode = traceMatchedNumber(traceJSONExit, output)
				}
			}
		}
		call.OriginalOutputTokens = traceMatchedNumber(traceOutputTokens, output)
		call.OriginalOutputLines = traceMatchedNumber(traceOutputLines, output)
		call.OutputTruncated = metadata.Truncated || metadata.OutputTruncated || call.OriginalOutputTokens != nil ||
			strings.HasPrefix(output, "Warning: truncated output") ||
			strings.Contains(output, "\nWarning: truncated output")
		if call.OutputTruncated && call.OriginalOutputTokens == nil {
			call.OriginalOutputTokens = metadata.OriginalTokens
		}
		if tool == "codex" && call.Command != "" && call.ExitCode == nil && len(traceProcessIDs(output)) != 0 {
			status = "running"
		}
	}
	switch {
	case status == "running":
		call.Error = nil
	case call.ExitCode != nil && *call.ExitCode != 0, call.Error != nil && *call.Error:
		status = "failed"
		call.Error = traceBool(true)
	case call.ExitCode != nil, call.Error != nil:
		status = "ok"
		call.Error = traceBool(false)
	}
	// Retain Gemini's recorded status separately for readers of its session format.
	if tool == "gemini" && call.Status != "" {
		call.SourceStatus = call.Status
	}
	call.Status = status
}

func traceProcessIDs(output string) []string {
	ids := traceMatchedIDs(traceSessionJSON, output)
	if len(ids) == 0 {
		return traceMatchedIDs(traceSessionText, output)
	}
	return ids
}

func codexMillis(n *int64) *time.Time {
	if n == nil || *n <= 0 {
		return nil
	}
	t := time.UnixMilli(*n).UTC()
	return &t
}

func traceElapsed(start, end *time.Time) *int64 {
	if start == nil || end == nil || end.Before(*start) {
		return nil
	}
	return traceNumber(end.Sub(*start).Milliseconds())
}

type traceItemTime struct {
	start, end *time.Time
	line       int
}

type traceExecWindow struct {
	entry, last *traceEntry
}

func codexExecInvokes(call *TraceCall, name string) bool {
	return strings.Contains(call.Input, "."+name+"(") || strings.Contains(call.Input, "."+name+" ") ||
		strings.Contains(call.Input, "."+name+"\n")
}

func codexWindows(entries []*traceEntry) ([]*traceExecWindow, map[string]*traceEntry, map[string]*traceExecWindow) {
	var windows []*traceExecWindow
	byCall := map[string]*traceEntry{}
	byCell := map[string]*traceExecWindow{}
	for _, e := range entries {
		c := e.Call
		if c == nil || e.RecordType == "event_msg.item_completed" {
			continue
		}
		byCall[c.ID] = e
		var window *traceExecWindow
		if name := traceToolName(c.Name); name == "exec" && strings.Contains(e.RecordType, "custom_tool_call") {
			window = &traceExecWindow{entry: e, last: e}
			windows = append(windows, window)
		} else if name == "wait" {
			var args struct {
				Cell string `json:"cell_id"`
			}
			_ = json.Unmarshal([]byte(c.Input), &args)
			if window = byCell[args.Cell]; window != nil {
				window.last = e
				e.checks = append(e.checks, window.entry)
			}
		}
		if window != nil && c.Output != nil {
			for _, id := range traceMatchedIDs(traceCellID, *c.Output) {
				byCell[id] = window
			}
		}
	}
	return windows, byCall, byCell
}

func (b *traceBuilder) linkCodexTools() {
	windows, byCall, cells := codexWindows(b.entries)
	type processKey struct{ agent, id string }
	commands := map[processKey][]*traceEntry{}
	launches := map[processKey][]*traceExecWindow{}
	for _, w := range windows {
		if !codexExecInvokes(w.entry.Call, "exec_command") {
			continue
		}
		for _, e := range []*traceEntry{w.entry, w.last} {
			if e.Call.Output == nil || (e == w.last && e != w.entry && e.Call.Output == w.entry.Call.Output) {
				continue
			}
			for _, id := range traceProcessIDs(*e.Call.Output) {
				key := processKey{w.entry.Agent, id}
				if previous := launches[key]; len(previous) == 0 || previous[len(previous)-1] != w {
					launches[key] = append(previous, w)
				}
			}
		}
	}
	for _, e := range b.entries {
		if times, ok := b.codexItemTimes[e.nativeID]; ok {
			e.itemStarted, e.itemCompleted = times.start, times.end
			if e.Kind == "thinking" && e.ThinkingDurationMS == nil {
				e.ThinkingDurationMS = traceElapsed(e.itemStarted, e.itemCompleted)
				if e.ThinkingDurationMS != nil {
					b.foldRecord(times.line)
				}
			}
		}
		if e.Call == nil {
			continue
		}
		if e.RecordType != "event_msg.item_completed" {
			if e.Call.Command != "" && e.Call.Status == "running" && e.Call.Output != nil {
				c := e.Call
				c.Background = true
				for _, id := range traceProcessIDs(*c.Output) {
					key := processKey{e.Agent, id}
					commands[key] = append(commands[key], e)
				}
			}
			continue
		}
		if e.Call.Command != "" {
			e.Call.EndedAt = e.Call.ResultAt
		}
		key := processKey{e.Agent, e.processID}
		var parent, returned *traceEntry
		if linked := byCall[e.runtimeCallID]; linked != nil && linked.Agent == e.Agent && traceToolName(linked.Call.Name) == "exec" {
			parent, returned = linked, linked
		}
		if e.processID != "" {
			commands[key] = append(commands[key], e)
			for _, w := range launches[key] {
				if codexLaunchPrecedes(w, e) {
					parent, returned = w.entry, w.last
				}
			}
		}
		if parent == nil {
			var best *traceExecWindow
			score := 0
			for _, w := range windows {
				n := codexWindowScore(w, e)
				if n >= score && n != 0 {
					best, score = w, n
				}
			}
			if best != nil {
				parent, returned = best.entry, best.last
			}
		}
		if parent != nil {
			b.linkCodexChild(parent, returned, e)
		}
	}

	// An open transcript can end before the only command's completion is logged.
	for key, owners := range launches {
		if len(owners) != 1 || len(commands[key]) != 0 {
			continue
		}
		w := owners[0]
		matches := traceJSLiteralCmd.FindAllStringSubmatch(w.entry.Call.Input, 2)
		if len(matches) != 1 || len(w.entry.children) != 0 ||
			strings.Count(w.entry.Call.Input, ".exec_command(") != 1 {
			continue
		}
		command := matches[0][1]
		if decoded, err := strconv.Unquote(command); err == nil {
			command = decoded
		} else {
			command = strings.Trim(command, "'`")
			if strings.ContainsAny(command, "\\$") {
				continue
			}
		}
		start := *w.entry
		start.Source.Part += "/command"
		start.RecordType = "event_msg.item_completed"
		start.processID = key.id
		start.Call = &TraceCall{Name: "shell", Input: command, Command: command, Status: "running", Background: true}
		child := b.emit(start)
		b.linkCodexChild(w.entry, w.last, child)
		commands[key] = append(commands[key], child)
	}

	for _, e := range b.entries {
		if e.Call == nil || e.RecordType == "event_msg.item_completed" {
			continue
		}
		c := e.Call
		name := traceToolName(c.Name)
		if name == "write_stdin" || name == "exec" && codexExecInvokes(c, "write_stdin") {
			ids := traceMatchedIDs(tracePollID, c.Input)
			if len(ids) == 0 && c.Output != nil {
				ids = traceProcessIDs(*c.Output)
			}
			for _, id := range ids {
				for _, command := range commands[processKey{e.Agent, id}] {
					if command.Timestamp != nil && e.Timestamp != nil && command.Timestamp.After(*e.Timestamp) {
						continue
					}
					if command.parent != e {
						e.checks = append(e.checks, command)
						command.checks = append(command.checks, e)
					}
				}
			}
		}
		for _, child := range e.children {
			if child.Call.Status == "failed" {
				c.Error, c.Status = traceBool(true), "failed"
			}
		}
		if len(e.children) != 0 && c.Status == "unknown" && c.Output != nil {
			allOK := true
			for _, child := range e.children {
				allOK = allOK && child.Call.Status == "ok"
			}
			if allOK {
				c.Status, c.Error = "ok", traceBool(false)
			}
		}
		e.Summary = codexToolSummary(e)
		if c.Output != nil && len(traceMatchedIDs(traceCellID, *c.Output)) != 0 && c.Status != "failed" {
			c.Status = "running"
		}
		if name == "wait" && len(e.checks) != 0 {
			for _, w := range cells {
				if w.entry == e.checks[0] && w.last == e && c.Status != "running" && w.entry.Call.Status == "running" {
					w.entry.Call.Status = c.Status
				}
			}
		}
	}
}

func codexLaunchPrecedes(w *traceExecWindow, e *traceEntry) bool {
	return w.entry.Timestamp == nil || e.Timestamp == nil || !e.Timestamp.Before(*w.entry.Timestamp)
}

func codexWindowScore(w *traceExecWindow, e *traceEntry) int {
	start, end := w.entry.Timestamp, w.last.Call.ResultAt
	c := w.entry.Call
	if w.entry.Agent != e.Agent || (w.entry.TurnID != "" && e.TurnID != "" && w.entry.TurnID != e.TurnID) {
		return 0
	}
	if e.Call.Command != "" && !codexExecInvokes(c, "exec_command") ||
		e.Call.Command == "" && !codexExecInvokes(c, "apply_patch") {
		return 0
	}
	if start != nil && e.Timestamp != nil {
		if e.Timestamp.Before(*start) || end != nil && e.Timestamp.After(*end) {
			return 0
		}
		if end == nil && w.entry.order > e.order {
			return 0
		}
	} else if w.entry.order >= e.order || (w.last.resultOrder != 0 && w.last.resultOrder < e.order) {
		return 0
	}
	if e.Call.Command != "" {
		for _, quoted := range traceJSLiteralCmd.FindAllStringSubmatch(c.Input, -1) {
			if quoted[1] == strconv.Quote(e.Call.Command) || strings.Trim(quoted[1], "'`") == e.Call.Command {
				return 3
			}
		}
	}
	if end != nil {
		return 2
	}
	return 1
}

func (b *traceBuilder) linkCodexChild(parent, returned, child *traceEntry) {
	child.parent = parent
	parent.children = append(parent.children, child)
	c := child.Call
	if c.Command == "" {
		return
	}
	c.EndedAt = c.ResultAt
	// The first model return after the command started is the end of its
	// foreground wait. A later cell check may also return the launch result.
	endWait := parent.Call.ResultAt
	if endWait == nil || (child.Timestamp != nil && endWait.Before(*child.Timestamp)) {
		endWait = returned.Call.ResultAt
	}
	if endWait != nil && (c.EndedAt == nil || c.EndedAt.After(*endWait)) {
		c.Background = true
		c.ResultAt = endWait
		c.DurationMS = traceElapsed(child.Timestamp, endWait)
	}
}

func codexToolSummary(e *traceEntry) string {
	c := e.Call
	switch traceToolName(c.Name) {
	case "exec":
		var commands []string
		failures, edits := 0, 0
		for _, child := range e.children {
			if child.Call.Command != "" {
				commands = append(commands, limitTraceRunes(traceCommandSummary(child.Call.Command), 70))
				if child.Call.Status == "failed" {
					failures++
				}
			} else if child.Call.Name == "apply_patch" {
				edits++
			}
		}
		if len(commands) == 0 && codexExecInvokes(c, "exec_command") {
			return "Ran commands"
		}
		if len(commands) != 0 {
			s := fmt.Sprintf("Ran %d %s", len(commands), traceNoun(len(commands), "command"))
			if failures != 0 {
				s += fmt.Sprintf(" (%d failed)", failures)
			}
			return s + ": " + limitTraceRunes(strings.Join(commands, "; "), 220)
		}
		if codexExecInvokes(c, "write_stdin") {
			return "Checked on a running command"
		}
		if edits > 0 || codexExecInvokes(c, "apply_patch") {
			return "Applied file changes"
		}
		if codexExecInvokes(c, "view_image") {
			n := strings.Count(c.Input, ".view_image(")
			if n > 1 {
				return fmt.Sprintf("Looked at %d pictures", n)
			}
			return "Looked at a picture"
		}
		return "Ran tool actions"
	case "wait":
		return "Checked on a running tool"
	case "write_stdin":
		return "Checked on a running command"
	case "view_image":
		return "Looked at a picture"
	case "sleep":
		var args struct {
			Duration *int64 `json:"duration_ms"`
		}
		_ = json.Unmarshal([]byte(c.Input), &args)
		if args.Duration != nil {
			return fmt.Sprintf("Waited %g s", float64(*args.Duration)/1000)
		}
		return "Waited"
	}
	return ""
}

func traceCommandSummary(command string) string {
	documents := traceHereDocuments(command)
	var scripts []string
	for _, script := range traceInlineScripts(command, documents) {
		s := fmt.Sprintf("%s script, %d %s", path.Base(script.interpreter), traceLines(script.body), traceNoun(int(traceLines(script.body)), "line"))
		var files []string
		seen := map[string]bool{}
		for _, w := range traceScriptWrites(script) {
			if w.Path != "" && !seen[w.Path] && !traceUnresolvedPath(w.Path) {
				seen[w.Path] = true
				files = append(files, w.Path)
			}
		}
		if len(files) != 0 {
			s += ", writes " + limitTraceRunes(strings.Join(files, ", "), 150)
		}
		scripts = append(scripts, s)
	}
	if len(scripts) != 0 {
		return limitTraceRunes(strings.Join(scripts, "; "), 220)
	}
	lines := strings.Split(strings.TrimSpace(command), "\n")
	if len(documents) != 0 {
		var shell strings.Builder
		start, inputLines := 0, int64(0)
		for _, doc := range documents {
			shell.WriteString(command[start:doc.start])
			start = doc.end
			inputLines += traceLines(command[doc.start:doc.stop])
		}
		shell.WriteString(command[start:])
		return limitTraceRunes(strings.Join(strings.Fields(shell.String()), " "), 175) +
			fmt.Sprintf(" (%d input %s)", inputLines, traceNoun(int(inputLines), "line"))
	}
	var parts []string
	for _, line := range lines {
		if line = strings.TrimSpace(line); line != "" {
			parts = append(parts, line)
		}
	}
	if len(parts) < 2 {
		return limitTraceRunes(strings.Join(parts, " "), 220)
	}
	// Include later commands even when the first line is long.
	if len(parts) > 3 {
		return fmt.Sprintf("%d lines: %s; %s; …; %s", len(lines), limitTraceRunes(parts[0], 55), limitTraceRunes(parts[1], 55), limitTraceRunes(parts[len(parts)-1], 55))
	}
	for i := range parts {
		parts[i] = limitTraceRunes(parts[i], 65)
	}
	return fmt.Sprintf("%d lines: %s", len(lines), strings.Join(parts, "; "))
}

func traceSortedEntries(entries []*traceEntry) []*traceEntry {
	ordered := append([]*traceEntry(nil), entries...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].order < ordered[j].order })
	return ordered
}
