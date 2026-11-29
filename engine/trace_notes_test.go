package engine

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestTraceNoteSourceSurvivesAppend(t *testing.T) {
	for _, tool := range []string{"codex", "claude"} {
		t.Run(tool, func(t *testing.T) {
			fixture := "trace-demo.jsonl"
			appended := `{"type":"system","timestamp":"2026-06-12T14:20:00.001Z","uuid":"late-record"}`
			if tool == "codex" {
				fixture = "trace-codex.jsonl"
				appended = `{"type":"event_msg","timestamp":"2026-02-11T09:42:00.001Z","payload":{"type":"error","message":"Late record"}}`
			}
			raw, err := os.ReadFile(filepath.Join("..", "testdata", fixture))
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			path := filepath.Join(dir, "session", "transcript.jsonl")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			readTrace := func(noRedact bool) Trace {
				t.Helper()
				file, err := os.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				trace, err := ParseTrace(file, noRedact)
				if err != nil {
					t.Fatal(err)
				}
				seen := make(map[TraceSource]bool)
				for _, event := range trace.Events {
					source := event.Source
					if source.Part == "" || (source.Line != 0 && source.Fingerprint == "") || seen[source] {
						t.Fatalf("missing or duplicate source: %+v", source)
					}
					seen[source] = true
				}
				return trace
			}
			before := readTrace(false)
			original := traceEventsOf(before, "tool")[0]
			if original.Source.ItemID == "" || (tool == "claude" && original.Source.RecordID == "") {
				t.Fatal("native identifiers were omitted")
			}
			store, err := NewTraceNotesStore(path, before, filepath.Join(dir, "notes.json"))
			if err != nil {
				t.Fatal(err)
			}
			text := "Track this call"
			doc, _, err := store.Add(0, before, TraceNoteChanges{
				Text: &text, Anchor: &TraceNoteTarget{Kind: "event", EventID: original.ID},
			})
			if err != nil {
				t.Fatal(err)
			}
			file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.WriteString("\n" + appended + "\n"); err != nil {
				t.Fatal(err)
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			after := readTrace(true)
			target := traceEventsOf(after, "tool")[0]
			if target.ID == original.ID || target.Source != original.Source {
				t.Fatalf("expected only the export ID to change: %s -> %s", original.ID, target.ID)
			}
			reloaded, err := store.Read()
			if err != nil {
				t.Fatal(err)
			}
			if note := reloaded.Resolve(after).Notes[0]; note.Orphaned || note.EventID != target.ID {
				t.Fatal("the appended transcript lost the note")
			}

			if err := os.WriteFile(path, append([]byte("\n"), raw...), 0o600); err != nil {
				t.Fatal(err)
			}
			moved := readTrace(false)
			if note := doc.Resolve(moved).Notes[0]; note.Orphaned || note.EventID != original.ID {
				t.Fatal("a uniquely identifiable record moved by one line lost the note")
			}
			lines := strings.Split(string(raw), "\n")
			lines[original.Source.Line-1] = ""
			if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
				t.Fatal(err)
			}
			if note := doc.Resolve(readTrace(false)).Notes[0]; !note.Orphaned || note.EventID != "" ||
				note.Text != text || *note.OffsetMS != *original.OffsetMS {
				t.Fatal("the missing event did not leave the note at its recorded time")
			}
			again, err := store.Read()
			if err != nil || len(again.Notes) != 1 || again.Revision != doc.Revision {
				t.Fatalf("resolution modified the notes file: %v", err)
			}
		})
	}
}

func TestTraceNoteConcurrentWriters(t *testing.T) {
	dir := t.TempDir()
	store := TraceNotesStore{
		path:  filepath.Join(dir, "notes.json"),
		empty: NotesDocument{Schema: 1, Tool: "codex", SessionID: "demo", Notes: []TraceNote{}},
	}
	results := make(chan error, 2)
	var start sync.WaitGroup
	start.Add(1)
	for _, text := range []string{"first", "second"} {
		go func() {
			start.Wait()
			_, _, err := store.Add(0, Trace{}, TraceNoteChanges{
				Text: &text, Anchor: &TraceNoteTarget{Kind: "moment", OffsetMS: traceNumber(100)},
			})
			results <- err
		}()
	}
	start.Done()
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, ErrNoteRevision) || b == nil && errors.Is(a, ErrNoteRevision)) {
		t.Fatalf("expected one successful and one stale writer, got %v and %v", a, b)
	}
	doc, err := store.Read()
	if err != nil || doc.Revision != 1 || len(doc.Notes) != 1 {
		t.Fatalf("expected one complete note: %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || files[0].Name() != "notes.json" {
		t.Fatalf("write left files behind: %v, %v", files, err)
	}
}

func TestTraceNoteAtomicWriteFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	original := []byte("keep this")
	child := filepath.Join(path, "original")
	if err := os.WriteFile(child, original, 0o600); err != nil {
		t.Fatal(err)
	}
	store := TraceNotesStore{path: path}
	if err := store.write(NotesDocument{Schema: 1, Revision: 1}); err == nil {
		t.Fatal("expected rename onto an existing directory to fail")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || !files[0].IsDir() {
		t.Fatalf("failed write left a partial file: %v, %v", files, err)
	}
	if data, err := os.ReadFile(child); err != nil || !bytes.Equal(data, original) {
		t.Fatal("failed write replaced the existing destination")
	}
}

func TestTraceNoteWriteSourceSurvivesCompletion(t *testing.T) {
	const prefix = `{"timestamp":"2026-02-11T09:42:00Z","type":"session_meta","payload":{"id":"demo","cwd":"/workspace"}}
{"timestamp":"2026-02-11T09:42:01Z","type":"turn_context","payload":{"cwd":"/workspace/project"}}
{"timestamp":"2026-02-11T09:42:02Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"patch-1","name":"apply_patch","input":"*** Begin Patch\n*** Add File: example.txt\n+sample\n*** End Patch"}}
`
	const completion = `{"timestamp":"2026-02-11T09:42:03Z","type":"event_msg","payload":{"type":"patch_apply_end","call_id":"patch-1","success":true,"changes":{"/workspace/project/example.txt":{"type":"add","content":"sample"}}}}`
	before, err := ParseTrace(strings.NewReader(prefix), false)
	if err != nil {
		t.Fatal(err)
	}
	write := traceEventsOf(before, "write")[0]
	anchor, err := noteAnchor(before, TraceNoteTarget{Kind: "event", EventID: write.ID})
	if err != nil {
		t.Fatal(err)
	}
	after, err := ParseTrace(strings.NewReader(prefix+completion), false)
	if err != nil {
		t.Fatal(err)
	}
	completed := traceEventsOf(after, "write")[0]
	note := after.ResolveNotes([]TraceNote{{Anchor: anchor}})[0]
	if completed.Write.Path != "/workspace/project/example.txt" || note.Orphaned || note.EventID != completed.ID || *note.OffsetMS != 3000 ||
		*note.Anchor.OffsetMS != 2000 {
		t.Fatalf("expected the completed write and new offset to resolve, got %+v", note)
	}
}
