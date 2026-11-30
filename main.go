package main

import (
	"fmt"
	"os"
	"strings"
)

const usage = `Usage:
  recap trace <session> [options]
  recap note <command> <session> [options]

Examples:
  recap trace --latest
  recap note list session.jsonl
`

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		fmt.Print(usage)
		return
	}
	switch args[0] {
	case "help", "-h", "--h", "-help", "--help":
		fmt.Print(usage)
	case "note":
		if err := runNote(args[1:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintf(os.Stderr, "recap: %v\n", err)
			os.Exit(noteExitCode(err))
		}
	case "trace":
		if err := runTrace(args[1:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintf(os.Stderr, "recap: %v\n", err)
			os.Exit(1)
		}
	default:
		if removedBriefFlag(args[0]) {
			fmt.Fprintln(os.Stderr, "The daily brief was removed. Use recap trace.")
		} else {
			fmt.Fprintf(os.Stderr, "recap: unknown argument %q (see recap --help)\n", args[0])
		}
		os.Exit(2)
	}
}

func removedBriefFlag(arg string) bool {
	if !strings.HasPrefix(arg, "-") {
		return false
	}
	name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
	switch name {
	case "days", "since", "tool", "inference", "sources", "raw", "min-score", "top", "archive-dir", "no-archive", "timeout":
		return true
	}
	return false
}
