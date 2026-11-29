package engine

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func geminiFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "testdata", "gemini", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCollectGemini(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GEMINI_CLI_HOME", "")
	t.Setenv("SANDBOX", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")

	root := filepath.Join(home, ".gemini", "tmp")
	project := filepath.Join(root, "field-guide")
	fixture := geminiFixture(t, "session-example.jsonl")
	writeFile(t, filepath.Join(project, ".project_root"), "/workspace/field-guide")
	session := filepath.Join(project, "chats", "session-example.jsonl")
	writeFile(t, session, fixture)
	writeFile(t, strings.TrimSuffix(session, "l"), geminiFixture(t, "session-legacy.json"))
	writeFile(t, filepath.Join(project, "chats", "parent", "session-subagent.jsonl"), fixture)
	writeFile(t, filepath.Join(project, "checkpoints", "session-checkpoint.json"), "{}")
	writeFile(t, filepath.Join(project, "chats", "logs.json"), "{}")

	opts := Options{Days: 1, MinScore: 2}
	res, err := Collect(opts)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Tools, []string{"claude", "codex", "pi", "gemini"}) || res.Sessions != 1 || res.Pairs != 2 || len(res.Candidates) != 2 {
		t.Fatalf("unexpected result: %+v", res)
	}
	for _, c := range res.Candidates {
		if c.Tool != "gemini" || c.SessionID != "8cb5d780-8a2b-4637-8cef-4b781d761591" || c.Cwd != "/workspace/field-guide" {
			t.Errorf("unexpected candidate: %+v", c)
		}
	}

	override := filepath.Join(home, "elsewhere")
	t.Setenv("GEMINI_CLI_HOME", "~/elsewhere")
	opts.Tool = "gemini"
	sources, err := DetectSources(opts)
	if err != nil || !reflect.DeepEqual(sources.Sources, []Source{{Tool: "gemini", Root: filepath.Join(override, ".gemini", "tmp")}}) {
		t.Fatalf("override sources = %+v, %v", sources, err)
	}

	legacy := filepath.Join(override, ".gemini", "tmp", "hash-project", "chats", "session-legacy.json")
	writeFile(t, legacy, geminiFixture(t, "session-legacy.json"))
	old := time.Now().AddDate(0, 0, -5)
	if err := os.Chtimes(legacy, old, old); err != nil {
		t.Fatal(err)
	}
	sources, err = DetectSources(opts)
	if err != nil || len(sources.Sources) != 1 || sources.Sources[0].Sessions != 1 || sources.Sources[0].RecentSessions != 0 {
		t.Fatalf("legacy sources = %+v, %v", sources, err)
	}
	opts.Days = 7
	res, err = Collect(opts)
	if err != nil || res.Sessions != 1 || res.Pairs != 2 || len(res.Candidates) != 2 {
		t.Fatalf("legacy result = %+v, %v", res, err)
	}
}

func TestGeminiReplaysHistoryChanges(t *testing.T) {
	log := strings.Join([]string{
		`{"sessionId":"session","projectHash":"hash","messages":[{"id":"u1","type":"user","content":"Why is the old message here?"}]}`,
		"",
		`{"id":"m1","type":"gemini","content":"original"}`,
		`{"id":"u2","type":"user","content":"Why was this discarded?"}`,
		`{"$rewindTo":"u2"}`,
		`{"$set":{"messages":[{"id":"u1","type":"user","content":"Why is the old message here?"},{"id":"m1","type":"gemini","content":"checkpoint","toolCalls":[{"id":"read","name":"read_file","result":"old"}]}]}}`,
		`{"id":"remove","type":"info","content":"Transient message"}`,
		`{"id":"warning","type":"warning","content":"New warning"}`,
		`{"$patch":{"updates":[{"id":"m1","content":"updated","toolCalls":[{"id":"read","result":"new"}]}],"removeIds":["remove"],"orderIds":["m1","u1"]}}`,
	}, "\n")
	header, rest := probeGemini(strings.NewReader(log))
	s, err := readGeminiSession(header, rest)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.ids, []string{"warning", "m1", "u1"}) || s.messages["u2"] != nil || s.messages["remove"] != nil {
		t.Fatalf("history order = %v, messages = %+v", s.ids, s.messages)
	}
	if s.blank != 1 || len(s.records) != 8 {
		t.Errorf("checkpoint log accounting: %d blanks, %d typed records", s.blank, len(s.records))
	}
	m := s.messages["m1"]
	if geminiText(m.Content) != "updated" || geminiText(m.ToolCalls[0].Result) != "new" {
		t.Fatalf("patch not applied: %+v", m)
	}
}
