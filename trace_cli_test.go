package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/madebywelch/recap/engine"
)

func TestTraceCLIGolden(t *testing.T) {
	unsetTraceEnv(t, "RECAP_TZ", "RECAP_CLOCK")
	for _, tt := range []struct{ format, path string }{
		{"json", "testdata/trace-v1.json"},
		{"text", "testdata/trace-text.txt"},
	} {
		t.Run(tt.format, func(t *testing.T) {
			var out, stderr bytes.Buffer
			err := runTrace([]string{"testdata/trace-codex.jsonl", "--prices", "testdata/trace-test-prices.json", "--format", tt.format}, &out, &stderr)
			if err != nil || stderr.Len() != 0 {
				t.Fatalf("trace: %v, stderr: %s", err, stderr.String())
			}
			want, err := os.ReadFile(tt.path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(want, out.Bytes()) {
				t.Fatalf("trace %s differs from %s", tt.format, tt.path)
			}
		})
	}
}

func TestTraceCLICSV(t *testing.T) {
	var out, stderr bytes.Buffer
	if err := runTrace([]string{"testdata/trace-codex-runtime.jsonl", "--format", "csv"}, &out, &stderr); err != nil || stderr.Len() != 0 {
		t.Fatalf("trace CSV: %v, stderr: %s", err, stderr.String())
	}
	rows, err := csv.NewReader(&out).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) < 2 || rows[0][0] != "id" || rows[0][16] != "lines_removed" || rows[1][5] != "session_start" {
		t.Fatalf("unexpected CSV header or initial event: %v", rows[:min(len(rows), 2)])
	}
}

func TestTraceCLIPaths(t *testing.T) {
	unsetTraceEnv(t, "RECAP_TZ", "RECAP_CLOCK")
	const transcript = "testdata/trace-demo.jsonl"
	const cwd = "/home/dev/field-notes"
	const short = "internal/store/list.go"
	const full = cwd + "/" + short
	const outside = "/tmp/field-notes-tests.log"
	var out, stderr bytes.Buffer
	if err := runTrace([]string{transcript, "--format", "json"}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	var trace engine.Trace
	if err := json.Unmarshal(out.Bytes(), &trace); err != nil {
		t.Fatal(err)
	}
	var edit, write engine.TraceEvent
	for _, e := range trace.Events {
		if e.Call != nil && e.Call.Name == "Edit" && strings.Contains(e.Call.Input, full) {
			edit = e
		}
		if e.Write != nil && e.Write.Path == full {
			write = e
		}
	}
	if trace.Header.Cwd != cwd || !strings.Contains(edit.Summary, full) || !strings.Contains(write.Summary, full) {
		t.Fatal("JSON did not retain the full paths")
	}

	out.Reset()
	if err := runTrace([]string{transcript, "--format", "text"}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Contains(got, full) || !strings.Contains(got, "Edit · "+short) ||
		!strings.Contains(got, short+" +1 −1 · recorded") || !strings.Contains(got, outside+" · possible") {
		t.Fatal("text did not display paths relative to the working directory")
	}

	out.Reset()
	target := filepath.Join(t.TempDir(), "trace.html")
	if err := runTrace([]string{transcript, "--out", target}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	_, data, _ := strings.Cut(string(page), `<script id="trace-data" type="application/json">`)
	data, _, _ = strings.Cut(data, "</script>")
	var embedded struct {
		Paths  map[string]string
		Labels map[string]struct {
			Summary string
			Paths   []string
		} `json:"event_labels"`
	}
	if err := json.Unmarshal([]byte(data), &embedded); err != nil {
		t.Fatal(err)
	}
	if embedded.Paths[full] != short || embedded.Paths[outside] != "" {
		t.Fatalf("unexpected path labels: %v", embedded.Paths)
	}
	for _, e := range []engine.TraceEvent{edit, write} {
		label := embedded.Labels[e.ID]
		if !strings.Contains(label.Summary, short) || strings.Contains(label.Summary, full) ||
			len(label.Paths) != 1 || label.Paths[0] != full {
			t.Errorf("unexpected HTML label for %s: %+v", e.ID, label)
		}
	}
}

func TestTraceCLITextAndHTML(t *testing.T) {
	unsetTraceEnv(t, "RECAP_TZ", "RECAP_CLOCK")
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
	for _, control := range []string{
		`id="pinned"`, `id="chart" tabindex="0"`, `id="zoom-selection"`, `id="clear-range"`,
		`id="range-times"`, `id="range-summary"`, `id="files-toggle"`, `id="events"`,
	} {
		if !bytes.Contains(html, []byte(control)) {
			t.Errorf("HTML trace is missing %s", control)
		}
	}
	if err := runTrace([]string{path, "--out", path}, &out, &stderr); err == nil {
		t.Fatal("CLI allowed overwriting input")
	}
}

func TestTraceCLILatest(t *testing.T) {
	unsetTraceEnv(t, "RECAP_TZ", "RECAP_CLOCK")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GEMINI_CLI_HOME", "")
	t.Setenv("SANDBOX", "")
	now := time.Now()
	for _, f := range []struct {
		fixture, path string
		age           time.Duration
	}{
		{"testdata/trace-claude.jsonl", ".claude/projects/demo/main.jsonl", time.Hour},
		{"testdata/trace-codex.jsonl", ".codex/sessions/2026/02/11/session.jsonl", time.Minute},
		{"testdata/trace-claude.jsonl", ".claude/projects/demo/main/subagents/side.jsonl", 0},
		{geminiFixturePath, ".gemini/tmp/guide/chats/session-example.jsonl", time.Second},
		{"testdata/gemini/session-legacy.json", ".gemini/tmp/guide/chats/session-example.json", 0},
		{geminiFixturePath, ".gemini/tmp/guide/chats/parent/session-child.jsonl", 0},
	} {
		data, err := os.ReadFile(f.fixture)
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
	for _, tool := range []string{"", "claude", "codex", "gemini"} {
		var out, stderr bytes.Buffer
		args := []string{"--latest", "--format", "json"}
		want := "gemini"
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
	chats := filepath.Join(home, ".gemini", "tmp", "guide", "chats")
	current := filepath.Join(chats, "session-example.jsonl")
	legacy := filepath.Join(chats, "session-example.json")
	if path, err := engine.LatestTracePath("gemini"); err != nil || path != current {
		t.Fatalf("resumed session: want %q, got %q (%v)", current, path, err)
	}
	if err := os.Remove(current); err != nil {
		t.Fatal(err)
	}
	if path, err := engine.LatestTracePath("gemini"); err != nil || path != legacy {
		t.Fatalf("legacy session: want %q, got %q (%v)", legacy, path, err)
	}
}

func TestRecapCLIFlags(t *testing.T) {
	if len(os.Args) > 2 && os.Args[2] == "--" {
		os.Args = append([]string{"recap"}, os.Args[3:]...)
		main()
		os.Exit(0)
	}
	t.Setenv("HOME", t.TempDir())
	const removed = "The daily brief was removed. Use recap trace.\n"
	for _, tc := range []struct {
		args   []string
		stdout string
		stderr string
		code   int
	}{
		{nil, usage, "", 0},
		{[]string{"--help"}, usage, "", 0},
		{[]string{"help"}, usage, "", 0},
		{[]string{"-h"}, usage, "", 0},
		{[]string{"--days", "3"}, "", removed, 2},
		{[]string{"--raw"}, "", removed, 2},
		{[]string{"--inference", "claude"}, "", removed, 2},
		{[]string{"--sources"}, "", removed, 2},
		{[]string{"-since=2026-02-11"}, "", removed, 2},
		{[]string{"--tool", "codex"}, "", removed, 2},
		{[]string{"--min-score", "-100"}, "", removed, 2},
		{[]string{"--top", "0"}, "", removed, 2},
		{[]string{"--archive-dir", "archive"}, "", removed, 2},
		{[]string{"--no-archive"}, "", removed, 2},
		{[]string{"--timeout", "3"}, "", removed, 2},
		{[]string{"trace", "--latest", "--tool", "pi"}, "", "recap: unknown trace tool \"pi\" (expected claude, codex or gemini)\n", 1},
	} {
		t.Run(strings.Join(append([]string{"recap"}, tc.args...), " "), func(t *testing.T) {
			args := append([]string{"-test.run=^TestRecapCLIFlags$", "--"}, tc.args...)
			command := exec.Command(os.Args[0], args...)
			var stdout, stderr bytes.Buffer
			command.Stdout, command.Stderr = &stdout, &stderr
			err := command.Run()
			if command.ProcessState.ExitCode() != tc.code || stdout.String() != tc.stdout || stderr.String() != tc.stderr {
				t.Fatalf("run error %v, exit %d, stdout %q, stderr %q", err, command.ProcessState.ExitCode(), &stdout, &stderr)
			}
		})
	}
}

func unsetTraceEnv(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTraceCLIClock(t *testing.T) {
	unsetTraceEnv(t, "RECAP_TZ", "RECAP_CLOCK")
	t.Setenv("ZONEINFO", filepath.Join(t.TempDir(), "missing"))
	winter := "testdata/trace-claude.jsonl"
	summer := filepath.Join(t.TempDir(), "summer.jsonl")
	fixture, err := os.ReadFile(winter)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(summer, bytes.ReplaceAll(fixture, []byte("2026-02-11"), []byte("2026-07-11")), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(path, start, event string, flags ...string) {
		t.Helper()
		var out, stderr bytes.Buffer
		args := append([]string{path, "--format", "text", "--verbose"}, flags...)
		if err := runTrace(args, &out, &stderr); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); !strings.Contains(got, start+" · ") || !strings.Contains(got, "+15.010s  WRITE    "+event) {
			t.Fatalf("expected header %q and event time %q", start, event)
		}
		out.Reset()
		if err := runTrace(append([]string{path, "--format", "text"}, flags...), &out, &stderr); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); strings.Contains(got, event) {
			t.Fatalf("compact trace includes event time %q", event)
		}
	}
	check(winter, "2026-02-11 4:42:00 AM EST", "4:42:15 AM EST")
	check(summer, "2026-07-11 5:42:00 AM EDT", "5:42:15 AM EDT")
	check(winter, "2026-02-11 09:42:00 UTC", "09:42:15 UTC", "--tz", "utc", "--clock", "24")
	t.Setenv("RECAP_TZ", "Asia/Tokyo")
	t.Setenv("RECAP_CLOCK", "24")
	check(winter, "2026-02-11 18:42:00 JST", "18:42:15 JST")
	check(winter, "2026-02-11 6:42:00 PM JST", "6:42:15 PM JST", "--clock", "12")
	check(winter, "2026-02-11 09:42:00 UTC", "09:42:15 UTC", "--tz=utc")

	var out, stderr bytes.Buffer
	target := filepath.Join(t.TempDir(), "trace.html")
	if err := runTrace([]string{winter, "--out", target}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	html, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(html, []byte(`"clock":{"zone":"Asia/Tokyo","hour12":false`)) {
		t.Fatal("HTML has the wrong initial display clock")
	}
}

func TestTraceCLIRejectsInvalidClock(t *testing.T) {
	t.Setenv("RECAP_TZ", "Wrong/Zone")
	t.Setenv("RECAP_CLOCK", "24")
	var out, stderr bytes.Buffer
	path := "testdata/trace-claude.jsonl"
	if err := runTrace([]string{path}, &out, &stderr); err == nil || !strings.Contains(err.Error(), "Wrong/Zone") {
		t.Fatalf("invalid environment zone: %v", err)
	}
	if err := runTrace([]string{path, "--tz=Missing/Zone"}, &out, &stderr); err == nil || !strings.Contains(err.Error(), "Missing/Zone") {
		t.Fatalf("invalid flag zone: %v", err)
	}
	if err := runTrace([]string{path, "--tz=utc", "--clock=13"}, &out, &stderr); err == nil || !strings.Contains(err.Error(), "13") {
		t.Fatalf("invalid clock: %v", err)
	}
}

func TestTraceVerboseDiffColor(t *testing.T) {
	unsetTraceEnv(t, "NO_COLOR")
	file, err := os.Open("testdata/trace-codex.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	trace, err := engine.ParseTrace(file, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, colored := range []bool{true, false} {
		if !colored {
			t.Setenv("NO_COLOR", "")
		}
		var out bytes.Buffer
		if err := engine.WriteTraceText(&out, trace, true, traceTextColor(true)); err != nil {
			t.Fatal(err)
		}
		got := out.String()
		for _, line := range []string{"\x1b[32m+List or export notes\x1b[0m", "\x1b[31m-List notes\x1b[0m", "\x1b[2m@@\x1b[0m"} {
			if strings.Contains(got, line) != colored {
				t.Errorf("colored=%t: unexpected diff line %q", colored, line)
			}
		}
		if !colored && (strings.Contains(got, "\x1b") || !strings.Contains(got, "+List or export notes\n")) {
			t.Fatal("NO_COLOR did not produce plain diff lines")
		}
	}
}

func TestTraceCLIUsageRows(t *testing.T) {
	for _, show := range []bool{false, true} {
		args := []string{"testdata/trace-claude-fidelity.jsonl", "--format", "text", "--verbose"}
		if show {
			args = append(args, "--usage-rows")
		}
		var out, stderr bytes.Buffer
		if err := runTrace(args, &out, &stderr); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		if strings.Contains(text, "  USAGE  ") != show || !strings.Contains(text, "Read 75k tokens (23k from cache), wrote 637") ||
			!strings.Contains(text, "50000 input tokens saved to cache") {
			t.Fatalf("unexpected token display with usage rows %v: %s", show, text)
		}
	}
}

func TestTraceCLIPrices(t *testing.T) {
	t.Setenv("RECAP_PRICES", "testdata/trace-test-prices.json")
	override := filepath.Join(t.TempDir(), "prices.json")
	if err := os.WriteFile(override, []byte(`{"date":"2000-01-02","sources":["example"],"models":{"codex-example":{"input":20,"cache_read":5,"output":100}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		args []string
		want string
	}{
		{nil, "Estimated cost $0.00099"},
		{[]string{"--prices", override}, "Estimated cost $0.0099"},
		{[]string{"--prices="}, "no price for codex-example"},
	} {
		var out, stderr bytes.Buffer
		args := append([]string{"testdata/trace-codex.jsonl", "--format", "text"}, tt.args...)
		if err := runTrace(args, &out, &stderr); err != nil || !strings.Contains(out.String(), tt.want) {
			t.Fatalf("trace %v: %v, missing %q in %s", tt.args, err, tt.want, out.String())
		}
	}
}

func TestTraceCLIDatedPrices(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "session.jsonl")
	const transcript = `{"sessionId":"dated-rates","projectHash":"example","startTime":"2026-11-30T22:00:00Z","kind":"main"}
{"id":"r1","type":"gemini","content":"Answer","tokens":{"input":120000,"cached":20000,"output":8000,"thoughts":2000},"model":"gemini-4-carbon"}
`
	if err := os.WriteFile(session, []byte(transcript), 0600); err != nil {
		t.Fatal(err)
	}
	override := filepath.Join(dir, "prices.json")
	const prices = `{"date":"2026-12-02","sources":["example"],"models":{"gemini-4-carbon":{
		"input":2,"cache_read":0.1,"output":10,"from":[{"date":"2026-12-01","output":20}]
	}}}`
	if err := os.WriteFile(override, []byte(prices), 0600); err != nil {
		t.Fatal(err)
	}
	for _, useFlag := range []bool{false, true} {
		args := []string{session, "--format", "text"}
		if useFlag {
			t.Setenv("RECAP_PRICES", "")
			args = append(args, "--prices", override)
		} else {
			t.Setenv("RECAP_PRICES", override)
		}
		var out, stderr bytes.Buffer
		if err := runTrace(args, &out, &stderr); err != nil {
			t.Fatal(err)
		}
		// The undated response uses the override's list date, which is
		// after the change. Only the output rate doubles.
		if !strings.Contains(out.String(), "$0.40 · Rates from 2026-12-01") || !strings.Contains(out.String(), "2026-12-02") {
			t.Fatalf("trace %v:\n%s", args, out.String())
		}
	}
}

// Pictures: JSON and CSV carry type and size, bytes only on request; the page shows them unless --no-images.
func TestTraceCLIPictures(t *testing.T) {
	unsetTraceEnv(t, "RECAP_TZ", "RECAP_CLOCK")
	const transcript = "testdata/trace-demo.jsonl"
	run := func(args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if err := runTrace(append([]string{transcript}, args...), &out, &stderr); err != nil || stderr.Len() != 0 {
			t.Fatalf("trace %v: %v, stderr: %s", args, err, stderr.String())
		}
		return out.String()
	}
	picture := func(doc string) engine.TraceImage {
		t.Helper()
		var trace engine.Trace
		if err := json.Unmarshal([]byte(doc), &trace); err != nil {
			t.Fatal(err)
		}
		for _, e := range trace.Events {
			if len(e.Images) != 0 {
				return e.Images[0]
			}
		}
		t.Fatal("no picture in the trace")
		return engine.TraceImage{}
	}
	img := picture(run("--format", "json"))
	if img.MediaType != "image/png" || img.Bytes == 0 || img.Data != "" || img.Size() != "2560x1600" || *img.Width != 2000 {
		t.Fatalf("picture without data: %+v", img)
	}
	if img := picture(run("--format", "json", "--image-data")); !strings.HasPrefix(img.Data, "data:image/png;base64,iVBORw0KGgo") {
		t.Fatalf("picture data: %.60s", img.Data)
	}
	rows, err := csv.NewReader(strings.NewReader(run("--format", "csv"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range rows[1:] {
		if row[17] != "" {
			found = row[17] == "image/png "+strconv.FormatInt(img.Bytes, 10)+" bytes 2560x1600"
		}
	}
	if rows[0][17] != "pictures" || !found {
		t.Fatalf("CSV pictures column: %v", rows[0])
	}
	dir := t.TempDir()
	page := func(args ...string) string {
		t.Helper()
		out := filepath.Join(dir, "trace.html")
		run(append([]string{"--out", out}, args...)...)
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	html := page()
	if !strings.Contains(html, "img-src data:;") || !strings.Contains(html, `"images":{"e`) || !strings.Contains(html, "data:image/png;base64,") {
		t.Fatal("the page should carry the picture and allow data: images")
	}
	if html := page("--no-images"); strings.Contains(html, "data:image/png;base64,") || !strings.Contains(html, `"images_omitted":true`) {
		t.Fatal("--no-images should leave the picture out")
	}
	var stderr bytes.Buffer
	if err := runTrace([]string{transcript, "--image-data"}, &bytes.Buffer{}, &stderr); err == nil {
		t.Fatal("--image-data needs JSON output")
	}
	if err := runTrace([]string{transcript, "--format", "json", "--no-images"}, &bytes.Buffer{}, &stderr); err == nil {
		t.Fatal("--no-images needs HTML output")
	}
}

// Claude Code's own cost record shows in the text header and never as a row.
func TestTraceCLIReportedCost(t *testing.T) {
	unsetTraceEnv(t, "RECAP_TZ", "RECAP_CLOCK")
	var out, stderr bytes.Buffer
	if err := runTrace([]string{"testdata/trace-demo.jsonl", "--format", "text"}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Claude Code reported $0.37\n") || strings.Contains(out.String(), "cost-state") {
		t.Fatalf("text header: %.600s", out.String())
	}
}
