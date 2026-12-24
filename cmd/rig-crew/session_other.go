//go:build !unix

package main

import "os"

// waitSignals is Ctrl-C alone, which the console sends to the child too.
var waitSignals = []os.Signal{os.Interrupt}

func passedOn(os.Signal) bool { return false }

func exitCode(p *os.ProcessState) int { return p.ExitCode() }
