package main

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A manifest can be a cloned repo's, so what is read from one is escaped before
// it reaches text output, where it could forge a line to copy.

var plainName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// showName quotes a pack, profile, harness or session name that is not plain.
func showName(s string) string {
	if plainName.MatchString(s) {
		return s
	}
	return strconv.Quote(s)
}

func showNames(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = showName(n)
	}
	return strings.Join(out, ", ")
}

// showText quotes a path, command or reason only if it holds an unprintable
// character, since these may hold spaces.
func showText(s string) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return !strconv.IsPrint(r) }) {
		return s
	}
	return strconv.Quote(s)
}
