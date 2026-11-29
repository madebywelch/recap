//go:build linux || darwin

package main

import (
	"os"
	"syscall"
	"unsafe"
)

func traceIsTerminal(file *os.File) bool {
	var term syscall.Termios
	_, _, err := syscall.Syscall(syscall.SYS_IOCTL, file.Fd(), terminalIoctl, uintptr(unsafe.Pointer(&term)))
	return err == 0
}
