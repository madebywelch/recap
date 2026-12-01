package engine

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

type traceScript struct {
	interpreter string
	body        string
}

var (
	traceInterpreter  = regexp.MustCompile(`(?:^|[;&|\n])[ \t]*(?:[\w.-]+=[^ \t\n]+[ \t]+)*(?:(?:/[^ \t\n;]+/)?(?:env|sudo)[ \t]+)?((?:/[^ \t\n;]+/)?(?:python(?:[0-9.]+)?|node(?:js)?|perl|ruby))\b([^\n]*)`)
	traceScriptFlag   = regexp.MustCompile(`(?:^|[ \t])-(?:c|e|E|pe|ne)\s+`)
	traceQuotedPath   = `(?:"([^"\r\n]+)"|'([^'\r\n]+)')`
	traceMode         = `["'](?:[wax][bt+]*|r[bt]*\+[bt]*)["']`
	tracePathAssign   = regexp.MustCompile(`\b([a-zA-Z_]\w*)\s*=\s*(?:pathlib\.)?Path\s*\(\s*` + traceQuotedPath + `\s*\)`)
	traceStringAssign = regexp.MustCompile(`(?m)(?:^|;)[ \t]*([a-zA-Z_]\w*)[ \t]*=[ \t]*` + traceQuotedPath + `[ \t]*(?:$|;)`)
	traceOpenVar      = regexp.MustCompile(`\bopen\s*\(\s*([a-zA-Z_]\w*)\s*,\s*(?:mode\s*=\s*)?` + traceMode)
	tracePythonPath   = regexp.MustCompile(`\b(?:pathlib\.)?Path\s*\(\s*` + traceQuotedPath + `\s*\)\s*\.\s*(?:write_text|write_bytes|touch)\s*\(`)
	tracePythonVar    = regexp.MustCompile(`\b([a-zA-Z_]\w*)\s*\.\s*(?:write_text|write_bytes|touch)\s*\(`)
	tracePythonOpen   = regexp.MustCompile(`\bopen\s*\(\s*` + traceQuotedPath + `\s*,\s*(?:mode\s*=\s*)?` + traceMode)
	tracePathOpen     = regexp.MustCompile(`\b(?:pathlib\.)?Path\s*\(\s*` + traceQuotedPath + `\s*\)\s*\.open\s*\(\s*(?:mode\s*=\s*)?` + traceMode)
	traceVarOpen      = regexp.MustCompile(`\b([a-zA-Z_]\w*)\.open\s*\(\s*(?:mode\s*=\s*)?` + traceMode)
	traceJSWrite      = regexp.MustCompile(`\b(?:writeFile|appendFile|createWriteStream|truncate|unlink)(?:Sync)?\s*\(\s*` + traceQuotedPath)
	traceRubyWrite    = regexp.MustCompile(`\b(?:File|IO)\.(?:write|binwrite|delete|unlink)\s*\(?\s*` + traceQuotedPath)
	traceRubyOpen     = regexp.MustCompile(`\bFile\.open\s*\(?\s*` + traceQuotedPath + `\s*,\s*` + traceMode)
	tracePerlOpen     = regexp.MustCompile(`\bopen\s*\(?\s*(?:my\s+)?\$\w+\s*,\s*["'](?:\+?>{1,2})["']\s*,\s*` + traceQuotedPath)
	tracePerlEdit     = regexp.MustCompile(`^\s*perl\s+-(?:\w*i\w*)\s+(?:-[eE]\s+)?["'][^"'\n]+["']\s+([^\s;&|]+)`)
	tracePatchStart   = regexp.MustCompile(`(?:^|[;|&\n])[ \t]*(?:git[ \t]+apply|patch|apply_patch)(?:[ \t]|$)`)
	traceDiffFile     = regexp.MustCompile(`(?m)^\+\+\+ (?:b/)?([^\t\r\n]+)`)
	traceRemovedFile  = regexp.MustCompile(`(?m)^--- (?:a/)?([^\t\r\n]+)\r?\n\+\+\+ /dev/null`)
)

func traceInlineScripts(command string, documents []traceHereDocument) []traceScript {
	var scripts []traceScript
	consumed := 0
	for _, loc := range traceInterpreter.FindAllStringSubmatchIndex(traceWithoutHereDocuments(command, documents), -1) {
		if loc[2] < consumed {
			continue
		}
		interpreter := command[loc[2]:loc[3]]
		args := command[loc[4]:loc[5]]
		for _, doc := range documents {
			if doc.opener >= loc[4] && doc.opener < loc[5] {
				scripts = append(scripts, traceScript{interpreter, strings.TrimSuffix(command[doc.start:doc.stop], "\n")})
				consumed = doc.end
				break
			}
		}
		if flag := traceScriptFlag.FindStringIndex(args); flag != nil && consumed <= loc[2] {
			offset := loc[4] + flag[1]
			arg := command[offset:]
			if len(arg) <= 1 || arg[0] != '\'' && arg[0] != '"' {
				continue
			}
			for i := 1; i < len(arg); i++ {
				if arg[i] == '\\' && arg[0] == '"' {
					i++
				} else if arg[i] == arg[0] {
					body := arg[1:i]
					if arg[0] == '"' {
						body = strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(body)
					}
					scripts = append(scripts, traceScript{interpreter, body})
					consumed = offset + i + 1
					break
				}
			}
		}
	}
	return scripts
}

func traceScriptWrites(script traceScript) []TraceWrite {
	var writes []TraceWrite
	seen := map[string]bool{}
	add := func(file, evidence string) {
		if file != "" && file != "/dev/null" && !seen[file] {
			writes = append(writes, TraceWrite{Path: file, Certainty: "script", Cause: "shell", Content: strings.TrimSpace(evidence)})
			seen[file] = true
		}
	}
	name := path.Base(script.interpreter)
	var direct []*regexp.Regexp
	switch {
	case strings.HasPrefix(name, "python"):
		direct = []*regexp.Regexp{tracePythonPath, tracePythonOpen, tracePathOpen}
	case strings.HasPrefix(name, "node"):
		direct = []*regexp.Regexp{traceJSWrite}
	case name == "ruby":
		direct = []*regexp.Regexp{traceRubyWrite, traceRubyOpen}
	case name == "perl":
		direct = []*regexp.Regexp{tracePerlOpen}
	}
	for _, pattern := range direct {
		for _, match := range pattern.FindAllStringSubmatchIndex(script.body, -1) {
			file := traceSubmatch(script.body, match, 1)
			if file == "" {
				file = traceSubmatch(script.body, match, 2)
			}
			add(file, traceScriptEvidence(script.body, match[0], match[1]))
		}
	}
	if strings.HasPrefix(name, "python") {
		// Resolve simple, preceding bindings in the same inline script.
		for _, rule := range []struct {
			bind *regexp.Regexp
			use  []*regexp.Regexp
		}{
			{tracePathAssign, []*regexp.Regexp{tracePythonVar, traceVarOpen, traceOpenVar}},
			{traceStringAssign, []*regexp.Regexp{traceOpenVar}},
		} {
			bindings := rule.bind.FindAllStringSubmatchIndex(script.body, -1)
			for _, pattern := range rule.use {
				for _, match := range pattern.FindAllStringSubmatchIndex(script.body, -1) {
					name := traceSubmatch(script.body, match, 1)
					for i := len(bindings) - 1; i >= 0; i-- {
						binding := bindings[i]
						if binding[0] > match[0] || traceSubmatch(script.body, binding, 1) != name {
							continue
						}
						between := script.body[binding[1]:match[0]]
						reassigned := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\s*=`)
						if !reassigned.MatchString(between) {
							file := traceSubmatch(script.body, binding, 2)
							if file == "" {
								file = traceSubmatch(script.body, binding, 3)
							}
							add(file, traceScriptEvidence(script.body, binding[0], binding[1])+"\n"+
								traceScriptEvidence(script.body, match[0], match[1]))
						}
						break
					}
				}
			}
		}
	}
	return writes
}

func traceSubmatch(s string, positions []int, group int) string {
	at := 2 * group
	if positions[at] < 0 {
		return ""
	}
	return s[positions[at]:positions[at+1]]
}

func traceScriptEvidence(script string, start, end int) string {
	before := strings.LastIndexByte(script[:start], '\n') + 1
	after := end
	if next := strings.IndexByte(script[end:], '\n'); next >= 0 {
		after += next
	} else {
		after = len(script)
	}
	return strings.TrimSpace(script[before:after])
}

func addTraceScriptWrites(command string, writes []TraceWrite) []TraceWrite {
	var evidence []TraceWrite
	documents := traceHereDocuments(command)
	for _, script := range traceInlineScripts(command, documents) {
		evidence = append(evidence, traceScriptWrites(script)...)
	}
	if match := tracePerlEdit.FindStringSubmatch(command); match != nil {
		evidence = append(evidence, TraceWrite{Path: match[1], Certainty: "script", Cause: "shell", Content: match[0]})
	}
	if tracePatchStart.MatchString(command) {
		source, _, _ := strings.Cut(command, "\n")
		if !traceGitInspection(source) {
			cause := "shell"
			if strings.Contains(source, "git apply") {
				cause = "git"
			}
			patchText := command
			if at := strings.Index(command, "\n*** Begin Patch"); at >= 0 {
				patchText = command[at+1:]
			}
			for _, patch := range codexPatch(patchText) {
				patch.Certainty, patch.Cause = "script", cause
				evidence = append(evidence, patch)
			}
			for _, pattern := range []*regexp.Regexp{traceDiffFile, traceRemovedFile} {
				for _, match := range pattern.FindAllStringSubmatch(command, -1) {
					if match[1] != "/dev/null" {
						evidence = append(evidence, TraceWrite{Path: match[1], Certainty: "script", Cause: cause, Content: match[0]})
					}
				}
			}
			if len(evidence) == 0 && !strings.Contains(source, "git apply") {
				writes = append(writes, TraceWrite{Certainty: "possible", Operation: "apply patch", Content: command})
			}
		}
	}
	for _, item := range evidence {
		found := false
		for i := range writes {
			if writes[i].Path == item.Path {
				found = true
				if writes[i].Certainty == "possible" {
					writes[i] = item
				}
				break
			}
		}
		if !found {
			writes = append(writes, item)
		}
	}
	return writes
}

func traceUnresolvedPath(file string) bool {
	return strings.ContainsAny(file, "$*`?~") || strings.Contains(file, "[") && strings.Contains(file, "]") ||
		strings.Contains(file, "{") && strings.Contains(file, "}")
}

func traceAbsolutePath(cwd, file string) string {
	volume, rest := tracePathVolume(file)
	if path.IsAbs(rest) {
		return volume + path.Clean(rest)
	}
	volume, dir := tracePathVolume(cwd)
	if !path.IsAbs(dir) {
		return path.Clean(file)
	}
	if volume != "" {
		file = strings.ReplaceAll(file, `\`, "/")
	}
	return volume + path.Join(dir, file)
}

func (b *traceBuilder) classifyTraceWrite(event *traceEntry, write *TraceWrite) {
	if write.Cause == "" {
		switch {
		case (write.Certainty == "recorded" || write.Operation == "git apply") && traceGitMutation(event.Call.Command) != "":
			write.Cause = "git"
		case event.Call.Command != "":
			write.Cause = "shell"
		default:
			write.Cause = "edit"
		}
	}
	file := traceAbsolutePath(event.cwd, write.Path)
	relative := traceRelativePath(b.Header.Cwd, file)
	switch {
	case write.Path == "" || traceUnresolvedPath(write.Path):
		write.Scope, write.Path = "unresolved", ""
	case relative != file || b.Header.Cwd == "" && !strings.HasPrefix(file, "/") && file != ".." && !strings.HasPrefix(file, "../"):
		write.Scope = "project"
	case traceScratchPath(file):
		write.Scope = "scratch"
	default:
		write.Scope = "outside"
	}
}

func traceScratchPath(file string) bool {
	_, file = tracePathVolume(strings.ToLower(file))
	for _, dir := range []string{"/tmp/", "/var/tmp/", "/private/tmp/", "/private/var/folders/", "/var/folders/", "/dev/shm/"} {
		if strings.HasPrefix(file, dir) {
			return true
		}
	}
	return strings.Contains(file, "/appdata/local/temp/") || strings.HasPrefix(file, "/windows/temp/")
}

type TraceCommit struct {
	Hash         string   `json:"hash"`
	Subject      string   `json:"subject"`
	Files        []string `json:"files,omitempty"`
	FilesChanged *int64   `json:"files_changed,omitempty"`
	LinesAdded   *int64   `json:"lines_added,omitempty"`
	LinesRemoved *int64   `json:"lines_removed,omitempty"`
	CallEvent    string   `json:"call_event"`
}

var (
	traceGitCommand = regexp.MustCompile(`(?:^|[;|&\n])\s*git\s+(?:-[cC]\s+(?:"[^"]+"|'[^']+'|[^\s]+)\s+)*(status|diff|add|commit|merge|checkout|switch|stash|reset|pull|apply|restore)\b([^;&|\n]*)`)
	traceGitStatus  = regexp.MustCompile(`^([ MADRCUT?!]{2}) (.+)$`)
	traceGitStat    = regexp.MustCompile(`^\s*(.+?)\s+\|\s+(?:[0-9]+\b|Bin\b)`)
	traceGitSummary = regexp.MustCompile(`^\s*([0-9]+) files? changed(?:, ([0-9]+) insertions?\(\+\))?(?:, ([0-9]+) deletions?\(-\))?`)
	traceGitCommit  = regexp.MustCompile(`^\[[^\]\n]+ ([0-9a-f]{4,16})\] (.+)$`)
	traceGitAdd     = regexp.MustCompile("^add '(.+)'$")
	traceGitMode    = regexp.MustCompile(`^\s*(?:(?:create|delete) mode [0-7]+|mode change [0-7]+ => [0-7]+|(?:rename|copy)) (.+)$`)
)

func traceGitCommands(command string) [][]string {
	if !strings.Contains(command, "git ") {
		return nil
	}
	documents := traceHereDocuments(command)
	var matches [][]string
	for _, loc := range traceGitCommand.FindAllStringSubmatchIndex(traceWithoutHereDocuments(command, documents), -1) {
		matches = append(matches, []string{command[loc[0]:loc[1]], command[loc[2]:loc[3]], command[loc[4]:loc[5]]})
	}
	return matches
}

func traceGitInspection(args string) bool {
	for _, flag := range strings.Fields(args) {
		switch flag {
		case "--check", "--stat", "--numstat", "--summary":
			return true
		}
	}
	return false
}

func traceGitMutation(command string) string {
	for _, match := range traceGitCommands(command) {
		switch match[1] {
		case "apply":
			if !traceGitInspection(match[2]) {
				return "git apply"
			}
		case "merge", "checkout", "switch", "stash", "reset", "pull", "restore":
			return "git " + match[1]
		}
	}
	return ""
}

func traceGitPaths(file string) []string {
	file = strings.TrimSpace(file)
	if strings.Contains(file, " => ") {
		if before, rest, ok := strings.Cut(file, "{"); ok {
			middle, after, closed := strings.Cut(rest, "}")
			if from, to, rename := strings.Cut(middle, " => "); closed && rename {
				return []string{before + from + after, before + to + after}
			}
		}
		from, to, _ := strings.Cut(file, " => ")
		return append(traceGitPaths(from), traceGitPaths(to)...)
	}
	if decoded, err := strconv.Unquote(file); err == nil {
		file = decoded
	}
	if file == "" || strings.HasPrefix(file, "...") || strings.HasSuffix(file, "/") || traceUnresolvedPath(file) {
		return nil
	}
	return []string{file}
}

type traceGitObservation struct {
	paths, staged []string
	commits       []*TraceCommit
}

func traceGitFacts(call *TraceCall) (facts traceGitObservation) {
	matches := traceGitCommands(call.Command)
	if len(matches) == 0 {
		return facts
	}
	status, stat, canCommit, gitAdd, stagedStat := false, false, false, false, false
	seen := map[string]bool{}
	add := func(file string) {
		for _, name := range traceGitPaths(file) {
			if !seen[name] {
				seen[name] = true
				facts.paths = append(facts.paths, name)
			}
		}
	}
	for _, match := range matches {
		switch match[1] {
		case "status":
			status = status || strings.Contains(match[2], "--short") || strings.Contains(match[2], "--porcelain") ||
				strings.Contains(" "+match[2]+" ", " -s ")
		case "diff":
			stat = stat || strings.Contains(match[2], "--stat")
			stagedStat = stagedStat || strings.Contains(match[2], "--stat") &&
				(strings.Contains(match[2], "--cached") || strings.Contains(match[2], "--staged"))
		case "commit", "merge", "pull":
			canCommit, stat = true, true
		case "checkout", "switch", "stash", "reset", "apply", "restore":
			status, stat = true, true
		case "add":
			gitAdd = true
			if call.Status != "ok" {
				continue
			}
			// Bare directories and globs are insufficient evidence of a file.
			if strings.ContainsAny(match[2], "\\") || strings.Contains(match[2], "--dry-run") {
				continue
			}
			for _, token := range shellWords.FindAllString(match[2], -1) {
				file := strings.Trim(token, "\"'")
				if !strings.HasPrefix(file, "-") && strings.Contains(path.Base(file), ".") && file != "." && file != ".." {
					add(file)
					facts.staged = append(facts.staged, traceGitPaths(file)...)
				}
			}
		}
	}
	if call.Output == nil {
		return facts
	}
	var commit *TraceCommit
	commitSeen := map[string]bool{}
	addCommitPath := func(file string) {
		for _, name := range traceGitPaths(file) {
			if !commitSeen[name] {
				commit.Files = append(commit.Files, name)
				commitSeen[name] = true
			}
		}
	}
	for _, line := range strings.Split(*call.Output, "\n") {
		if canCommit {
			if m := traceGitCommit.FindStringSubmatch(line); m != nil {
				commit = &TraceCommit{Hash: m[1], Subject: m[2]}
				commitSeen = map[string]bool{}
				facts.commits = append(facts.commits, commit)
			}
			if commit != nil {
				if m := traceGitSummary.FindStringSubmatch(line); m != nil {
					files, _ := strconv.ParseInt(m[1], 10, 64)
					added, _ := strconv.ParseInt(m[2], 10, 64)
					removed, _ := strconv.ParseInt(m[3], 10, 64)
					commit.FilesChanged, commit.LinesAdded, commit.LinesRemoved = &files, &added, &removed
				}
				if m := traceGitMode.FindStringSubmatch(line); m != nil {
					add(m[1])
					addCommitPath(m[1])
				}
			}
		}
		if stat {
			if m := traceGitStat.FindStringSubmatch(line); m != nil {
				add(m[1])
				if stagedStat {
					facts.staged = append(facts.staged, traceGitPaths(m[1])...)
				}
				if commit != nil {
					addCommitPath(m[1])
				}
			}
		}
		if status {
			if m := traceGitStatus.FindStringSubmatch(line); m != nil && m[1] != "  " && m[1] != "!!" {
				add(m[2])
				if m[1][0] != ' ' && m[1][0] != '?' {
					facts.staged = append(facts.staged, traceGitPaths(m[2])...)
				}
			}
		}
		if gitAdd {
			if m := traceGitAdd.FindStringSubmatch(line); m != nil {
				add(m[1])
				facts.staged = append(facts.staged, traceGitPaths(m[1])...)
			}
		}
	}
	return facts
}

func (b *traceBuilder) attachGitEvidence() {
	writes := map[string][]*traceEntry{}
	commits := map[string]bool{}
	stagedByCwd := map[string]map[string]bool{}
	byCall := map[*traceEntry]map[string]*traceEntry{}
	for _, e := range b.entries {
		if e.Write == nil || e.Write.Path == "" {
			continue
		}
		if byCall[e.sourceCall] == nil {
			byCall[e.sourceCall] = map[string]*traceEntry{}
		}
		byCall[e.sourceCall][traceAbsolutePath(e.cwd, e.Write.Path)] = e
	}
	for _, e := range traceSortedEntries(b.entries) {
		if e.Write != nil && e.Write.Path != "" {
			key := traceAbsolutePath(e.cwd, e.Write.Path)
			writes[key] = append(writes[key], e)
			continue
		}
		if e.Call == nil || e.Call.Command == "" {
			continue
		}
		facts := traceGitFacts(e.Call)
		if len(facts.paths)+len(facts.commits)+len(facts.staged) == 0 {
			continue
		}
		when := e.Call.EndedAt
		if when == nil {
			when = e.Call.ResultAt
		}
		anchor := e.anchor
		if when != nil {
			anchor = *when
		}
		order := max(e.order, e.resultOrder)
		evidence := map[string]*traceEntry{}
		staged := stagedByCwd[e.cwd]
		if staged == nil {
			staged = map[string]bool{}
			stagedByCwd[e.cwd] = staged
		}
		for _, file := range facts.staged {
			staged[file] = true
		}
		for _, commit := range facts.commits {
			if commits[commit.Hash] {
				continue
			}
			// Use prior staged names only when their complete count matches
			// the commit's own total and they include every directly named file.
			if commit.FilesChanged != nil && int64(len(staged)) == *commit.FilesChanged {
				allNamed := true
				for _, file := range commit.Files {
					allNamed = allNamed && staged[file]
				}
				if allNamed {
					commit.Files = sortedTracePaths(staged)
				}
			}
			source := e.Source
			source.Part += "/commit:" + commit.Hash
			commitEvent := b.emit(traceEntry{TraceEvent: TraceEvent{
				Kind: "commit", Source: source, Timestamp: when, Agent: e.Agent, RecordType: e.RecordType, Commit: commit,
			}, order: order, anchor: anchor, sourceCall: e})
			commits[commit.Hash] = true
			clear(staged)
			for _, file := range commit.Files {
				evidence[file] = commitEvent
				if !slices.Contains(facts.paths, file) {
					facts.paths = append(facts.paths, file)
				}
			}
		}
		mutation := traceGitMutation(e.Call.Command)
		for _, file := range facts.paths {
			seen := e
			if event := evidence[file]; event != nil {
				seen = event
			}
			key := traceAbsolutePath(e.cwd, file)
			history := writes[key]
			if mutation == "" && len(history) != 0 {
				write := history[len(history)-1]
				write.gitEvidence = append(write.gitEvidence, seen)
				continue
			}
			if existing := byCall[e][key]; existing != nil {
				existing.gitEvidence = append(existing.gitEvidence, seen)
				continue
			}
			write := &TraceWrite{Path: file, CallID: e.Call.ID, Tool: e.Call.Name, Certainty: "possible", Cause: "git", Operation: mutation}
			b.classifyTraceWrite(e, write)
			source := e.Source
			source.Part += "/git:" + traceFingerprint([]byte(file))
			item := b.emit(traceEntry{TraceEvent: TraceEvent{
				Kind: "write", Source: source, Timestamp: when, Agent: e.Agent, RecordType: e.RecordType, Write: write,
			}, order: order, anchor: anchor, sourceCall: e, cwd: e.cwd, gitEvidence: []*traceEntry{seen}})
			writes[key] = append(history, item)
		}
	}
}

func groupTraceGitWrites(entries []*traceEntry) {
	groups := map[*traceEntry][]*traceEntry{}
	for _, e := range entries {
		if e.Write != nil && e.Write.Cause == "git" && e.sourceCall != nil && traceGitMutation(e.sourceCall.Call.Command) != "" {
			groups[e.sourceCall] = append(groups[e.sourceCall], e)
		}
	}
	for call, writes := range groups {
		if len(writes) < 2 {
			continue
		}
		for _, item := range writes {
			item.Group = writes[0].ID
		}
		for _, item := range writes {
			item.Write.Operation = traceGitMutation(call.Call.Command)
		}
		writes[0].Summary = fmt.Sprintf("%d files changed by %s", len(writes), writes[0].Write.Operation)
	}
}

func sortedTracePaths(names map[string]bool) []string {
	files := make([]string, 0, len(names))
	for file := range names {
		files = append(files, file)
	}
	sort.Strings(files)
	return files
}
