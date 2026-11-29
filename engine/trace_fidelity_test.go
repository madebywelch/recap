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
{"type":"future_example"}` + "\n\nmalformed\n "
	trace, err := ParseTrace(strings.NewReader(data), false)
	if err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]TraceRecordCount{
		"assistant": {Shown: 1}, "user": {Folded: 1}, "tools-used": {NotShown: 1}, "future_example": {Shown: 1},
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
		"File attached: notes.md", "Skills listed: 12", "Environment snapshot", "Context addition: future source delta"} {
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
