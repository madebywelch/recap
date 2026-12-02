package engine

import (
	"bytes"
	"encoding/csv"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestCodexRuntimeFacts(t *testing.T) {
	trace := readTraceFixture(t, "codex-runtime", false)
	h := trace.Header
	if !reflect.DeepEqual(h.ToolCalls, map[string]int{"exec": 8, "wait": 1, "sleep": 1}) ||
		h.CommandsRun != 7 || h.CommandsFailed != 1 || h.Responses != 11 || h.Prompts != 1 {
		t.Fatalf("activity totals: %+v", h)
	}
	byID := map[string]TraceEvent{}
	byCall := map[string]TraceEvent{}
	for _, e := range trace.Events {
		byID[e.ID] = e
		if e.Call != nil {
			byCall[e.Call.ID] = e
		}
	}
	for _, e := range trace.Events {
		switch e.Kind {
		case "input", "output", "thinking", "tool":
			if byID[e.ResponseEvent].ResponseEvent != e.ResponseEvent || e.ResponseEvent == "" {
				t.Fatalf("event without a primary response: %+v", e)
			}
		}
	}
	program := byCall["program-a"]
	failed := byCall["shell:command-101"]
	if !slices.Contains(program.Call.Children, failed.ID) || failed.Call.ParentEvent != program.ID ||
		program.ResponseEvent != failed.ResponseEvent || program.Call.Status != "failed" || !*program.Call.Error ||
		failed.Call.Status != "failed" || failed.Call.ExitCode == nil || *failed.Call.ExitCode != 1 ||
		!failed.Call.OutputTruncated || !strings.Contains(failed.Summary, "exit 1") {
		t.Fatalf("incorrect tool or command result: %+v %+v", program.Call, failed.Call)
	}
	requireTraceNumber(t, failed.Call.OriginalOutputTokens, 321)
	requireTraceNumber(t, failed.Call.OriginalOutputLines, 14)
	if !strings.Contains(failed.Call.Command, "\nrg needle notes.txt") || strings.HasPrefix(failed.Call.Command, "[") ||
		!strings.Contains(failed.Summary, "rg needle notes.txt") || !strings.Contains(program.Summary, "Ran 2 commands (1 failed)") ||
		!strings.Contains(program.Summary, "python3 script, 4 lines, writes") || strings.Contains(program.Summary, "Promise") {
		t.Fatalf("unreadable command summaries: %s | %s", program.Summary, failed.Summary)
	}

	slow := byCall["shell:command-4242"]
	poll, finalPoll := byCall["program-c"], byCall["program-d"]
	if !slow.Call.Background || slow.Call.EndedAt == nil || slow.Call.EndedAt.Sub(*slow.Timestamp).Milliseconds() != 990 ||
		slow.Call.ResultAt == nil || slow.Call.ResultAt.Equal(*slow.Call.EndedAt) ||
		slow.Call.ParentEvent != byCall["program-b"].ID || slow.Call.Status != "ok" ||
		!slices.Equal(slow.Call.Checks, []string{poll.ID, finalPoll.ID}) ||
		!slices.Equal(poll.Call.Checks, []string{slow.ID}) || !slices.Equal(finalPoll.Call.Checks, []string{slow.ID}) ||
		!strings.HasPrefix(poll.Summary, "Checked on a running command") {
		t.Fatalf("background command or checks: %+v, %+v, %+v", slow.Call, poll.Call, finalPoll.Call)
	}
	requireTraceNumber(t, slow.Call.DurationMS, 120)
	cell, wait := byCall["program-h"], byCall["program-i"]
	if !slices.Equal(cell.Call.Children, []string{byCall["shell:command-109"].ID}) || !slices.Equal(wait.Call.Checks, []string{cell.ID}) {
		t.Fatalf("runtime continuation: %+v, %+v", cell.Call, wait.Call)
	}
	if !strings.HasPrefix(byCall["program-j"].Summary, "Waited 0.03 s") {
		t.Fatal(byCall["program-j"].Summary)
	}
	thought := traceEventsOf(trace, "thinking")[0]
	requireTraceNumber(t, thought.ThinkingDurationMS, 300)
	requireTraceNumber(t, thought.Tokens.Reasoning, 136)
	if thought.Summary != "Thought for 0.3 s, 136 tokens (text encrypted)" || thought.Text != "" {
		t.Fatalf("encrypted thinking: %+v", thought)
	}
	requireTraceNumber(t, h.Tokens.FreshInput, 385)
	requireTraceNumber(t, h.Tokens.CachedInput, 660)
	requireTraceNumber(t, h.Tokens.CacheWrite, 55)
	requireTraceNumber(t, h.Tokens.Output, 220)
	requireTraceNumber(t, program.WaitMS, 420)
	if *h.Time.ModelMS+*h.Time.CommandsMS+*h.Time.OtherMS != *h.DurationMS || *h.Time.ToolMS > *h.DurationMS ||
		*h.Time.ModelMS == 0 || *h.Time.CommandsMS == 0 {
		t.Fatalf("time accounting: %+v", h.Time)
	}

	context := traceEventsOf(trace, "context")
	if len(context) != 5 || len(traceEventsOf(trace, "input")) != 1 || len(traceEventsOf(trace, "quota")) != 0 {
		t.Fatalf("setup, prompts or quota: %+v", trace.Events)
	}
	for _, e := range context {
		if e.Group != context[0].ID || !e.Setup || strings.HasPrefix(e.Summary, "<") {
			t.Fatalf("setup grouping: %+v", e)
		}
	}
	for _, subtype := range []string{"event_msg.token_count", "event_msg.agent_message_delta"} {
		count := h.RecordSubtypes["event_msg"][subtype]
		if count.NotShown != 1 || count.Reason == "" {
			t.Fatalf("subtype %s: %+v", subtype, count)
		}
	}
	if timing := h.RecordSubtypes["event_msg"]["event_msg.item_completed.Reasoning"]; timing.Folded != 1 {
		t.Fatalf("reasoning timing was not folded: %+v", timing)
	}
	if !strings.Contains(h.Records["world_state"].Reason, "permissions") {
		t.Fatalf("world state was unexplained: %+v", h.Records["world_state"])
	}
	assertOldTraceNote(t, trace, context[0].Source, "input", context[0].ID)
}

func TestTraceFileEvidence(t *testing.T) {
	trace := readTraceFixture(t, "codex-runtime", false)
	h := trace.Header
	if h.FilesWritten != 4 || h.PossibleFiles != 0 || h.ScratchFiles != 1 || h.Commits != 1 {
		t.Fatalf("file counts: %+v", h)
	}
	byFile := map[string]TraceEvent{}
	for _, e := range traceEventsOf(trace, "write") {
		byFile[e.Write.Path] = e
	}
	p := byFile["src/atlas.py"].Write
	if p == nil || p.Scope != "project" || p.Cause != "shell" || p.Certainty != "script" ||
		!strings.Contains(p.Content, "Path('src/atlas.py')\np.write_text") || len(p.SeenInGit) != 2 {
		t.Fatalf("script and Git evidence: %+v", p)
	}
	if byFile["docs/doc.md"].Write == nil || len(byFile["docs/doc.md"].Write.SeenInGit) != 2 ||
		byFile["/tmp/atlas.tmp"].Write.Scope != "scratch" || byFile["/var/local/example.state"].Write.Scope != "outside" ||
		byFile[""].Write.Scope != "unresolved" || byFile["$OUT"].Write != nil {
		t.Fatal("unexpected file scopes or Git evidence")
	}
	a, b := byFile["src/a.txt"], byFile["src/b.txt"]
	if a.Group == "" || a.Group != b.Group || a.Write.Cause != "git" || a.Summary != "2 files changed by git merge" {
		t.Fatalf("merge grouping: %+v %+v", a, b)
	}
	commit := traceEventsOf(trace, "commit")[0].Commit
	if commit.Hash != "abc12ef" || commit.Subject != "Update sample export" || commit.CallEvent == "" ||
		!slices.Equal(commit.Files, []string{"docs/doc.md", "src/atlas.py"}) {
		t.Fatalf("commit details: %+v", commit)
	}
	requireTraceNumber(t, commit.FilesChanged, 2)
	requireTraceNumber(t, commit.LinesAdded, 4)
	requireTraceNumber(t, commit.LinesRemoved, 1)
}

func TestTraceInlineWrites(t *testing.T) {
	for _, tc := range []struct{ command, path, evidence string }{
		{`python3 -c 'open("python.txt", "wb").write(b"x")'`, "python.txt", "open("},
		{`node -e 'require("fs").writeFileSync("node.txt", "x")'`, "node.txt", "writeFileSync"},
		{"node <<'JS'\nrequire('fs').appendFileSync('append.txt', 'x')\nJS", "append.txt", "appendFileSync"},
		{`ruby -e 'File.write("ruby.txt", "x")'`, "ruby.txt", "File.write"},
		{`perl -e 'open(my $f, ">", "perl.txt")'`, "perl.txt", "open("},
		{"git apply <<'PATCH'\n--- a/old.txt\n+++ b/new.txt\nPATCH", "new.txt", "+++ b/"},
		{"patch -p1 <<'PATCH'\n--- a/old.txt\n+++ /dev/null\nPATCH", "old.txt", "--- a/"},
		{"apply_patch <<'PATCH'\n*** Begin Patch\n*** Add File: note.txt\n+sample\n*** End Patch\nPATCH", "note.txt", "sample"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			writes := addTraceScriptWrites(tc.command, shellWrites(tc.command))
			for _, w := range writes {
				if w.Path == tc.path && w.Certainty == "script" && strings.Contains(w.Content, tc.evidence) {
					return
				}
			}
			t.Fatalf("missing evidence for %s: %+v", tc.path, writes)
		})
	}
}

func TestTraceHeredocSeparatesShellFromInput(t *testing.T) {
	command := "cat > sample.txt <<'TEXT'\nAn unmatched apostrophe: ' \n" +
		"git merge written-as-text\nTEXT\npython3 - <<'PY'\nopen('actual.txt', 'w').close()\nPY"
	writes := addTraceScriptWrites(command, shellWrites(command))
	if len(writes) != 2 || writes[0].Path != "sample.txt" || writes[1].Path != "actual.txt" ||
		writes[1].Certainty != "script" || traceGitMutation(command) != "" {
		t.Fatalf("the heredoc swallowed a command or its content was treated as shell: %+v", writes)
	}
	if got := traceCommandSummary(command); got != "python3 script, 1 line, writes actual.txt" {
		t.Fatalf("summary displayed heredoc content: %q", got)
	}
}

func TestClaudeBookkeepingAndGroupedMerge(t *testing.T) {
	trace := readTraceFixture(t, "claude-bookkeeping", false)
	input := traceEventsOf(trace, "input")[0]
	call := traceEventsOf(trace, "tool")[0]
	usage := traceEventsOf(trace, "usage")[0]
	thinking := traceEventsOf(trace, "thinking")[0]
	writes := traceEventsOf(trace, "write")
	if len(traceEventsOf(trace, "queue")) != 0 || !strings.Contains(input.Summary, "waited 2 ms in the queue") ||
		len(input.FoldedSources) != 2 || len(call.Call.SavedInputs) != 1 || !strings.Contains(call.Call.SavedInputs[0], "Saved sample arguments") ||
		len(call.FoldedSources) != 1 || usage.ReportedAt == nil || !usage.Timestamp.Equal(*call.Timestamp) || usage.ResponseEvent != call.ID || thinking.ResponseEvent != call.ID ||
		len(writes) != 2 || writes[0].Group == "" || writes[0].Group != writes[1].Group ||
		writes[0].Write.Cause != "git" || writes[1].Write.Certainty != "recorded" {
		t.Fatalf("Claude events: %+v", trace.Events)
	}
	requireTraceNumber(t, input.QueueWaitMS, 2)
	requireTraceNumber(t, call.Call.MoreFiles, 3)
	for i, label := range []string{"Model instructions provided", "Automatic mode enabled", "Session details provided"} {
		if e := traceEventsOf(trace, "context")[i]; e.Summary != label {
			t.Fatalf("context label: %q", e.Summary)
		}
	}
	requireTraceNumber(t, trace.Header.Tokens.FreshInput, 35)
	requireTraceNumber(t, trace.Header.Tokens.CachedInput, 60)
	requireTraceNumber(t, trace.Header.Tokens.CacheWrite, 5)
	requireTraceNumber(t, trace.Header.Tokens.Output, 20)
	for _, old := range input.FoldedSources {
		assertOldTraceNote(t, trace, old.Source, old.Kind, input.ID)
	}
	assertOldTraceNote(t, trace, call.FoldedSources[0].Source, "context", call.ID)
}

func assertOldTraceNote(t *testing.T, trace Trace, source TraceSource, kind, id string) {
	t.Helper()
	note := TraceNote{Anchor: TraceNoteAnchor{Kind: "event", Source: &source, EventKind: kind}}
	if got := trace.ResolveNotes([]TraceNote{note})[0]; got.Orphaned || got.EventID != id {
		t.Fatalf("old note source %+v: %+v", source, got)
	}
}

func TestTraceCSV(t *testing.T) {
	trace := readTraceFixture(t, "codex-runtime", false)
	var out bytes.Buffer
	if err := WriteTraceCSV(&out, trace); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&out).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	columns := "id,parent,response,elapsed_ms,time,kind,tool,summary,status,exit_code,duration_ms,tokens_read,tokens_written,cost,files,lines_added,lines_removed,pictures,cache_rebuild,cache_pause_ms,cache_lifetime_ms,cache_waited_on,cache_tokens_resent,cache_avoidable_cost"
	if len(rows) != len(trace.Events)+1 || strings.Join(rows[0], ",") != columns {
		t.Fatalf("CSV dimensions or columns: %v", rows[0])
	}
	for i, e := range trace.Events {
		row := rows[i+1]
		if row[0] != e.ID || row[7] != e.Summary {
			t.Fatalf("CSV row %v differs from event %s", row, e.ID)
		}
		switch {
		case e.Commit != nil && (row[14] != "docs/doc.md\nsrc/atlas.py" || row[15] != "4" || row[16] != "1"):
			t.Fatalf("bad commit row: %v", row)
		case e.Call != nil && e.Call.ID == "shell:command-101" &&
			(row[1] != e.Call.ParentEvent || row[2] != e.ResponseEvent || row[8] != "failed" || row[9] != "1" || row[10] != "45"):
			t.Fatalf("bad failed command row: %v", row)
		case e.Call != nil && e.Call.ID == "program-a" && (row[11] != "100" || row[12] != "20"):
			t.Fatalf("bad token totals: %v", row)
		}
	}
}
