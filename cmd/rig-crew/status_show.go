package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/AindriuB/rig-crew/internal/install"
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

// canShow reports that s holds nothing that would break or reorder a line. Odd
// but harmless characters, such as U+3000, pass.
func canShow(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' ||
			r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069'
	})
}

// showText quotes a path or reason only if it cannot be shown, since these may
// hold spaces.
func showText(s string) string {
	if canShow(s) {
		return s
	}
	return strconv.Quote(s)
}

// showCommand is a command for the user to copy. Escaping it would change what a
// shell reads, so one that cannot be shown is not printed: value, its culprit, is.
func showCommand(command, what, value string) string {
	if canShow(command) {
		return command
	}
	return fmt.Sprintf("(no command: the %s holds characters that cannot be shown safely: %s)", what, strconv.Quote(value))
}

// ownLines is an error whose line breaks rig-crew wrote, with the outside text
// in it already escaped.
type ownLines string

func (e ownLines) Error() string { return string(e) }

// errText escapes an error, which can carry text from a manifest or a path.
func errText(err error) string {
	switch e := err.(type) {
	case ownLines:
		return string(e)
	case *install.ConflictError:
		shown := &install.ConflictError{}
		for _, c := range e.Conflicts {
			shown.Conflicts = append(shown.Conflicts, install.Conflict{Path: showText(c.Path), Reason: showText(c.Reason)})
		}
		return shown.Error()
	}
	return showText(err.Error())
}
