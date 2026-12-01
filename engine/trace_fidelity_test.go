package engine

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTraceRecordAccountingAndSummaries(t *testing.T) {
	fixtures, err := filepath.Glob("../testdata/trace-*.jsonl")
	if err != nil || len(fixtures) == 0 {
		t.Fatalf("locate fixtures: %v", err)
	}
	for _, path := range fixtures {
		t.Run(filepath.Base(path), func(t *testing.T) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			trace, err := ParseTrace(bytes.NewReader(data), false)
			if err != nil {
				t.Fatal(err)
			}
			lines := bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n"))
			total := trace.Header.MalformedLines + trace.Header.BlankLines
			for _, r := range trace.Header.Records {
				total += r.Shown + r.Folded + r.NotShown
			}
			if total != len(lines) {
				t.Fatalf("accounted for %d of %d lines", total, len(lines))
			}
			rawNames := map[string]bool{}
			var collect func(any)
			collect = func(value any) {
				switch v := value.(type) {
				case map[string]any:
					for k, item := range v {
						if name, ok := item.(string); ok && (k == "type" || k == "subtype") {
							rawNames[name] = true
						}
						collect(item)
					}
				case []any:
					for _, item := range v {
						collect(item)
					}
				}
			}
			for _, line := range lines {
				var record any
				if json.Unmarshal(line, &record) == nil {
					collect(record)
				}
			}
			for _, e := range trace.Events {
				if rawNames[e.Summary] || e.Summary == e.RecordType || strings.TrimSpace(e.Summary) == "" {
					t.Errorf("%s has a raw or empty summary %q", e.ID, e.Summary)
				}
			}
		})
	}
}

func TestRecordDisposition(t *testing.T) {
	data := `{"type":"assistant","sessionId":"example","message":{"content":[{"type":"tool_use","name":"Read","id":"read","input":{}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"read","content":"Example"}]}}
{"type":"tools-used"}
{"type":"future_example"}
{"type":"new_format","timestamp":123}` + "\n\nmalformed\n "
	trace, err := ParseTrace(strings.NewReader(data), false)
	if err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]TraceRecordCount{
		"assistant": {Shown: 1}, "user": {Folded: 1}, "tools-used": {NotShown: 1, Reason: "Bookkeeping that can repeat a prompt or tool result shown elsewhere."}, "future_example": {Shown: 1}, "new_format": {Shown: 1},
	} {
		if got := trace.Header.Records[kind]; got != want {
			t.Errorf("%s: got %+v, want %+v", kind, got, want)
		}
	}
	if trace.Header.BlankLines != 2 || trace.Header.MalformedLines != 1 {
		t.Fatal("blank and malformed lines were not accounted for")
	}
}

func TestClaudeContextAdditions(t *testing.T) {
	trace := readTraceFixture(t, "claude-fidelity", false)
	context := traceEventsOf(trace, "context")
	if len(context) != 7 {
		t.Fatalf("got %d context additions", len(context))
	}
	for i, prefix := range []string{"Tool list changed: 3 added, 1 removed", "Reminder: Keep", "Reminder: Use",
		"File attached: notes.md", "Skills listed: 12", "Environment snapshot", "Session supplied future source delta"} {
		event := context[i]
		if event.Group != context[0].ID || !strings.HasPrefix(event.Summary, prefix) || event.Text == "" {
			t.Errorf("unexpected context event %+v", event)
		}
	}
	if strings.Contains(context[2].Text, "fixturetoken") || !strings.Contains(context[2].Text, "[REDACTED]") {
		t.Fatal("rendered attachment did not use the redactor")
	}
	queued := traceEventsOf(trace, "queue")
	if len(queued) != 2 || !strings.HasPrefix(queued[0].Summary, "Message queued: ") || !strings.HasPrefix(queued[1].Summary, "Message taken from queue: ") {
		t.Fatalf("unexpected queue events %+v", queued)
	}
	var out bytes.Buffer
	if err := WriteTraceText(&out, trace, true, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"7 context additions: tool list change, 2 reminders", "Available tools: Read, Bash, Write"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q from text trace", want)
		}
	}
}

// Attachment shapes seen in a real Claude Code session, staged with made-up values.
func TestClaudeContextSummaries(t *testing.T) {
	line := func(attachment string) string {
		return `{"type":"attachment","sessionId":"staged","timestamp":"2026-09-10T15:30:00.000Z","attachment":` + attachment + `}` + "\n"
	}
	data := line(`{"type":"deferred_tools_record","entries":[],"toolInputCopies":[{"id":"call-a","copy":"x"},{"id":"call-b","copy":"y"}]}`) +
		line(`{"type":"agent_listing_delta","addedTypes":["planner","reviewer"],"removedTypes":["helper"],"isInitial":false}`) +
		line(`{"type":"prompt_snapshot","systemPrompt":["One.","Two."],"tools":[{"name":"Read"}]}`) +
		line(`{"type":"date","date":"2026-09-10"}`)
	trace, err := ParseTrace(strings.NewReader(data), false)
	if err != nil {
		t.Fatal(err)
	}
	context := traceEventsOf(trace, "context")
	want := []string{"Tool inputs saved: 2", "Agent types changed: 2 added, 1 removed", "System prompt saved: 2 parts, 1 tool", "Date given: 2026-09-10"}
	if len(context) != len(want) {
		t.Fatalf("got %d context additions", len(context))
	}
	for i, summary := range want {
		if context[i].Summary != summary || context[i].Text == "" || strings.Contains(context[i].Summary, "_") {
			t.Errorf("context %d: got %q with text %q, want %q", i, context[i].Summary, context[i].Text, summary)
		}
	}
	if !strings.Contains(context[1].Text, "Added: planner, reviewer") || context[2].Text != "One.\n\nTwo." {
		t.Errorf("unexpected details %q, %q", context[1].Text, context[2].Text)
	}
}

func TestResponseUsageIsCountedOnce(t *testing.T) {
	fixture := readTraceFixture(t, "claude-fidelity", false)
	usage := traceEventsOf(fixture, "usage")
	output := traceEventsOf(fixture, "output")
	if len(usage) != 2 || len(output) != 2 || *fixture.Header.Tokens.Output != 797 || *fixture.Header.Tokens.Input != 2050 ||
		*fixture.Header.Tokens.Cached != 98150 || *fixture.Header.Tokens.CacheWrite != 50000 {
		t.Fatal("split Claude responses changed the totals")
	}
	for i, u := range usage {
		if output[i].Usage == nil || *u.Tokens.Output != *output[i].Usage.Output || u.ResponseEvent != output[i].ID {
			t.Errorf("failed to link usage %+v to response %+v", u, output[i])
		}
	}
	thinking := traceEventsOf(fixture, "thinking")[0]
	if thinking.Summary != "Thought for 12 s, 480 tokens (text not recorded)" || thinking.ThinkingDurationMS == nil {
		t.Errorf("thinking metadata missing: %+v", thinking)
	}
	codex := readTraceFixture(t, "codex", false)
	if size := codex.Header.Tokens.contextSize("codex"); size == nil || *size != 320 {
		t.Fatal("Codex's cached tokens are already part of input")
	}
}

func TestClaudeResponseAndToolSettings(t *testing.T) {
	trace := readTraceFixture(t, "claude-fidelity", false)
	if trace.Header.RunSettings["cli_version"] != "2.10.0" || trace.Header.RunSettings["permission_mode"] != "default" ||
		trace.Header.RunSettings["model"] != "claude-example" || trace.Header.RunSettings["git_branch"] != "topic/export" {
		t.Fatalf("wrong initial settings: %v", trace.Header.RunSettings)
	}
	output := traceEventsOf(trace, "output")
	first, last := output[0], output[1]
	if first.StopLabel != "Called a tool" || first.Settings["requested_model"] != "claude-alias" || first.Settings["per_turn_effort"] != "medium" ||
		first.Settings["request_effort"] != "high" || first.Settings["max_tokens"] != int64(4096) || first.Settings["context_management_edits"] != true {
		t.Fatalf("split response or request facts lost: %+v", first)
	}
	if last.StopReason != "max_tokens" || last.StopLabel != "Hit the output limit" || last.Settings["context_management_edits"] != false ||
		last.Settings["git_branch"] != "topic/review" || last.Settings["cli_version"] != "2.10.1" {
		t.Fatalf("terminal Claude facts lost: %+v", last)
	}
	if _, ok := last.Settings["requested_model"]; ok {
		t.Fatal("invented a requested model")
	}
	call := traceEventsOf(trace, "tool")[0]
	requireTraceNumber(t, call.ToolInputStreamMS, 450)
	if call.Call.PermissionDecision == nil || call.Call.PermissionDecision.Source != "user" || call.Call.PermissionDecision.Decision != "allow" ||
		call.Call.Sandboxed == nil || !*call.Call.Sandboxed {
		t.Fatalf("permission decision or sandbox setting lost: %+v", call.Call)
	}
	if count := trace.Header.Records["api-request"]; count.Folded != 1 || count.Shown != 1 {
		t.Fatalf("unexpected API request accounting: %+v", count)
	}
}

func TestCodexTurnFacts(t *testing.T) {
	trace := readTraceFixture(t, "codex", false)
	start := traceEventsOf(trace, "turn_start")[0]
	end := traceEventsOf(trace, "turn_end")
	if start.TurnID != "turn-a" || start.RootTurnID != "turn-a" || start.Turn.StartedAt.Format("15:04:05") != "09:42:01" ||
		end[0].Turn.CompletedAt.Format("15:04:05") != "09:42:20" {
		t.Fatal("stored turn ids or times missing")
	}
	requireTraceNumber(t, start.ModelContextWindow, 128000)
	requireTraceNumber(t, end[0].Turn.DurationMS, 19100)
	requireTraceNumber(t, end[0].Turn.FirstTokenMS, 900)
	requireTraceNumber(t, traceEventsOf(trace, "usage")[1].ModelContextWindow, 180000)
	if end[1].Turn.AbortReason != "budget_limited" || end[1].StopLabel != "Turn ended with an error" ||
		!bytes.Contains(end[1].Turn.TerminalError, []byte("Example turn budget")) || end[1].Turn.FirstTokenMS != nil {
		t.Fatalf("terminal facts missing or fabricated: %+v", end[1])
	}
	quota := traceEventsOf(trace, "quota")
	if len(quota) != 1 || !bytes.Contains(quota[0].Quota, []byte(`"used_percent":42.5`)) {
		t.Fatalf("quota snapshot missing: %+v", quota)
	}
	if trace.Header.RunSettings["git_branch"] != "topic/export" || trace.Header.RunSettings["cli_version"] != "0.98.0" ||
		trace.Header.RunSettings["effort"] != "high" || traceValue(trace.Header.RunSettings["approval_policy"]) != "on-request" ||
		!strings.Contains(traceValue(trace.Header.RunSettings["sandbox_policy"]), "workspace-write") {
		t.Fatalf("wrong Codex settings: %v", trace.Header.RunSettings)
	}
	changes := traceEventsOf(trace, "settings")
	if len(changes) != 1 || changes[0].Settings["effort"] != "low" || traceValue(changes[0].Settings["approval_policy"]) != "never" {
		t.Fatalf("missing Codex settings changes: %+v", changes)
	}
}

func TestClaudeBashRecordedDiff(t *testing.T) {
	trace := readTraceFixture(t, "claude-fidelity", false)
	writes := traceEventsOf(trace, "write")
	if len(writes) != 1 {
		t.Fatalf("want one recorded write, got %+v", writes)
	}
	e := writes[0]
	w := e.Write
	if w.Certainty != "recorded" || w.Path != "/example/work/notes.md" || w.Diff != "@@ -1,1 +1,1 @@\n-old example\n+fresh example\n" ||
		trace.Header.FilesWritten != 1 || trace.Header.PossibleFiles != 0 {
		t.Fatalf("recorded Bash patch did not replace the guess: %+v", w)
	}
	requireTraceNumber(t, e.OffsetMS, 16000)
	requireTraceNumber(t, w.LinesAdded, 1)
	requireTraceNumber(t, w.LinesRemoved, 1)
	call := traceEventsOf(trace, "tool")[0]
	if w.CallEvent != call.ID || !strings.Contains(call.Summary, "1 more file changed than was recorded") {
		t.Fatalf("missing tool link or truncation message: %+v", call)
	}
	requireTraceNumber(t, call.Call.MoreFiles, 1)
}

func TestClaudeBashEditShapes(t *testing.T) {
	data := `{"type":"assistant","sessionId":"example","message":{"content":[{"type":"tool_use","name":"Bash","id":"a","input":{"command":"touch inferred-only"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"Example","is_error":true}]},"sourceToolUseID":"a","toolUseResult":{"bashEditDiff":{"changedFiles":["recorded-only"],"files":[],"moreFiles":0}}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"b","input":{"command":"touch no-edits"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"b","content":"Example"}]},"toolUseResult":{"bashEditDiff":{}}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"c","input":{"command":"touch possible"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"c","content":"Example"}]}}
`
	trace, err := ParseTrace(strings.NewReader(data), false)
	if err != nil {
		t.Fatal(err)
	}
	writes := traceEventsOf(trace, "write")
	if len(writes) != 2 {
		t.Fatalf("got %d writes", len(writes))
	}
	first, second := writes[0].Write, writes[1].Write
	if first.Certainty != "recorded" || first.Path != "recorded-only" || first.Diff != "" || first.LinesAdded != nil || first.LinesRemoved != nil ||
		second.Certainty != "possible" || second.Path != "possible" {
		t.Fatalf("unexpected shell write evidence: %+v %+v", first, second)
	}
}
