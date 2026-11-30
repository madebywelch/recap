package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/madebywelch/recap/engine"
)

const geminiFixturePath = "testdata/gemini/session-example.jsonl"

func TestGeminiTraceGoldens(t *testing.T) {
	t.Setenv("RECAP_NOTES_DIR", t.TempDir())
	for _, test := range []struct {
		format, golden string
		flags          []string
	}{
		{"json", "testdata/gemini/trace-v1.json", nil},
		{"text", "testdata/gemini/trace-text.txt", []string{"--verbose", "--tz", "utc", "--clock", "24"}},
	} {
		t.Run(test.format, func(t *testing.T) {
			want, err := os.ReadFile(test.golden)
			if err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if err := runTrace(append([]string{geminiFixturePath, "--format", test.format}, test.flags...), &out, &stderr); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(out.Bytes(), want) {
				t.Fatalf("trace differs from %s:\n%s", test.golden, out.String())
			}
		})
	}
}

func TestGeminiBuiltBinaryNote(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "recap")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	fixture, err := os.ReadFile(geminiFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "gemini")
	path := filepath.Join(home, ".gemini", "tmp", "project", "chats", "session-example.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RECAP_NOTES_DIR", filepath.Join(dir, "notes"))
	t.Setenv("GEMINI_CLI_HOME", home)
	t.Setenv("SANDBOX", "")
	run := func(args ...string) []byte {
		t.Helper()
		out, err := exec.Command(binary, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("recap %v: %v\n%s", args, err, out)
		}
		return out
	}
	readTrace := func() engine.Trace {
		t.Helper()
		var trace engine.Trace
		if err := json.Unmarshal(run("trace", path, "--format", "json"), &trace); err != nil {
			t.Fatal(err)
		}
		return trace
	}
	var tool engine.TraceEvent
	for _, e := range readTrace().Events {
		if e.Call != nil && e.Call.Name == "write_file" {
			tool = e
			break
		}
	}
	if tool.ID == "" {
		t.Fatal("no write tool event")
	}
	note := "Verify the first version of the checklist."
	run("note", "add", "--latest", "--tool", "gemini", "--event", tool.ID, "--author", "Fixture author", note)
	if result := run("note", "list", "--latest", "--tool", "gemini"); !bytes.Contains(result, []byte(note)) {
		t.Fatalf("note list: %s", result)
	}
	for _, line := range bytes.Split(fixture, []byte("\n")) {
		if !bytes.Contains(line, []byte(`"write_file"`)) || !bytes.Contains(line, []byte(`"status":"success"`)) {
			continue
		}
		// The CLI appends another snapshot rather than editing its original line.
		fixture = append(fixture, line...)
		fixture = append(fixture, '\n')
		break
	}
	fixture = append(fixture, []byte(`{"id":"new-notice","type":"warning","timestamp":"2026-11-12T14:00:09Z","content":"A newly recorded notice."}`+"\n")...)
	if err := os.WriteFile(path, fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	updated := readTrace()
	if len(updated.Notes) != 1 || updated.Notes[0].Orphaned || updated.Notes[0].Text != note || updated.Notes[0].EventID == tool.ID {
		t.Fatalf("expected a note on the moved event: %+v", updated.Notes)
	}
	for _, e := range updated.Events {
		if updated.Notes[0].EventID == e.ID && e.Call != nil && e.Call.Name == "write_file" &&
			e.Source.Line != tool.Source.Line && strings.HasPrefix(e.Source.Part, "call:") {
			return
		}
	}
	t.Fatal("note no longer points to the write call's new snapshot")
}
