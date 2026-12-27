package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	crew "github.com/AindriuB/rig-crew"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/claude"
	"github.com/AindriuB/rig-crew/internal/harness/codex"
	"github.com/AindriuB/rig-crew/internal/install"
)

// The commands of the guide's set-up are taken from its text and run, so that
// they cannot rot. A new command in that section has to be added here.

const (
	guideSection = "## Set up the pilot"
	guidePaths   = "/path/to/"

	guideInstall   = "install"
	guideUse       = "use"
	guideUninstall = "uninstall --role"
	guideRunForm   = "run"
	guideOff       = "use --off"
)

// guideRoles is the role each of the guide's two worktrees is for.
var guideRoles = map[string]string{"product": "product-owner", "tech": "tech-lead"}

type guideCommand struct {
	form string
	line string // as run, with the scratch folders in it
	dir  string // the worktree it names or is called from
}

func guideText(t *testing.T) string {
	t.Helper()
	return readFile(t, filepath.Join("..", "..", "docs", "examples", "team-handoff.md"))
}

// guideLines is the rig-crew lines of the sh blocks in the set-up section.
func guideLines(text string) ([]string, error) {
	// A Windows checkout may have CRLF line ends.
	_, section, ok := strings.Cut(strings.ReplaceAll(text, "\r\n", "\n"), "\n"+guideSection+"\n")
	if !ok {
		return nil, errors.New("no section " + guideSection)
	}
	section, _, _ = strings.Cut(section, "\n## ")
	var lines []string
	shell := false
	for _, line := range strings.Split(section, "\n") {
		switch {
		case strings.HasPrefix(line, "```"):
			shell = line == "```sh"
		case shell && strings.HasPrefix(line, "rig-crew "):
			lines = append(lines, line)
		}
	}
	return lines, nil
}

func guideForm(words []string) (string, bool) {
	switch {
	case len(words) < 2:
	case words[1] == "install" && !slices.Contains(words, "--role"):
		return guideInstall, true
	case words[1] == "use" && slices.Contains(words, "--off"):
		return guideOff, true
	case words[1] == "use":
		return guideUse, true
	case words[1] == "uninstall" && slices.Contains(words, "--role"):
		return guideUninstall, true
	case words[1] == "run":
		return guideRunForm, true
	}
	return "", false
}

// guideAfter is the word after flag, or "".
func guideAfter(words []string, flag string) string {
	if i := slices.Index(words, flag); i >= 0 && i+1 < len(words) {
		return words[i+1]
	}
	return ""
}

// guideCommands puts the scratch folders into the guide's lines, and --dry-run
// into run, so that nothing is ever started.
func guideCommands(text string, dirs map[string]string) ([]guideCommand, error) {
	lines, err := guideLines(text)
	if err != nil {
		return nil, err
	}
	var out []guideCommand
	roleDir, found := map[string]string{}, map[string]bool{}
	for _, line := range lines {
		for name, dir := range dirs {
			line = strings.ReplaceAll(line, guidePaths+name, quoteArg(dir))
		}
		if strings.Contains(line, guidePaths) {
			return nil, fmt.Errorf("a folder the test does not know: %s", line)
		}
		words := shellWords(line)
		form, ok := guideForm(words)
		if !ok {
			return nil, fmt.Errorf("unknown command: %s", line)
		}
		c := guideCommand{form: form, line: line, dir: guideAfter(words, "--project")}
		switch form {
		case guideUse:
			roleDir[words[2]] = c.dir
		case guideRunForm:
			c.dir = roleDir[guideAfter(words, "--profile")]
			if c.dir == "" || !strings.Contains(line, " -- ") {
				return nil, fmt.Errorf("run without a use line for its profile, or without --: %s", line)
			}
			c.line = strings.Replace(line, " -- ", " --dry-run -- ", 1)
		}
		found[form] = true
		out = append(out, c)
	}
	for _, form := range []string{guideInstall, guideUse, guideUninstall, guideRunForm, guideOff} {
		if !found[form] {
			return nil, errors.New("no command of the form " + form)
		}
	}
	return out, nil
}

// guideFollow runs the set-up of text where the worktrees named in old have the
// older install --role, and reports the first thing that is not as the guide says.
func guideFollow(t *testing.T, text string, old ...string) error {
	t.Helper()
	c := newClash(t)
	codexHome := filepath.Join(c.home, ".codex")
	// Nothing may come from the real home, and there is no codex to start.
	t.Setenv("USERPROFILE", c.home)
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("PATH", t.TempDir())

	dirs := map[string]string{}
	for name := range guideRoles {
		dirs[name] = realPath(t, t.TempDir())
		// As in a linked worktree; it also ends the search for the repository root.
		writeFile(t, filepath.Join(dirs[name], ".git"), "gitdir: elsewhere\n")
	}
	commands, err := guideCommands(text, dirs)
	if err != nil {
		return err
	}
	hasOld := map[string]bool{}
	for _, name := range old {
		c.old(t, guideRoles[name], "codex", "team-handoff", dirs[name])
		hasOld[dirs[name]] = true
	}

	runLine := func(cmd guideCommand, want int) (string, error) {
		var out, errb bytes.Buffer
		d := deps{HomeDir: func() (string, error) { return c.home, nil }, Content: crew.Content(),
			Registry: harness.NewRegistry(claude.New(), codex.New()), Rig: c.fake,
			Cwd: func() (string, error) { return cmd.dir, nil }, Stdin: strings.NewReader(""),
			Getenv: func(key string) string {
				if key == "CODEX_HOME" {
					return codexHome
				}
				return ""
			}}
		if code := run(context.Background(), shellWords(cmd.line)[1:], &out, &errb, d); code != want {
			return "", fmt.Errorf("%s: exit %d, want %d: %s%s", cmd.line, code, want, out.String(), errb.String())
		}
		return errb.String(), nil
	}
	written := func() map[string]string {
		return snapshot(t, c.home, dirs["product"], dirs["tech"])
	}

	if len(old) > 0 {
		for _, cmd := range commands {
			switch {
			case cmd.form == guideInstall:
				if _, err := runLine(cmd, 0); err != nil {
					return err
				}
			case cmd.form == guideUse && !hasOld[cmd.dir]:
				if _, err := runLine(cmd, 0); err != nil {
					return err
				}
			case cmd.form == guideUse:
				before := written()
				errs, err := runLine(cmd, 1)
				if err != nil {
					return err
				}
				if !reflect.DeepEqual(before, written()) {
					return fmt.Errorf("%s: refused, but something was written", cmd.line)
				}
				var want []string
				for _, u := range commands {
					if u.form == guideUninstall && u.dir == cmd.dir {
						want = append(want, u.line)
					}
				}
				if got := printed(errs); !slices.Equal(got, want) {
					return fmt.Errorf("%s: printed %q, the guide has %q", cmd.line, got, want)
				}
			}
		}
		for _, cmd := range commands {
			if cmd.form != guideUninstall {
				continue
			}
			// The line for a worktree without the older role switches off the
			// role that use made active there.
			if _, err := runLine(cmd, 0); err != nil {
				return err
			}
			left, err := filepath.Glob(filepath.Join(cmd.dir, ".agents", "skills", "*"))
			if err != nil || len(left) > 0 {
				return fmt.Errorf("%s: skill folders left: %q %v", cmd.line, left, err)
			}
		}
	}

	last := 0
	for i, cmd := range commands {
		if cmd.form == guideUse {
			last = i
		}
	}
	for i, cmd := range commands {
		if cmd.form == guideUninstall || cmd.form == guideInstall && len(old) > 0 {
			continue
		}
		if _, err := runLine(cmd, 0); err != nil {
			return err
		}
		if i == last {
			if err := guideActive(dirs); err != nil {
				return err
			}
		}
	}
	for _, base := range []string{c.home, dirs["product"], dirs["tech"]} {
		left, err := filepath.Glob(filepath.Join(base, ".agents", "skills", "*"))
		if err != nil || len(left) > 0 {
			return fmt.Errorf("skill folders left after use --off: %q %v", left, err)
		}
	}
	return nil
}

// guideActive checks what the two use commands leave.
func guideActive(dirs map[string]string) error {
	for name, dir := range dirs {
		for other, role := range guideRoles {
			_, err := os.Stat(filepath.Join(dir, ".agents", "skills", "rig-crew-"+role, "SKILL.md"))
			if (err == nil) != (name == other) {
				return fmt.Errorf("%s worktree: entry skill of %s: present is %t", name, role, err == nil)
			}
		}
		roles, err := install.ReadV1(filepath.Join(dir, ".agents"))
		if err != nil || len(roles) > 0 {
			return fmt.Errorf("%s worktree: record of an older role left: %v %v", name, roles, err)
		}
	}
	return nil
}

func TestGuide_SetUpCommandsRun(t *testing.T) {
	text := guideText(t)
	for name, old := range map[string][]string{
		"old role in both worktrees":    {"product", "tech"},
		"old role in the product one":   {"product"},
		"old role in the tech-lead one": {"tech"},
		"no old role":                   nil,
	} {
		t.Run(name, func(t *testing.T) {
			if err := guideFollow(t, text, old...); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGuide_ChangedTextFails(t *testing.T) {
	text := strings.ReplaceAll(guideText(t), "\r\n", "\n")
	lines, err := guideLines(text)
	if err != nil {
		t.Fatal(err)
	}
	type change struct{ name, text, says string }
	changes := []change{
		{"no section", strings.Replace(text, guideSection, "## Set up", 1), "no section"},
		{"an unknown command", strings.Replace(text, lines[0], lines[0]+"\nrig-crew status", 1), "unknown command"},
		{"an unknown folder", strings.Replace(text, guidePaths+"product", guidePaths+"other", 1), "does not know"},
	}
	seen := map[string]bool{}
	for _, form := range []string{guideInstall, guideUse, guideUninstall, guideRunForm, guideOff} {
		without := text
		for _, line := range lines {
			if got, _ := guideForm(shellWords(line)); got != form {
				continue
			}
			without = strings.Replace(without, line+"\n", "", 1)
			if !seen[form] {
				seen[form] = true
				// Only a run of the line can tell that the flag is wrong.
				bad := strings.Replace(line, "--harness", "--harnes", 1)
				changes = append(changes, change{"a misspelt flag of " + form, strings.Replace(text, line, bad, 1), "harnes"})
			}
		}
		says := "no command of the form " + form
		if form == guideUse {
			says = "without a use line" // run has no worktree to be called from
		}
		changes = append(changes, change{"no " + form, without, says})
	}
	for _, c := range changes {
		t.Run(c.name, func(t *testing.T) {
			if c.text == text {
				t.Fatal("the text was not changed")
			}
			err := guideFollow(t, c.text, "product", "tech")
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("got %v, want an error with %q", err, c.says)
			}
		})
	}
}
