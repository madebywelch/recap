//go:build !linux && !darwin && !windows

package main

import "os"

func traceIsTerminal(file *os.File) bool {
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
