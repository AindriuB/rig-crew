package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/harness/codex"
)

var bothHarnesses = []string{"claude", "codex"}

// moved is a home with the packs of both harnesses and a project that is
// activated at from, and then moved to to.
type moved struct {
	*env
	from, to string
}

const ownRule = "Bash(ls)"

func newMoved(t *testing.T, harnesses ...string) *moved {
	t.Helper()
	e := newCodexEnv(t)
	e.home = realPath(t, e.home)
	e.proj = repository(t, "old")
	e.claudePacks(t)
	e.ok(t, "install", "product-owner", "tech-lead", "--harness", "codex")
	writeFile(t, localSettings(e.proj), `{"permissions":{"allow":["`+ownRule+`"]}}`)
	m := &moved{env: e, from: e.proj, to: filepath.Join(realPath(t, t.TempDir()), "new")}
	for _, h := range harnesses {
		m.ok(t, useArgs(h, m.from, "")...)
	}
	return m
}

func (m *moved) move(t *testing.T) {
	t.Helper()
	rename(t, m.from, m.to)
	m.proj = m.to
}

func movedProject(t *testing.T, harnesses ...string) *moved {
	t.Helper()
	m := newMoved(t, harnesses...)
	m.move(t)
	return m
}

// useArgs is use in dir for one harness, with its first profile unless one is given.
func useArgs(h, dir, profile string) []string {
	first := map[string]string{"claude": "lead", "codex": "tech-lead"}
	if profile == "" {
		profile = first[h]
	}
	return append([]string{"use", profile, "--project", dir}, flagOf(h)...)
}

func offArgs(h, dir string) []string {
	return append([]string{"use", "--off", "--project", dir}, flagOf(h)...)
}

func flagOf(h string) []string {
	if h == "claude" {
		return nil
	}
	return []string{"--harness", h}
}

func otherProfile(h string) string {
	return map[string]string{"claude": "owner", "codex": "product-owner"}[h]
}

func ownerOf(h string) string {
	if h == "claude" {
		return "activation:project"
	}
	return "activation:project:" + h
}

func recordFile(dir string) string { return filepath.Join(dir, ownState, "manifest.json") }

// records are the owners of dir's manifest.
func records(t *testing.T, dir string) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	if !exists(recordFile(dir)) {
		return out
	}
	for name, v := range readJSON(t, recordFile(dir))["owners"].(map[string]any) {
		out[name] = v.(map[string]any)
	}
	return out
}

// editRecord changes the record of one harness in dir.
func editRecord(t *testing.T, dir, h string, edit func(rec map[string]any)) {
	t.Helper()
	m := readJSON(t, recordFile(dir))
	edit(m["owners"].(map[string]any)[ownerOf(h)].(map[string]any))
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, recordFile(dir), string(b))
}

func (m *moved) listed(t *testing.T) []string {
	t.Helper()
	return listedProjects(m.home)
}

// all is every file under the home and the folders that are there.
func (m *moved) all(t *testing.T, more ...string) map[string]string {
	t.Helper()
	roots := []string{m.home}
	for _, r := range append([]string{m.from, m.to}, more...) {
		if fi, err := os.Lstat(r); err == nil && fi.IsDir() {
			roots = append(roots, r)
		}
	}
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

// asJSON is s as a JSON file holds it.
func asJSON(t *testing.T, s string) string {
	t.Helper()
	quoted, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Trim(string(quoted), `"`)
}

// noTrace checks that no file under the home or the new folder names the old one.
func (m *moved) noTrace(t *testing.T) {
	t.Helper()
	inJSON := asJSON(t, m.from)
	for p, data := range m.all(t) {
		if strings.Contains(data, m.from) || strings.Contains(data, inJSON) {
			t.Errorf("%s names the old folder: %s", p, data)
		}
	}
}

// off checks that nothing of an activation is left in dir, the list or the workflows.
func (m *moved) off(t *testing.T, dir string) {
	t.Helper()
	if n := len(records(t, dir)); n != 0 {
		t.Errorf("%d records left", n)
	}
	if slices.Contains(m.listed(t), dir) {
		t.Errorf("still listed: %q", m.listed(t))
	}
	for _, p := range []string{filepath.Join(dir, ".claude", "rules", "rig-crew"), copied(dir, "tech-shape")} {
		if exists(p) {
			t.Errorf("left %s", p)
		}
	}
	data := readFile(t, localSettings(dir))
	if !strings.Contains(data, ownRule) || strings.Contains(data, "rig-crew") || strings.Contains(data, "Bash(rig ") {
		t.Errorf("settings: %s", data)
	}
	if wf := filepath.Join(m.home, ".rig", "workflows", "team-handoff.json"); exists(wf) {
		t.Errorf("workflow left")
	}
}

func (m *moved) codexRun(dir string) *codexRun {
	return &codexRun{env: m.env, repo: dir, adapter: codex.New(), command: os.Args[0]}
}

func TestMoved_UseAndOff(t *testing.T) {
	for _, h := range bothHarnesses {
		for name, profile := range map[string]string{"same": "", "another": otherProfile(h)} {
			t.Run(h+", use, "+name+" profile", func(t *testing.T) {
				m := movedProject(t, h)
				m.ok(t, useArgs(h, m.to, profile)...)
				if out, _ := m.ok(t, useArgs(h, m.to, profile)...); !strings.Contains(out, "nothing to change") {
					t.Errorf("second: %q", out)
				}
				if got := m.listed(t); !slices.Equal(got, []string{m.to}) {
					t.Errorf("listed %q", got)
				}
				out, _ := m.ok(t, "status")
				if !strings.Contains(out, "project "+m.to) || strings.Contains(out, "stale") {
					t.Errorf("status: %s", out)
				}
				m.noTrace(t)
				m.ok(t, offArgs(h, m.to)...)
				m.off(t, m.to)
			})
		}
		t.Run(h+", off", func(t *testing.T) {
			m := movedProject(t, h)
			m.ok(t, offArgs(h, m.to)...)
			m.off(t, m.to)
			m.noTrace(t)
		})
	}
	for _, order := range [][]string{{"claude", "codex"}, {"codex", "claude"}} {
		first, second := order[0], order[1]
		for _, firstOff := range []bool{false, true} {
			for _, secondOff := range []bool{false, true} {
				name := first + " then " + second + ", off " + map[bool]string{true: "y", false: "n"}[firstOff] + map[bool]string{true: "y", false: "n"}[secondOff]
				t.Run(name, func(t *testing.T) {
					m := movedProject(t, "claude", "codex")
					args := func(h string, off bool) []string {
						if off {
							return offArgs(h, m.to)
						}
						return useArgs(h, m.to, "")
					}
					m.ok(t, args(first, firstOff)...)
					if rec := records(t, m.to)[ownerOf(second)]; rec == nil || rec["project"] != m.to {
						t.Fatalf("the other record: %v", rec)
					}
					if second == "codex" {
						m.codexRun(m.to).started(t, m.to, "tech-lead")
					} else {
						m.claudeSession(t, m.to, "lead")
					}
					m.ok(t, args(second, secondOff)...)
					m.noTrace(t)
					if firstOff && secondOff {
						m.off(t, m.to)
					}
				})
			}
		}
	}
	for _, h := range bothHarnesses {
		t.Run(h+", row 4, not listed", func(t *testing.T) {
			m := newMoved(t, h)
			editGlobalList(t, m.env)
			m.ok(t, useArgs(h, m.from, "")...)
			if got := m.listed(t); !slices.Equal(got, []string{m.from}) {
				t.Errorf("listed %q", got)
			}
			editGlobalList(t, m.env)
			m.ok(t, offArgs(h, m.from)...)
			m.off(t, m.from)
		})
		other := map[string]string{"claude": "codex", "codex": "claude"}[h]
		t.Run(h+", row 7, only the other harness", func(t *testing.T) {
			m := movedProject(t, other)
			before := records(t, m.to)[ownerOf(other)]
			m.ok(t, offArgs(h, m.to)...)
			m.ok(t, useArgs(h, m.to, "")...)
			if got := records(t, m.to)[ownerOf(other)]; !reflect.DeepEqual(before, got) {
				t.Errorf("touched: %v", got)
			}
			m.ok(t, useArgs(other, m.to, "")...)
			m.noTrace(t)
		})
		// What a kill of a takeover by use leaves: the record, before the list.
		t.Run(h+", killed before the list", func(t *testing.T) {
			m := movedProject(t, h)
			m.ok(t, useArgs(h, m.to, "")...)
			editGlobalList(t, m.env, m.from)
			m.ok(t, useArgs(h, m.to, "")...)
			want := []string{m.from, m.to}
			slices.Sort(want)
			if got := m.listed(t); !slices.Equal(got, want) {
				t.Errorf("listed %q", got)
			}
			editGlobalList(t, m.env, m.from)
			m.ok(t, offArgs(h, m.to)...)
			m.off(t, m.to)
		})
		t.Run(h+", killed after the record was removed", func(t *testing.T) {
			m := movedProject(t, h)
			m.ok(t, offArgs(h, m.to)...)
			editGlobalList(t, m.env, m.from)
			m.ok(t, offArgs(h, m.to)...)
			m.off(t, m.to)
		})
	}
	// A kill between the file removals: the marks are there and run switches
	// what is left off.
	t.Run("codex, killed part way through the files", func(t *testing.T) {
		m := movedProject(t, "codex")
		m.ok(t, "use", "product-owner", "--global", "--harness", "codex")
		remove(t, copied(m.to, "tech-shape", "SKILL.md"))
		remove(t, copied(m.to, "decision-record"))
		c := m.codexRun(m.to)
		off, _ := c.both(t, m.to, "product-owner")
		allOff(t, off, copied(m.to, "rig-crew-tech-lead", "SKILL.md"))
		m.ok(t, offArgs("codex", m.to)...)
		if exists(copied(m.to, "rig-crew-tech-lead")) || len(records(t, m.to)) != 0 || len(m.listed(t)) != 0 {
			t.Errorf("left: %q", m.listed(t))
		}
	})
	t.Run("claude, a file edited", func(t *testing.T) {
		m := movedProject(t, "claude")
		rule := filepath.Join(m.to, ".claude", "rules", "rig-crew", "lead-lead-paths.md")
		if !exists(rule) {
			t.Fatalf("no rule at %s: %v", rule, records(t, m.to))
		}
		writeFile(t, rule, "mine")
		m.refused(t, 1, []string{showText(rule), "modified"}, offArgs("claude", m.to)...)
	})
}

// sameAsDry runs args as a dry run, which writes nothing, and then for real.
func (m *moved) sameAsDry(t *testing.T, args []string) int {
	t.Helper()
	before := m.all(t)
	dryCode, dryOut, dryErr := m.run(append(args, "--dry-run")...)
	if after := m.all(t); !reflect.DeepEqual(before, after) {
		t.Fatalf("%v: the dry run wrote", args)
	}
	code, out, errs := m.run(args...)
	for _, only := range []string{"activation recorded, no files changed\n", "activation removed, no files changed\n"} {
		out = strings.Replace(out, only, "", 1)
	}
	if code != dryCode || out != dryOut || errs != dryErr {
		t.Fatalf("%v: dry %d %q %q\nreal %d %q %q", args, dryCode, dryOut, dryErr, code, out, errs)
	}
	return code
}

func TestMoved_DryRunIsTheSame(t *testing.T) {
	for _, h := range bothHarnesses {
		for row, make := range map[string]func(t *testing.T) *moved{
			"1": func(t *testing.T) *moved { return movedProject(t, h) },
			"2": func(t *testing.T) *moved {
				m := newMoved(t, h)
				copyTree(t, m.from, m.to)
				m.proj = m.to
				return m
			},
			"3": func(t *testing.T) *moved {
				m := movedProject(t, h)
				writeFile(t, recordFile(m.to), "{")
				return m
			},
		} {
			for cmd, args := range map[string]func(m *moved) []string{
				"use":         func(m *moved) []string { return useArgs(h, m.to, "") },
				"use another": func(m *moved) []string { return useArgs(h, m.to, otherProfile(h)) },
				"off":         func(m *moved) []string { return offArgs(h, m.to) },
			} {
				t.Run(h+", row "+row+", "+cmd, func(t *testing.T) {
					m := make(t)
					want := 1
					if row == "1" {
						want = 0
					}
					if code := m.sameAsDry(t, args(m)); code != want {
						t.Fatalf("code=%d", code)
					}
				})
			}
		}
	}
}

// Rows 4, 5 and 7: as today.
func TestMoved_DryRunAsToday(t *testing.T) {
	for _, h := range bothHarnesses {
		other := map[string]string{"claude": "codex", "codex": "claude"}[h]
		for row, make := range map[string]func(t *testing.T) *moved{
			"4": func(t *testing.T) *moved {
				m := newMoved(t, h)
				editGlobalList(t, m.env)
				return m
			},
			"5": func(t *testing.T) *moved { return newMoved(t, h) },
			"7": func(t *testing.T) *moved { return newMoved(t, other) },
		} {
			for _, off := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, row %s, off %v", h, row, off), func(t *testing.T) {
					m := make(t)
					args := useArgs(h, m.from, "")
					if off {
						args = offArgs(h, m.from)
					}
					m.to = m.from
					if code := m.sameAsDry(t, args); code != 0 {
						t.Fatalf("code=%d", code)
					}
				})
			}
		}
	}
}

// The refusals of a project that did not move see the recorded copies of a moved one.
func TestMoved_UsersFolderStillRefused(t *testing.T) {
	for _, broken := range []bool{false, true} {
		m := movedProject(t, "codex")
		if broken {
			// The command's own read fails then, and D's record is read by itself.
			another := repository(t)
			m.ok(t, "use", "lead", "--project", another)
			writeFile(t, recordFile(another), "{")
		}
		remove(t, copied(m.to, "tech-shape", ownMark))
		for _, args := range [][]string{useArgs("codex", m.to, ""), offArgs("codex", m.to)} {
			for _, extra := range [][]string{nil, {"--dry-run"}} {
				errs := m.refused(t, 1, []string{"now your own"}, append(slices.Clone(args), extra...)...)
				if got := listedPaths(errs); !slices.Equal(got, []string{copied(m.to, "tech-shape")}) {
					t.Fatalf("broken=%v: listed %q", broken, got)
				}
			}
		}
	}
}

// A planted record of the other harness names a workflow that is not in the
// folder of workflows. Reading that folder, or through that link, would fail.
func TestMoved_OtherRecordsWorkflowElsewhere(t *testing.T) {
	for _, h := range bothHarnesses {
		other := map[string]string{"claude": "codex", "codex": "claude"}[h]
		for cmd, args := range map[string]func(h, dir string) []string{
			"use": func(h, dir string) []string { return useArgs(h, dir, "") },
			"off": offArgs,
		} {
			for _, linked := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, %s, link %v", h, cmd, linked), func(t *testing.T) {
					do := func(plant bool) (string, *moved) {
						m := movedProject(t, "claude", "codex")
						private := filepath.Join(m.home, "private")
						planted := filepath.Join(private, "notes")
						if err := os.MkdirAll(planted, 0o755); err != nil {
							t.Fatal(err)
						}
						if linked {
							m.symlink(t, t.TempDir(), filepath.Join(private, ownState))
						}
						if plant {
							editRecord(t, m.to, other, func(rec map[string]any) { rec["workflow"] = planted })
						}
						code, out, errs := m.run(args(h, m.to)...)
						said := fmt.Sprintf("%d\n%s\n%s", code, out, errs)
						return strings.NewReplacer(m.to, "NEW", m.from, "OLD", m.home, "HOME").Replace(said), m
					}
					want, _ := do(false)
					got, m := do(true)
					if got != want || !strings.HasPrefix(got, "0\n") {
						t.Fatalf("got %s\nwant %s", got, want)
					}
					rec := records(t, m.to)[ownerOf(other)]
					if rec["project"] != m.to || rec["workflow"] != filepath.Join(m.home, "private", "notes") {
						t.Errorf("the other record: %v", rec)
					}
				})
			}
		}
	}
}

// follow does what the by-hand message says and nothing else.
func (m *moved) follow(t *testing.T, errs string) {
	t.Helper()
	for _, command := range printed(errs) {
		m.ok(t, shellWords(command)[1:]...)
	}
	_, path, ok := strings.Cut(errs, "move the record file out of the project: ")
	if !ok {
		t.Fatalf("no file to move: %s", errs)
	}
	path, _, _ = strings.Cut(path, "\n")
	if path != recordFile(m.to) {
		t.Fatalf("file %q", path)
	}
	rename(t, path, filepath.Join(t.TempDir(), "record"))
	switch {
	case strings.Contains(errs, "remove the entries listed under each settings file"):
		obey(t, errs)
	default:
		moveOut(t, listedPaths(errs))
	}
	if !strings.Contains(errs, "run the command again") {
		t.Fatalf("no way on: %s", errs)
	}
}

// refusedByHand runs use and use --off, which change nothing and say what to clear.
func (m *moved) refusedByHand(t *testing.T, h string) string {
	t.Helper()
	before := m.all(t)
	var said []string
	for _, args := range [][]string{useArgs(h, m.to, ""), offArgs(h, m.to)} {
		for _, extra := range [][]string{nil, {"--dry-run"}, {"--json"}} {
			code, out, errs := m.run(append(slices.Clone(args), extra...)...)
			if code != 1 || !strings.Contains(errs, "nothing is changed") || out != "" {
				t.Fatalf("%v %v: code=%d out=%q err=%q", args, extra, code, out, errs)
			}
			if strings.Contains(errs, "now your own") || strings.Contains(errs, "still there") {
				t.Fatalf("words of another refusal: %s", errs)
			}
			said = append(said, errs)
		}
	}
	if after := m.all(t); !reflect.DeepEqual(before, after) {
		t.Fatal("changed something")
	}
	for _, s := range said[1:] {
		if s != said[0] {
			t.Fatalf("two messages:\n%s\n%s", said[0], s)
		}
	}
	return said[0]
}

var unproven = map[string]func(t *testing.T, m *moved, h string){
	"the old folder has its record": func(t *testing.T, m *moved, _ string) {
		copyTree(t, m.from, m.to)
		m.proj = m.to
	},
	"the old folder is not listed": func(t *testing.T, m *moved, _ string) {
		m.move(t)
		editGlobalList(t, m.env)
	},
	"another home": func(t *testing.T, m *moved, h string) {
		m.move(t)
		other := t.TempDir()
		editRecord(t, m.to, h, func(rec map[string]any) { rec["home"] = other })
	},
	// Its files are under this folder, and still it accounts for none of them.
	"another home, not moved": func(t *testing.T, m *moved, h string) {
		m.to = m.from
		other := t.TempDir()
		editRecord(t, m.from, h, func(rec map[string]any) { rec["home"] = other })
	},
	"a root elsewhere": func(t *testing.T, m *moved, h string) {
		m.move(t)
		editRecord(t, m.to, h, func(rec map[string]any) {
			rec["root"] = filepath.Join(m.from, "deeper", filepath.Base(rec["root"].(string)))
		})
	},
	"not JSON": func(t *testing.T, m *moved, _ string) {
		m.move(t)
		writeFile(t, recordFile(m.to), "{")
	},
	"a null record": func(t *testing.T, m *moved, h string) {
		m.move(t)
		writeFile(t, recordFile(m.to), `{"version":2,"owners":{"`+ownerOf(h)+`":null}}`)
	},
}

func TestMoved_ClearByHandThenUse(t *testing.T) {
	for _, h := range bothHarnesses {
		other := map[string]string{"claude": "codex", "codex": "claude"}[h]
		for name, make := range unproven {
			for _, with := range [][]string{{h}, {h, other}} {
				t.Run(h+", "+name+", "+strings.Join(with, " and "), func(t *testing.T) {
					m := newMoved(t, with...)
					make(t, m, h)
					errs := m.refusedByHand(t, h)
					// A sound record of the other harness is switched off first.
					var want []string
					sound := len(with) == 2 && (strings.HasPrefix(name, "another home") || name == "a root elsewhere")
					if sound {
						want = []string{"rig-crew " + strings.Join(append([]string{"use", "--off", "--project", quoteArg(m.to)}, flagOf(other)...), " ")}
					}
					wantPrinted(t, errs, want...)
					if h == "claude" && name != "" && !strings.Contains(errs, "enabledPlugins: "+plugin("lead")) {
						t.Fatalf("no entries: %s", errs)
					}
					if h == "codex" && !slices.Contains(listedPaths(errs), copied(m.to, "tech-shape")) {
						t.Fatalf("no copies: %s", errs)
					}
					m.follow(t, errs)
					m.ok(t, useArgs(h, m.to, "")...)
					m.ok(t, offArgs(h, m.to)...)
				})
			}
		}
	}
	// A record with no file does not account for entries it cannot have.
	t.Run("claude, a record that lists no files", func(t *testing.T) {
		m := newMoved(t)
		m.ok(t, "use", "owner", "--project", m.from)
		unproven["the old folder is not listed"](t, m, "claude")
		errs := m.refusedByHand(t, "claude")
		if !strings.Contains(errs, "enabledPlugins: "+plugin("owner")) {
			t.Fatalf("no entries: %s", errs)
		}
		m.follow(t, errs)
		m.ok(t, "use", "owner", "--project", m.to)
		m.ok(t, offArgs("claude", m.to)...)
	})
	t.Run("before the checks of packs, and with another manifest broken", func(t *testing.T) {
		m := newMoved(t, "codex")
		another := repository(t)
		m.ok(t, "use", "lead", "--project", another)
		writeFile(t, recordFile(another), "{")
		unproven["the old folder has its record"](t, m, "codex")
		for _, args := range [][]string{useArgs("codex", m.to, "no-such-profile"), offArgs("codex", m.to)} {
			code, _, errs := m.run(args...)
			if code != 1 || !strings.Contains(errs, "move the record file out of the project: "+recordFile(m.to)) {
				t.Fatalf("%v: code=%d err=%q", args, code, errs)
			}
		}
	})
	// Row 6: its own error, and no advice to move it.
	for name, make := range map[string]func(t *testing.T, m *moved){
		"another version": func(t *testing.T, m *moved) { writeFile(t, recordFile(m.to), `{"version":9}`) },
		"a linked record": func(t *testing.T, m *moved) {
			away := filepath.Join(t.TempDir(), "record")
			rename(t, recordFile(m.to), away)
			m.symlink(t, away, recordFile(m.to))
		},
		"a linked state folder": func(t *testing.T, m *moved) {
			away := filepath.Join(t.TempDir(), "state")
			rename(t, filepath.Join(m.to, ownState), away)
			m.symlink(t, away, filepath.Join(m.to, ownState))
		},
	} {
		for _, h := range bothHarnesses {
			t.Run(h+", "+name, func(t *testing.T) {
				m := movedProject(t, h)
				make(t, m)
				before := m.all(t)
				for _, args := range [][]string{useArgs(h, m.to, ""), offArgs(h, m.to)} {
					for _, extra := range [][]string{nil, {"--dry-run"}} {
						code, _, errs := m.run(append(slices.Clone(args), extra...)...)
						if code != 1 || strings.Contains(errs, "move the record file") {
							t.Fatalf("%v %v: code=%d err=%q", args, extra, code, errs)
						}
					}
				}
				if !reflect.DeepEqual(before, m.all(t)) {
					t.Fatal("changed something")
				}
			})
		}
	}
}

// caseless reports a disk that does not tell letter case apart.
func caseless(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a"), "")
	return exists(filepath.Join(dir, "A"))
}

func TestMoved_WhereTheOldFolderIs(t *testing.T) {
	// works checks row 1 for both commands, and that the old folder is left alone.
	works := func(t *testing.T, h string, make func(t *testing.T) *moved) {
		t.Helper()
		for _, off := range []bool{false, true} {
			m := make(t)
			var old map[string]string
			if exists(m.from) && !within(m.to, m.from) && !within(m.from, m.to) {
				old = snapshot(t, m.from)
			}
			if off {
				if code := m.sameAsDry(t, offArgs(h, m.to)); code != 0 {
					t.Fatalf("off: code=%d", code)
				}
				m.off(t, m.to)
			} else {
				if code := m.sameAsDry(t, useArgs(h, m.to, "")); code != 0 {
					t.Fatalf("use: code=%d", code)
				}
				if rec := records(t, m.to)[ownerOf(h)]; rec["project"] != m.to {
					t.Errorf("record names %v", rec["project"])
				}
			}
			if slices.Contains(m.listed(t), m.from) {
				t.Errorf("off=%v: still listed", off)
			}
			if old != nil && !reflect.DeepEqual(old, snapshot(t, m.from)) {
				t.Error("changed the old folder")
			}
		}
	}
	// stops checks a refusal of both commands that gives no by-hand advice.
	stops := func(t *testing.T, h string, m *moved, path string) {
		t.Helper()
		for _, args := range [][]string{useArgs(h, m.to, ""), offArgs(h, m.to), append(useArgs(h, m.to, ""), "--dry-run"), append(offArgs(h, m.to), "--dry-run")} {
			code, out, errs := m.run(args...)
			if code != 1 || out != "" || !strings.Contains(errs, path) || strings.Contains(errs, "move the record file") {
				t.Fatalf("%v: code=%d out=%q err=%q", args, code, out, errs)
			}
		}
		if len(records(t, m.to)) != 1 || records(t, m.to)[ownerOf(h)]["project"] != m.from {
			t.Fatalf("record %v", records(t, m.to))
		}
	}
	for _, h := range bothHarnesses {
		other := map[string]string{"claude": "codex", "codex": "claude"}[h]
		t.Run(h+", gone", func(t *testing.T) {
			works(t, h, func(t *testing.T) *moved { return movedProject(t, h) })
		})
		t.Run(h+", on a drive that is not there", func(t *testing.T) {
			works(t, h, func(t *testing.T) *moved {
				m := movedProject(t, h)
				gone := filepath.Join(realPath(t, t.TempDir()), "not", "mounted")
				editRecord(t, m.to, h, func(rec map[string]any) {
					rec["project"], rec["root"] = gone, filepath.Join(gone, filepath.Base(rec["root"].(string)))
				})
				wf := filepath.Join(m.home, ".rig", "workflows", ownState, "manifest.json")
				if exists(wf) {
					writeFile(t, wf, strings.ReplaceAll(readFile(t, wf), asJSON(t, m.from), asJSON(t, gone)))
				}
				m.from = gone
				editGlobalList(t, m.env, gone)
				return m
			})
		})
		t.Run(h+", there without a record", func(t *testing.T) {
			works(t, h, func(t *testing.T) *moved {
				m := movedProject(t, h)
				writeFile(t, filepath.Join(m.from, "new.txt"), "a new project")
				return m
			})
		})
		t.Run(h+", a parent of the new folder", func(t *testing.T) {
			works(t, h, func(t *testing.T) *moved {
				m := newMoved(t, h)
				m.to = filepath.Join(m.from, "sub")
				tmp := filepath.Join(t.TempDir(), "tmp")
				rename(t, m.from, tmp)
				rename(t, tmp, m.to)
				m.proj = m.to
				return m
			})
		})
		t.Run(h+", inside the new folder", func(t *testing.T) {
			works(t, h, func(t *testing.T) *moved {
				m := newMoved(t)
				base := filepath.Join(realPath(t, t.TempDir()), "project")
				m.to, m.from = base, filepath.Join(base, "sub")
				rename(t, m.proj, m.from)
				m.ok(t, useArgs(h, m.from, "")...)
				tmp := filepath.Join(t.TempDir(), "tmp")
				rename(t, m.from, tmp)
				remove(t, base)
				rename(t, tmp, base)
				m.proj = base
				return m
			})
		})
		for name, make := range map[string]func(t *testing.T, m *moved){
			"a record of this harness":    func(t *testing.T, m *moved) { m.ok(t, useArgs(h, m.from, "")...) },
			"a record of another harness": func(t *testing.T, m *moved) { m.ok(t, useArgs(other, m.from, "")...) },
			"a record that is not valid":  func(t *testing.T, m *moved) { writeFile(t, recordFile(m.from), "{") },
		} {
			t.Run(h+", there with "+name, func(t *testing.T) {
				m := movedProject(t, h)
				if err := os.MkdirAll(m.from, 0o755); err != nil {
					t.Fatal(err)
				}
				make(t, m)
				m.refusedByHand(t, h)
			})
		}
		for name, make := range map[string]func(t *testing.T, m *moved) string{
			"a file for the state folder": func(t *testing.T, m *moved) string {
				writeFile(t, filepath.Join(m.from, ownState), "x")
				return filepath.Join(m.from, ownState)
			},
			"a file for the folder": func(t *testing.T, m *moved) string {
				writeFile(t, m.from, "x")
				return m.from
			},
			"a linked state folder": func(t *testing.T, m *moved) string {
				target := t.TempDir()
				if err := os.MkdirAll(m.from, 0o755); err != nil {
					t.Fatal(err)
				}
				m.symlink(t, target, filepath.Join(m.from, ownState))
				return filepath.Join(m.from, ownState)
			},
			"no permission": func(t *testing.T, m *moved) string {
				if runtime.GOOS == "windows" || os.Geteuid() == 0 {
					t.Skip("cannot take the permission away")
				}
				state := filepath.Join(m.from, ownState)
				if err := os.MkdirAll(state, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(m.from, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(m.from, 0o755) })
				return state
			},
		} {
			t.Run(h+", cannot be checked: "+name, func(t *testing.T) {
				m := movedProject(t, h)
				stops(t, h, m, make(t, m))
			})
		}
		t.Run(h+", a listed link to the new folder", func(t *testing.T) {
			m := movedProject(t, h)
			m.symlink(t, m.to, m.from)
			m.ok(t, useArgs(h, m.to, "")...)
			if rec := records(t, m.to)[ownerOf(h)]; rec["project"] != m.from {
				t.Errorf("record names %v", rec["project"])
			}
			m.ok(t, offArgs(h, m.to)...)
			if len(records(t, m.to)) != 0 || len(m.listed(t)) != 0 {
				t.Errorf("left: %q", m.listed(t))
			}
		})
		t.Run(h+", a listed link, with another manifest broken", func(t *testing.T) {
			m := movedProject(t, h)
			m.symlink(t, m.to, m.from)
			another := repository(t)
			m.ok(t, "use", "owner", "--project", another)
			writeFile(t, recordFile(another), "{")
			m.ok(t, offArgs(h, m.to)...)
			if len(records(t, m.to)) != 0 {
				t.Error("left")
			}
		})
		t.Run(h+", a link to the new folder that is not listed", func(t *testing.T) {
			m := movedProject(t, h)
			m.symlink(t, m.to, m.from)
			editGlobalList(t, m.env)
			m.refusedByHand(t, h)
		})
		for _, onList := range []bool{true, false} {
			name := map[bool]string{true: "listed", false: "not listed"}[onList]
			t.Run(h+", another spelling, "+name, func(t *testing.T) {
				if !caseless(t) {
					t.Skip("the disk tells letter case apart")
				}
				m := newMoved(t, h)
				m.to = filepath.Join(filepath.Dir(m.from), strings.ToUpper(filepath.Base(m.from)))
				m.move(t)
				if !onList {
					editGlobalList(t, m.env)
					before := records(t, m.to)
					for _, args := range [][]string{useArgs(h, m.to, ""), offArgs(h, m.to)} {
						if code, _, errs := m.run(args...); code != 1 || !strings.Contains(errs, "nothing is changed") {
							t.Fatalf("%v: code=%d err=%q", args, code, errs)
						}
					}
					if !reflect.DeepEqual(before, records(t, m.to)) {
						t.Fatal("changed")
					}
					return
				}
				m.ok(t, useArgs(h, m.to, "")...)
				if rec := records(t, m.to)[ownerOf(h)]; rec["project"] != m.from {
					t.Errorf("record names %v", rec["project"])
				}
				m.ok(t, offArgs(h, m.to)...)
				if len(records(t, m.to)) != 0 {
					t.Error("left")
				}
			})
		}
		t.Run(h+", taken over by another copy", func(t *testing.T) {
			m := newMoved(t, h)
			second := filepath.Join(realPath(t, t.TempDir()), "second")
			copyTree(t, m.from, second)
			m.move(t)
			m.ok(t, useArgs(h, m.to, "")...)
			m.to, m.proj = second, second
			m.refusedByHand(t, h)
		})
	}
}

// What run prints in a moved project gets the user out of it.
func TestMoved_RunNamesTheCommands(t *testing.T) {
	listedMove := func(t *testing.T) *moved {
		m := movedProject(t, "codex")
		editGlobalList(t, m.env, m.from, m.to)
		m.ok(t, "use", "tech-lead", "--global", "--harness", "codex")
		return m
	}
	for i, name := range []string{"use", "use --off"} {
		t.Run("listed, "+name, func(t *testing.T) {
			m := listedMove(t)
			c := m.codexRun(m.to)
			errs := c.stopped(t, m.to, "tech-lead", []string{"lie outside " + showText(m.to)})
			to := quoteArg(m.to)
			wantPrinted(t, errs,
				"rig-crew use tech-lead --project "+to+" --harness codex",
				"rig-crew use --off --project "+to+" --harness codex")
			m.ok(t, shellWords(printed(errs)[i])[1:]...)
			c.started(t, m.to, "tech-lead")
		})
	}
	t.Run("listed, the old folder inside", func(t *testing.T) {
		m := newMoved(t)
		base := filepath.Join(realPath(t, t.TempDir()), "project")
		sub := filepath.Join(base, "sub")
		rename(t, m.proj, sub)
		m.ok(t, useArgs("codex", sub, "")...)
		writeFile(t, recordFile(base), readFile(t, recordFile(sub)))
		remove(t, recordFile(sub))
		m.proj = base
		editGlobalList(t, m.env, base, sub)
		errs := m.codexRun(base).stopped(t, base, "tech-lead", []string{"lie outside " + showText(base)})
		if len(printed(errs)) != 2 {
			t.Fatalf("err %q", errs)
		}
	})
	for what, name := range map[string]string{"a quote": `x" & calc & "y`, "a substitution": "$(calc)"} {
		t.Run("listed, a profile with "+what, func(t *testing.T) {
			m := listedMove(t)
			editRecord(t, m.to, "codex", func(rec map[string]any) {
				rec["activation"].(map[string]any)["profiles"] = []string{"tech-lead", name}
			})
			errs := m.codexRun(m.to).stopped(t, m.to, "tech-lead",
				[]string{"lie outside " + showText(m.to), "run use there with the profile you want"})
			wantPrinted(t, errs, "rig-crew use --off --project "+quoteArg(m.to)+" --harness codex")
			if strings.Contains(errs, "calc") {
				t.Fatalf("err %q", errs)
			}
		})
	}
	t.Run("listed, not a proven move", func(t *testing.T) {
		m := listedMove(t)
		editRecord(t, m.to, "codex", func(rec map[string]any) { rec["home"] = m.to })
		errs := m.codexRun(m.to).stopped(t, m.to, "tech-lead", []string{"lie outside " + showText(m.to)})
		wantPrinted(t, errs)
	})
	t.Run("listed, claude", func(t *testing.T) {
		m := movedProject(t, "claude")
		editGlobalList(t, m.env, m.from, m.to)
		m.claudeSession(t, m.to, "lead")
	})
	t.Run("not listed, codex", func(t *testing.T) {
		m := movedProject(t, "codex")
		m.ok(t, "use", "product-owner", "--global", "--harness", "codex")
		c := m.codexRun(m.to)
		off, errs := c.both(t, m.to, "product-owner")
		allOff(t, off, skillFiles(m.to, leadSkills)...)
		oneReport(t, errs, m.to, false)
		_, command, _ := strings.Cut(reports(errs)[0], "says why it cannot: ")
		m.ok(t, shellWords(command)[1:]...)
		// The global activation keeps the workflow.
		if len(records(t, m.to)) != 0 || len(m.listed(t)) != 0 || exists(copied(m.to, "tech-shape")) {
			t.Fatalf("left: %q", m.listed(t))
		}
		if _, errs = c.both(t, m.to, "product-owner"); len(reports(errs)) != 0 {
			t.Fatalf("still reported: %q", errs)
		}
	})
	t.Run("not listed, claude", func(t *testing.T) {
		m := movedProject(t, "claude")
		_, errs := m.claudeSession(t, m.to, "owner")
		if code, out := m.printed(t, errs, m.to); code != 0 {
			t.Fatalf("code=%d out=%q", code, out)
		}
		m.off(t, m.to)
	})
}

// refreshes are the commands of status's outdated lines.
func refreshes(out string) []string {
	var got []string
	for _, line := range strings.Split(out, "\n") {
		if _, command, ok := strings.Cut(line, "refresh with: "); ok && strings.HasPrefix(line, "outdated ") {
			got = append(got, command)
		}
	}
	return got
}

func (m *moved) statusJSON(t *testing.T, args ...string) statusOut {
	t.Helper()
	out, _ := m.ok(t, append([]string{"status", "--json"}, args...)...)
	var s statusOut
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestMoved_Status(t *testing.T) {
	t.Run("a proven move", func(t *testing.T) {
		m := movedProject(t, "claude", "codex")
		out, _ := m.ok(t, "status", "--project", m.to)
		if strings.Count(out, "recorded for "+m.from) != 2 || strings.Contains(out, "unrecorded ") {
			t.Fatalf("status: %s", out)
		}
		if !strings.Contains(out, "stale "+m.from+": its record is gone; if the folder was moved, use in the new place takes it over") {
			t.Fatalf("stale: %s", out)
		}
		commands := refreshes(out)
		to := quoteArg(m.to)
		want := []string{"rig-crew use lead --project " + to, "rig-crew use tech-lead --project " + to + " --harness codex"}
		if !slices.Equal(commands, want) {
			t.Fatalf("commands %q, want %q\n%s", commands, want, out)
		}
		s := m.statusJSON(t, "--project", m.to)
		if len(s.Projects) != 2 || s.Projects[0].RecordedFor != m.from || s.Projects[1].RecordedFor != m.from || len(s.Outdated) != 2 {
			t.Fatalf("json %+v", s)
		}
		for _, command := range commands {
			m.ok(t, shellWords(command)[1:]...)
		}
		out, _ = m.ok(t, "status")
		for _, w := range []string{"recorded for", "outdated", "stale"} {
			if strings.Contains(out, w) {
				t.Errorf("%q: %s", w, out)
			}
		}
		if s = m.statusJSON(t); len(s.Projects) != 2 || s.Projects[0].RecordedFor != "" || len(s.Stale) != 0 {
			t.Fatalf("json %+v", s)
		}
	})
	t.Run("a stale project, taken over in the new place", func(t *testing.T) {
		m := movedProject(t, "codex")
		out, _ := m.ok(t, "status")
		if !strings.Contains(out, "if the folder was moved, use in the new place takes it over") {
			t.Fatalf("status: %s", out)
		}
		m.ok(t, useArgs("codex", m.to, "")...)
		if out, _ = m.ok(t, "status"); strings.Contains(out, "\nstale ") {
			t.Fatalf("status: %s", out)
		}
	})
	for _, h := range bothHarnesses {
		for name, make := range unproven {
			if name == "not JSON" || name == "a null record" {
				continue
			}
			t.Run(h+", "+name, func(t *testing.T) {
				m := newMoved(t, h)
				make(t, m, h)
				s := m.statusJSON(t, "--project", m.to)
				var reason string
				for _, o := range s.Outdated {
					if o.Project == m.to {
						reason = o.Reason
						if o.Command != "" {
							t.Errorf("command %q", o.Command)
						}
					}
				}
				for _, w := range []string{recordFile(m.to), "rig-crew use there tells what to clear"} {
					if !strings.Contains(reason, w) {
						t.Fatalf("reason %q lacks %q", reason, w)
					}
				}
				out, _ := m.ok(t, "status", "--project", m.to)
				if !strings.Contains(out, recordFile(m.to)) {
					t.Fatalf("status: %s", out)
				}
				if !strings.HasPrefix(name, "another home") && !strings.Contains(out, "recorded for "+m.from) {
					t.Fatalf("status: %s", out)
				}
				// Doing what it says: use there, and then what use says.
				code, _, errs := m.run(useArgs(h, m.to, "")...)
				if code != 1 {
					t.Fatalf("code=%d err=%q", code, errs)
				}
				m.follow(t, errs)
				m.ok(t, useArgs(h, m.to, "")...)
				if s = m.statusJSON(t, "--project", m.to); len(s.Outdated) != 0 || s.Projects[0].RecordedFor != "" {
					t.Fatalf("json %+v", s)
				}
			})
		}
	}
}
