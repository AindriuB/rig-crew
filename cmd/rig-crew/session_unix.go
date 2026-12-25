//go:build unix

package main

import (
	"os"
	"syscall"
)

// waitSignals are caught, so that run outlives the child and clears up.
var waitSignals = []os.Signal{syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP}

// passedOn is false for the signals a terminal has already sent to the child.
func passedOn(s os.Signal) bool { return s == syscall.SIGTERM || s == syscall.SIGHUP }

func exitCode(p *os.ProcessState) int {
	if w, ok := p.Sys().(syscall.WaitStatus); ok && w.Signaled() {
		return 128 + int(w.Signal())
	}
	return p.ExitCode()
}
