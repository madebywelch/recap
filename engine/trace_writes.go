package engine

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
)

func traceLines(s string) int64 {
	if s == "" {
		return 0
	}
	n := int64(strings.Count(s, "\n"))
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

type claudeEdit struct {
	Old string `json:"old_string"`
	New string `json:"new_string"`
	All bool   `json:"replace_all"`
}

func claudeWrites(name string, input json.RawMessage) []TraceWrite {
	var in struct {
		Path     string  `json:"file_path"`
		Notebook string  `json:"notebook_path"`
		Content  *string `json:"content"`
		claudeEdit
		Edits   []claudeEdit `json:"edits"`
		Cell    string       `json:"cell_id"`
		Mode    string       `json:"edit_mode"`
		Source  *string      `json:"new_source"`
		Command string       `json:"command"`
	}
	if json.Unmarshal(input, &in) != nil {
		return nil
	}
	w := TraceWrite{Path: in.Path, Certainty: "recorded"}
	switch name {
	case "Write":
		w.Operation = "write"
		if in.Content != nil {
			w.Content, w.LinesAdded = *in.Content, traceNumber(traceLines(*in.Content))
		}
	case "Edit", "MultiEdit":
		w.Operation = "edit"
		edits := in.Edits
		if name == "Edit" {
			edits = []claudeEdit{in.claudeEdit}
		}
		var diff strings.Builder
		var added, removed int64
		var all bool
		for _, edit := range edits {
			diff.WriteString("@@\n")
			if edit.All {
				all = true
				diff.WriteString("Replace all matches with this change\n")
			}
			old, new := claudeChangedLines(edit.Old, edit.New)
			for _, line := range old {
				diff.WriteString("-" + line + "\n")
			}
			for _, line := range new {
				diff.WriteString("+" + line + "\n")
			}
			if len(old) == 0 && len(new) == 0 && edit.Old != edit.New {
				diff.WriteString("Trailing newline changed\n")
			}
			added += int64(len(new))
			removed += int64(len(old))
		}
		w.Diff = diff.String()
		if len(edits) != 0 && !all {
			w.LinesAdded, w.LinesRemoved = traceNumber(added), traceNumber(removed)
		}
	case "NotebookEdit":
		w.Path, w.Operation = in.Notebook, in.Mode
		if w.Operation == "" {
			w.Operation = "replace"
		}
		if in.Cell != "" {
			w.Diff = "Cell " + in.Cell
		}
		if w.Operation != "delete" && in.Source != nil {
			w.Content, w.LinesAdded = *in.Source, traceNumber(traceLines(*in.Source))
			if w.Operation == "insert" {
				w.LinesRemoved = traceNumber(0)
			}
		}
	case "Bash":
		return shellWrites(in.Command)
	default:
		return nil
	}
	if w.Path == "" {
		return nil
	}
	return []TraceWrite{w}
}

// Edit arguments can include unchanged lines for matching. Trim shared context
// at both ends when the tool result does not supply its actual patch.
func claudeChangedLines(original, updated string) ([]string, []string) {
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	}
	old, new := split(original), split(updated)
	for len(old) != 0 && len(new) != 0 && old[0] == new[0] {
		old, new = old[1:], new[1:]
	}
	for len(old) != 0 && len(new) != 0 && old[len(old)-1] == new[len(new)-1] {
		old, new = old[:len(old)-1], new[:len(new)-1]
	}
	return old, new
}

func prefixedTraceLines(prefix, s string) string {
	if s == "" {
		return ""
	}
	return prefix + strings.ReplaceAll(strings.TrimSuffix(s, "\n"), "\n", "\n"+prefix) + "\n"
}

func codexPatch(patch string) []TraceWrite {
	if !strings.HasPrefix(strings.TrimSpace(patch), "*** Begin Patch") {
		var wrapper struct {
			Patch string `json:"patch"`
		}
		if json.Unmarshal([]byte(patch), &wrapper) != nil || wrapper.Patch == "" {
			return nil
		}
		patch = wrapper.Patch
	}
	var writes []TraceWrite
	var w TraceWrite
	var diff, content strings.Builder
	var added, removed int64
	finish := func() {
		if w.Path == "" {
			return
		}
		w.Diff, w.Content = diff.String(), content.String()
		if w.Operation != "delete" || removed > 0 {
			w.LinesAdded, w.LinesRemoved = traceNumber(added), traceNumber(removed)
		} else {
			w.LinesAdded = traceNumber(0)
		}
		writes = append(writes, w)
		w = TraceWrite{}
		diff.Reset()
		content.Reset()
		added, removed = 0, 0
	}
	for _, line := range strings.Split(strings.TrimSpace(patch), "\n") {
		switch {
		case strings.HasPrefix(line, "*** Add File: "):
			finish()
			w = TraceWrite{Path: strings.TrimPrefix(line, "*** Add File: "), Certainty: "recorded", Operation: "add"}
		case strings.HasPrefix(line, "*** Update File: "):
			finish()
			w = TraceWrite{Path: strings.TrimPrefix(line, "*** Update File: "), Certainty: "recorded", Operation: "edit"}
		case strings.HasPrefix(line, "*** Delete File: "):
			finish()
			w = TraceWrite{Path: strings.TrimPrefix(line, "*** Delete File: "), Certainty: "recorded", Operation: "delete"}
		case strings.HasPrefix(line, "*** Move to: "):
			w.FromPath, w.Path, w.Operation = w.Path, strings.TrimPrefix(line, "*** Move to: "), "move"
		case line == "*** End Patch":
			finish()
			return writes
		}
		if w.Path == "" {
			continue
		}
		diff.WriteString(line + "\n")
		switch {
		case strings.HasPrefix(line, "+"):
			added++
			if w.Operation == "add" {
				content.WriteString(line[1:] + "\n")
			}
		case strings.HasPrefix(line, "-"):
			removed++
		}
	}
	finish()
	return writes
}

func codexShellTool(name string) bool {
	switch name {
	case "exec_command", "shell_command", "shell", "container.exec", "functions.exec_command":
		return true
	}
	return false
}

func traceCommand(raw json.RawMessage) string {
	if s, ok := traceString(raw); ok {
		if json.Valid([]byte(s)) {
			return traceCommand(json.RawMessage(s))
		}
		return s
	}
	var words []string
	if json.Unmarshal(raw, &words) == nil {
		if len(words) >= 3 {
			switch path.Base(words[0]) {
			case "sh", "bash", "zsh", "dash", "fish":
				if strings.Contains(words[1], "c") && strings.HasPrefix(words[1], "-") {
					return words[2]
				}
			}
		}
		for i, word := range words {
			if strings.ContainsAny(word, " \t\n<>|&;") {
				words[i] = "'" + strings.ReplaceAll(word, "'", "'\"'\"'") + "'"
			}
		}
		return strings.Join(words, " ")
	}
	var args struct {
		Cmd     json.RawMessage `json:"cmd"`
		Command json.RawMessage `json:"command"`
	}
	if json.Unmarshal(raw, &args) != nil {
		return ""
	}
	if len(args.Cmd) > 0 {
		return traceCommand(args.Cmd)
	}
	if len(args.Command) > 0 {
		return traceCommand(args.Command)
	}
	return ""
}

// This lexer recognizes common literal shell words and operators. It does
// not evaluate expansions, scripts, substitutions, aliases or shell state.
var shellWords = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'[^']*'|&&|\|\||&>>?|&>|>>?|<<<?|[|;<>&\n]|(?:[^\s"'|;<>&\\]|\\.)+`)
var shellFD = regexp.MustCompile(`^\d+$`)

type traceHereDocument struct {
	opener, start, stop, end int
}

func traceHereDocuments(command string) []traceHereDocument {
	if !strings.Contains(command, "<<") {
		return nil
	}
	var documents []traceHereDocument
	for at := 0; at < len(command); {
		// Lex the shell up to the next heredoc header. Skip the raw bodies
		// before lexing more shell text, since their quotes may be unbalanced.
		source := command[at:]
		tokens := shellWords.FindAllStringIndex(source, -1)
		headerEnd := len(source)
		bodyEnd := -1
		for i, span := range tokens {
			if span[0] >= headerEnd || i+1 == len(tokens) {
				break
			}
			if source[span[0]:span[1]] != "<<" {
				continue
			}
			delimiter, end := "", tokens[i+1][0]
			for j := i + 1; j < len(tokens) && tokens[j][0] == end && !strings.ContainsAny(source[tokens[j][0]:tokens[j][1]], "|;<>&\n"); j++ {
				delimiter += source[tokens[j][0]:tokens[j][1]]
				end = tokens[j][1]
			}
			dash := strings.HasPrefix(delimiter, "-")
			delimiter = strings.NewReplacer("'", "", `"`, "", `\`, "").Replace(strings.TrimPrefix(delimiter, "-"))
			newline := strings.IndexByte(source[end:], '\n')
			if delimiter == "" || newline < 0 {
				continue
			}
			headerEnd = end + newline
			start := max(at+headerEnd+1, bodyEnd)
			doc := traceHereDocument{opener: at + span[0], start: start, stop: len(command), end: len(command)}
			for pos := start; pos < len(command); {
				line, _, _ := strings.Cut(command[pos:], "\n")
				next := min(pos+len(line)+1, len(command))
				if dash {
					line = strings.TrimLeft(line, "\t")
				}
				if line == delimiter {
					doc.stop, doc.end = pos, next
					break
				}
				pos = next
			}
			documents = append(documents, doc)
			bodyEnd = doc.end
		}
		if bodyEnd < 0 {
			break
		}
		at = bodyEnd
	}
	return documents
}

func traceWithoutHereDocuments(command string, documents []traceHereDocument) string {
	if len(documents) == 0 {
		return command
	}
	source := []byte(command)
	for _, doc := range documents {
		for i := doc.start; i < doc.end; i++ {
			if source[i] != '\n' {
				source[i] = ' '
			}
		}
	}
	return string(source)
}

func shellWrites(command string) []TraceWrite {
	var writes []TraceWrite
	seen := map[string]bool{}
	add := func(target, operation string) {
		target = strings.Trim(target, "'\"")
		if strings.HasSuffix(target, ")") && !strings.Contains(target, "(") {
			// The redirect closes a subshell or substitution: (cmd >file).
			target = strings.TrimRight(target, ")")
		}
		if strings.HasPrefix(target, "-") || target == "" || target == "/dev/null" {
			return
		}
		if seen[target] {
			return
		}
		seen[target] = true
		writes = append(writes, TraceWrite{Path: target, Certainty: "possible", Operation: operation, Content: command})
	}
	documents := traceHereDocuments(command)
	tokens := shellWords.FindAllStringIndex(traceWithoutHereDocuments(command, documents), -1)
	var segment []string
	flush := func() {
		if len(segment) == 0 {
			return
		}
		if segment[0] == "sudo" || segment[0] == "command" {
			segment = segment[1:]
		}
		if len(segment) == 0 {
			return
		}
		tool := path.Base(strings.Trim(segment[0], "'\""))
		args := segment[1:]
		var targets []string
		for _, arg := range args {
			if !strings.HasPrefix(arg, "-") {
				targets = append(targets, arg)
			}
		}
		switch tool {
		case "tee", "rm", "touch", "truncate":
			for _, target := range targets {
				add(target, tool)
			}
		case "mv", "cp", "install":
			if len(targets) >= 2 {
				add(targets[len(targets)-1], tool)
			}
			if tool == "mv" && len(targets) == 2 {
				add(targets[0], "move source")
			}
		case "sed":
			for _, arg := range args {
				if strings.HasPrefix(arg, "-i") || strings.HasPrefix(arg, "--in-place") {
					for i := 1; i < len(targets); i++ {
						add(targets[i], "sed in-place")
					}
					break
				}
			}
		case "git":
			if len(args) > 0 && args[0] == "apply" {
				for _, arg := range args[1:] {
					if arg == "--check" || arg == "--stat" || arg == "--numstat" || arg == "--summary" {
						return
					}
				}
				writes = append(writes, TraceWrite{Certainty: "possible", Operation: "git apply", Content: command})
			}
		}
	}
	// Heredoc bodies contain input text. Inspect their caller separately.
	for i := 0; i < len(tokens); i++ {
		span := tokens[i]
		word := command[span[0]:span[1]]
		switch word {
		case "|", "||", "&&", "&", ";", "\n":
			flush()
			segment = nil
		case ">", ">>", "&>", "&>>":
			if i+1 < len(tokens) {
				next := tokens[i+1]
				target := command[next[0]:next[1]]
				switch target {
				case "&":
					if i+2 < len(tokens) && next[1] == tokens[i+2][0] {
						fd := command[tokens[i+2][0]:tokens[i+2][1]]
						if shellFD.MatchString(fd) || fd == "-" {
							i += 2
						}
					}
				case ">", ">>", "<", "|", "||", "&&", ";", "\n":
				default:
					add(target, "redirect")
					i++
				}
			}
		case "<", "<<", "<<<":
			if i+1 < len(tokens) {
				i++
			}
		default:
			if i+1 < len(tokens) && span[1] == tokens[i+1][0] && command[span[1]] == '>' && shellFD.MatchString(word) {
				continue
			}
			segment = append(segment, word)
		}
	}
	flush()
	return writes
}

type claudePatchHunk struct {
	OldStart int      `json:"oldStart"`
	OldLines int      `json:"oldLines"`
	NewStart int      `json:"newStart"`
	NewLines int      `json:"newLines"`
	Lines    []string `json:"lines"`
}

func claudeApplyPatch(w *TraceWrite, hunks []claudePatchHunk) {
	if len(hunks) == 0 {
		return
	}
	var added, removed int64
	var diff strings.Builder
	for _, hunk := range hunks {
		fmt.Fprintf(&diff, "@@ -%d,%d +%d,%d @@\n", hunk.OldStart, hunk.OldLines, hunk.NewStart, hunk.NewLines)
		diff.WriteString(strings.Join(hunk.Lines, "\n") + "\n")
		a, r := diffLineCounts(hunk.Lines)
		added, removed = added+a, removed+r
	}
	w.Diff, w.LinesAdded, w.LinesRemoved = diff.String(), traceNumber(added), traceNumber(removed)
}

type claudeBashEditDiff struct {
	ChangedFiles []string `json:"changedFiles"`
	Files        []struct {
		Path  string            `json:"filePath"`
		Hunks []claudePatchHunk `json:"hunks"`
	} `json:"files"`
	MoreFiles *int64 `json:"moreFiles"`
}

func claudeBashEdits(raw json.RawMessage) *claudeBashEditDiff {
	var result struct {
		EditDiff *claudeBashEditDiff `json:"bashEditDiff"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return nil
	}
	return result.EditDiff
}

func (diff *claudeBashEditDiff) writes() []TraceWrite {
	var writes []TraceWrite
	hunks := map[string][]claudePatchHunk{}
	var paths []string
	remember := func(path string) {
		if _, seen := hunks[path]; !seen && path != "" {
			paths = append(paths, path)
			hunks[path] = nil
		}
	}
	for _, file := range diff.Files {
		remember(file.Path)
		hunks[file.Path] = append(hunks[file.Path], file.Hunks...)
	}
	for _, path := range diff.ChangedFiles {
		remember(path)
	}
	for _, path := range paths {
		write := TraceWrite{Path: path, Certainty: "recorded"}
		claudeApplyPatch(&write, hunks[path])
		writes = append(writes, write)
	}
	return writes
}

func claudeWriteCounts(raw json.RawMessage) func(*TraceWrite) {
	var result struct {
		Type     string            `json:"type"`
		Original *string           `json:"originalFile"`
		Patch    []claudePatchHunk `json:"structuredPatch"`
	}
	if json.Unmarshal(raw, &result) != nil || (result.Original == nil && result.Type != "create" && len(result.Patch) == 0) {
		return nil
	}
	return func(w *TraceWrite) {
		switch {
		case w.Operation == "write" && result.Type == "create":
			w.LinesRemoved = traceNumber(0)
		case w.Operation == "write" && result.Original != nil:
			w.original = *result.Original
			w.LinesRemoved = traceNumber(traceLines(*result.Original))
		case w.Operation == "edit" && len(result.Patch) > 0:
			claudeApplyPatch(w, result.Patch)
		}
	}
}

type codexPatchChange struct {
	Type     string  `json:"type"`
	Content  *string `json:"content"`
	Diff     string  `json:"unified_diff"`
	MovePath string  `json:"move_path"`
}

func codexPatchChanges(changes map[string]codexPatchChange) []TraceWrite {
	paths := make([]string, 0, len(changes))
	for p := range changes {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var writes []TraceWrite
	for _, p := range paths {
		c := changes[p]
		w := TraceWrite{Path: p, Certainty: "recorded", Operation: c.Type, Diff: c.Diff}
		switch c.Type {
		case "add":
			w.LinesRemoved = traceNumber(0)
			if c.Content != nil {
				w.Content, w.LinesAdded = *c.Content, traceNumber(traceLines(*c.Content))
			}
		case "delete":
			w.LinesAdded = traceNumber(0)
			if c.Content != nil {
				w.Diff, w.LinesRemoved = prefixedTraceLines("-", *c.Content), traceNumber(traceLines(*c.Content))
			}
		case "update":
			w.Operation = "edit"
			if c.MovePath != "" {
				w.FromPath, w.Path, w.Operation = p, c.MovePath, "move"
			}
			body := c.Diff
			if _, hunks, ok := strings.Cut(body, "\n@@"); ok {
				body = "@@" + hunks
			}
			added, removed := diffLineCounts(strings.Split(body, "\n"))
			w.LinesAdded, w.LinesRemoved = traceNumber(added), traceNumber(removed)
		default:
			continue
		}
		writes = append(writes, w)
	}
	return writes
}

func diffLineCounts(lines []string) (added, removed int64) {
	for _, line := range lines {
		if strings.HasPrefix(line, "+") {
			added++
		}
		if strings.HasPrefix(line, "-") {
			removed++
		}
	}
	return
}
