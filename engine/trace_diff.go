package engine

import (
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

type traceDiff struct {
	Path    string          `json:"path"`
	Added   *int64          `json:"added"`
	Removed *int64          `json:"removed"`
	Lines   []traceDiffLine `json:"lines,omitempty"`
	Message string          `json:"message,omitempty"`
	Command string          `json:"command,omitempty"`
}

type traceDiffLine struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	Old  int    `json:"old,omitempty"`
	New  int    `json:"new,omitempty"`
}

func traceDiffs(trace Trace) map[string]traceDiff {
	diffs := make(map[string]traceDiff)
	for _, e := range trace.Events {
		if e.Write != nil {
			diffs[e.ID] = displayTraceDiff(e.Write)
		}
	}
	return diffs
}

func displayTraceDiff(w *TraceWrite) traceDiff {
	d := traceDiff{Path: w.Path, Added: w.LinesAdded, Removed: w.LinesRemoved}
	if w.Certainty == "possible" {
		d.Message, d.Command = "The command suggests a write. File content was not recorded.", w.Content
		return d
	}
	if w.Tool == "NotebookEdit" && w.Diff != "" {
		d.Message = w.Diff
	}
	switch {
	case w.Tool == "NotebookEdit" && w.Content != "":
		d.Lines = parseTraceDiff(prefixedTraceLines("+", w.Content))
	case w.Tool == "NotebookEdit" && w.LinesAdded == nil:
		if d.Message != "" {
			d.Message += " · "
		}
		d.Message += "File content was not recorded."
		return d
	case w.Tool == "NotebookEdit":
		// An empty recorded source has no diff lines.
	case w.Diff != "":
		d.Lines = parseTraceDiff(w.Diff)
	case w.Content != "" || w.original != "":
		d.Lines = parseTraceDiff(prefixedTraceLines("-", w.original) + prefixedTraceLines("+", w.Content))
	}
	if len(d.Lines) == 0 {
		message := "File content was not recorded."
		if w.LinesAdded != nil && w.LinesRemoved != nil {
			message = "The recorded change has no diff lines."
		}
		if d.Message != "" {
			d.Message += " · "
		}
		d.Message += message
	}
	return d
}

var traceHunk = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(?: |$)`)

type traceDiffRange struct {
	next, remaining int
}

func newTraceDiffRange(start, count string) traceDiffRange {
	next, _ := strconv.Atoi(start)
	remaining := 1
	if count != "" {
		remaining, _ = strconv.Atoi(count)
	}
	return traceDiffRange{next, remaining}
}

func (r *traceDiffRange) line() int {
	if r.next < 1 || r.remaining < 1 {
		return 0
	}
	n := r.next
	r.next++
	r.remaining--
	return n
}

func parseTraceDiff(diff string) []traceDiffLine {
	codex := strings.HasPrefix(diff, "*** Add File: ") || strings.HasPrefix(diff, "*** Update File: ") ||
		strings.HasPrefix(diff, "*** Delete File: ")
	unified := strings.HasPrefix(diff, "--- ") && strings.Contains(diff, "\n+++ ") && strings.Contains(diff, "\n@@")
	var lines []traceDiffLine
	var old, new traceDiffRange
	for _, text := range strings.Split(strings.TrimSuffix(diff, "\n"), "\n") {
		line := traceDiffLine{Kind: "context", Text: text}
		switch {
		case codex && (strings.HasPrefix(text, "*** ") || text == ""):
			// The patch protocol adds file and end-of-file markers.
			continue
		case unified && (strings.HasPrefix(text, "--- ") || strings.HasPrefix(text, "+++ ")):
			line.Kind = "meta"
		case strings.HasPrefix(text, "@@"):
			line.Kind = "hunk"
			old, new, unified = traceDiffRange{}, traceDiffRange{}, false
			// Codex patch headings can contain a context anchor after @@.
			if !codex {
				if m := traceHunk.FindStringSubmatch(text); m != nil {
					old, new = newTraceDiffRange(m[1], m[2]), newTraceDiffRange(m[3], m[4])
				}
			}
		case strings.HasPrefix(text, "+"):
			line.Kind, line.New = "add", new.line()
		case strings.HasPrefix(text, "-"):
			line.Kind, line.Old = "remove", old.line()
		case strings.HasPrefix(text, " "):
			line.Old, line.New = old.line(), new.line()
		case strings.HasPrefix(text, "\\ "):
			line.Kind = "meta"
		}
		lines = append(lines, line)
	}
	return lines
}

var traceDiffColors = map[string]string{"add": "32", "remove": "31", "hunk": "2", "meta": "2"}

func writeTraceTextDiff(w io.Writer, diff traceDiff, color bool) {
	if diff.Message != "" {
		traceTextBody(w, "", diff.Message)
	}
	if diff.Command != "" {
		traceTextBody(w, "Shell command", diff.Command)
	}
	if len(diff.Lines) == 0 {
		return
	}
	fmt.Fprintf(w, "%23s\n", "Diff")
	for _, line := range diff.Lines {
		text := traceTerminal(line.Text)
		if code := traceDiffColors[line.Kind]; color && code != "" {
			text = "\x1b[" + code + "m" + text + "\x1b[0m"
		}
		fmt.Fprintf(w, "                        %s\n", text)
	}
}
