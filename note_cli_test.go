package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/madebywelch/recap/engine"
)

func TestNoteTimes(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  int64
	}{
		{"1:53", 113000}, {"1:53.5", 113500}, {"113s", 113000}, {"113000", 113000},
		{"0:00.001", 1}, {"0.07s", 70}, {"0", 0}, {"9223372036854775.807s", 9223372036854775807},
	} {
		if got, err := parseNoteTime(tc.input); err != nil || got != tc.want {
			t.Errorf("parseNoteTime(%q) = %d, %v; want %d", tc.input, got, err, tc.want)
		}
	}
	for _, input := range []string{"", "-1", "1.5", "1:60", "1:3", "1:53s", "1:53.", "3.5555s", "0:0:1", "9223372036854775.808s"} {
		if _, err := parseNoteTime(input); !errors.Is(err, engine.ErrNoteInput) {
			t.Errorf("accepted %q: %v", input, err)
		}
	}
}

func TestNoteCLILifecycle(t *testing.T) {
	const transcript = "testdata/trace-codex.jsonl"
	for _, tc := range []struct {
		kind, flag, value, event string
		offset, end              int64
	}{
		{"event", "--event", "e5", "e5", 300, 0},
		{"moment", "--at", "1:53.5", "", 113500, 0},
		{"period", "--range", "880-1.5s", "", 880, 1500},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			sidecar := filepath.Join(t.TempDir(), "notes.json")
			call := func(action string, args ...string) (string, error) {
				t.Helper()
				out, stderr := new(bytes.Buffer), new(bytes.Buffer)
				err := runNote(append([]string{action, transcript, "--notes", sidecar}, args...), out, stderr)
				return out.String(), err
			}
			list := func() engine.ResolvedNotesDocument {
				t.Helper()
				output, err := call("list", "--format", "json")
				var doc engine.ResolvedNotesDocument
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal([]byte(output), &doc); err != nil {
					t.Fatal(err)
				}
				return doc
			}

			if doc := list(); doc.Revision != 0 || doc.Notes == nil || len(doc.Notes) != 0 {
				t.Fatal("new session must have an empty notes array at revision zero")
			}
			if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
				t.Fatalf("list created a file: %v", err)
			}
			const original = "  First line\nSecond line  "
			reply, err := call("add", tc.flag, tc.value, "--author", "Reviewer", "--tag", "first", "--tag", "second", original)
			if err != nil {
				t.Fatal(err)
			}
			id := strings.TrimSpace(reply)
			doc := list()
			if doc.Revision != 1 || len(doc.Notes) != 1 {
				t.Fatal("added note was not listed")
			}
			n := doc.Notes[0]
			if id == "" || n.ID != id || n.Anchor.Kind != tc.kind || n.Text != original || n.Author != "Reviewer" ||
				strings.Join(n.Tags, ",") != "first,second" || n.CreatedAt.IsZero() || !n.UpdatedAt.Equal(n.CreatedAt) ||
				n.EventID != tc.event || n.OffsetMS == nil || *n.OffsetMS != tc.offset || n.Orphaned {
				t.Fatalf("unexpected added note: %+v", n)
			}
			if (tc.end != 0) != (n.Anchor.EndMS != nil) || n.Anchor.EndMS != nil && *n.Anchor.EndMS != tc.end {
				t.Fatalf("unexpected end: %v", n.Anchor.EndMS)
			}
			if output, err := call("list"); err != nil || !strings.Contains(output, "NOTE") || !strings.Contains(output, original[:12]) {
				t.Fatalf("missing note in text list: %q, %v", output, err)
			}
			if _, err := call("edit", id, "--revision", "0", "stale"); !errors.Is(err, engine.ErrNoteRevision) {
				t.Fatalf("expected stale revision, got %v", err)
			}
			if _, err := call("edit", id, "--clear-tags", "--author", "Second author", "Edited text"); err != nil {
				t.Fatal(err)
			}
			edited := list()
			n = edited.Notes[0]
			if edited.Revision != 2 || n.Text != "Edited text" || n.Author != "Second author" || len(n.Tags) != 0 ||
				n.Anchor.Kind != tc.kind || n.EventID != tc.event || !n.CreatedAt.Equal(doc.Notes[0].CreatedAt) || n.UpdatedAt.Before(n.CreatedAt) {
				t.Fatalf("unexpected edited note: %+v", n)
			}
			if _, err := call("edit", id, "--at", "40"); err != nil {
				t.Fatal(err)
			}
			reanchored := list()
			if n := reanchored.Notes[0]; n.Anchor.Kind != "moment" || n.EventID != "" || *n.OffsetMS != 40 {
				t.Fatalf("unexpected new anchor: %+v", n)
			}
			if _, err := call("rm", id); err != nil {
				t.Fatal(err)
			}
			if doc := list(); doc.Revision != 4 || doc.Notes == nil || len(doc.Notes) != 0 {
				t.Fatal("removed note stayed in the list")
			}
			if _, err := call("rm", id); !errors.Is(err, engine.ErrNoteNotFound) {
				t.Fatalf("expected missing note error, got %v", err)
			}
		})
	}
}

func TestNotePaths(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("RECAP_NOTES_DIR", "")
	transcript := filepath.Join(home, ".codex", "sessions", "source.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("testdata/trace-codex.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	add := func(sessionAndOptions ...string) error {
		t.Helper()
		return runNote(append(append([]string{"add"}, sessionAndOptions...), "--at", "0", "Review"),
			new(bytes.Buffer), new(bytes.Buffer))
	}
	if err := add("--latest", "--tool", "codex"); err != nil {
		t.Fatal(err)
	}
	defaultDir := filepath.Join(home, ".local", "share", "recap", "notes")
	switch runtime.GOOS {
	case "darwin":
		defaultDir = filepath.Join(home, "Library", "Application Support", "recap", "notes")
	case "windows":
		defaultDir = filepath.Join(home, "AppData", "Roaming", "recap", "notes")
	}
	expectFile := func(path string) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("missing notes file %s: %v", path, err)
		}
	}
	const name = "codex-codex-demo.json"
	expectFile(filepath.Join(defaultDir, name))
	if runtime.GOOS == "linux" {
		xdg := t.TempDir()
		t.Setenv("XDG_DATA_HOME", xdg)
		if err := add(transcript); err != nil {
			t.Fatal(err)
		}
		expectFile(filepath.Join(xdg, "recap", "notes", name))
	}
	overridden := t.TempDir()
	t.Setenv("RECAP_NOTES_DIR", overridden)
	if err := add(transcript); err != nil {
		t.Fatal(err)
	}
	expectFile(filepath.Join(overridden, name))
	explicit := filepath.Join(t.TempDir(), "project-notes.json")
	if err := add(transcript, "--notes", explicit); err != nil {
		t.Fatal(err)
	}
	expectFile(explicit)
	for _, protected := range []string{
		transcript, filepath.Join(filepath.Dir(transcript), "notes", "shared.json"),
		filepath.Join(home, ".claude", "notes.json"), filepath.Join(home, ".codex", "notes.json"),
	} {
		if err := add(transcript, "--notes", protected); err == nil {
			t.Fatalf("allowed protected notes path %q", protected)
		}
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Dir(transcript), link); err == nil {
		if err := add(transcript, "--notes", filepath.Join(link, "linked.json")); err == nil {
			t.Fatal("symlink into transcript folder was allowed")
		}
	}
	files, err := os.ReadDir(filepath.Dir(transcript))
	if err != nil || len(files) != 1 || files[0].Name() != "source.jsonl" {
		t.Fatalf("notes created files next to the session: %v, %v", files, err)
	}
	after, err := os.ReadFile(transcript)
	if err != nil || !bytes.Equal(after, fixture) {
		t.Fatal("notes changed the session file")
	}
}

func TestTraceJSONWithNotesGolden(t *testing.T) {
	const transcript = "testdata/trace-codex.jsonl"
	sidecar := filepath.Join(t.TempDir(), "notes.json")
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if err := os.WriteFile(sidecar, read("testdata/trace-annotated-notes.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := runTrace([]string{transcript, "--notes", sidecar, "--prices", "testdata/trace-test-prices.json", "--format", "json"}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	// The annotated golden shares the unchanged header and events with trace-v1.json.
	want := strings.TrimSuffix(string(read("testdata/trace-v1.json")), "\n}\n") + ",\n" +
		string(read("testdata/trace-v1-notes.txt")) + "}\n"
	if out.String() != want {
		t.Fatal("annotated trace differs from the JSON golden")
	}
	out.Reset()
	if err := runTrace([]string{transcript, "--notes", sidecar, "--format", "text"}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	point, anchored, orphaned := strings.Index(got, "A moment before the question"),
		strings.Index(got, "Follow this input"), strings.Index(got, "A missing event")
	if !strings.Contains(got, "\n3 notes\n") || !strings.Contains(got, "[event e5]") ||
		!strings.Contains(got, "[orphaned event]") || point < 0 || anchored <= point || orphaned <= anchored {
		t.Fatalf("notes out of order or absent from text: %s", got)
	}
}
