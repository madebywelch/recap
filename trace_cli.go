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
	tool := flags.String("tool", "", "source with --latest: claude, codex or gemini (default all three)")
	format := flags.String("format", "html", "output format: html, text, json or csv")
	out := flags.String("out", "", "HTML output path (default <session>.trace.html)")
	prices := flags.String("prices", "", "trace price list file (overrides RECAP_PRICES)")
	notes := flags.String("notes", "", "session notes file (overrides RECAP_NOTES_DIR)")
	serve := flags.Bool("serve", false, "serve the HTML trace on 127.0.0.1 with a notes API")
	port := flags.Int("port", 0, "listen port with --serve (default a free port)")
	noRedact := flags.Bool("no-redact", false, "retain transcript secrets")
	usageRows := flags.Bool("usage-rows", false, "include standalone token usage rows in text output")
	verbose := flags.Bool("verbose", false, "include event times and full event bodies in text output")
	zone := flags.String("tz", "America/New_York", "time zone: IANA name, utc or local (overrides RECAP_TZ)")
	clock := flags.String("clock", "12", "clock format: 12 or 24 (overrides RECAP_CLOCK)")
	noImages := flags.Bool("no-images", false, "leave pictures the agent looked at out of the HTML page")
	imageData := flags.Bool("image-data", false, "include each picture's bytes as a data URI in JSON output")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: recap trace <file> [options]\n       recap trace --latest [--tool claude|codex|gemini] [options]\n\nOptions:")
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
	if *imageData && *format != "json" {
		return fmt.Errorf("--image-data requires --format json")
	}
	if *noImages && *format != "html" {
		return fmt.Errorf("--no-images requires HTML output")
	}
	if *out != "" && *format != "html" {
		return fmt.Errorf("--out requires --format html")
	}
	if *format != "html" && *format != "json" && *format != "text" && *format != "csv" {
		return fmt.Errorf("unknown trace format %q (expected html, text, json or csv)", *format)
	}

	chosen := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { chosen[f.Name] = true })
	if *serve && (*format != "html" || chosen["out"]) {
		return fmt.Errorf("--serve requires HTML output and cannot be combined with --out")
	}
	if chosen["port"] && !*serve {
		return fmt.Errorf("--port requires --serve")
	}
	if *port < 0 || *port > 65535 {
		return fmt.Errorf("--port must be between 0 and 65535")
	}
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

	if !chosen["prices"] {
		*prices = os.Getenv("RECAP_PRICES")
	}
	f, trace, err := openTraceSessionWithPrices(paths, *latest, *tool, *noRedact, *prices)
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
	if *noImages {
		trace.WithoutImages()
	}
	if *imageData {
		trace.WithImageData()
	}
	if *serve {
		return serveTrace(stdout, *port, display, trace, store)
	}
	trace.Notes = trace.ResolveNotes(doc.Notes)
	switch *format {
	case "csv":
		return engine.WriteTraceCSV(stdout, trace)
	case "json":
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(trace)
	case "text":
		return display.WriteTextWithUsageRows(stdout, trace, *verbose, traceWriterColor(stdout), *usageRows)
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
	return openTraceSessionWithPrices(paths, latest, tool, noRedact, "")
}

func openTraceSessionWithPrices(paths []string, latest bool, tool string, noRedact bool, prices string) (*os.File, engine.Trace, error) {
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
	trace, err := engine.ParseTraceWithPrices(f, noRedact, prices)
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
