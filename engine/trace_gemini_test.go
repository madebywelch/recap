package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestTraceGeminiFormats(t *testing.T) {
	for _, test := range []struct {
		name         string
		recordCount  int
		duration     *int64
		projectFiles int
	}{
		{"session-example.jsonl", 39, traceNumber(3950), 1},
		{"session-legacy.json", 15, nil, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			trace, err := ParseTrace(strings.NewReader(geminiFixture(t, test.name)), false)
			if err != nil {
				t.Fatal(err)
			}
			h := trace.Header
			if h.Tool != "gemini" || h.ProjectHash == "[REDACTED]" || h.Turns != 2 || h.FilesWritten != test.projectFiles || h.PossibleFiles != 1 || !reflect.DeepEqual(h.Models, []string{"gemini-2.5-flash"}) {
				t.Fatalf("unexpected header: %+v", h)
			}
			want := TraceTokens{FreshInput: traceNumber(5980), CachedInput: traceNumber(2910), Input: traceNumber(8890), Output: traceNumber(260), Cached: traceNumber(2910), Total: traceNumber(9278)}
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
						if c.Error == nil || !*c.Error || c.Status != "failed" || c.SourceStatus != "success" || c.ExitCode == nil || *c.ExitCode != 1 ||
							c.Output == nil || !strings.Contains(*c.Output, "Exit Code: 1") || !reflect.DeepEqual(c.DurationMS, test.duration) ||
							!strings.Contains(event.Summary, "exit 1") || strings.Contains(event.Summary, " · error") {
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
				add.Certainty != "recorded" || add.Operation != "add" || add.Diff != "@@ -0,0 +1,1 @@\n+Run the smoke test.\n" ||
				edit.Operation != "edit" || edit.CallEvent == "" || edit.LinesAdded == nil || *edit.LinesAdded != 1 ||
				edit.LinesRemoved == nil || *edit.LinesRemoved != 1 || edit.Diff != "@@ -1,1 +1,1 @@\n-Run the smoke test.\n+Run the smoke test before deploy.\n" {
				t.Fatalf("unexpected writes: %+v\n%+v\n%+v", shell, add, edit)
			}
		})
	}
}

func TestGeminiTraceWorkingDirectory(t *testing.T) {
	data := geminiFixture(t, "session-example.jsonl")
	// Workspace updates later in the session cannot replace the first directory.
	data += "{\"$set\":{\"directories\":[\"/workspace/later\"]}}\n"
	trace, err := ParseTrace(strings.NewReader(data), false)
	if err != nil || trace.Header.Cwd != "/workspace/field-guide" {
		t.Fatalf("workspace fallback: cwd=%q, err=%v", trace.Header.Cwd, err)
	}
	project := t.TempDir()
	chats := filepath.Join(project, "chats")
	if err := os.Mkdir(chats, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".project_root"), []byte("/workspace/from-marker\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	session := filepath.Join(chats, "session-example.jsonl")
	if err := os.WriteFile(session, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(session)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	trace, err = ParseTrace(file, false)
	if err != nil || trace.Header.Cwd != "/workspace/from-marker" {
		t.Fatalf("marker precedence: cwd=%q, err=%v", trace.Header.Cwd, err)
	}
}

func TestGeminiDiffKeepsLinesThatLookLikeFileHeaders(t *testing.T) {
	const hunk = "@@ -1,1 +1,1 @@\n--- Current\n+++ Proposed\n"
	for _, prefix := range []string{"", "Index: sample\n============\n--- sample\tCurrent\n+++ sample\tProposed\n"} {
		raw, err := json.Marshal(map[string]string{"filePath": "sample", "fileDiff": prefix + hunk})
		if err != nil {
			t.Fatal(err)
		}
		write := geminiFileWrite(geminiCall{Name: "replace", ResultDisplay: raw})
		if write.Diff != hunk || traceCount(write.LinesRemoved) != 1 || traceCount(write.LinesAdded) != 1 {
			t.Fatalf("unexpected diff or counts: %+v", write)
		}
	}
}

func TestGeminiTraceCosts(t *testing.T) {
	const session = `{"sessionId":"priced-fixture","projectHash":"project","startTime":"2026-11-12T14:00:00Z"}
{"id":"flash","timestamp":"2026-11-12T14:00:01Z","type":"gemini","model":"gemini-2.5-flash","content":"Flash response","tokens":{"input":1200,"cached":320,"output":44,"thoughts":50,"tool":8}}
{"id":"at","timestamp":"2026-11-12T14:00:02Z","type":"gemini","model":"gemini-2.5-pro","content":"At threshold","tokens":{"input":200000,"cached":50000,"output":50,"thoughts":50}}
{"id":"above","timestamp":"2026-11-12T14:00:03Z","type":"gemini","model":"gemini-2.5-pro","content":"Above threshold","tokens":{"input":200001,"cached":50000,"output":50,"thoughts":50}}
{"id":"unknown","timestamp":"2026-11-12T14:00:04Z","type":"gemini","model":"gemini-2.5-flash-2026-11-12","content":"Unknown response","tokens":{"input":1200,"output":44}}
`
	trace, err := ParseTrace(strings.NewReader(session), false)
	if err != nil {
		t.Fatal(err)
	}
	var priced []TraceCost
	for _, event := range trace.Events {
		if event.Kind != "output" {
			continue
		}
		if event.Source.RecordID == "unknown" {
			if event.Cost != nil || event.CostUnavailable != "no price for gemini-2.5-flash-2026-11-12" {
				t.Fatalf("unknown model: %+v", event)
			}
		} else if event.Cost != nil {
			priced = append(priced, *event.Cost)
		}
	}
	// Flash: (880 * $0.30 + 320 * $0.03 + 94 * $2.50) / 1M = $0.0005086.
	// Pro at 200k: (150000 * $1.25 + 50000 * $0.125 + 100 * $10) / 1M = $0.19475.
	// Pro above 200k: (150001 * $2.50 + 50000 * $0.25 + 100 * $15) / 1M = $0.3890025.
	want := []string{"0.0005086", "0.19475", "0.3890025"}
	if len(priced) != len(want) {
		t.Fatalf("priced %d responses, want %d", len(priced), len(want))
	}
	for i, cost := range priced {
		if got, _ := cost.Total.MarshalJSON(); string(got) != want[i] {
			t.Errorf("response %d cost %s, want %s", i, got, want[i])
		}
	}
	flash := priced[0]
	if len(flash.Lines) != 3 || flash.Lines[0].Tokens != 880 || flash.Lines[1].Tokens != 320 ||
		flash.Lines[2].Tokens != 94 || !strings.Contains(strings.Join(flash.RateNotes, " "), "Tool-use prompt tokens are unpriced") {
		t.Fatalf("flash cost lines: %+v", flash)
	}
	if !reflect.DeepEqual(priced[1].RateNotes, []string{"Rates through 2026-11-30"}) ||
		!reflect.DeepEqual(priced[2].RateNotes, []string{"Rates through 2026-11-30; Long-context rates: input 200%, output 150%"}) {
		t.Fatalf("threshold rate notes: %v, %v", priced[1].RateNotes, priced[2].RateNotes)
	}
	summary := trace.Header.Cost
	if summary == nil || summary.Responses != 3 || summary.Unpriced["no price for gemini-2.5-flash-2026-11-12"] != 1 {
		t.Fatalf("cost summary: %+v", summary)
	}
	if got, _ := summary.Total.MarshalJSON(); string(got) != "0.5842611" {
		t.Fatalf("session total: %s", got)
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
