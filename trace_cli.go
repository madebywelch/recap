package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/madebywelch/recap/engine"
)

func runTrace(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("trace", flag.ContinueOnError)
	flags.SetOutput(stderr)
	latest := flags.Bool("latest", false, "use the newest local transcript")
	tool := flags.String("tool", "", "source with --latest: claude or codex (default both)")
	format := flags.String("format", "html", "output format: html, text or json")
	out := flags.String("out", "", "HTML output path (default <session>.trace.html)")
	notes := flags.String("notes", "", "session notes file (overrides RECAP_NOTES_DIR)")
	noRedact := flags.Bool("no-redact", false, "retain transcript secrets")
	verbose := flags.Bool("verbose", false, "include event times and full event bodies in text output")
	zone := flags.String("tz", "America/New_York", "time zone: IANA name, utc or local (overrides RECAP_TZ)")
	clock := flags.String("clock", "12", "clock format: 12 or 24 (overrides RECAP_CLOCK)")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: recap trace <file> [options]\n       recap trace --latest [--tool claude|codex] [options]\n\nOptions:")
		flags.PrintDefaults()
	}
	options, paths := traceArgs(flags, args)
	if err := flags.Parse(options); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if len(paths) > 1 || *latest == (len(paths) == 1) {
		return fmt.Errorf("trace requires one transcript path or --latest (see recap trace --help)")
	}
	if *tool != "" && !*latest {
		return fmt.Errorf("--tool requires --latest")
	}
	if *out != "" && *format != "html" {
		return fmt.Errorf("--out requires --format html")
	}
	if *format != "html" && *format != "json" && *format != "text" {
		return fmt.Errorf("unknown trace format %q (expected html, text or json)", *format)
	}

	chosen := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { chosen[f.Name] = true })
	if value, ok := os.LookupEnv("RECAP_TZ"); ok && !chosen["tz"] {
		*zone = value
	}
	if value, ok := os.LookupEnv("RECAP_CLOCK"); ok && !chosen["clock"] {
		*clock = value
	}
	display, err := engine.NewTraceClock(*zone, *clock)
	if err != nil {
		return err
	}

	f, trace, err := openTraceSession(paths, *latest, *tool, *noRedact)
	if err != nil {
		return err
	}
	defer f.Close()
	store, err := engine.NewTraceNotesStore(f.Name(), trace, *notes)
	if err != nil {
		return err
	}
	doc, err := store.Read()
	if err != nil {
		return err
	}
	trace.Notes = trace.ResolveNotes(doc.Notes)
	switch *format {
	case "json":
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(trace)
	case "text":
		return display.WriteText(stdout, trace, *verbose, traceWriterColor(stdout))
	}
	if *out == "" {
		base := filepath.Base(f.Name())
		*out = strings.TrimSuffix(base, filepath.Ext(base)) + ".trace.html"
	}
	if err := writeTraceFile(*out, f, trace, display); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, *out)
	return err
}

func openTraceSession(paths []string, latest bool, tool string, noRedact bool) (*os.File, engine.Trace, error) {
	var path string
	if latest {
		var err error
		path, err = engine.LatestTracePath(tool)
		if err != nil {
			return nil, engine.Trace{}, err
		}
	} else {
		path = paths[0]
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, engine.Trace{}, err
	}
	trace, err := engine.ParseTrace(f, noRedact)
	if err != nil {
		f.Close()
		return nil, engine.Trace{}, err
	}
	return f, trace, nil
}

func traceTextColor(terminal bool) bool {
	_, noColor := os.LookupEnv("NO_COLOR")
	return terminal && !noColor
}

func traceWriterColor(w io.Writer) bool {
	file, terminal := w.(*os.File)
	return traceTextColor(terminal && traceIsTerminal(file))
}

// The standard flag parser stops at the first positional argument. Keep the
// transcript path separate so options work on either side of it.
func traceArgs(flags *flag.FlagSet, args []string) (options, paths []string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			paths = append(paths, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			paths = append(paths, arg)
			continue
		}
		options = append(options, arg)
		name, _, inline := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if opt := flags.Lookup(name); opt != nil && !inline {
			_, boolean := opt.Value.(interface{ IsBoolFlag() bool })
			if !boolean && i+1 < len(args) {
				i++
				options = append(options, args[i])
			}
		}
	}
	return options, paths
}

func writeTraceFile(path string, source *os.File, trace engine.Trace, clock engine.TraceClock) error {
	if dest, err := os.Stat(path); err == nil {
		input, err := source.Stat()
		if err != nil {
			return err
		}
		if os.SameFile(input, dest) {
			return fmt.Errorf("trace output would overwrite the input transcript")
		}
	}
	// CreateTemp limits access to the current user (a trace can contain
	// sensitive text even after redaction). Rename publishes a complete file.
	f, err := os.CreateTemp(filepath.Dir(path), ".recap-trace-*.html")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = clock.WriteHTML(f, trace)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
