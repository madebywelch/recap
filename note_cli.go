package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/madebywelch/recap/engine"
)

const noteUsage = `Usage: recap note add <session> (--event ID | --at TIME | --range START-END) [--tag TAG]... [--author NAME] "text"
       recap note list <session> [--format text|json]
       recap note edit <session> <note-id> [--event ID | --at TIME | --range START-END] [--tag TAG]... [--clear-tags] [--author NAME] ["text"]
       recap note rm <session> <note-id>
       recap note import <session> <file>

Replace <session> with --latest [--tool claude|codex|gemini] to pick a local session.
Use --notes FILE to override where notes are stored. Mutations accept --revision N.
Times accept minutes:seconds, seconds with an s suffix, or integer milliseconds.
`

func runNote(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, noteUsage)
		return fmt.Errorf("%w: a note command is required", engine.ErrNoteInput)
	}
	action := args[0]
	switch action {
	case "-h", "--help", "help":
		_, err := fmt.Fprint(stdout, noteUsage)
		return err
	case "add", "list", "edit", "rm", "import":
	default:
		return fmt.Errorf("%w: unknown note command %q (see recap note --help)", engine.ErrNoteInput, action)
	}

	flags := flag.NewFlagSet("note "+action, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() { fmt.Fprint(stdout, noteUsage) }
	latest := flags.Bool("latest", false, "")
	tool := flags.String("tool", "", "")
	notes := flags.String("notes", "", "")
	var format string
	var revision uint64
	var event, moment, period, author string
	var tags []string
	var clearTags bool
	if action == "list" {
		flags.StringVar(&format, "format", "text", "")
	} else {
		flags.Uint64Var(&revision, "revision", 0, "")
	}
	if action == "add" || action == "edit" {
		flags.StringVar(&event, "event", "", "")
		flags.StringVar(&moment, "at", "", "")
		flags.StringVar(&period, "range", "", "")
		flags.StringVar(&author, "author", "", "")
		flags.Func("tag", "", func(tag string) error {
			tags = append(tags, tag)
			return nil
		})
	}
	if action == "edit" {
		flags.BoolVar(&clearTags, "clear-tags", false, "")
	}
	options, positional := traceArgs(flags, args[1:])
	if err := flags.Parse(options); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("%w: %v", engine.ErrNoteInput, err)
	}
	chosen := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { chosen[f.Name] = true })
	var paths []string
	if !*latest && len(positional) != 0 {
		paths, positional = positional[:1], positional[1:]
	}
	if !*latest && len(paths) == 0 {
		return fmt.Errorf("%w: provide a transcript path or --latest", engine.ErrNoteInput)
	}
	if chosen["tool"] && (!*latest || (*tool != "claude" && *tool != "codex" && *tool != "gemini")) {
		return fmt.Errorf("%w: use --tool claude, codex or gemini with --latest", engine.ErrNoteInput)
	}
	if action == "list" && format != "text" && format != "json" {
		return fmt.Errorf("%w: --format must be text or json", engine.ErrNoteInput)
	}

	var change engine.TraceNoteChanges
	var id string
	switch action {
	case "add":
		if len(positional) != 1 {
			return fmt.Errorf("%w: add requires one text argument", engine.ErrNoteInput)
		}
		change.Text = &positional[0]
	case "edit":
		if len(positional) < 1 || len(positional) > 2 {
			return fmt.Errorf("%w: edit requires a note ID and accepts one text argument", engine.ErrNoteInput)
		}
		id = positional[0]
		if len(positional) == 2 {
			change.Text = &positional[1]
		}
	case "rm":
		if len(positional) != 1 {
			return fmt.Errorf("%w: rm requires one note ID", engine.ErrNoteInput)
		}
		id = positional[0]
	case "import":
		if len(positional) != 1 {
			return fmt.Errorf("%w: import requires one notes file", engine.ErrNoteInput)
		}
	case "list":
		if len(positional) != 0 {
			return fmt.Errorf("%w: unexpected arguments after the session", engine.ErrNoteInput)
		}
	}

	anchorCount := 0
	for _, name := range []string{"event", "at", "range"} {
		if chosen[name] {
			anchorCount++
		}
	}
	if anchorCount > 1 || (action == "add" && anchorCount != 1) {
		return fmt.Errorf("%w: choose one of --event, --at or --range", engine.ErrNoteInput)
	}
	if anchorCount == 1 {
		target, err := noteTarget(chosen["event"], chosen["at"], event, moment, period)
		if err != nil {
			return err
		}
		change.Anchor = &target
	}
	if len(tags) != 0 && clearTags {
		return fmt.Errorf("%w: choose --tag or --clear-tags", engine.ErrNoteInput)
	}
	if len(tags) != 0 || clearTags {
		change.Tags = &tags
	}
	if chosen["author"] {
		change.Author = &author
	}

	var imported []byte
	if action == "import" {
		data, err := os.ReadFile(positional[0])
		if err != nil {
			return err
		}
		imported = data
	}
	f, trace, err := openTraceSession(paths, *latest, *tool, false)
	if err != nil {
		return err
	}
	defer f.Close()
	store, err := engine.NewTraceNotesStore(f.Name(), trace, *notes)
	if err != nil {
		return err
	}
	if action == "list" || !chosen["revision"] {
		doc, err := store.Read()
		if err != nil {
			return err
		}
		if action == "list" {
			if format == "json" {
				return writeNoteJSON(stdout, doc.Resolve(trace))
			}
			return engine.WriteTraceNotesText(stdout, trace.ResolveNotes(doc.Notes), traceWriterColor(stdout))
		}
		revision = doc.Revision
	}
	switch action {
	case "add":
		_, id, err = store.Add(revision, trace, change)
	case "edit":
		_, err = store.Edit(revision, trace, id, change)
	case "rm":
		_, err = store.Remove(revision, id)
	case "import":
		var added, skipped int
		if _, added, skipped, err = store.Import(revision, imported); err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "Imported %d %s. Skipped %d already saved.\n", added, noteNoun(added), skipped)
		return err
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, id)
	return err
}

func noteNoun(n int) string {
	if n == 1 {
		return "note"
	}
	return "notes"
}

func writeNoteJSON(w io.Writer, doc engine.ResolvedNotesDocument) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

func noteExitCode(err error) int {
	switch {
	case errors.Is(err, engine.ErrNoteInput):
		return 2
	case errors.Is(err, engine.ErrNoteNotFound):
		return 3
	case errors.Is(err, engine.ErrNoteRevision), errors.Is(err, engine.ErrNoteBusy):
		return 4
	default:
		return 1
	}
}

func noteTarget(byEvent, byMoment bool, event, moment, period string) (engine.TraceNoteTarget, error) {
	if byEvent {
		if event == "" {
			return engine.TraceNoteTarget{}, fmt.Errorf("%w: --event requires an export event ID", engine.ErrNoteInput)
		}
		return engine.TraceNoteTarget{Kind: "event", EventID: event}, nil
	}
	if byMoment {
		ms, err := parseNoteTime(moment)
		return engine.TraceNoteTarget{Kind: "moment", OffsetMS: &ms}, err
	}
	start, end, ok := strings.Cut(period, "-")
	if !ok {
		return engine.TraceNoteTarget{}, fmt.Errorf("%w: --range requires START-END", engine.ErrNoteInput)
	}
	a, err := parseNoteTime(start)
	if err != nil {
		return engine.TraceNoteTarget{}, err
	}
	b, err := parseNoteTime(end)
	if err != nil {
		return engine.TraceNoteTarget{}, err
	}
	return engine.TraceNoteTarget{Kind: "period", OffsetMS: &a, EndMS: &b}, nil
}

func parseNoteTime(value string) (int64, error) {
	invalid := fmt.Errorf("%w: invalid time %q (use minutes:seconds, seconds with s, or milliseconds)", engine.ErrNoteInput, value)
	minutes, seconds, clock := strings.Cut(value, ":")
	inSeconds := strings.HasSuffix(value, "s")
	if !clock && !inSeconds {
		ms, err := strconv.ParseUint(value, 10, 63)
		if err != nil {
			return 0, invalid
		}
		return int64(ms), nil
	}
	if !clock {
		seconds = strings.TrimSuffix(value, "s")
	}
	whole, fraction, decimal := strings.Cut(seconds, ".")
	s, err := strconv.ParseUint(whole, 10, 63)
	if err != nil || (clock && (s >= 60 || len(whole) != 2)) {
		return 0, invalid
	}
	var ms uint64
	if decimal {
		if fraction == "" || len(fraction) > 3 {
			return 0, invalid
		}
		ms, err = strconv.ParseUint(fraction+strings.Repeat("0", 3-len(fraction)), 10, 16)
		if err != nil {
			return 0, invalid
		}
	}
	if clock {
		m, err := strconv.ParseUint(minutes, 10, 63)
		if err != nil || m > (math.MaxInt64-s)/60 {
			return 0, invalid
		}
		s += m * 60
	}
	if s > (math.MaxInt64-ms)/1000 {
		return 0, invalid
	}
	return int64(s*1000 + ms), nil
}
