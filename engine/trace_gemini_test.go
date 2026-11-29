package engine

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestTraceGeminiFormats(t *testing.T) {
	for _, test := range []struct {
		name        string
		recordCount int
		duration    *int64
	}{
		{"session-example.jsonl", 39, traceNumber(3950)},
		{"session-legacy.json", 15, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			trace, err := ParseTrace(strings.NewReader(geminiFixture(t, test.name)), false)
			if err != nil {
				t.Fatal(err)
			}
			h := trace.Header
			if h.Tool != "gemini" || h.ProjectHash == "[REDACTED]" || h.Turns != 2 || h.FilesWritten != 1 || h.PossibleFiles != 1 || !reflect.DeepEqual(h.Models, []string{"gemini-2.5-flash"}) {
				t.Fatalf("unexpected header: %+v", h)
			}
			want := TraceTokens{Input: traceNumber(8890), Output: traceNumber(260), Cached: traceNumber(2910), Total: traceNumber(9278)}
			if test.duration != nil {
				want.Reasoning, want.Tool = traceNumber(100), traceNumber(28)
			}
			if !reflect.DeepEqual(h.Tokens, want) || *h.Tokens.contextSize(h.Tool) != 8890 {
				t.Fatalf("unexpected token totals: %s", traceTokenSummary(h.Tokens))
			}
			count := h.MalformedLines + h.BlankLines
			for _, row := range h.Records {
				count += row.Shown + row.Folded + row.NotShown
			}
			if count != test.recordCount || h.Records["user"].Folded != 4 {
				t.Fatalf("record accounting: %d of %d, %+v", count, test.recordCount, h.Records)
			}

			var writes []*TraceWrite
			usage := 0
			for _, event := range trace.Events {
				if _, raw := h.Records[event.Summary]; raw || event.Summary == event.RecordType || event.Summary == "" {
					t.Errorf("event has a raw or empty summary: %+v", event)
				}
				if event.Source.Line < 1 || event.Source.Part == "" || event.Source.Fingerprint == "" {
					t.Errorf("event has no source: %+v", event)
				}
				switch event.Kind {
				case "usage":
					if event.ResponseEvent == "" {
						t.Error("usage is missing its response")
					}
					usage++
				case "tool":
					if event.Usage == nil {
						t.Error("tool-only response is missing its usage")
					}
					if c := event.Call; c.Name == "run_shell_command" {
						if c.Error == nil || !*c.Error || c.Status != "success" || c.Output == nil || !strings.Contains(*c.Output, "Exit Code: 1") || !reflect.DeepEqual(c.DurationMS, test.duration) {
							t.Errorf("unexpected failed shell call: %+v", c)
						}
					}
				case "write":
					writes = append(writes, event.Write)
				}
			}
			if usage != 6 || len(writes) != 3 {
				t.Fatalf("%d usage rows and %d writes", usage, len(writes))
			}
			shell, add, edit := writes[0], writes[1], writes[2]
			if shell.Certainty != "possible" || shell.Path != "validation.txt" ||
				add.Certainty != "recorded" || add.Operation != "add" || !strings.Contains(add.Diff, "+Run the smoke test.") ||
				edit.Operation != "edit" || edit.CallEvent == "" || edit.LinesAdded == nil || *edit.LinesAdded != 1 ||
				edit.LinesRemoved == nil || *edit.LinesRemoved != 1 || !strings.Contains(edit.Diff, "-Run the smoke test.\n+Run the smoke test before deploy.") {
				t.Fatalf("unexpected writes: %+v\n%+v\n%+v", shell, add, edit)
			}
		})
	}
}

func TestGeminiNoteSurvivesLegacyRewrite(t *testing.T) {
	data := geminiFixture(t, "session-legacy.json")
	trace, err := ParseTrace(strings.NewReader(data), false)
	if err != nil {
		t.Fatal(err)
	}
	var eventID string
	for _, e := range trace.Events {
		if e.Kind == "thinking" {
			eventID = e.ID
			break
		}
	}
	anchor, err := noteAnchor(trace, TraceNoteTarget{Kind: "event", EventID: eventID})
	if err != nil {
		t.Fatal(err)
	}

	var legacy geminiMetadata
	if err := json.Unmarshal([]byte(data), &legacy); err != nil {
		t.Fatal(err)
	}
	// Inserting messages and reformatting the entire object changes its logical positions.
	legacy.Messages = append([]json.RawMessage{json.RawMessage(`{"id":"new","type":"info","timestamp":"2026-11-12T14:00:02Z","content":"Added later."}`)}, legacy.Messages...)
	updated, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	trace, err = ParseTrace(strings.NewReader(string(updated)), false)
	if err != nil {
		t.Fatal(err)
	}
	if got := trace.ResolveNotes([]TraceNote{{Anchor: anchor}})[0]; got.Orphaned || got.EventID == "" || got.EventID == eventID {
		t.Fatalf("note did not follow the moved event: %+v", got)
	}
}
