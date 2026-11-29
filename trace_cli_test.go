package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTraceCLIJSONGolden(t *testing.T) {
	var out, stderr bytes.Buffer
	err := runTrace([]string{"testdata/trace-codex.jsonl", "--format", "json"}, &out, &stderr)
	if err != nil || stderr.Len() != 0 {
		t.Fatalf("trace: %v, stderr: %s", err, stderr.String())
	}
	want, err := os.ReadFile("testdata/trace-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, out.Bytes()) {
		t.Fatal("trace JSON differs from testdata/trace-v1.json")
	}
}

func TestTraceCLITextAndHTML(t *testing.T) {
	path := "testdata/trace-codex.jsonl"
	for _, verbose := range []bool{false, true} {
		var out, stderr bytes.Buffer
		args := []string{"--format=text", path}
		if verbose {
			args = append(args, "--verbose", "--no-redact")
		}
		if err := runTrace(args, &out, &stderr); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); !strings.Contains(got, "+6.000s  TOOL") || strings.Contains(got, "\x1b") ||
			strings.Contains(got, "sk_example_0123456789abcdef") != verbose {
			t.Fatalf("unexpected terminal output, verbose=%t", verbose)
		}
	}
	var out, stderr bytes.Buffer
	target := filepath.Join(t.TempDir(), "trace.html")
	if err := runTrace([]string{path, "--out", target}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	html, err := os.ReadFile(target)
	if err != nil || !bytes.Contains(html, []byte(`id="trace-data"`)) || out.String() != target+"\n" {
		t.Fatalf("HTML missing from specified output: %v", err)
	}
	if err := runTrace([]string{path, "--out", path}, &out, &stderr); err == nil {
		t.Fatal("CLI allowed overwriting input")
	}
}

func TestTraceCLILatest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	now := time.Now()
	for _, f := range []struct {
		source, path string
		age          time.Duration
	}{
		{"claude", ".claude/projects/demo/main.jsonl", time.Hour},
		{"codex", ".codex/sessions/2026/02/11/session.jsonl", time.Minute},
		{"claude", ".claude/projects/demo/main/subagents/side.jsonl", 0},
	} {
		data, err := os.ReadFile("testdata/trace-" + f.source + ".jsonl")
		if err != nil {
			t.Fatal(err)
		}
		at := now.Add(-f.age)
		path := filepath.Join(home, f.path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	for _, tool := range []string{"", "claude", "codex"} {
		var out, stderr bytes.Buffer
		args := []string{"--latest", "--format", "json"}
		want := "codex"
		if tool != "" {
			args = append(args, "--tool", tool)
			want = tool
		}
		if err := runTrace(args, &out, &stderr); err != nil {
			t.Fatal(err)
		}
		var trace struct{ Header struct{ Tool string } }
		if err := json.Unmarshal(out.Bytes(), &trace); err != nil || trace.Header.Tool != want {
			t.Fatalf("source selection: want %q, got %q (%v)", want, trace.Header.Tool, err)
		}
	}
}

func TestRecapCLIFlags(t *testing.T) {
	if len(os.Args) > 2 && os.Args[2] == "--" {
		os.Args = append([]string{"recap"}, os.Args[3:]...)
		main()
		os.Exit(0)
	}
	t.Setenv("HOME", t.TempDir())
	command := exec.Command(os.Args[0], "-test.run=^TestRecapCLIFlags$", "--", "--raw", "--no-archive",
		"--days", "3", "--top", "0", "--tool", "codex", "--inference", "pi", "--min-score", "-100")
	out, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(out, &object); err != nil {
		t.Fatal(err)
	}
	if len(object) != 7 || len(object["engineVersion"]) == 0 || string(object["candidates"]) != "[]" || object["schema"] != nil {
		t.Fatalf("plain recap no longer produces the engine envelope: %s", out)
	}
}
