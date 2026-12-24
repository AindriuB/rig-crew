//go:build !unix

package main

// childSignals has nothing to do where the signal tests do not run.
func childSignals(string, string) {}
