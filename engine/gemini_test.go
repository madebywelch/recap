package engine

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func geminiFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "testdata", "gemini", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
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
	if geminiVisibleText(m.Content) != "updated" || geminiVisibleText(m.ToolCalls[0].Result) != "new" {
		t.Fatalf("patch not applied: %+v", m)
	}
}
