package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// killOrder are the files of the copies in the order a removal takes them: the
// marks after all the others. A test cannot kill the command, so it removes the
// first of them by hand.
func killOrder(t *testing.T, base string, skills []string) []string {
	t.Helper()
	var files, marks []string
	for _, s := range skills {
		err := filepath.WalkDir(copied(base, s), func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil || d.IsDir():
			case d.Name() == ownMark:
				marks = append(marks, p)
			default:
				files = append(files, p)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return append(files, marks...)
}

// bareProfile is a profile whose pack has no skill.
func (c *codexRun) bareProfile(t *testing.T) {
	t.Helper()
	c.ok(t, "pack", "add", capPack(t, "bare", nil, nil))
	c.ok(t, "install", "bare", "--harness", "codex")
	c.ok(t, "profile", "new", "bare", "--packs", "bare")
}

func TestRemoval_RunAgainAfterAKill(t *testing.T) {
	keepsTheUsers(t)

	commands := map[string][]string{"off": {"use", "--off"}, "use": {"use", "bare"}}
	for _, level := range []string{"project", "global"} {
		for name, command := range commands {
			t.Run("codex "+level+" "+name, func(t *testing.T) {
				c := newCodexRun(t)
				c.bareProfile(t)
				dir, base, other := c.repo, c.repo, ""
				if level == "global" {
					dir, base, other = "", c.home, c.repo
				}
				args := append(append(slices.Clone(command), "--harness", "codex"), where(dir)...)
				// Another pack at the other level, so that a session starts.
				c.activate(t, "tech-lead", other)
				c.activate(t, "product-owner", dir)
				order := killOrder(t, base, ownerSkills)
				c.ok(t, args...)
				want := c.tree(t)

				for n := 1; n <= len(order); n++ {
					c.activate(t, "product-owner", dir)
					for _, f := range order[:n] {
						remove(t, f)
					}
					got := c.started(t, c.repo, "tech-lead")
					for _, s := range ownerSkills {
						if exists(copied(base, s, "SKILL.md")) && !listed(got, base, s) {
							t.Errorf("after %d removals: %s is on: %s", n, s, switchedOff(got))
						}
					}
					c.ok(t, args...)
					if after := c.tree(t); !reflect.DeepEqual(want, after) {
						t.Fatalf("after %d removals: got %v, want %v", n, after, want)
					}
				}
			})
		}

		for name, command := range map[string][]string{
			"off": {"use", "--off"}, "use": {"use", "bare"}, "use again": {"use", "product-owner"},
		} {
			t.Run("codex "+level+" empty folder "+name, func(t *testing.T) {
				c := newCodexRun(t)
				c.bareProfile(t)
				dir, base := c.repo, c.repo
				if level == "global" {
					dir, base = "", c.home
				}
				c.activate(t, "product-owner", dir)
				for _, f := range killOrder(t, base, ownerSkills) {
					remove(t, f)
				}
				// Folders in folders, with no file at any depth.
				if err := os.MkdirAll(copied(base, "discover", "a", "b"), 0o755); err != nil {
					t.Fatal(err)
				}
				c.ok(t, append(append(slices.Clone(command), "--harness", "codex"), where(dir)...)...)
				written := name == "use again"
				for _, s := range ownerSkills[1:] {
					if exists(copied(base, s)) != written {
						t.Errorf("%s: there %v, want %v", s, !written, written)
					}
				}
			})
		}

		for name, hold := range map[string]func(t *testing.T, c *codexRun, folder string){
			"a file": func(t *testing.T, c *codexRun, folder string) {
				writeFile(t, filepath.Join(folder, "deeper", "mine.md"), "mine")
			},
			"a link": func(t *testing.T, c *codexRun, folder string) {
				c.symlink(t, t.TempDir(), filepath.Join(folder, "mine"))
			},
			"nothing, being a link": func(t *testing.T, c *codexRun, folder string) {
				remove(t, folder)
				c.symlink(t, t.TempDir(), folder)
			},
			"a folder that cannot be read": func(t *testing.T, c *codexRun, folder string) {
				shut := filepath.Join(folder, "shut")
				if err := os.Mkdir(shut, 0o000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(shut, 0o755) })
				if _, err := os.ReadDir(shut); err == nil || runtime.GOOS == "windows" {
					t.Skip("no folder here is closed to its owner")
				}
			},
		} {
			t.Run("codex "+level+" folder holds "+name, func(t *testing.T) {
				c := newCodexRun(t)
				c.bareProfile(t)
				dir, base := c.repo, c.repo
				if level == "global" {
					dir, base = "", c.home
				}
				c.activate(t, "product-owner", dir)
				folder := copied(base, "discover")
				for _, f := range killOrder(t, base, []string{"discover"}) {
					remove(t, f)
				}
				hold(t, c, folder)
				for _, command := range commands {
					args := append(append(slices.Clone(command), "--harness", "codex"), where(dir)...)
					code, out, errs := c.run(args...)
					if code != 1 || !slices.Equal(listedPaths(errs), []string{folder}) || !strings.Contains(errs, "nothing is changed") {
						t.Fatalf("%v: code=%d out=%q err=%q", command, code, out, errs)
					}
				}
				if !exists(copied(base, "requirements", "SKILL.md")) {
					t.Fatal("removed")
				}
			})
		}
	}

	// Claude Code judges nothing by a mark: only the emptied folders are left.
	for name, command := range map[string][]string{"off": {"use", "--off"}, "use": {"use", "other"}} {
		t.Run("claude "+name, func(t *testing.T) {
			e := claudeEnv(t)
			args := append(slices.Clone(command), e.at(e.proj)...)
			e.use(t, "lead", e.proj)
			e.ok(t, args...)
			want := snapshot(t, e.proj)
			e.use(t, "lead", e.proj)
			removed := 0
			for p, data := range snapshot(t, e.ruleAt(e.proj)) {
				if data != "<dir>" {
					remove(t, p)
					removed++
				}
			}
			if removed == 0 {
				t.Fatal("no rule")
			}
			e.ok(t, args...)
			if got := snapshot(t, e.proj); !reflect.DeepEqual(want, got) {
				t.Fatalf("got %v, want %v", got, want)
			}
		})
	}
}

// puts replace a recorded folder with something of the user's, and give the
// check that it is still there.
var puts = map[string]func(t *testing.T, e *env, at string) func(){
	"a file": func(t *testing.T, e *env, at string) func() {
		removeAll(t, at)
		writeFile(t, at, "mine")
		return func() {
			t.Helper()
			if b, err := os.ReadFile(at); string(b) != "mine" {
				t.Errorf("the file at %s: %q, %v", at, b, err)
			}
		}
	},
	"a link to nothing": func(t *testing.T, e *env, at string) func() {
		removeAll(t, at)
		return linked(t, e, filepath.Join(t.TempDir(), "gone"), at)
	},
	// The folders are there and no file is, so the pruning reaches a link at a
	// parent too.
	"a link to empty folders": func(t *testing.T, e *env, at string) func() {
		target := t.TempDir()
		for p, data := range snapshot(t, at) {
			if data == "<dir>" {
				if err := os.MkdirAll(target+strings.TrimPrefix(p, at), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		}
		removeAll(t, at)
		return linked(t, e, target, at)
	},
}

func removeAll(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

func linked(t *testing.T, e *env, target, at string) func() {
	t.Helper()
	e.symlink(t, target, at)
	return func() {
		t.Helper()
		if got, err := os.Readlink(at); got != target {
			t.Errorf("the link at %s: to %q, %v", at, got, err)
		}
	}
}

// keepsTheUsers has the cases of a file or a link that stands where a recorded
// folder or one of its parents was. A command may remove or refuse. Only
// Windows reads a path below a file as gone.
func keepsTheUsers(t *testing.T) {
	for kind, put := range puts {
		for _, place := range [][]string{{"discover"}, nil} {
			for _, command := range [][]string{{"use", "--off"}, {"use", "bare"}} {
				name := strings.Join(append([]string{"codex", strings.Join(command, " "), kind, "at skills"}, place...), " ")
				t.Run(name, func(t *testing.T) {
					c := newCodexRun(t)
					c.bareProfile(t)
					c.activate(t, "product-owner", c.repo)
					kept := put(t, c.env, copied(c.repo, place...))
					c.run(append(append(slices.Clone(command), "--harness", "codex"), where(c.repo)...)...)
					kept()
				})
			}
		}

		for _, place := range []string{"rules/rig-crew", "rules"} {
			for _, command := range [][]string{{"use", "--off"}, {"use", "other"}} {
				t.Run(strings.Join([]string{"claude", strings.Join(command, " "), kind, "at", place}, " "), func(t *testing.T) {
					e := claudeEnv(t)
					e.use(t, "lead", e.proj)
					kept := put(t, e, filepath.Join(e.proj, ".claude", filepath.FromSlash(place)))
					e.run(append(slices.Clone(command), e.at(e.proj)...)...)
					kept()
				})
			}
		}

		// uninstall removes the skills of a role, not the rules folder.
		for h, role := range map[string]struct{ name, workflow, root, skill string }{
			"claude": {"developer", "solo", ".claude", "loop-task"},
			"codex":  {"product-owner", "team-handoff", ".agents", "discover"},
		} {
			for _, place := range [][]string{{role.skill}, nil} {
				name := strings.Join(append([]string{h, "uninstall", kind, "at skills"}, place...), " ")
				t.Run(name, func(t *testing.T) {
					e := newCodexEnv(t)
					args := []string{"--role", role.name, "--harness", h, "--project", e.proj}
					e.ok(t, append([]string{"install", "--workflow", role.workflow}, args...)...)
					kept := put(t, e, filepath.Join(append([]string{e.proj, role.root, "skills"}, place...)...))
					e.run(append([]string{"uninstall"}, args...)...)
					kept()
				})
			}
		}
	}
}
