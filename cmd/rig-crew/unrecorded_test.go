package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/claude"
	"github.com/AindriuB/rig-crew/internal/harness/codex"
	"github.com/AindriuB/rig-crew/internal/plan"
)

const ownMark = ".rig-crew-copy"

var (
	ownerSkills = []string{"discover", "requirements", "rig-crew-product-owner"}
	leadSkills  = []string{"decision-record", "rig-crew-tech-lead", "tech-shape"}
)

// isOff reports that the file is switched off in what run would pass.
func isOff(text, file string) bool {
	return strings.Contains(text, `{path="`+strings.ReplaceAll(file, `\`, `\\`)+`",enabled=false}`)
}

// both runs a session that must start, for real and as a dry run, and gives the
// skills.config of each with the reports of the real one.
func (c *codexRun) both(t *testing.T, cwd, profile string) (off []string, errs string) {
	t.Helper()
	dir := fakeHarness(t, "exit:0")
	code, out, errs := c.session(cwd, profile, replace)
	saw := children(t, dir)
	if code != 0 || len(saw) != 1 {
		t.Fatalf("code=%d out=%q err=%q", code, out, errs)
	}
	code, out, dryErrs := c.session(cwd, profile, append([]string{"--dry-run"}, replace...))
	// The child writes to stderr too, so only the reports are compared.
	if code != 0 || !strings.Contains(errs, dryErrs) {
		t.Fatalf("dry run: code=%d out=%q err=%q want %q", code, out, dryErrs, errs)
	}
	return []string{switchedOff(saw[0].Args), out}, dryErrs
}

// allOff checks that every file is switched off, on the dry run too.
func allOff(t *testing.T, off []string, files ...string) {
	t.Helper()
	for _, text := range off {
		for _, f := range files {
			if !isOff(text, f) {
				t.Errorf("still on: %s\n%s", f, text)
			}
		}
	}
}

// noneOff checks that no file is switched off.
func noneOff(t *testing.T, off []string, files ...string) {
	t.Helper()
	for _, text := range off {
		for _, f := range files {
			if isOff(text, f) {
				t.Errorf("switched off: %s", f)
			}
		}
	}
}

func skillFiles(base string, skills []string) []string {
	out := make([]string, len(skills))
	for i, s := range skills {
		out[i] = copied(base, s, "SKILL.md")
	}
	return out
}

// reports are the unrecorded-copies lines of stderr.
func reports(errs string) []string {
	var out []string
	for _, line := range strings.Split(errs, "\n") {
		if strings.HasPrefix(line, "report unrecorded-copies: ") {
			out = append(out, line)
		}
	}
	return out
}

// oneReport checks that one report names base and the command that lists them.
func oneReport(t *testing.T, errs, base string, global bool) {
	t.Helper()
	command := "rig-crew use --off --project " + quoteArg(base) + " --harness codex"
	if global {
		command = "rig-crew use --off --global --harness codex"
	}
	got := reports(errs)
	if len(got) != 1 || !strings.Contains(got[0], base) || !strings.Contains(got[0], command) ||
		!strings.Contains(got[0], "removes what rig-crew recorded there") {
		t.Fatalf("reports %q, want one with %q and %q", got, base, command)
	}
}

// editGlobal changes the global manifest.
func (c *codexRun) editGlobal(t *testing.T, edit func(m map[string]any)) {
	t.Helper()
	path := filepath.Join(c.home, ownState, "manifest.json")
	var m map[string]any
	if err := json.Unmarshal([]byte(readFile(t, path)), &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(b))
}

// list puts exactly these projects on the global list.
func (c *codexRun) list(t *testing.T, projects ...string) {
	t.Helper()
	c.editGlobal(t, func(m map[string]any) { m["projects"] = projects })
}

// repository is a new folder that holds .git.
func repository(t *testing.T, path ...string) string {
	t.Helper()
	dir := realPath(t, t.TempDir())
	dir = filepath.Join(append([]string{dir}, path...)...)
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

func rename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

// copyTree copies the files of from, links aside, to to.
func copyTree(t *testing.T, from, to string) {
	t.Helper()
	for path, data := range snapshot(t, from) {
		rel, err := filepath.Rel(from, path)
		if err != nil {
			t.Fatal(err)
		}
		if data != "<dir>" {
			writeFile(t, filepath.Join(to, rel), data)
		}
	}
}

// forget drops the files of one skill from a record's files.
func forget(skill string) func(map[string]any) {
	return func(rec map[string]any) {
		files := rec["files"].(map[string]any)
		for name := range files {
			if strings.HasPrefix(name, "skills/"+skill+"/") {
				delete(files, name)
			}
		}
	}
}

// lostRecord is one way to lose the record of tech-lead's copies in c.repo.
type lostRecord struct {
	c       *codexRun
	session string // where the session runs
	off     []string
	base    string   // whose copies the report names
	keep    []string // listed whether or not base is
}

func (l *lostRecord) projectCopies(base string) {
	l.session, l.base, l.off = base, base, skillFiles(base, leadSkills)
}

func TestUnrecorded_RunCases(t *testing.T) {
	const unplacedWords = "lie outside"
	for _, tc := range []struct {
		name string
		lose func(t *testing.T, l *lostRecord)
		// listed and unlisted say what run does with the folder on the global
		// list and off it: "report", "silent", "exit" words, or "" if not tried.
		listed, unlisted string
	}{
		{"1 state folder deleted", func(t *testing.T, l *lostRecord) {
			remove(t, filepath.Join(l.c.repo, ownState))
		}, "report", "report"},
		{"2 project moved", func(t *testing.T, l *lostRecord) {
			to := l.c.repo + "-moved"
			rename(t, l.c.repo, to)
			l.projectCopies(to)
		}, unplacedWords, "report"},
		{"2 folder above moved", func(t *testing.T, l *lostRecord) {
			repo := repository(t, "above", "repo")
			l.c.activate(t, "tech-lead", repo)
			above := filepath.Dir(repo)
			rename(t, above, above+"-renamed")
			l.projectCopies(filepath.Join(above+"-renamed", "repo"))
		}, unplacedWords, "report"},
		{"3 project copied with its record", func(t *testing.T, l *lostRecord) {
			to := repository(t)
			copyTree(t, l.c.repo, to)
			l.projectCopies(to)
		}, unplacedWords, "report"},
		{"4 record made under another home", func(t *testing.T, l *lostRecord) {
			other := t.TempDir()
			l.c.record(t, l.c.repo, "codex", func(rec map[string]any) { rec["home"] = other })
		}, "silent", "report"},
		{"5 list lost the folder", func(t *testing.T, l *lostRecord) {}, "", "report"},
		{"6 record unreadable", func(t *testing.T, l *lostRecord) {
			writeFile(t, filepath.Join(l.c.repo, ownState, "manifest.json"), "{not json")
		}, "manifest", "report"},
		{"7 no activation of this harness", func(t *testing.T, l *lostRecord) {
			l.c.record(t, l.c.repo, "codex", func(rec map[string]any) { rec["activation"].(map[string]any)["harness"] = "claude" })
		}, "report", "report"},
		{"7 activation at the wrong level", func(t *testing.T, l *lostRecord) {
			l.c.record(t, l.c.repo, "codex", func(rec map[string]any) { rec["activation"].(map[string]any)["level"] = "global" })
		}, "report", "report"},
		{"8 older record lists fewer copies", func(t *testing.T, l *lostRecord) {
			l.c.record(t, l.c.repo, "codex", forget("tech-shape"))
		}, "report", "report"},
		{"9 use killed before the record", func(t *testing.T, l *lostRecord) {
			remove(t, filepath.Join(l.c.repo, ownState, "manifest.json"))
			remove(t, copied(l.c.repo, "tech-shape", "SKILL.md"))
			l.off = skillFiles(l.c.repo, leadSkills[:2])
		}, "report", "report"},
		{"10 copied into a new worktree", func(t *testing.T, l *lostRecord) {
			to := repository(t)
			copyTree(t, filepath.Join(l.c.repo, ".agents"), filepath.Join(to, ".agents"))
			l.projectCopies(to)
		}, "", "report"},
		{"10 skills linked into a new worktree", func(t *testing.T, l *lostRecord) {
			to := repository(t)
			for _, s := range leadSkills {
				if err := os.MkdirAll(copied(to), 0o755); err != nil {
					t.Fatal(err)
				}
				l.c.symlink(t, copied(l.c.repo, s), copied(to, s))
			}
			l.projectCopies(to)
			l.keep = []string{l.c.repo}
		}, "", "silent"}, // the other worktree's record lists them
		{"10 agents folder linked", func(t *testing.T, l *lostRecord) {
			to := repository(t)
			l.c.symlink(t, filepath.Join(l.c.repo, ".agents"), filepath.Join(to, ".agents"))
			l.projectCopies(to)
		}, "", "real folder"},
		{"11 copy moved deeper", func(t *testing.T, l *lostRecord) {
			rename(t, copied(l.c.repo, "tech-shape"), copied(l.c.repo, "old", "tech-shape"))
			l.off = append(skillFiles(l.c.repo, leadSkills[:2]), copied(l.c.repo, "old", "tech-shape", "SKILL.md"))
		}, "report", "report"},
	} {
		for _, listed := range []bool{true, false} {
			want := tc.unlisted
			if listed {
				want = tc.listed
			}
			if want == "" {
				continue
			}
			name := tc.name + " unlisted"
			if listed {
				name = tc.name + " listed"
			}
			t.Run(name, func(t *testing.T) {
				c := newCodexRun(t)
				c.activate(t, "product-owner", "")
				c.activate(t, "tech-lead", c.repo)
				l := &lostRecord{c: c}
				l.projectCopies(c.repo)
				tc.lose(t, l)
				projects := append([]string{}, l.keep...)
				if listed {
					projects = append(projects, l.base)
				}
				slices.Sort(projects)
				c.list(t, projects...)
				switch want {
				case "report":
					off, errs := c.both(t, l.session, "product-owner")
					allOff(t, off, l.off...)
					noneOff(t, off, copied(c.home, "discover", "SKILL.md"))
					oneReport(t, errs, l.base, false)
				case "silent":
					off, errs := c.both(t, l.session, "product-owner")
					allOff(t, off, l.off...)
					noneOff(t, off, copied(c.home, "discover", "SKILL.md"))
					if len(reports(errs)) != 0 {
						t.Fatalf("reports %q", errs)
					}
				default:
					// stopped snapshots the project, which may have moved.
					c.proj = t.TempDir()
					c.stopped(t, l.session, "product-owner", []string{want})
				}
			})
		}
	}
	t.Run("8 the session's own pack", func(t *testing.T) {
		c := newCodexRun(t)
		c.activate(t, "product-owner", c.repo)
		c.record(t, c.repo, "codex", forget("discover"))
		c.stopped(t, c.repo, "product-owner", []string{"cannot refresh it", copied(c.repo, "discover")})
		// With nothing there, use writes it.
		remove(t, copied(c.repo, "discover"))
		errs := c.stopped(t, c.repo, "product-owner", []string{"out of date"})
		c.ok(t, shellWords(printed(errs)[0])[1:]...)
		c.started(t, c.repo, "product-owner")
	})
	t.Run("another project's record that is not all placed", func(t *testing.T) {
		c := newCodexRun(t)
		c.activate(t, "product-owner", "")
		other := repository(t)
		c.activate(t, "tech-lead", other)
		c.record(t, other, "codex", func(rec map[string]any) { rec["files"].(map[string]any)["../out"] = "x" })
		if err := os.MkdirAll(copied(c.repo), 0o755); err != nil {
			t.Fatal(err)
		}
		c.symlink(t, copied(other, "tech-shape"), copied(c.repo, "tech-shape"))
		off, errs := c.both(t, c.repo, "product-owner")
		allOff(t, off, copied(c.repo, "tech-shape", "SKILL.md"))
		oneReport(t, errs, c.repo, false)
		_, got := c.status(t)
		if !slices.Contains(got, other+"|"+copied(other, "tech-shape")) {
			t.Fatalf("status %q", got)
		}
	})
	t.Run("12 the home state folder deleted", func(t *testing.T) {
		c := newCodexRun(t)
		c.activate(t, "tech-lead", "")
		remove(t, filepath.Join(c.home, ownState))
		c.ok(t, "install", "product-owner", "tech-lead", "--harness", "codex")
		c.activate(t, "product-owner", c.repo)
		off, errs := c.both(t, c.repo, "product-owner")
		allOff(t, off, skillFiles(c.home, leadSkills)...)
		noneOff(t, off, copied(c.repo, "discover", "SKILL.md"))
		oneReport(t, errs, c.home, true)
	})
}

// ownSkill writes a skill of the user's own.
func ownSkill(t *testing.T, dir, name, body string) string {
	t.Helper()
	file := filepath.Join(dir, "SKILL.md")
	writeFile(t, file, "---\nname: "+name+"\ndescription: mine\n---\n"+body+"\n")
	return file
}

func TestUnrecorded_OwnSkillsLeftAlone(t *testing.T) {
	// Both inputs of f-hmxr: a recorded folder that is now the user's stays on.
	// The third and fourth are a copy whose mark was deleted and one whose mark
	// names another folder. use and use --off refuse each, and say how to go on.
	for _, tc := range []struct {
		name  string
		level string
		make  func(t *testing.T, c *codexRun, base string) string // gives the folder
	}{
		{"replaced by a skill of his own", "project", func(t *testing.T, c *codexRun, base string) string {
			remove(t, copied(base, "tech-shape"))
			ownSkill(t, copied(base, "tech-shape"), "tech-shape", "my own")
			return copied(base, "tech-shape")
		}},
		{"replaced by a skill of his own, globally", "global", func(t *testing.T, c *codexRun, base string) string {
			remove(t, copied(base, "tech-shape"))
			ownSkill(t, copied(base, "tech-shape"), "tech-shape", "my own")
			return copied(base, "tech-shape")
		}},
		{"renamed in letter case", "project", func(t *testing.T, c *codexRun, base string) string {
			if _, err := os.Stat(copied(base, "TECH-SHAPE")); err != nil {
				t.Skip("this disk tells letter case apart")
			}
			rename(t, copied(base, "tech-shape"), copied(base, "Tech-Shape"))
			return copied(base, "tech-shape")
		}},
		{"mark deleted", "project", func(t *testing.T, c *codexRun, base string) string {
			remove(t, copied(base, "tech-shape", ownMark))
			return copied(base, "tech-shape")
		}},
		{"mark deleted, record at the wrong level", "project", func(t *testing.T, c *codexRun, base string) string {
			remove(t, copied(base, "tech-shape", ownMark))
			c.record(t, base, "codex", func(rec map[string]any) { rec["activation"].(map[string]any)["level"] = "global" })
			for _, other := range []string{"decision-record", "rig-crew-tech-lead"} {
				if !exists(copied(base, other, ownMark)) {
					t.Fatal(other)
				}
			}
			return copied(base, "tech-shape")
		}},
		{"a link to a skill of his own", "project", func(t *testing.T, c *codexRun, base string) string {
			theirs := filepath.Join(realPath(t, t.TempDir()), "tech-shape")
			ownSkill(t, theirs, "tech-shape", "my own")
			remove(t, copied(base, "tech-shape"))
			c.symlink(t, theirs, copied(base, "tech-shape"))
			return copied(base, "tech-shape")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCodexRun(t)
			dir, base := c.repo, c.repo
			if tc.level == "global" {
				dir, base = "", c.home
			}
			c.activate(t, "product-owner", "")
			if dir == "" {
				c.activate(t, "tech-lead", dir)
				c.activate(t, "product-owner", c.repo)
			} else {
				c.activate(t, "tech-lead", dir)
			}
			folder := tc.make(t, c, base)
			file := filepath.Join(folder, "SKILL.md")
			kept := readFile(t, file)
			// Where a link leads is checked too.
			led, err := filepath.EvalSymlinks(folder)
			if err != nil {
				t.Fatal(err)
			}
			wrongLevel := strings.Contains(tc.name, "wrong level")
			if !wrongLevel {
				off, errs := c.both(t, c.repo, "product-owner")
				noneOff(t, off, file)
				if strings.Contains(errs, "tech-shape") {
					t.Fatalf("run mentions it: %s", errs)
				}
				_, got := c.status(t)
				if slices.ContainsFunc(got, func(u string) bool { return strings.Contains(strings.ToLower(u), "tech-shape") }) {
					t.Fatalf("status lists it: %q", got)
				}
			}
			use := append([]string{"use", "tech-lead"}, where(dir)...)
			off := append([]string{"use", "--off"}, where(dir)...)
			c.refusesUsers(t, []string{folder}, use...)
			c.refusesUsers(t, []string{folder}, off...)
			// The way out it prints: move it out, run again, and put it back.
			away := filepath.Join(t.TempDir(), "mine")
			rename(t, folder, away)
			back := folder
			if wrongLevel {
				// The copies left are no record's to use, so off goes first; use
				// then writes there, and his goes back under another name.
				c.ok(t, append(off, "--harness", "codex")...)
				c.ok(t, append(use, "--harness", "codex")...)
				back += "-mine"
			} else {
				c.ok(t, append(use, "--harness", "codex")...)
				c.ok(t, append(off, "--harness", "codex")...)
			}
			rename(t, away, back)
			if readFile(t, filepath.Join(back, "SKILL.md")) != kept {
				t.Fatal("changed")
			}
			if back == folder && led != folder && readFile(t, filepath.Join(led, "SKILL.md")) != kept {
				t.Fatal("changed where the link leads")
			}
		})
	}
	// run refuses the session's own copy once its mark is deleted, and prints no use.
	for _, level := range []string{"project", "global"} {
		t.Run("run, the session's copy without its mark, "+level, func(t *testing.T) {
			c := newCodexRun(t)
			dir, base, cwd := c.repo, c.repo, c.repo
			if level == "global" {
				dir, base = "", c.home
			}
			c.activate(t, "product-owner", dir)
			folder := copied(base, "discover")
			remove(t, filepath.Join(folder, ownMark))
			kept := snapshot(t, folder)
			errs := c.stopped(t, cwd, "product-owner", []string{"cannot refresh it", folder})
			wantWayOut(t, errs)
			if len(printed(errs)) != 0 || !slices.Equal(listedPaths(errs), []string{folder}) {
				t.Fatalf("err %q", errs)
			}
			if !reflect.DeepEqual(kept, snapshot(t, folder)) {
				t.Fatal("changed")
			}
			away := filepath.Join(t.TempDir(), "mine")
			rename(t, folder, away)
			errs = c.stopped(t, cwd, "product-owner", []string{"out of date"})
			c.ok(t, shellWords(printed(errs)[0])[1:]...)
			c.started(t, cwd, "product-owner")
			if !reflect.DeepEqual(kept[filepath.Join(folder, "SKILL.md")], readFile(t, filepath.Join(away, "SKILL.md"))) {
				t.Fatal("changed")
			}
		})
	}

	// Only this harness's record at this level, when use can read it, refuses.
	for _, tc := range []struct {
		name string
		make func(t *testing.T, c *codexRun) []string // the command to run
	}{
		{"a project's folder, using globally", func(t *testing.T, c *codexRun) []string {
			c.activate(t, "product-owner", "")
			c.activate(t, "tech-lead", c.repo)
			remove(t, copied(c.repo, "tech-shape", ownMark))
			return []string{"use", "--off", "--global"}
		}},
		{"a global folder, using in a project", func(t *testing.T, c *codexRun) []string {
			c.activate(t, "tech-lead", "")
			remove(t, copied(c.home, "tech-shape", ownMark))
			return []string{"use", "product-owner", "--project", c.repo}
		}},
		{"another project's folder", func(t *testing.T, c *codexRun) []string {
			other := repository(t)
			c.activate(t, "tech-lead", other)
			remove(t, copied(other, "tech-shape", ownMark))
			return []string{"use", "product-owner", "--project", c.repo}
		}},
		{"another harness's record", func(t *testing.T, c *codexRun) []string {
			c.activate(t, "tech-lead", c.repo)
			remove(t, copied(c.repo, "tech-shape", ownMark))
			c.record(t, c.repo, "codex", func(rec map[string]any) { rec["activation"].(map[string]any)["harness"] = "claude" })
			return []string{"use", "product-owner", "--project", c.repo}
		}},
		// As today, and as today nothing is listed either.
		{"a record made under another home", func(t *testing.T, c *codexRun) []string {
			c.activate(t, "tech-lead", c.repo)
			remove(t, copied(c.repo, "tech-shape", ownMark))
			writeFile(t, copied(c.repo, "extra", ownMark), `{"skill":"extra","files":[]}`)
			other := t.TempDir()
			c.record(t, c.repo, "codex", func(rec map[string]any) { rec["home"] = other })
			return []string{"use", "--off", "--project", c.repo}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCodexRun(t)
			args := append(tc.make(t, c), "--harness", "codex")
			_, out, errs := c.run(append(args, "--dry-run")...)
			_, out2, errs2 := c.run(args...)
			if said := errs + errs2; strings.Contains(said, "now your own") || strings.Contains(said, "still there") {
				t.Fatalf("%q %q %q", out, out2, said)
			}
		})
	}

	// f-1941: the refusal holds when another listed project's manifest cannot be
	// read, wherever that project sorts among the others.
	for _, level := range []string{"project", "global"} {
		for _, broken := range []string{"!first", "~last"} {
			t.Run("another manifest cannot be read, "+level+", "+broken, func(t *testing.T) {
				c := newCodexRun(t)
				dir, base := c.repo, c.repo
				if level == "global" {
					dir, base = "", c.home
				}
				c.activate(t, "tech-lead", dir)
				c.breakListed(t, broken)
				folder := copied(base, "tech-shape")
				remove(t, filepath.Join(folder, ownMark))
				c.refusesUsers(t, []string{folder}, append([]string{"use", "--off"}, where(dir)...)...)
				c.refusesUsers(t, []string{folder}, append([]string{"use", "tech-lead"}, where(dir)...)...)
			})
		}
	}
	// Without such a folder of this level's own record, use --off removes as
	// before, and use fails on the manifest.
	for _, tc := range []struct {
		name string
		make func(t *testing.T, c *codexRun)
		kept bool // the record's files stay
	}{
		{"untouched copies", func(t *testing.T, c *codexRun) {}, false},
		{"a record made under another home", func(t *testing.T, c *codexRun) {
			remove(t, copied(c.repo, "tech-shape", ownMark))
			other := t.TempDir()
			c.record(t, c.repo, "codex", func(rec map[string]any) { rec["home"] = other })
		}, true},
		{"a manifest that lists another project", func(t *testing.T, c *codexRun) {
			other := repository(t)
			c.activate(t, "tech-lead", other)
			remove(t, copied(other, "tech-shape", ownMark))
			path := filepath.Join(c.repo, ownState, "manifest.json")
			var m map[string]any
			if err := json.Unmarshal([]byte(readFile(t, path)), &m); err != nil {
				t.Fatal(err)
			}
			m["projects"] = []string{other}
			b, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, path, string(b))
		}, false},
	} {
		t.Run("another manifest cannot be read, "+tc.name, func(t *testing.T) {
			c := newCodexRun(t)
			c.activate(t, "tech-lead", c.repo)
			tc.make(t, c)
			c.breakListed(t, "~last")
			_, _, errs := c.run("use", "tech-lead", "--project", c.repo, "--harness", "codex")
			if strings.Contains(errs, "now your own") {
				t.Fatalf("use: %q", errs)
			}
			_, _, errs = c.run("use", "--off", "--project", c.repo, "--harness", "codex")
			if strings.Contains(errs, "now your own") {
				t.Fatalf("use --off: %q", errs)
			}
			if !tc.kept && exists(copied(c.repo, "tech-shape", "SKILL.md")) {
				t.Fatalf("still there: %q", errs)
			}
		})
	}

	// f-1wqs: a record at the wrong level says which copies from before the mark
	// are not the user's. Marked ones it does not record. At the global level
	// install refuses such a record itself.
	for _, off := range []bool{false, true} {
		t.Run(fmt.Sprintf("copies without marks, record at the wrong level, off %v", off), func(t *testing.T) {
			c := newCodexRun(t)
			c.activate(t, "tech-lead", c.repo)
			args := []string{"use", "tech-lead", "--project", c.repo, "--harness", "codex"}
			if off {
				args = []string{"use", "--off", "--project", c.repo, "--harness", "codex"}
			}
			c.record(t, c.repo, "codex", func(rec map[string]any) {
				rec["activation"].(map[string]any)["level"] = "global"
			})
			if !off {
				code, _, errs := c.run(args...)
				if code != 1 || !slices.Equal(listedPaths(errs), folders(c.repo, leadSkills)) {
					t.Fatalf("marked: code=%d err=%q", code, errs)
				}
			}
			c.record(t, c.repo, "codex", func(rec map[string]any) {
				files := rec["files"].(map[string]any)
				for name := range files {
					if strings.HasSuffix(name, ownMark) {
						delete(files, name)
					}
				}
			})
			for _, s := range leadSkills {
				remove(t, copied(c.repo, s, ownMark))
			}
			kept := readFile(t, copied(c.repo, "tech-shape", "SKILL.md"))
			c.ok(t, append(args, "--dry-run")...)
			c.ok(t, args...)
			if off == exists(copied(c.repo, "tech-shape", "SKILL.md")) {
				t.Fatal("tech-shape: removed or left wrongly")
			}
			if !off && readFile(t, copied(c.repo, "tech-shape", "SKILL.md")) != kept {
				t.Fatal("changed")
			}
		})
	}

	c := newCodexRun(t)
	c.activate(t, "product-owner", "")
	// A marked folder that was renamed, one named as a pack's skill, one with the
	// same bytes as a pack's, and skills the user added inside copies.
	c.activate(t, "tech-lead", c.repo)
	renamed := copied(c.repo, "my-shape")
	rename(t, copied(c.repo, "tech-shape"), renamed)
	named := ownSkill(t, copied(c.repo, "discover"), "discover", "my own")
	same := copied(c.repo, "requirements", "SKILL.md")
	writeFile(t, same, readFile(t, copied(c.home, "requirements", "SKILL.md")))
	recorded := ownSkill(t, copied(c.repo, "decision-record", "mine"), "added", "my own")
	unrecorded := ownSkill(t, copied(c.home, "discover", "mine"), "added", "my own")
	mine := []string{filepath.Join(renamed, "SKILL.md"), named, same, recorded, unrecorded}
	kept := snapshot(t, renamed, filepath.Dir(named), filepath.Dir(same), filepath.Dir(recorded), filepath.Dir(unrecorded))
	silent := func(text string) {
		t.Helper()
		for _, f := range mine {
			if strings.Contains(text, filepath.Dir(f)) && !strings.Contains(text, filepath.Join(filepath.Dir(f), "SKILL.md")+`",enabled`) {
				t.Fatalf("mentions %s: %s", filepath.Dir(f), text)
			}
		}
	}
	off, errs := c.both(t, c.repo, "product-owner")
	noneOff(t, off, mine...)
	allOff(t, off, copied(c.repo, "decision-record", "SKILL.md"))
	silent(errs)
	// With the record gone, the user's skills stay out of everything that is said.
	remove(t, filepath.Join(c.repo, ownState))
	c.list(t)
	off, errs = c.both(t, c.repo, "product-owner")
	noneOff(t, off, mine...)
	for _, f := range mine[:3] {
		if strings.Contains(errs, filepath.Dir(f)) {
			t.Fatalf("run mentions %s: %s", filepath.Dir(f), errs)
		}
	}
	for _, args := range [][]string{
		{"use", "--off", "--project", c.repo}, {"use", "tech-lead", "--project", c.repo},
		{"status", "--project", c.repo}, {"status", "--project", c.repo, "--json"},
	} {
		line := args
		if args[0] == "use" {
			line = append(line, "--harness", "codex")
		}
		_, out, errs := c.run(line...)
		for _, f := range mine[:3] {
			dir := filepath.Dir(f)
			if strings.Contains(out+errs, dir+"\n") || strings.Contains(out+errs, dir+`"`) {
				t.Fatalf("%v mentions %s: %s%s", args, dir, out, errs)
			}
		}
		if !reflect.DeepEqual(kept, snapshot(t, renamed, filepath.Dir(named), filepath.Dir(same), filepath.Dir(recorded), filepath.Dir(unrecorded))) {
			t.Fatalf("%v changed the user's skills", args)
		}
	}
}

func TestUnrecorded_GlobalCopyWins(t *testing.T) {
	c := newCodexRun(t)
	c.activate(t, "product-owner", "")
	c.activate(t, "product-owner", c.repo)
	remove(t, filepath.Join(c.repo, ownState))
	c.list(t)
	off, errs := c.both(t, c.repo, "product-owner")
	allOff(t, off, skillFiles(c.repo, ownerSkills)...)
	noneOff(t, off, skillFiles(c.home, ownerSkills[:2])...)
	oneReport(t, errs, c.repo, false)

	// A link to the copy the session uses is that copy.
	remove(t, filepath.Join(c.repo, ".agents"))
	if err := os.MkdirAll(copied(c.repo), 0o755); err != nil {
		t.Fatal(err)
	}
	c.symlink(t, copied(c.home, "discover"), copied(c.repo, "discover"))
	c.symlink(t, copied(c.home, "requirements"), copied(c.repo, "other-name"))
	off, errs = c.both(t, c.repo, "product-owner")
	noneOff(t, off, append(skillFiles(c.home, ownerSkills[:2]), skillFiles(c.repo, []string{"discover", "other-name"})...)...)
	if len(reports(errs)) != 0 {
		t.Fatalf("reports %q", errs)
	}
}

// breakListed adds to the global list a project, beside the repository, whose
// manifest cannot be read.
func (c *codexRun) breakListed(t *testing.T, name string) {
	t.Helper()
	broken := filepath.Join(filepath.Dir(c.repo), name)
	writeFile(t, filepath.Join(broken, ownState, "manifest.json"), "{")
	c.editGlobal(t, func(m map[string]any) {
		listed, _ := m["projects"].([]any)
		m["projects"] = append(listed, broken)
	})
}

// tree is snapshot for folders that hold links, which it does not follow.
func tree(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir():
				out[p] = "<dir>"
			case d.Type()&fs.ModeSymlink != 0:
				out[p], err = os.Readlink(p)
			default:
				var b []byte
				b, err = os.ReadFile(p)
				out[p] = string(b)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// refusesUsers checks that args, plain, dry and in JSON, exits 1, changes
// nothing, and names the folders with the way to go on.
func (c *codexRun) refusesUsers(t *testing.T, want []string, args ...string) {
	t.Helper()
	home := realPath(t, c.home)
	before := tree(t, home, c.repo)
	for _, extra := range [][]string{nil, {"--dry-run"}, {"--json"}} {
		code, out, errs := c.run(append(append(args, "--harness", "codex"), extra...)...)
		if code != 1 || !slices.Equal(listedPaths(errs), want) || !strings.Contains(errs, "nothing is changed") {
			t.Fatalf("%v %v: code=%d out=%q err=%q", args, extra, code, out, errs)
		}
		wantWayOut(t, errs)
		if !reflect.DeepEqual(before, tree(t, home, c.repo)) {
			t.Fatalf("%v %v: changed something", args, extra)
		}
	}
}

// wantWayOut checks what is said of a folder that is now the user's.
func wantWayOut(t *testing.T, errs string) {
	t.Helper()
	for _, w := range []string{"out of .agents/skills first", "run the command again", "put it back", "another name"} {
		if !strings.Contains(errs, w) {
			t.Fatalf("lacks %q: %s", w, errs)
		}
	}
}

// listedPaths are the copies a message lists, one to a line.
func listedPaths(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if p, ok := strings.CutPrefix(line, "  "); ok && filepath.IsAbs(p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// moveOut takes each folder out of .agents/skills, as the message says.
func moveOut(t *testing.T, folders []string) {
	t.Helper()
	for _, f := range folders {
		rename(t, f, filepath.Join(t.TempDir(), filepath.Base(f)))
	}
}

func folders(base string, skills []string) []string {
	out := make([]string, len(skills))
	for i, s := range skills {
		out[i] = copied(base, s)
	}
	slices.Sort(out)
	return out
}

func wantListed(t *testing.T, text string, want []string) {
	t.Helper()
	if got := listedPaths(text); !slices.Equal(got, want) {
		t.Fatalf("listed %q, want %q\n%s", got, want, text)
	}
	for _, w := range []string{"out of .agents/skills", "delete", ownMark} {
		if !strings.Contains(text, w) {
			t.Fatalf("lacks %q: %s", w, text)
		}
	}
}

func TestUnrecorded_NotActiveNamesAWayOut(t *testing.T) {
	for _, level := range []string{"project", "global"} {
		t.Run(level, func(t *testing.T) {
			c := newCodexRun(t)
			dir, base, cwd := c.repo, c.repo, c.repo
			if level == "global" {
				dir, base, cwd = "", c.home, realPath(t, c.home)
			}
			c.activate(t, "product-owner", dir)
			c.loseRecord(t, base)
			if dir != "" {
				c.list(t)
			}
			errs := c.stopped(t, cwd, "product-owner", []string{"not active"})
			// run cannot know whether use will refuse, so it gives no other order.
			if got := listedPaths(errs); !slices.Equal(got, folders(base, ownerSkills)) || strings.Contains(errs, "move each folder") {
				t.Fatalf("listed %q: %s", got, errs)
			}
			unclaimed(t, errs)
			command := printed(errs)
			if len(command) != 1 {
				t.Fatalf("commands %q", command)
			}
			// The command alone is refused, and says the same.
			code, _, refused := c.run(shellWords(command[0])[1:]...)
			if code != 1 {
				t.Fatalf("code=%d err=%q", code, refused)
			}
			wantListed(t, refused, folders(base, ownerSkills))
			moveOut(t, listedPaths(refused))
			c.ok(t, shellWords(command[0])[1:]...)
			c.started(t, cwd, "product-owner")
		})
	}
}

// unclaimed checks that run does not say what it cannot know.
func unclaimed(t *testing.T, errs string) {
	t.Helper()
	if strings.Contains(errs, "rig-crew record lists") {
		t.Fatalf("says that no record lists them: %s", errs)
	}
}

// With the record right and the folder off the list, the printed command works.
func TestUnrecorded_NotActiveWithTheListLost(t *testing.T) {
	c := newCodexRun(t)
	c.activate(t, "tech-lead", c.repo)
	c.list(t)
	errs := c.stopped(t, c.repo, "tech-lead", []string{"not active", "if that command is refused"})
	unclaimed(t, errs)
	command := printed(errs)
	if len(command) != 1 {
		t.Fatalf("commands %q", command)
	}
	c.ok(t, shellWords(command[0])[1:]...)
	c.started(t, c.repo, "tech-lead")
}

// refusedCopies checks that args exits 1, changes nothing and lists the folders.
func (c *codexRun) refusedCopies(t *testing.T, want []string, args ...string) {
	t.Helper()
	home := realPath(t, c.home)
	before := snapshot(t, home, c.repo)
	for _, extra := range [][]string{nil, {"--dry-run"}, {"--json"}} {
		code, out, errs := c.run(append(append(args, "--harness", "codex"), extra...)...)
		if code != 1 {
			t.Fatalf("%v %v: code=%d out=%q err=%q", args, extra, code, out, errs)
		}
		wantListed(t, errs, want)
		if !reflect.DeepEqual(before, snapshot(t, home, c.repo)) {
			t.Fatalf("%v %v: changed something", args, extra)
		}
	}
}

func TestUnrecorded_UseRefuses(t *testing.T) {
	for _, level := range []string{"project", "global"} {
		t.Run(level, func(t *testing.T) {
			c := newCodexRun(t)
			dir, base := c.repo, c.repo
			if level == "global" {
				dir, base = "", c.home
			}
			c.activate(t, "tech-lead", dir)
			c.loseRecord(t, base)
			// The new profile shares no skill with the copies.
			use := append([]string{"use", "product-owner"}, where(dir)...)
			off := append([]string{"use", "--off"}, where(dir)...)
			c.refusedCopies(t, folders(base, leadSkills), use...)
			c.refusedCopies(t, folders(base, leadSkills), off...)
			moveOut(t, folders(base, leadSkills))
			c.ok(t, append(off, "--harness", "codex")...)
			c.ok(t, append(use, "--harness", "codex")...)
		})
	}
	t.Run("a record restored from before", func(t *testing.T) {
		c := newCodexRun(t)
		c.activate(t, "tech-lead", c.repo)
		c.record(t, c.repo, "codex", forget("tech-shape"))
		c.refusedCopies(t, folders(c.repo, []string{"tech-shape"}), "use", "tech-lead", "--project", c.repo)
	})
	t.Run("the global level names no project copy", func(t *testing.T) {
		c := newCodexRun(t)
		c.activate(t, "tech-lead", c.repo)
		remove(t, filepath.Join(c.repo, ownState))
		c.activate(t, "product-owner", "")
		_, errs := c.ok(t, "use", "--off", "--global", "--harness", "codex")
		if strings.Contains(errs, "tech-shape") {
			t.Fatalf("err %q", errs)
		}
	})
}

func TestUnrecorded_OffListsTheRest(t *testing.T) {
	for _, level := range []string{"project", "global"} {
		t.Run(level, func(t *testing.T) {
			c := newCodexRun(t)
			dir, base := c.repo, c.repo
			if level == "global" {
				dir, base = "", c.home
			}
			c.activate(t, "tech-lead", dir)
			c.record(t, base, "codex", forget("tech-shape"))
			off := append(append([]string{"use", "--off"}, where(dir)...), "--harness", "codex")
			rest := folders(base, []string{"tech-shape"})
			before := snapshot(t, base)
			code, out, errs := c.run(append(off, "--dry-run")...)
			if code != 1 || !strings.Contains(out, copied(base, "decision-record", "SKILL.md")) || !reflect.DeepEqual(before, snapshot(t, base)) {
				t.Fatalf("dry run: code=%d out=%q err=%q", code, out, errs)
			}
			wantListed(t, errs, rest)
			code, out, errs = c.run(off...)
			if code != 1 || exists(copied(base, "decision-record")) || exists(copied(base, "rig-crew-tech-lead")) || !exists(copied(base, "tech-shape", "SKILL.md")) {
				t.Fatalf("code=%d out=%q err=%q", code, out, errs)
			}
			wantListed(t, errs, rest)
			// Again, with no record left.
			code, _, errs = c.run(off...)
			if code != 1 {
				t.Fatalf("code=%d err=%q", code, errs)
			}
			wantListed(t, errs, rest)
			moveOut(t, rest)
			c.ok(t, off...)
		})
	}
	// Both inputs of f-fk5b: the dry run judges by what the removal would leave.
	for _, tc := range []struct {
		name string
		make func(t *testing.T, c *codexRun)
		left []string // the skills whose marked folders stay
	}{
		{"record at the wrong level", func(t *testing.T, c *codexRun) {
			c.record(t, c.repo, "codex", func(rec map[string]any) { rec["activation"].(map[string]any)["level"] = "global" })
		}, nil},
		{"record from before the mark", func(t *testing.T, c *codexRun) {
			c.record(t, c.repo, "codex", func(rec map[string]any) {
				files := rec["files"].(map[string]any)
				for name := range files {
					if strings.HasSuffix(name, ownMark) {
						delete(files, name)
					}
				}
			})
		}, leadSkills},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCodexRun(t)
			c.activate(t, "tech-lead", c.repo)
			tc.make(t, c)
			off := []string{"use", "--off", "--project", c.repo, "--harness", "codex"}
			dryCode, _, dryErrs := c.run(append(off, "--dry-run")...)
			code, _, errs := c.run(off...)
			want, wantCode := []string(nil), 0
			if tc.left != nil {
				want, wantCode = folders(c.repo, tc.left), 1
			}
			if code != wantCode || dryCode != wantCode {
				t.Fatalf("code=%d dry=%d, want %d: %q %q", code, dryCode, wantCode, errs, dryErrs)
			}
			if !slices.Equal(listedPaths(errs), want) || !slices.Equal(listedPaths(dryErrs), want) {
				t.Fatalf("listed %q, dry %q, want %q", listedPaths(errs), listedPaths(dryErrs), want)
			}
		})
	}
	t.Run("a second record of the copies", func(t *testing.T) {
		c := newCodexRun(t)
		c.activate(t, "tech-lead", c.repo)
		path := filepath.Join(c.repo, ownState, "manifest.json")
		var m map[string]any
		if err := json.Unmarshal([]byte(readFile(t, path)), &m); err != nil {
			t.Fatal(err)
		}
		owners := m["owners"].(map[string]any)
		for name, v := range owners {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			var second map[string]any
			if err := json.Unmarshal(b, &second); err != nil {
				t.Fatal(err)
			}
			owners[name+"-second"] = second
		}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, string(b))
		off := []string{"use", "--off", "--project", c.repo, "--harness", "codex"}
		dryCode, _, dryErrs := c.run(append(off, "--dry-run")...)
		code, _, errs := c.run(off...)
		// The files stay, as the second record still owns them.
		if code != 0 || dryCode != 0 || len(listedPaths(errs)) != 0 || len(listedPaths(dryErrs)) != 0 {
			t.Fatalf("code=%d dry=%d: %q %q", code, dryCode, errs, dryErrs)
		}
	})
	t.Run("list lost the folder", func(t *testing.T) {
		c := newCodexRun(t)
		c.activate(t, "tech-lead", c.repo)
		c.list(t)
		c.ok(t, "use", "--off", "--project", c.repo, "--harness", "codex")
		if exists(copied(c.repo, "tech-shape")) {
			t.Fatal("still there")
		}
	})
}

type unrecordedJSON struct {
	Unrecorded []struct {
		Project string `json:"project"`
		Harness string `json:"harness"`
		Path    string `json:"path"`
	} `json:"unrecorded"`
}

// status gives the text, and each unrecorded copy in JSON as "project|path".
func (c *codexRun) status(t *testing.T, args ...string) (string, []string) {
	t.Helper()
	text, _ := c.ok(t, append([]string{"status"}, args...)...)
	out, _ := c.ok(t, append([]string{"status", "--json"}, args...)...)
	var s unrecordedJSON
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, u := range s.Unrecorded {
		if u.Harness != "codex" {
			t.Fatalf("harness %q", u.Harness)
		}
		got = append(got, u.Project+"|"+u.Path)
	}
	slices.Sort(got)
	return text, got
}

func TestUnrecorded_Status(t *testing.T) {
	c := newCodexRun(t)
	c.activate(t, "product-owner", c.repo)
	plain, got := c.status(t)
	jsonPlain, _ := c.ok(t, "status", "--json")
	if got != nil || strings.Contains(jsonPlain, "unrecorded") || strings.Contains(plain, "unrecorded") {
		t.Fatalf("%q %q %q", got, plain, jsonPlain)
	}
	// Global copies, a listed project whose record is gone, one whose record is
	// of another harness alone, one with no record at all, and one that is not listed.
	c.activate(t, "tech-lead", "")
	c.loseRecord(t, c.home)
	c.activate(t, "product-owner", c.repo)
	stale, claudeOnly, empty, unlisted := repository(t), repository(t), repository(t), repository(t)
	c.activate(t, "tech-lead", stale)
	remove(t, filepath.Join(stale, ownState))
	c.ok(t, "install", "product-owner")
	c.ok(t, "use", "product-owner", "--project", claudeOnly)
	copyTree(t, copied(c.repo, "discover"), copied(claudeOnly, "discover"))
	copyTree(t, copied(c.repo, "discover"), copied(empty, "discover"))
	writeFile(t, filepath.Join(empty, ownState, "manifest.json"), `{"version":2,"owners":{}}`)
	copyTree(t, copied(c.repo, "discover"), copied(unlisted, "discover"))
	projects := []string{c.repo, stale, claudeOnly, empty}
	slices.Sort(projects)
	c.list(t, projects...)

	var want []string
	for _, p := range folders(c.home, leadSkills) {
		want = append(want, "|"+p)
	}
	for _, p := range folders(stale, leadSkills) {
		want = append(want, stale+"|"+p)
	}
	want = append(want, claudeOnly+"|"+copied(claudeOnly, "discover"), empty+"|"+copied(empty, "discover"))
	slices.Sort(want)
	text, got := c.status(t)
	if !slices.Equal(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	for _, w := range want {
		_, path, _ := strings.Cut(w, "|")
		if !strings.Contains(text, path) {
			t.Errorf("text lacks %s: %s", path, text)
		}
	}
	// --project adds one that is not listed and leaves the others out.
	text, got = c.status(t, "--project", unlisted)
	if !strings.Contains(text, copied(unlisted, "discover")) || strings.Contains(text, copied(empty, "discover")) || len(got) != 4 {
		t.Fatalf("%q %s", got, text)
	}
}

func TestUnrecorded_Planted(t *testing.T) {
	c := newCodexRun(t)
	c.activate(t, "product-owner", "")
	outside := ownSkill(t, filepath.Join(realPath(t, t.TempDir()), "theirs"), "theirs", "out")
	plant := func(folder, text string) string {
		writeFile(t, copied(c.repo, folder, ownMark), text)
		return copied(c.repo, folder)
	}
	// A mark that lists what is not its folder's SKILL.md files.
	odd := plant("odd", `{"skill":"odd","files":["../../../../`+filepath.Base(filepath.Dir(outside))+`/SKILL.md","`+
		filepath.ToSlash(outside)+`","notes.md","../discover/SKILL.md","link/SKILL.md","gone/SKILL.md",`+
		`"notes.md/SKILL.md","folder/SKILL.md",`+
		// Windows reads a backslash as a separator: out of the folder, and through the link.
		`"..\\mine/SKILL.md","link\\x/SKILL.md","SKILL.md"]}`)
	mine := ownSkill(t, copied(c.repo, "mine"), "mine", "mine")
	beyond := ownSkill(t, filepath.Join(filepath.Dir(outside), "x"), "x", "out")
	writeFile(t, filepath.Join(odd, "folder", "SKILL.md", "x"), "x")
	writeFile(t, filepath.Join(odd, "notes.md"), "n")
	writeFile(t, filepath.Join(odd, "SKILL.md"), "s")
	c.symlink(t, filepath.Dir(outside), filepath.Join(odd, "link"))
	writeFile(t, copied(c.repo, "discover", "SKILL.md"), "mine")
	// Marks that cannot be checked.
	garbage := plant("garbage", "{")
	huge := plant("huge", `{"skill":"huge","files":["SKILL.md"]}`+strings.Repeat(" ", 1<<20))
	dir := copied(c.repo, "folder")
	writeFile(t, filepath.Join(dir, ownMark, "x"), "x")
	want := []string{garbage, huge, dir}
	if runtime.GOOS != "windows" {
		pipe := copied(c.repo, "pipe")
		if err := os.MkdirAll(pipe, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := exec.Command("mkfifo", filepath.Join(pipe, ownMark)).Run(); err == nil {
			want = append(want, pipe)
		}
		plant("new\nline", `{"skill":"new\nline","files":["SKILL.md"]}`)
		writeFile(t, copied(c.repo, "new\nline", "SKILL.md"), "s")
	}
	c.symlink(t, copied(c.repo), copied(c.repo, "loop"))
	// A record that is not listed is not opened.
	writeFile(t, filepath.Join(c.repo, ownState, "manifest.json"), "{not json")

	off, errs := c.both(t, c.repo, "product-owner")
	allOff(t, off, filepath.Join(odd, "SKILL.md"))
	noneOff(t, off, mine, beyond, filepath.Join(odd, "link", "x", "SKILL.md"), outside, filepath.Join(odd, "notes.md"), filepath.Join(odd, "notes.md", "SKILL.md"), filepath.Join(odd, "folder", "SKILL.md"), copied(c.repo, "discover", "SKILL.md"),
		filepath.Join(odd, "link", "SKILL.md"), copied(c.home, "discover", "SKILL.md"), filepath.Join(huge, "SKILL.md"))
	for _, text := range off {
		if strings.Contains(text, "enabled=true") || strings.Contains(text, "gone") || strings.Contains(text, "..") {
			t.Fatalf("off %s", text)
		}
	}
	for _, line := range strings.Split(strings.TrimSuffix(errs, "\n"), "\n") {
		if !strings.HasPrefix(line, "report ") {
			t.Fatalf("a broken line %q in %q", line, errs)
		}
	}
	if !strings.Contains(errs, "could not check") || !strings.Contains(errs, want[0]) && !strings.Contains(errs, huge) && !strings.Contains(errs, dir) {
		t.Fatalf("err %q", errs)
	}
	if strings.Contains(errs, outside) {
		t.Fatalf("err %q", errs)
	}
	// Planted copies make no pack active.
	planted := repository(t)
	for _, skill := range leadSkills {
		writeFile(t, copied(planted, skill, ownMark), `{"skill":"`+skill+`","files":["SKILL.md"]}`)
		writeFile(t, copied(planted, skill, "SKILL.md"), "s")
	}
	c.proj = planted
	c.stopped(t, planted, "tech-lead", []string{"not active"})
}

// TestUnrecorded_DeeperSkillFiles is rows a to d of the task's table.
func TestUnrecorded_DeeperSkillFiles(t *testing.T) {
	deeper := []string{"examples/SKILL.md", "a/b/c/d/e/f/SKILL.md"}
	var overlay []string
	for _, skill := range []string{"discover", "tech-shape"} {
		for _, f := range append([]string{"SKILL.md"}, deeper...) {
			overlay = append(overlay, skill+"/"+f)
		}
	}
	setup := func(t *testing.T) *codexRun {
		c := newCodexRun(t)
		c.install(t, poolOverlay(t, overlay...), "product-owner", "tech-lead")
		return c
	}
	packs := func(base, skill string) []string {
		return []string{copied(base, skill, "SKILL.md"), copied(base, skill, filepath.FromSlash(deeper[0])), copied(base, skill, filepath.FromSlash(deeper[1]))}
	}
	added := func(t *testing.T, base, skill string) string {
		return ownSkill(t, copied(base, skill, "added"), "added", "mine")
	}
	for _, row := range []string{"a recorded, another pack's", "b unrecorded"} {
		t.Run(row, func(t *testing.T) {
			c := setup(t)
			c.activate(t, "product-owner", "")
			c.activate(t, "tech-lead", c.repo)
			mine := added(t, c.repo, "tech-shape")
			if row[0] == 'b' {
				remove(t, filepath.Join(c.repo, ownState))
			}
			off, _ := c.both(t, c.repo, "product-owner")
			allOff(t, off, packs(c.repo, "tech-shape")...)
			noneOff(t, off, mine)
		})
	}
	t.Run("c and d, the farther copy and the used one", func(t *testing.T) {
		c := setup(t)
		c.activate(t, "product-owner", "")
		c.activate(t, "product-owner", c.repo)
		far, near := added(t, c.home, "discover"), added(t, c.repo, "discover")
		off, _ := c.both(t, c.repo, "product-owner")
		allOff(t, off, packs(c.home, "discover")...)
		noneOff(t, off, append(packs(c.repo, "discover"), far, near)...)
	})
	t.Run("the user's folder, recorded and not", func(t *testing.T) {
		c := setup(t)
		c.activate(t, "product-owner", "")
		c.activate(t, "tech-lead", c.repo)
		remove(t, copied(c.repo, "tech-shape", ownMark))
		mine := added(t, c.repo, "tech-shape")
		for _, listed := range []bool{true, false} {
			if !listed {
				remove(t, filepath.Join(c.repo, ownState))
			}
			off, _ := c.both(t, c.repo, "product-owner")
			noneOff(t, off, append(packs(c.repo, "tech-shape"), mine)...)
		}
	})
	t.Run("links inside a switched-off copy", func(t *testing.T) {
		c := setup(t)
		c.activate(t, "product-owner", "")
		c.activate(t, "tech-lead", c.repo)
		theirs := ownSkill(t, filepath.Join(realPath(t, t.TempDir()), "theirs"), "theirs", "mine")
		inside := copied(c.repo, "tech-shape")
		remove(t, filepath.Join(inside, "examples"))
		c.symlink(t, filepath.Dir(theirs), filepath.Join(inside, "examples"))
		remove(t, filepath.Join(inside, "a"))
		c.symlink(t, copied(c.home, "discover"), filepath.Join(inside, "a"))
		for _, listed := range []bool{true, false} {
			if !listed {
				remove(t, filepath.Join(c.repo, ownState))
			}
			off, _ := c.both(t, c.repo, "product-owner")
			allOff(t, off, filepath.Join(inside, "SKILL.md"))
			noneOff(t, off, theirs, filepath.Join(inside, "examples", "SKILL.md"),
				copied(c.home, "discover", "SKILL.md"), filepath.Join(inside, "a", "SKILL.md"),
				filepath.Join(inside, "a", "b", "c", "d", "e", "f", "SKILL.md"))
		}
	})
}

// loseRecord drops the Codex activation from base's manifest, and leaves the
// installed packs that the home folder's holds too.
func (c *codexRun) loseRecord(t *testing.T, base string) {
	t.Helper()
	path := filepath.Join(base, ownState, "manifest.json")
	var m map[string]any
	if err := json.Unmarshal([]byte(readFile(t, path)), &m); err != nil {
		t.Fatal(err)
	}
	owners := m["owners"].(map[string]any)
	for name, v := range owners {
		if a, ok := v.(map[string]any)["activation"].(map[string]any); ok && a["harness"] == "codex" {
			delete(owners, name)
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(b))
}

// noUnrecorded is the Codex adapter that can check for stale copies alone.
type noUnrecorded struct{ harness.Harness }

func (h noUnrecorded) StaleCopies(req harness.ActivationRequest) ([]plan.File, error) {
	return h.Harness.(staleCopier).StaleCopies(req)
}

// finds is a harness that copies nothing and yet has copies to list.
type finds struct{ harness.Harness }

func (finds) Unrecorded(at harness.Folder, _ []harness.Active, _ []string) ([]string, string, []plan.Report) {
	return []string{filepath.Join(at.Path, "a-copy")}, "be rid of them", []plan.Report{{Code: "seen", Message: "looked"}}
}

func TestUnrecorded_EveryHarnessWithTheMethodIsAsked(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	d := e.deps(e.proj, strings.NewReader(""))
	d.Registry = harness.NewRegistry(finds{claude.New()})
	do := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := run(context.Background(), args, &out, &errb, d)
		return code, out.String(), errb.String()
	}
	home := realPath(t, e.home)
	for _, args := range [][]string{{"use", "one", "--global"}, {"use", "--off", "--global"}} {
		code, _, errs := do(args...)
		if code != 1 || !strings.Contains(errs, "a-copy") || !strings.Contains(errs, "be rid of them") || !strings.Contains(errs, "report seen: looked") {
			t.Fatalf("%v: code=%d err=%q", args, code, errs)
		}
	}
	code, out, errs := do("status")
	if code != 0 || !strings.Contains(out, "a-copy") || !strings.Contains(out, "be rid of them") || !strings.Contains(errs, "report seen: looked") {
		t.Fatalf("status: code=%d out=%q err=%q", code, out, errs)
	}
	fakeHarness(t, "exit:0")
	d.HomeDir = func() (string, error) { return home, nil }
	code, _, errs = do("run", "--profile", "one", "--", os.Args[0])
	// Two folders, one of them the home folder.
	if code != 0 || len(reports(errs)) != 2 || !strings.Contains(errs, "rig-crew use --off --global") || !strings.Contains(errs, "report seen: looked") {
		t.Fatalf("run: code=%d err=%q", code, errs)
	}
}

func TestUnrecorded_Edges(t *testing.T) {
	t.Run("a harness that copies and cannot tell", func(t *testing.T) {
		c := newCodexRun(t)
		c.activate(t, "product-owner", c.repo)
		c.adapter = noUnrecorded{codex.New()}
		c.stopped(t, c.repo, "product-owner", []string{"cannot check for copies"})
	})
	t.Run("run offers no use that would be refused", func(t *testing.T) {
		c := newCodexRun(t)
		c.activate(t, "tech-lead", "")
		c.loseRecord(t, c.home)
		c.activate(t, "tech-lead", c.repo)
		copyTree(t, copied(c.repo, "tech-shape"), copied(c.home, "tech-shape"))
		moveOut(t, []string{copied(c.home, "tech-shape")})
		c.ok(t, "use", "--off", "--project", c.repo, "--harness", "codex")
		moveOut(t, []string{copied(c.home, "decision-record"), copied(c.home, "rig-crew-tech-lead")})
		c.activate(t, "product-owner", "")
		copyTree(t, copied(c.home, "discover"), copied(c.home, "old", "discover"))
		c.newer(t, "product-owner")
		errs := c.stopped(t, c.repo, "product-owner", []string{"use cannot refresh it", copied(c.home, "old", "discover")})
		unclaimed(t, errs)
		wantPrinted(t, errs)
	})
	t.Run("a record of another folder is left to use", func(t *testing.T) {
		c := newCodexRun(t)
		c.activate(t, "tech-lead", c.repo)
		to := c.repo + "-moved"
		rename(t, c.repo, to)
		for _, args := range [][]string{{"use", "tech-lead", "--project", to}, {"use", "--off", "--project", to}} {
			code, _, errs := c.run(append(args, "--harness", "codex")...)
			if code != 1 || len(listedPaths(errs)) != 0 {
				t.Fatalf("%v: code=%d err=%q", args, code, errs)
			}
		}
	})
	t.Run("a session below the repository root, and in the home folder", func(t *testing.T) {
		c := newCodexRun(t)
		c.activate(t, "product-owner", "")
		c.activate(t, "tech-lead", c.repo)
		c.list(t)
		below := filepath.Join(c.repo, "below")
		if err := os.Mkdir(below, 0o755); err != nil {
			t.Fatal(err)
		}
		off, errs := c.both(t, below, "product-owner")
		allOff(t, off, skillFiles(c.repo, leadSkills)...)
		oneReport(t, errs, c.repo, false)
		// A home folder that holds .git is one folder, with one report.
		if err := os.Mkdir(filepath.Join(c.home, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		c.activate(t, "tech-lead", c.repo)
		copyTree(t, copied(c.repo, "tech-shape"), copied(c.home, "tech-shape"))
		home := realPath(t, c.home)
		off, errs = c.both(t, home, "product-owner")
		allOff(t, off, copied(c.home, "tech-shape", "SKILL.md"))
		oneReport(t, errs, c.home, true)
	})
	t.Run("a record elsewhere does not excuse use", func(t *testing.T) {
		// Only the level's own Codex record is left to use.
		for _, tc := range []struct {
			name string
			odd  func(t *testing.T, c *codexRun)
			dir  bool // use in the project, or globally
		}{
			{"another harness's", func(t *testing.T, c *codexRun) {
				c.ok(t, "install", "product-owner")
				c.ok(t, "use", "product-owner", "--project", c.repo)
				c.record(t, c.repo, "claude", func(rec map[string]any) { rec["files"] = map[string]any{"../out": "x"} })
			}, true},
			{"another level's", func(t *testing.T, c *codexRun) {
				c.activate(t, "product-owner", "")
				c.record(t, c.home, "codex", badPath)
			}, true},
			{"another project's", func(t *testing.T, c *codexRun) {
				other := repository(t)
				c.activate(t, "product-owner", other)
				c.record(t, other, "codex", badPath)
			}, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := newCodexRun(t)
				tc.odd(t, c)
				writeFile(t, copied(c.repo, "tech-shape", ownMark), `{"skill":"tech-shape","files":[]}`)
				code, _, errs := c.run("use", "tech-lead", "--project", c.repo, "--harness", "codex")
				if code != 1 || !slices.Equal(listedPaths(errs), []string{copied(c.repo, "tech-shape")}) {
					t.Fatalf("code=%d err=%q", code, errs)
				}
			})
		}
		t.Run("a project's, using globally", func(t *testing.T) {
			c := newCodexRun(t)
			c.activate(t, "product-owner", c.repo)
			c.record(t, c.repo, "codex", badPath)
			writeFile(t, copied(c.home, "tech-shape", ownMark), `{"skill":"tech-shape","files":[]}`)
			code, _, errs := c.run("use", "tech-lead", "--global", "--harness", "codex")
			if code != 1 || !slices.Equal(listedPaths(errs), []string{copied(c.home, "tech-shape")}) {
				t.Fatalf("code=%d err=%q", code, errs)
			}
		})
		t.Run("its own, of another home", func(t *testing.T) {
			c := newCodexRun(t)
			c.activate(t, "tech-lead", c.repo)
			other := t.TempDir()
			c.record(t, c.repo, "codex", func(rec map[string]any) { rec["home"] = other })
			writeFile(t, copied(c.repo, "extra", ownMark), `{"skill":"extra","files":[]}`)
			code, _, errs := c.run("use", "tech-lead", "--project", c.repo, "--harness", "codex")
			if code != 1 || len(listedPaths(errs)) != 0 {
				t.Fatalf("code=%d err=%q", code, errs)
			}
			// Nor does run's refusal send the user to move them.
			errs = c.stopped(t, c.repo, "product-owner", []string{"not active"})
			if len(listedPaths(errs)) != 0 {
				t.Fatalf("err=%q", errs)
			}
		})
	})
	t.Run("clearing a session looks for nothing", func(t *testing.T) {
		c := newCodexRun(t)
		c.activate(t, "tech-lead", "")
		c.loseRecord(t, c.home)
		(&two{env: c.env}).leftSession(t, "s1", "codex", "product-owner")
		_, errs := c.ok(t, "use", "--off", "--session", "s1", "--harness", "codex")
		if errs != "" {
			t.Fatalf("err %q", errs)
		}
	})
	t.Run("another manifest cannot be read", func(t *testing.T) {
		c := newCodexRun(t)
		c.activate(t, "tech-lead", c.repo)
		c.activate(t, "product-owner", "")
		writeFile(t, filepath.Join(c.repo, ownState, "manifest.json"), "{")
		_, errs := c.ok(t, "use", "--off", "--global", "--harness", "codex")
		if !strings.Contains(errs, "cannot check for copies") {
			t.Fatalf("err %q", errs)
		}
	})
}
