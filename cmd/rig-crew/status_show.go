package main

import (
	"fmt"
	"path/filepath"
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
	case *install.WorkflowInUseError:
		return showInUse(e)
	}
	return showText(err.Error())
}

// defaultHarness is the harness a command takes when --harness is not given.
const defaultHarness = "claude"

// offCommand is the command that removes one activation. name is the project
// directory or the session name, and is not used for the global level.
func offCommand(level, name, harnessName string) string {
	command := "rig-crew use --off --" + level
	if level != install.LevelGlobal {
		command += " " + quoteArg(name)
	}
	if harnessName != "" && harnessName != defaultHarness {
		command += " --harness " + quoteArg(harnessName)
	}
	return command
}

// showInUse says who uses a workflow file and how to free each.
func showInUse(e *install.WorkflowInUseError) string {
	var b strings.Builder
	fmt.Fprintf(&b, "workflow %s is used by others, so it is not replaced and nothing is written: %s",
		showName(strings.TrimSuffix(filepath.Base(e.Path), ".json")), showText(e.Path))
	for _, u := range e.Users {
		b.WriteString("\n  ")
		switch u.Level {
		case install.LevelGlobal:
			fmt.Fprintf(&b, "active globally; to free it, run: %s", showCommand(offCommand(u.Level, "", u.Harness), "harness name", u.Harness))
		case install.LevelProject:
			fmt.Fprintf(&b, "active in project %s; to free it, run: %s",
				showText(u.Project), showCommand(offCommand(u.Level, u.Project, u.Harness), "project path or harness", u.Project))
		case install.LevelSession:
			name := strings.TrimPrefix(u.Owner, "session:")
			fmt.Fprintf(&b, "active in session %s; once that session has ended, run: %s",
				showName(name), showCommand(offCommand(u.Level, name, u.Harness), "session name or harness", name))
		case install.LevelUnknown:
			fmt.Fprintf(&b, "held by %s in %s, an activation this rig-crew does not know, so it has no command to free it",
				showName(u.Owner), showText(u.Root))
		default:
			fmt.Fprintf(&b, "role %s is installed in %s; remove it with rig-crew uninstall --role %s, with its --harness and --global or --project",
				showName(u.Owner), showText(u.Root), showCommand(quoteArg(u.Owner), "role name", u.Owner))
		}
	}
	return b.String()
}
