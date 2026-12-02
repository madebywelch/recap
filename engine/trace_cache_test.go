package engine

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

// cacheSession writes a staged Claude Code transcript. Times are seconds from 10:00:00 UTC.
type cacheSession struct {
	lines []string
	n     int
}

func (s *cacheSession) add(at float64, record map[string]any) {
	s.n++
	record["sessionId"] = "cache-test"
	record["uuid"] = "u" + string(rune('a'+s.n%26)) + strings.Repeat("x", s.n/26)
	record["timestamp"] = time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC).Add(time.Duration(at * float64(time.Second))).Format(time.RFC3339Nano)
	if _, ok := record["isSidechain"]; !ok {
		record["isSidechain"] = false
	}
	line, _ := json.Marshal(record)
	s.lines = append(s.lines, string(line))
}

func (s *cacheSession) prompt(at float64, text string) {
	s.add(at, map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
}

type cacheUsage struct{ input, read, short, long, output int64 }

func (s *cacheSession) reply(at float64, id, model, agent string, u cacheUsage, block map[string]any) {
	record := map[string]any{"type": "assistant", "message": map[string]any{
		"role": "assistant", "id": id, "type": "message", "model": model, "content": []any{block},
		"usage": map[string]any{
			"input_tokens": u.input, "cache_read_input_tokens": u.read, "cache_creation_input_tokens": u.short + u.long, "output_tokens": u.output,
			"cache_creation": map[string]any{"ephemeral_5m_input_tokens": u.short, "ephemeral_1h_input_tokens": u.long},
		},
	}}
	if agent != "" {
		record["isSidechain"], record["agentId"] = true, agent
	}
	s.add(at, record)
}

func (s *cacheSession) text(at float64, id, model string, u cacheUsage) {
	s.reply(at, id, model, "", u, map[string]any{"type": "text", "text": "Done."})
}

func (s *cacheSession) call(at float64, id, model, agent, tool, input string, u cacheUsage) {
	var args any
	_ = json.Unmarshal([]byte(input), &args)
	s.reply(at, id, model, agent, u, map[string]any{"type": "tool_use", "id": "tool-" + id, "name": tool, "input": args})
}

func (s *cacheSession) result(at float64, id, agent string) {
	record := map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": "tool-" + id, "content": "ok", "is_error": false},
	}}}
	if agent != "" {
		record["isSidechain"], record["agentId"] = true, agent
	}
	s.add(at, record)
}

func (s *cacheSession) trace(t *testing.T) Trace {
	t.Helper()
	trace, err := ParseTrace(strings.NewReader(strings.Join(s.lines, "\n")+"\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	return trace
}

const sonnet = "claude-sonnet-4-6"

func cacheRebuilds(trace Trace) []TraceEvent {
	var found []TraceEvent
	for _, e := range trace.Events {
		if e.CacheRebuild != nil {
			found = append(found, e)
		}
	}
	return found
}

func onlyRebuild(t *testing.T, trace Trace) *TraceCacheRebuild {
	t.Helper()
	found := cacheRebuilds(trace)
	if len(found) != 1 {
		t.Fatalf("rebuilds = %d, want 1: %+v", len(found), found)
	}
	return found[0].CacheRebuild
}

func requireAmount(t *testing.T, got *traceAmount, want string) {
	t.Helper()
	if got == nil || got.decimal() != want {
		t.Fatalf("amount = %v, want %s", got, want)
	}
}

// A command ran past the 5-minute lifetime and the next response wrote the whole prompt again.
func TestCacheRebuildAfterPause(t *testing.T) {
	var s cacheSession
	s.prompt(0, "Run the tests.")
	s.call(5, "m1", sonnet, "", "Bash", `{"command":"npm test"}`, cacheUsage{2, 0, 20000, 0, 50})
	s.result(485, "m1", "")
	s.text(490, "m2", sonnet, cacheUsage{2, 0, 20500, 0, 40})
	trace := s.trace(t)
	r := onlyRebuild(t, trace)
	if r.Reason != "pause" || r.Expected || r.Partial || r.LifetimeBasis != "recorded" || r.ChargedAs != "cache_write" {
		t.Fatalf("rebuild: %+v", r)
	}
	requireTraceNumber(t, r.PauseMS, 485000)
	requireTraceNumber(t, r.LifetimeMS, 300000)
	if r.Tokens != 20002 || r.WaitedOn.Kind != "command" || r.WaitedOn.Name != "npm test" || r.WaitedOn.DurationMS == nil || *r.WaitedOn.DurationMS != 480000 {
		t.Fatalf("tokens or wait: %d %+v", r.Tokens, r.WaitedOn)
	}
	// 20,002 tokens at the 5-minute write rate ($3.75) instead of the read rate ($0.30).
	requireAmount(t, r.AvoidableCost, "0.0690069")
	want := "Cache rebuilt after 8 min 5 s, longer than its 5 min lifetime, waiting on a command (npm test, 8 min). 20,002 tokens were sent again at the write price: about $0.069 more than a cache read."
	if r.Sentence != want {
		t.Fatalf("sentence:\n%s\nwant:\n%s", r.Sentence, want)
	}
	h := trace.Header.CacheRebuilds
	if h == nil || h.AfterPause.Count != 1 || h.AfterPause.Tokens != 20002 || h.Other.Count != 0 || h.ShareOfEstimate == nil {
		t.Fatalf("header: %+v", h)
	}
	requireAmount(t, h.AfterPause.AvoidableCost, "0.0690069")
	if line := h.headline(); !strings.Contains(line, "1 after pause, about $0.069 more than cache reads (") {
		t.Fatalf("headline: %s", line)
	}
}

// A long gap is not a rebuild when the cache read held.
func TestCacheHeldAfterLongGap(t *testing.T) {
	var s cacheSession
	s.prompt(0, "Run the tests.")
	s.call(5, "m1", sonnet, "", "Bash", `{"command":"npm test"}`, cacheUsage{2, 0, 20000, 0, 50})
	s.result(1200, "m1", "")
	s.text(1205, "m2", sonnet, cacheUsage{2, 20000, 500, 0, 40})
	trace := s.trace(t)
	if found := cacheRebuilds(trace); len(found) != 0 {
		t.Fatalf("flagged a held cache: %+v", found[0].CacheRebuild)
	}
	if h := trace.Header.CacheRebuilds; h == nil || h.AfterPause.Count+h.Other.Count+h.AfterCompaction.Count != 0 || h.headline() != "Cache rebuilds · none found" {
		t.Fatalf("header: %+v", h)
	}
}

// The first response is never a rebuild, and a short miss is the prompt's start changing.
func TestCacheRebuildPrefixChanged(t *testing.T) {
	var s cacheSession
	s.prompt(0, "Look around.")
	s.call(5, "m1", sonnet, "", "Read", `{"file_path":"/w/a.go"}`, cacheUsage{2, 0, 20000, 0, 50})
	s.result(6, "m1", "")
	s.text(10, "m2", sonnet, cacheUsage{2, 0, 20500, 0, 40})
	r := onlyRebuild(t, s.trace(t))
	if r.Reason != "prefix_changed" || r.PreviousEvent == "" || !strings.HasPrefix(r.Sentence, "Cache rebuilt with no pause: 6 s since the last request, within the 5 min lifetime. The start of the prompt changed") {
		t.Fatalf("rebuild: %+v", r)
	}
}

// A read that fell by more than half is a partial rebuild of the part that was lost.
func TestCacheRebuildPartial(t *testing.T) {
	var s cacheSession
	s.prompt(0, "Look around.")
	s.call(5, "m1", sonnet, "", "Read", `{"file_path":"/w/a.go"}`, cacheUsage{2, 30000, 2000, 0, 50})
	s.result(6, "m1", "")
	s.text(10, "m2", sonnet, cacheUsage{2, 11000, 21500, 0, 40})
	r := onlyRebuild(t, s.trace(t))
	if !r.Partial || r.Tokens != 21002 || !strings.HasPrefix(r.Sentence, "Cache partly rebuilt") {
		t.Fatalf("rebuild: %+v", r)
	}
}

// A 1-hour write keeps the cache for an hour, so an 8-minute pause does not explain a miss.
func TestCacheRebuildUsesRecordedLifetime(t *testing.T) {
	var s cacheSession
	s.prompt(0, "Run the tests.")
	s.call(5, "m1", sonnet, "", "Bash", `{"command":"npm test"}`, cacheUsage{2, 0, 0, 20000, 50})
	s.result(485, "m1", "")
	s.text(490, "m2", sonnet, cacheUsage{2, 0, 0, 20500, 40})
	r := onlyRebuild(t, s.trace(t))
	requireTraceNumber(t, r.LifetimeMS, 3600000)
	if r.Reason != "prefix_changed" || r.LifetimeBasis != "recorded" {
		t.Fatalf("rebuild: %+v", r)
	}
	// The lost tokens were charged at the 1-hour write rate ($6) instead of the read rate.
	requireAmount(t, r.AvoidableCost, "0.1140114")
}

func TestCacheRebuildAfterCompaction(t *testing.T) {
	var s cacheSession
	s.prompt(0, "Keep going.")
	s.call(5, "m1", sonnet, "", "Read", `{"file_path":"/w/a.go"}`, cacheUsage{2, 60000, 2000, 0, 50})
	s.result(6, "m1", "")
	s.add(7, map[string]any{"type": "system", "subtype": "compact_boundary", "content": "Conversation compacted"})
	s.text(20, "m2", sonnet, cacheUsage{2, 0, 9000, 0, 40})
	trace := s.trace(t)
	r := onlyRebuild(t, trace)
	if r.Reason != "compaction" || !r.Expected || !strings.Contains(r.Sentence, "which is expected") {
		t.Fatalf("rebuild: %+v", r)
	}
	if h := trace.Header.CacheRebuilds; h.AfterCompaction.Count != 1 || h.AfterPause.Count != 0 || h.ShareOfEstimate != nil {
		t.Fatalf("compaction counted as waste: %+v", h)
	}
}

func TestCacheRebuildModelChanged(t *testing.T) {
	var s cacheSession
	s.prompt(0, "Think harder.")
	s.call(5, "m1", sonnet, "", "Read", `{"file_path":"/w/a.go"}`, cacheUsage{2, 0, 20000, 0, 50})
	s.result(6, "m1", "")
	s.text(10, "m2", "claude-opus-4-6", cacheUsage{2, 0, 20500, 0, 40})
	r := onlyRebuild(t, s.trace(t))
	if r.Reason != "model_changed" || !strings.Contains(r.Sentence, "the model changed from claude-sonnet-4-6 to claude-opus-4-6") {
		t.Fatalf("rebuild: %+v", r)
	}
}

// The next thing after the response was a typed prompt, nine minutes later.
func TestCacheRebuildWaitingOnPerson(t *testing.T) {
	var s cacheSession
	s.prompt(0, "Start.")
	s.text(5, "m1", sonnet, cacheUsage{2, 0, 20000, 0, 50})
	s.prompt(545, "Now the docs.")
	s.text(550, "m2", sonnet, cacheUsage{2, 0, 20500, 0, 40})
	r := onlyRebuild(t, s.trace(t))
	if r.Reason != "pause" || r.WaitedOn.Kind != "person" || !strings.Contains(r.Sentence, "waiting on a person: the next thing was a typed prompt") {
		t.Fatalf("rebuild: %+v", r)
	}
}

// The main agent waited on a child agent. The child keeps its own cache, which held.
func TestCacheRebuildChildAgent(t *testing.T) {
	var s cacheSession
	s.prompt(0, "Delegate the review.")
	s.call(5, "m1", sonnet, "", "Task", `{"description":"Review the diff","prompt":"Review it."}`, cacheUsage{2, 0, 20000, 0, 50})
	s.call(10, "c1", sonnet, "agent-1", "Bash", `{"command":"go test ./..."}`, cacheUsage{2, 0, 8000, 0, 30})
	s.result(12, "c1", "agent-1")
	s.call(15, "c2", sonnet, "agent-1", "Bash", `{"command":"go vet ./..."}`, cacheUsage{2, 8000, 300, 0, 30})
	s.result(400, "c2", "agent-1")
	s.textAgent(405, "c3", sonnet, "agent-1", cacheUsage{2, 0, 8600, 0, 30})
	s.result(720, "m1", "")
	s.text(725, "m2", sonnet, cacheUsage{2, 0, 20500, 0, 40})
	found := cacheRebuilds(s.trace(t))
	if len(found) != 2 {
		t.Fatalf("rebuilds = %d, want one per agent", len(found))
	}
	child, main := found[0], found[1]
	if child.Agent != "agent-1" || child.CacheRebuild.Tokens != 8302 || child.CacheRebuild.WaitedOn.Kind != "command" || child.CacheRebuild.WaitedOn.Name != "go vet ./..." {
		t.Fatalf("child rebuild: %s %+v", child.Agent, child.CacheRebuild)
	}
	r := main.CacheRebuild
	if main.Agent != "main" || r.Tokens != 20002 || r.Reason != "pause" || r.WaitedOn.Kind != "agent" || r.WaitedOn.Name != "Review the diff" {
		t.Fatalf("main rebuild: %+v", r)
	}
}

func (s *cacheSession) textAgent(at float64, id, model, agent string, u cacheUsage) {
	s.reply(at, id, model, agent, u, map[string]any{"type": "text", "text": "Done."})
}

// An unknown model shows the rebuild and its tokens without a dollar figure.
func TestCacheRebuildUnknownModel(t *testing.T) {
	var s cacheSession
	s.prompt(0, "Run the tests.")
	s.call(5, "m1", "example-model", "", "Bash", `{"command":"make test"}`, cacheUsage{2, 0, 20000, 0, 50})
	s.result(485, "m1", "")
	s.text(490, "m2", "example-model", cacheUsage{2, 0, 20500, 0, 40})
	trace := s.trace(t)
	r := onlyRebuild(t, trace)
	if r.AvoidableCost != nil || r.Tokens != 20002 || r.CostUnavailable != "no price for example-model" || r.LifetimeMS != nil || r.Reason != "prefix_changed" {
		t.Fatalf("rebuild: %+v", r)
	}
	if !strings.HasSuffix(r.Sentence, "20,002 tokens were sent again at the write price. No estimate: no price for example-model.") {
		t.Fatalf("sentence: %s", r.Sentence)
	}
	if h := trace.Header.CacheRebuilds; h.Other.Unpriced != 1 || h.Other.AvoidableCost != nil {
		t.Fatalf("header: %+v", h)
	}
}

// Codex before GPT-5.6 records no cache writes, so a miss is billed as fresh input.
func TestCacheRebuildCodex(t *testing.T) {
	start := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	at := func(s float64) string {
		return start.Add(time.Duration(s * float64(time.Second))).Format(time.RFC3339Nano)
	}
	usage := func(s float64, input, cached int64) string {
		return `{"timestamp":"` + at(s) + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":` +
			itoa(input) + `,"output_tokens":20,"cached_input_tokens":` + itoa(cached) + `,"total_tokens":` + itoa(input+20) + `}}}}`
	}
	call := func(s float64, id, cmd string) string {
		return `{"timestamp":"` + at(s) + `","type":"response_item","payload":{"type":"function_call","call_id":"` + id +
			`","name":"exec_command","arguments":"{\"cmd\": \"` + cmd + `\"}"}}`
	}
	output := func(s float64, id string) string {
		return `{"timestamp":"` + at(s) + `","type":"response_item","payload":{"type":"function_call_output","call_id":"` + id + `","output":"Process exited with code 0"}}`
	}
	lines := []string{
		`{"timestamp":"` + at(0) + `","type":"session_meta","payload":{"id":"codex-cache","cwd":"/w"}}`,
		`{"timestamp":"` + at(0) + `","type":"turn_context","payload":{"model":"gpt-5.4","cwd":"/w"}}`,
		`{"timestamp":"` + at(0) + `","type":"event_msg","payload":{"type":"user_message","message":"Build it."}}`,
		call(2, "c1", "ls"), output(3, "c1"), usage(3.1, 20000, 0),
		call(4, "c2", "make build"), output(604, "c2"), usage(604.1, 21000, 19968),
		`{"timestamp":"` + at(610) + `","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Built."}]}}`,
		usage(610.1, 22000, 0),
	}
	trace, err := ParseTrace(strings.NewReader(strings.Join(lines, "\n")+"\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	r := onlyRebuild(t, trace)
	if r.Reason != "pause" || r.LifetimeMS != nil || r.ChargedAs != "input" || r.Tokens != 21000 ||
		r.WaitedOn.Kind != "command" || r.WaitedOn.Name != "make build" {
		t.Fatalf("rebuild: %+v", r)
	}
	requireTraceNumber(t, r.PauseMS, 601000)
	// 21,000 tokens at the input rate ($2.50) instead of the cached rate ($0.25).
	requireAmount(t, r.AvoidableCost, "0.04725")
	if !strings.Contains(r.Sentence, "This model's cache has no fixed lifetime.") || !strings.Contains(r.Sentence, "at the full input price") {
		t.Fatalf("sentence: %s", r.Sentence)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestCacheLifetimesHaveSources(t *testing.T) {
	if !tracePriceDate(cacheLifetimes.Date) {
		t.Fatal("lifetimes need a date")
	}
	for _, p := range cacheLifetimes.Providers {
		if !strings.HasPrefix(p.Source, "https://") || !tracePriceDate(p.Read) || len(p.Models) == 0 {
			t.Fatalf("provider %q needs a source, a read date and models", p.Name)
		}
	}
	for model, want := range map[string]int64{"claude-opus-5-5": 300000, "gpt-6.2-sol": 1800000, "gpt-5.6-terra": 1800000, "gpt-5.4": 0} {
		if p := cacheLifetimes.provider(model); p == nil || p.ShortMS != want {
			t.Fatalf("%s: %+v", model, p)
		}
	}
	if p := cacheLifetimes.provider("gemini-2.5-pro"); p == nil || !p.Uncovered {
		t.Fatal("Gemini should be marked as not covered")
	}
}
