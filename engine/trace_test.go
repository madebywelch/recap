package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func readTraceFixture(t *testing.T, source string, noRedact bool) Trace {
	t.Helper()
	file, err := os.Open(filepath.Join("..", "testdata", "trace-"+source+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	trace, err := ParseTrace(file, noRedact)
	if err != nil {
		t.Fatal(err)
	}
	return trace
}

func traceEventsOf(trace Trace, kind string) []TraceEvent {
	var events []TraceEvent
	for _, event := range trace.Events {
		if event.Kind == kind {
			events = append(events, event)
		}
	}
	return events
}

func requireTraceNumber(t *testing.T, n *int64, want int64) {
	t.Helper()
	if n == nil || *n != want {
		t.Fatalf("got %v, want %d", n, want)
	}
}

func checkTraceOrder(t *testing.T, trace Trace, wantDuration int64) {
	t.Helper()
	requireTraceNumber(t, trace.Header.DurationMS, wantDuration)
	var previous int64
	for _, e := range trace.Events {
		if e.Timestamp == nil || e.OffsetMS == nil || e.Timestamp.Sub(*trace.Header.Start).Milliseconds() != *e.OffsetMS || *e.OffsetMS < previous {
			t.Fatalf("bad offset/order after %d ms: %+v", previous, e)
		}
		if e.ID == "" || e.Agent == "" {
			t.Fatalf("missing identity: %+v", e)
		}
		previous = *e.OffsetMS
	}
}

func TestClaudeTrace(t *testing.T) {
	trace := readTraceFixture(t, "claude", false)
	checkTraceOrder(t, trace, 72700)
	h := trace.Header
	if h.Tool != "claude" || h.Turns != 2 || h.FilesWritten != 4 || h.PossibleFiles != 1 || h.MalformedLines != 1 {
		t.Fatalf("unexpected header: %+v", h)
	}
	requireTraceNumber(t, h.Tokens.Input, 704)
	requireTraceNumber(t, h.Tokens.Output, 1375)
	requireTraceNumber(t, h.Tokens.Cached, 0)
	requireTraceNumber(t, h.Tokens.CacheWrite, 9240)
	requireTraceNumber(t, h.Tokens.Reasoning, 24)
	requireTraceNumber(t, h.Tokens.CacheWriteShort, 640)
	requireTraceNumber(t, h.Tokens.CacheWriteLong, 200)
	if !reflect.DeepEqual(h.Models, []string{"claude-sonnet-example"}) {
		t.Fatalf("unexpected model usage: %+v", h)
	}

	inputs := traceEventsOf(trace, "input")
	if len(inputs) != 3 || inputs[0].Injected || !inputs[1].Injected || !strings.Contains(inputs[1].Text, "<system-reminder>") {
		t.Fatalf("unexpected inputs: %+v", inputs)
	}
	requireTraceNumber(t, inputs[0].OffsetMS, 420)
	outputs := traceEventsOf(trace, "output")
	if len(outputs) != 4 || outputs[1].Agent != "reviewer" {
		t.Fatalf("subagent output missing: %+v", outputs)
	}
	thinking := traceEventsOf(trace, "thinking")
	if len(thinking) != 2 || thinking[0].Thinking != "text" || !strings.Contains(thinking[0].Text, "creation time") ||
		thinking[1].Thinking != "encrypted" || thinking[1].Text != "" || thinking[1].Tokens != nil {
		t.Fatalf("unexpected thinking events: %+v", thinking)
	}
	other := traceEventsOf(trace, "other")
	if len(other) != 1 || other[0].RecordType != "future_record" || len(traceEventsOf(trace, "compaction")) != 1 {
		t.Fatalf("structural records missing: %+v", other)
	}

	calls := traceEventsOf(trace, "tool")
	read, write, failed := calls[0].Call, calls[1].Call, calls[len(calls)-1].Call
	if read.Output == nil || !strings.Contains(*read.Output, "package internal") || read.Error == nil || *read.Error ||
		write.ResultAt == nil || write.Output == nil || *write.Output != "Created internal/export.go" || failed.Error == nil || !*failed.Error {
		t.Fatalf("calls not paired: %+v %+v %+v", read, write, failed)
	}
	requireTraceNumber(t, read.DurationMS, 1400)
	requireTraceNumber(t, write.DurationMS, 2260)
	writes := traceEventsOf(trace, "write")
	if len(writes) != 6 {
		t.Fatalf("want five recorded writes and one possible write, got %d", len(writes))
	}
	for i, want := range []struct {
		path, tool, content, diff string
		added, removed            int64
	}{
		{"internal/export.go", "Write", "func Export", "", 5, 0},
		{"cmd/notes/main.go", "Edit", "", "+    exportNotes()", 2, 0},
		{"README.md", "MultiEdit", "", "+Listing and exporting notes", 2, 1},
		{"examples/notes.ipynb", "NotebookEdit", "!notes export\n", "Cell export-demo", 1, 0},
	} {
		e, w := writes[i], writes[i].Write
		if w.Path != want.path || w.Tool != want.tool || w.Certainty != "recorded" || w.CallID == "" || w.CallEvent == "" ||
			!strings.Contains(w.Content, want.content) || !strings.Contains(w.Diff, want.diff) {
			t.Fatalf("unexpected write: %+v", w)
		}
		requireTraceNumber(t, w.LinesAdded, want.added)
		requireTraceNumber(t, w.LinesRemoved, want.removed)
		if i == 0 {
			requireTraceNumber(t, e.OffsetMS, 10460)
			if w.CallEvent != calls[1].ID {
				t.Fatalf("write points to %q, want %q", w.CallEvent, calls[1].ID)
			}
		}
	}
	w := writes[4].Write
	if w.Certainty != "possible" || w.Path != "reports/test.log" || w.LinesAdded != nil || !strings.Contains(w.Content, "tee") {
		t.Fatalf("unexpected shell write: %+v", w)
	}
}

func TestTraceDemo(t *testing.T) {
	trace := readTraceFixture(t, "demo", false)
	checkTraceOrder(t, trace, 1040000)
	h := trace.Header
	if h.Tool != "claude" || h.MalformedLines != 0 || h.Turns != 7 || h.FilesWritten != 3 || h.PossibleFiles != 0 || h.ScratchFiles != 1 {
		t.Fatalf("unexpected demo header: %+v", h)
	}
	wantCalls := map[string]int{"Bash": 20, "Edit": 3, "Glob": 1, "Grep": 4, "Read": 7}
	if !reflect.DeepEqual(h.ToolCalls, wantCalls) {
		t.Fatalf("tool calls = %v, want %v", h.ToolCalls, wantCalls)
	}
	for kind, want := range map[string]int{"input": 7, "output": 9, "thinking": 8, "usage": 49, "write": 4, "commit": 1} {
		if got := len(traceEventsOf(trace, kind)); got != want {
			t.Errorf("%s events = %d, want %d", kind, got, want)
		}
	}
	for _, e := range traceEventsOf(trace, "tool") {
		if e.Call.Output == nil || e.Call.DurationMS == nil {
			t.Errorf("demo call %s lacks a timed result", e.Call.ID)
		}
	}
	for _, e := range traceEventsOf(trace, "write") {
		if e.Write.Certainty == "recorded" && (!strings.HasPrefix(e.Write.Diff, "@@ -") || e.Write.CallEvent == "") {
			t.Errorf("demo write lacks a numbered diff or tool link: %+v", e.Write)
		}
	}
	// The last response rebuilt its cache after a command ran past the 5-minute lifetime.
	if r := h.CacheRebuilds; r == nil || r.AfterPause.Count != 1 || r.Other.Count != 0 || r.AfterCompaction.Count != 0 {
		t.Errorf("demo cache rebuilds: %+v", h.CacheRebuilds)
	}
	// The closing steps: one response with several parts, a commit, a background server and a screenshot.
	var server, screenshot TraceEvent
	for _, e := range traceEventsOf(trace, "tool") {
		if strings.HasPrefix(e.Call.Command, "go run ") {
			server = e
		}
		if len(e.Images) != 0 {
			screenshot = e
		}
	}
	if !server.Call.Background || server.Call.Status != "ok" {
		t.Errorf("background server call: %+v", server.Call)
	}
	if screenshot.Call == nil || screenshot.Summary != "Read · /tmp/field-notes-empty.png · picture 2560x1600 · 400ms" {
		t.Errorf("screenshot summary: %q", screenshot.Summary)
	}
	if len(screenshot.FoldedSources) != 1 || screenshot.FoldedSources[0].Kind != "input" || *screenshot.Call.Output != "" {
		t.Errorf("the scaled-picture note should fold into the Read call: %+v", screenshot.FoldedSources)
	}
	for _, e := range traceEventsOf(trace, "input") {
		if strings.Contains(e.Text, "[Image:") || strings.Contains(e.Summary, "[Image:") {
			t.Errorf("picture note shown as input: %q", e.Summary)
		}
	}
	if r := h.ReportedCost; r == nil || r.TotalUSD != 0.3678 || r.Source != "Claude Code" {
		t.Errorf("reported cost: %+v", h.ReportedCost)
	}
	if got := h.Records["cost-state"]; got.Folded != 1 || got.Shown != 0 {
		t.Errorf("cost-state record counted as %+v", got)
	}
	for _, e := range trace.Events {
		if e.Kind == "other" {
			t.Errorf("unrecognized row: %+v", e)
		}
	}
}

func TestCodexTrace(t *testing.T) {
	trace := readTraceFixture(t, "codex", false)
	checkTraceOrder(t, trace, 21000)
	h := trace.Header
	if h.Tool != "codex" || h.Turns != 1 || h.FilesWritten != 5 || h.PossibleFiles != 3 || h.MalformedLines != 1 {
		t.Fatalf("unexpected header: %+v", h)
	}
	requireTraceNumber(t, h.Tokens.Input, 320)
	requireTraceNumber(t, h.Tokens.Output, 54)
	requireTraceNumber(t, h.Tokens.Cached, 128)
	requireTraceNumber(t, h.Tokens.Reasoning, 21)
	usage := traceEventsOf(trace, "usage")
	if len(usage) != 2 || usage[0].RecordType != "event_msg.token_count" || usage[1].RecordType != "token_usage_record" ||
		usage[1].Model != "codex-example" {
		t.Fatalf("usage duplicate or unavailable: %+v", usage)
	}

	inputs := traceEventsOf(trace, "input")
	if len(inputs) != 1 || inputs[0].Injected || len(traceEventsOf(trace, "context")) != 2 {
		t.Fatalf("unexpected inputs: %+v", inputs)
	}
	outputs := traceEventsOf(trace, "output")
	if len(outputs) != 2 || outputs[1].Agent != "example-helper" {
		t.Fatalf("subagent output missing: %+v", outputs)
	}
	thinking := traceEventsOf(trace, "thinking")
	if len(thinking) != 4 {
		t.Fatalf("want four reasoning events: %+v", thinking)
	}
	for i, status := range []string{"text", "summary", "encrypted", "empty"} {
		if e := thinking[i]; e.Thinking != status || (e.Text == "") != (i > 1) {
			t.Errorf("unexpected reasoning: %+v", e)
		}
	}
	requireTraceNumber(t, thinking[2].Tokens.Reasoning, 5)
	if thinking[3].Tokens != nil {
		t.Fatalf("fabricated empty reasoning count: %+v", thinking[3].Tokens)
	}

	calls := traceEventsOf(trace, "tool")
	if len(calls) != 6 || calls[0].Call.Output == nil || *calls[0].Call.Output != "Success. Updated files." ||
		calls[1].Call.Error == nil || *calls[1].Call.Error || calls[2].Call.Error == nil || !*calls[2].Call.Error ||
		calls[4].Call.Name != "shell" || calls[4].Call.Output == nil || *calls[4].Call.Output != "" {
		t.Fatalf("unexpected tool pairing: %+v", calls)
	}
	requireTraceNumber(t, calls[0].Call.DurationMS, 1250)
	requireTraceNumber(t, calls[4].OffsetMS, 12400)
	requireTraceNumber(t, calls[4].Call.DurationMS, 400)

	writes := traceEventsOf(trace, "write")
	if len(writes) != 8 {
		t.Fatalf("want five patch writes and three shell writes, got %d", len(writes))
	}
	for i, want := range []struct{ path, operation string }{
		{"export.txt", "add"}, {"README.md", "edit"}, {"notes.txt", "move"}, {"legacy.txt", "delete"},
	} {
		e, w := writes[i], writes[i].Write
		if w.Path != want.path || w.Operation != want.operation || w.Certainty != "recorded" || w.CallEvent != calls[0].ID || w.Diff == "" {
			t.Fatalf("unexpected patch write: %+v", w)
		}
		requireTraceNumber(t, e.OffsetMS, 7250)
	}
	if w := writes[0].Write; w.Content != "One note\nSecond note\n" {
		t.Fatalf("patch addition is wrong: %+v", w)
	}
	requireTraceNumber(t, writes[0].Write.LinesAdded, 2)
	requireTraceNumber(t, writes[1].Write.LinesRemoved, 1)
	if writes[2].Write.FromPath != "notes.old" || writes[3].Write.LinesRemoved != nil {
		t.Fatalf("unexpected move/delete counts: %+v %+v", writes[2].Write, writes[3].Write)
	}
	if w := writes[6].Write; w.Certainty != "possible" || w.Path != "reports/complete" || w.CallEvent != calls[4].ID {
		t.Fatalf("unexpected nested command write: %+v", w)
	}
	native := writes[7]
	if w := native.Write; w.Certainty != "recorded" || w.Path != "example.txt" || w.CallEvent != calls[5].ID || !strings.Contains(w.Diff, "+line") {
		t.Fatalf("unexpected runtime patch write: %+v", w)
	}
	requireTraceNumber(t, native.OffsetMS, 17400)
	requireTraceNumber(t, native.Write.LinesAdded, 2)
	requireTraceNumber(t, native.Write.LinesRemoved, 1)
	requireTraceNumber(t, calls[5].Call.DurationMS, 400)
}

func TestTraceShellWrites(t *testing.T) {
	cases := []struct {
		command string
		paths   []string
	}{
		{`printf "%s" value > "out file.txt"; echo again >> log.txt`, []string{"out file.txt", "log.txt"}},
		{`test-runner 2>errors.log | tee -a output.log`, []string{"errors.log", "output.log"}},
		{`sed -i 's/foo/bar/' file.txt`, []string{"file.txt"}},
		{`mv before.txt after.txt && cp a.txt b.txt && rm -rf tmp`, []string{"after.txt", "before.txt", "b.txt", "tmp"}},
		{`git apply example.patch`, []string{""}},
		{`cat file.txt; echo ">" x; cat < input.txt 2>&1; git apply --check example.patch; sed -i`, nil},
		// Heredoc bodies are input, so a ">" inside them is not a redirect.
		{"python3 - <<'EOF' > report.txt\nprint(1 > 0)\nrows = [x for x in y if x > 2]\nEOF\necho done > done.txt", []string{"report.txt", "done.txt"}},
		{"cat <<-\"END\" | tee notes.md\n\tconst f = e => e > 1;\n\tEND\n(cd sub && make > build.log)", []string{"notes.md", "build.log"}},
		{"node <<JS\nlet a = b > c;", nil},
	}
	for _, c := range cases {
		t.Run(c.command, func(t *testing.T) {
			var got []string
			for _, w := range shellWrites(c.command) {
				got = append(got, w.Path)
				if w.Certainty != "possible" || w.Content != c.command || w.LinesAdded != nil || w.LinesRemoved != nil {
					t.Fatalf("unsupported shell inference: %+v", w)
				}
			}
			if !reflect.DeepEqual(got, c.paths) {
				t.Fatalf("paths = %v, want %v", got, c.paths)
			}
		})
	}
}

func TestTraceHTMLClockRangeAcrossDaylightSaving(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	clock := TraceClock{location: loc, hour12: true}
	start := time.Date(2026, 3, 8, 6, 30, 0, 0, time.UTC)
	trace := Trace{Header: TraceHeader{Start: &start, DurationMS: traceNumber(time.Hour.Milliseconds())}}
	got := clock.pageClock(trace).Transitions
	want := []traceZoneTransition{
		{start.UnixMilli(), traceZoneAt{-5 * 3600, "EST"}},
		{start.Add(30 * time.Minute).UnixMilli(), traceZoneAt{-4 * 3600, "EDT"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("range clock transitions = %+v, want %+v", got, want)
	}
}

func TestTraceRedactionAndHTMLEscaping(t *testing.T) {
	const key = "sk_example_0123456789abcdef"
	const password = "plainfixture0123456789"
	const attack = "</script><script>window.traceInjected = true</script>"
	const img = `<img src=x onerror="window.traceInjected = true">`
	const noteMarkup = "Note: " + attack + " " + img + " sk_notefixture_0123456789abcdef\x1b[31m"
	diffInput := `{"type":"response_item","payload":{"type":"custom_tool_call","call_id":"test-diff","name":"apply_patch","input":%s}}`
	patch, err := json.Marshal("*** Begin Patch\n*** Add File: markup.txt\n+" + attack + "\n+" + img + "\n+" + key + "\n*** End Patch")
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile(filepath.Join("..", "testdata", "trace-codex.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	input := string(fixture) + "\n" + fmt.Sprintf(diffInput, patch)
	for _, raw := range []bool{false, true} {
		trace, err := ParseTrace(strings.NewReader(input), raw)
		if err != nil {
			t.Fatal(err)
		}
		trace.Notes = trace.ResolveNotes([]TraceNote{{
			ID: "note-test", Text: noteMarkup, Author: "Tester",
			Anchor: TraceNoteAnchor{Kind: "moment", OffsetMS: traceNumber(500)},
		}})
		jsonData, err := json.Marshal(trace)
		if err != nil {
			t.Fatal(err)
		}
		var html, terminal bytes.Buffer
		if err := WriteTraceHTML(&html, trace); err != nil {
			t.Fatal(err)
		}
		if err := WriteTraceText(&terminal, trace, true, false); err != nil {
			t.Fatal(err)
		}
		for _, output := range [][]byte{jsonData, html.Bytes(), terminal.Bytes()} {
			for _, secret := range []string{key, password} {
				if bytes.Contains(output, []byte(secret)) != raw {
					t.Errorf("unexpected exposure for raw=%t", raw)
				}
			}
			if bytes.Contains(output, []byte("[REDACTED]")) == raw {
				t.Errorf("redaction marker does not match raw=%t", raw)
			}
		}
		if strings.Contains(html.String(), attack) || strings.Contains(html.String(), img) || strings.Count(html.String(), "</script>") != 2 {
			t.Fatal("transcript content can close the data script")
		}
		_, after, ok := strings.Cut(html.String(), `<script id="trace-data" type="application/json">`)
		firstScript, _, closed := strings.Cut(after, "</script>")
		var decoded struct {
			Trace
			Diffs map[string]traceDiff
		}
		if !ok || !closed || json.Unmarshal([]byte(firstScript), &decoded) != nil {
			t.Fatal("embedded JSON cannot be decoded")
		}
		if len(decoded.Notes) != 1 || decoded.Notes[0].Text != noteMarkup || strings.Contains(terminal.String(), "\x1b[31m") ||
			!strings.Contains(terminal.String(), "sk_notefixture_0123456789abcdef") {
			t.Fatal("note markup did not round-trip in HTML or was unsafe or redacted in terminal output")
		}
		if calls := traceEventsOf(decoded.Trace, "tool"); calls[1].Call.Output == nil || !strings.Contains(*calls[1].Call.Output, attack) {
			t.Fatal("escaped transcript markup did not round-trip")
		}
		var markup traceDiff
		for _, diff := range decoded.Diffs {
			if diff.Path == "markup.txt" {
				markup = diff
				break
			}
		}
		if len(markup.Lines) != 3 || markup.Lines[0].Text != "+"+attack || markup.Lines[1].Text != "+"+img ||
			strings.Contains(markup.Lines[2].Text, key) != raw {
			t.Fatal("embedded diff markup or redaction did not round-trip")
		}
	}
}

func TestTraceMissingTimestampsAndOrphanResults(t *testing.T) {
	input := `{"type":"session_meta","payload":{"id":"test"}}
{"type":"response_item","payload":{"type":"function_call_output","call_id":"orphan","output":"message"}}
{"type":"response_item","payload":{"type":"function_call","name":"wait","call_id":"unfinished"}}
`
	trace, err := ParseTrace(strings.NewReader(input), false)
	if err != nil {
		t.Fatal(err)
	}
	if trace.Header.Start != nil || trace.Header.DurationMS != nil || len(trace.Events) != 3 {
		t.Fatalf("unexpected timestamps or events: %+v", trace)
	}
	for _, e := range trace.Events {
		if e.OffsetMS != nil || e.Timestamp != nil {
			t.Fatalf("invented time: %+v", e)
		}
	}
	if trace.Events[1].Kind != "tool_result" || !strings.Contains(trace.Events[1].Text, "message") ||
		trace.Events[2].Call.Output != nil || trace.Events[2].Call.Error != nil {
		t.Fatalf("unmatched tool lifecycle lost: %+v", trace.Events)
	}
}

// Claude Code records context additions alongside internal request bookkeeping.
func TestClaudeTraceContextAndBookkeeping(t *testing.T) {
	input := `{"type":"user","uuid":"u1","sessionId":"s","cwd":"/w","timestamp":"2026-06-12T14:20:00Z","message":{"role":"user","content":"Run the tests."}}
{"type":"api-request","id":"r1","sessionId":"s","timestamp":"2026-06-12T14:20:01Z","params":{"model":"m","max_tokens":1}}
{"type":"api-request-blob","hash":"h","sessionId":"s","message":{"role":"user"}}
{"type":"api-request-shape","sessionId":"s","timestamp":"2026-06-12T14:20:01Z","shape":{"tools":[]}}
{"type":"attachment","uuid":"a1","sessionId":"s","timestamp":"2026-06-12T14:20:01Z","attachment":{"type":"deferred_tools_record","names":["Edit"]}}
{"type":"atis-latch","sessionId":"s","atis":{}}
{"type":"last-prompt","sessionId":"s","lastPrompt":"Run the tests."}
{"type":"tools-used","sessionId":"s","names":["Bash"]}
{"type":"assistant","uuid":"a2","sessionId":"s","cwd":"/w","timestamp":"2026-06-12T14:20:05Z","message":{"role":"assistant","model":"m","content":[{"type":"text","text":"Done."}]}}
`
	trace, err := ParseTrace(strings.NewReader(input), false)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range trace.Events {
		kinds = append(kinds, e.Kind)
	}
	if strings.Join(kinds, ",") != "session_start,input,settings,context,output" || trace.Header.MalformedLines != 0 {
		t.Fatalf("bookkeeping records became events: %v", kinds)
	}
}

func TestTracePageDiffs(t *testing.T) {
	for _, fixture := range []struct {
		name string
		want []traceDiff
	}{
		{"claude", []traceDiff{
			{Path: "internal/export.go", Added: traceNumber(5), Removed: traceNumber(0), Lines: []traceDiffLine{
				{Kind: "add", Text: "+package internal"}, {Kind: "add", Text: "+"},
				{Kind: "add", Text: "+func Export(notes []Note) string {"},
				{Kind: "add", Text: "+    return plainText(notes)"}, {Kind: "add", Text: "+}"},
			}},
			{Path: "cmd/notes/main.go", Added: traceNumber(2), Removed: traceNumber(0), Lines: []traceDiffLine{
				{Kind: "hunk", Text: "@@"}, {Kind: "add", Text: "+case \"export\":"}, {Kind: "add", Text: "+    exportNotes()"},
			}},
			{Path: "README.md", Added: traceNumber(2), Removed: traceNumber(1), Lines: []traceDiffLine{
				{Kind: "hunk", Text: "@@ -3,2 +3,2 @@"}, {Kind: "context", Text: " ## Commands", Old: 3, New: 3},
				{Kind: "remove", Text: "-Listing notes", Old: 4}, {Kind: "add", Text: "+Listing and exporting notes", New: 4},
				{Kind: "hunk", Text: "@@ -10,1 +10,2 @@"}, {Kind: "context", Text: " notes list", Old: 10, New: 10},
				{Kind: "add", Text: "+notes export", New: 11},
			}},
			{Path: "examples/notes.ipynb", Added: traceNumber(1), Removed: traceNumber(0), Message: "Cell export-demo",
				Lines: []traceDiffLine{{Kind: "add", Text: "+!notes export"}}},
			{Path: "reports/test.log", Message: "The command suggests a write. File content was not recorded.",
				Command: "go test ./... | tee reports/test.log"},
		}},
		{"codex", []traceDiff{
			{Path: "export.txt", Added: traceNumber(2), Removed: traceNumber(0), Lines: []traceDiffLine{
				{Kind: "add", Text: "+One note"}, {Kind: "add", Text: "+Second note"},
			}},
			{Path: "README.md", Added: traceNumber(1), Removed: traceNumber(1), Lines: []traceDiffLine{
				{Kind: "hunk", Text: "@@"}, {Kind: "remove", Text: "-List notes"}, {Kind: "add", Text: "+List or export notes"},
			}},
			{Path: "notes.txt", Added: traceNumber(0), Removed: traceNumber(0), Lines: []traceDiffLine{
				{Kind: "hunk", Text: "@@"}, {Kind: "context", Text: " Keep notes in order"},
			}},
			{Path: "legacy.txt", Added: traceNumber(0), Message: "File content was not recorded."},
		}},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			trace := readTraceFixture(t, fixture.name, false)
			var page bytes.Buffer
			if err := WriteTraceHTML(&page, trace); err != nil {
				t.Fatal(err)
			}
			_, data, _ := strings.Cut(page.String(), `<script id="trace-data" type="application/json">`)
			data, _, _ = strings.Cut(data, "</script>")
			var embedded struct {
				Diffs map[string]traceDiff
			}
			if err := json.Unmarshal([]byte(data), &embedded); err != nil {
				t.Fatal(err)
			}
			writes := traceEventsOf(trace, "write")
			for i, want := range fixture.want {
				if got := embedded.Diffs[writes[i].ID]; !reflect.DeepEqual(got, want) {
					t.Errorf("%s diff = %+v, want %+v", want.Path, got, want)
				}
				if fixture.name == "codex" && writes[i].Write.CallEvent != writes[0].Write.CallEvent {
					t.Errorf("%s is not linked to the multi-file patch", want.Path)
				}
			}
		})
	}
}

func TestTraceDiffEvidence(t *testing.T) {
	anchor := parseTraceDiff("*** Update File: README.md\n@@ -12 +34 @@\n-old\n+new\n")
	if anchor[1].Old != 0 || anchor[2].New != 0 {
		t.Fatal("Codex patch context anchors were treated as line numbers")
	}
	incomplete := parseTraceDiff("@@ -0,1 +8,1 @@\n-old\n+new\n")
	if incomplete[0].Text != "@@" || incomplete[1].Old != 0 || incomplete[2].New != 8 {
		t.Fatal("missing hunk start changed the displayed line numbers")
	}
	content := "old\n\n"
	writes := codexPatchChanges(map[string]codexPatchChange{"old.txt": {Type: "delete", Content: &content}})
	diff := displayTraceDiff(&writes[0])
	want := []traceDiffLine{{Kind: "remove", Text: "-old"}, {Kind: "remove", Text: "-"}}
	if !reflect.DeepEqual(diff.Lines, want) {
		t.Fatalf("recorded deletion diff = %+v, want %+v", diff.Lines, want)
	}
}

func TestTraceRelativePath(t *testing.T) {
	for _, c := range []struct{ name, cwd, path, want string }{
		{"inside", "/home/dev/field-notes", "/home/dev/field-notes/internal/list.go", "internal/list.go"},
		{"outside", "/home/dev/field-notes", "/tmp/tests.log", "/tmp/tests.log"},
		{"sibling", "/home/dev/field-notes", "/home/dev/field-notes-old/x.go", "/home/dev/field-notes-old/x.go"},
		{"no cwd", "", "/home/dev/field-notes/x.go", "/home/dev/field-notes/x.go"},
		{"no path", "/home/dev/field-notes", "", ""},
		{"equal", "/home/dev/field-notes/", "/home/dev/field-notes", "."},
		{"trailing slash", "/home/dev/field-notes/", "/home/dev/field-notes/internal/", "internal"},
		{"relative", "/home/dev/field-notes", "./internal/list.go", "./internal/list.go"},
		{"relative cwd", "field-notes", "/field-notes/x.go", "/field-notes/x.go"},
		{"parent traversal", "/home/dev/field-notes", "/home/dev/field-notes/../x.go", "/home/dev/field-notes/../x.go"},
		{"POSIX case", "/home/dev/field-notes", "/home/dev/Field-Notes/x.go", "/home/dev/Field-Notes/x.go"},
		{"root", "/", "/home/dev/field-notes", "home/dev/field-notes"},
		{"Windows drive", `C:\Dev\Notes\`, `c:\dev\notes\src\list.go`, `src\list.go`},
		{"Windows forward slash", `C:\Dev\Notes`, "c:/dev/notes/src/list.go", "src/list.go"},
		{"Windows sibling", `C:\Dev\Notes`, `C:\Dev\Notes-old\x.go`, `C:\Dev\Notes-old\x.go`},
		{"Windows other drive", `C:\Dev\Notes`, `D:\Dev\Notes\x.go`, `D:\Dev\Notes\x.go`},
		{"Windows share", `\\server\share\Notes`, `\\SERVER\share\Notes\src\x.go`, `src\x.go`},
		{"Windows other share", `\\server\share`, `\\server\share-old\x.go`, `\\server\share-old\x.go`},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := traceRelativePath(c.cwd, c.path); got != c.want {
				t.Errorf("traceRelativePath(%q, %q) = %q, want %q", c.cwd, c.path, got, c.want)
			}
		})
	}
}

func TestTraceDisplayToolPaths(t *testing.T) {
	const cwd = "/home/dev/field-notes"
	const file = cwd + "/src/main.go"
	for _, c := range []struct{ name, input, summary string }{
		{"Read", `{"file_path":"` + file + `"}`, "Read · src/main.go"},
		{"Edit", `{"file_path":"` + file + `"}`, "Edit · src/main.go"},
		{"Write", `{"file_path":"` + file + `"}`, "Write · src/main.go"},
		{"read_file", `{"path":"` + file + `"}`, "read_file · src/main.go"},
		{"apply_patch", "*** Begin Patch\n*** Update File: " + file + "\n@@\n-old\n+new\n*** End Patch", "apply_patch · src/main.go"},
		{"apply_patch", `{"` + file + `":{"type":"update"}}`, "apply_patch · src/main.go"},
		{"exec_command", `{"cmd":"cat ` + file + `","path":"` + file + `"}`, "exec_command · cat " + file},
	} {
		e := TraceEvent{Kind: "tool", Call: &TraceCall{Name: c.name, Input: c.input}}
		e.Summary = traceSummary(e)
		label := traceDisplayLabel(e, cwd)
		if label.Summary != c.summary || (c.name != "exec_command" && !reflect.DeepEqual(label.Paths, []string{file})) {
			t.Errorf("%s label = %+v, want summary %q", c.name, label, c.summary)
		}
		if got := traceDisplayLabel(e, "").Summary; got != e.Summary {
			t.Errorf("label without cwd changed from %q to %q", e.Summary, got)
		}
	}
}

func TestTraceTextHeaderCounts(t *testing.T) {
	for _, c := range []struct {
		count int
		want  string
	}{
		{0, "0 files written · 0 possible files · 0 malformed lines skipped"},
		{1, "1 file written · 1 possible file · 1 malformed line skipped"},
		{2, "2 files written · 2 possible files · 2 malformed lines skipped"},
	} {
		trace := Trace{Header: TraceHeader{Prompts: c.count, FilesWritten: c.count, PossibleFiles: c.count, MalformedLines: c.count}}
		var out bytes.Buffer
		if err := WriteTraceText(&out, trace, false, false); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(out.String(), "\n")
		if want := fmt.Sprintf("%d %s · 0 responses · 0 commands (0 failed)", c.count, traceNoun(c.count, "prompt")); lines[2] != want {
			t.Errorf("activity = %q, want %q", lines[2], want)
		}
		if got := lines[3]; got != c.want {
			t.Errorf("header = %q, want %q", got, c.want)
		}
	}
}

// A picture in a Codex tool result attaches to the call as type and size, never as output text.
func TestTraceCodexPicture(t *testing.T) {
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAQAAAADCAIAAAA7ljmRAAAAEUlEQVR4nGMQEBAQEBBgYAAAI4UCwVi7ZNcAAAAASUVORK5CYII="
	transcript := `{"timestamp":"2026-02-11T09:42:00.000Z","type":"session_meta","payload":{"id":"codex-img","cwd":"/workspace/example"}}
{"timestamp":"2026-02-11T09:42:01.000Z","type":"response_item","payload":{"type":"function_call","name":"view_image","call_id":"v1","arguments":"{\"path\":\"/workspace/example/shot.png\"}"}}
{"timestamp":"2026-02-11T09:42:02.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"v1","output":[{"type":"input_image","image_url":"data:image/png;base64,` + png + `"}]}}
`
	trace, err := ParseTrace(strings.NewReader(transcript), false)
	if err != nil {
		t.Fatal(err)
	}
	calls := traceEventsOf(trace, "tool")
	if len(calls) != 1 || len(calls[0].Images) != 1 || *calls[0].Call.Output != "" {
		t.Fatalf("picture call: %+v", calls)
	}
	img := calls[0].Images[0]
	if img.MediaType != "image/png" || img.Size() != "4x3" || img.Data != "" || img.DataURI() != "data:image/png;base64,"+png {
		t.Fatalf("picture: %+v", img)
	}
	if !strings.HasSuffix(calls[0].Summary, "picture 4x3 · 1s") {
		t.Fatalf("summary: %q", calls[0].Summary)
	}
}
