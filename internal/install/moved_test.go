package install

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/plan"
)

// movedEnv is a home, and a project that was activated at from and is now at to.
type movedEnv struct {
	env
	from, to string
}

var movedDirs = map[string]string{"claude": ".claude", "codex": ".agents"}

func ownerFor(h string) string { return "activation:project:" + h }

const movedRule = `"Bash(ls)"`

// activation is the plan of one harness in the project at dir: two copies with
// their marks, a settings entry and a workflow that both harnesses share.
func (m movedEnv) activation(dir, h string) plan.Plan {
	root := filepath.Join(dir, movedDirs[h])
	p := plan.Plan{Harness: h, Owner: ownerFor(h), Root: root, StateDir: filepath.Join(dir, stateDir),
		Scope:      plan.Scope{Base: dir, Home: m.home},
		Activation: &plan.Activation{Harness: h, Level: LevelProject, Packs: []string{h}},
		Workflow:   &plan.WorkflowFile{Path: m.workflow(), Data: []byte(`{"name":"w"}`)},
		Merges: []plan.JSONMerge{{Path: filepath.Join(root, "settings.json"),
			Append: []plan.Entry{{Key: []string{"permissions", "allow"}, Value: "Bash(rig task)"}}}},
	}
	for _, rel := range sortedKeys(removalFiles) {
		data := removalFiles[rel]
		p.Files = append(p.Files, plan.File{Path: filepath.Join(root, filepath.FromSlash(rel)), Data: []byte(data)})
	}
	return p
}

func (m movedEnv) workflow() string { return filepath.Join(m.home, ".rig", "workflows", "w.json") }

func (m movedEnv) sd() string { return filepath.Join(m.to, stateDir) }

func (m movedEnv) oldRecord() string { return filepath.Join(m.from, stateDir, "manifest.json") }

func realDirOf(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func newMovedEnv(t *testing.T, harnesses ...string) movedEnv {
	t.Helper()
	m := movedEnv{env: newEnv(t), from: filepath.Join(realDirOf(t), "old"), to: filepath.Join(realDirOf(t), "new")}
	for _, h := range harnesses {
		m.write(filepath.Join(m.from, movedDirs[h], "settings.json"), `{"permissions":{"allow":[`+movedRule+`]}}`)
		m.apply(m.activation(m.from, h))
	}
	if err := os.Rename(m.from, m.to); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m movedEnv) removeOwner(h string, o Options) (Result, error) {
	return Remove(context.Background(), m.home, m.sd(), ownerFor(h), o)
}

func (m movedEnv) applyOwner(h string, o Options) (Result, error) {
	return Apply(context.Background(), m.activation(m.to, h), o)
}

// files is everything under the home and the two folders.
func (m movedEnv) files() map[string]string {
	out := map[string]string{}
	for _, root := range []string{m.home, m.from, m.to} {
		if fi, err := os.Lstat(root); err == nil && fi.IsDir() {
			for k, v := range tree(m.t, root) {
				out[k] = v
			}
		}
	}
	return out
}

func (m movedEnv) listed() []string {
	m.t.Helper()
	if !exists(m.gman()) {
		return nil
	}
	return readV2(m.t, m.env, m.gman()).Projects
}

func (m movedEnv) list(projects ...string) {
	m.t.Helper()
	man := readV2(m.t, m.env, m.gman())
	man.Projects = projects
	m.writeJSON(m.gman(), man)
}

func (m movedEnv) writeJSON(path string, v any) {
	m.t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		m.t.Fatal(err)
	}
	m.write(path, string(b))
}

// edit changes the record of one harness in the moved project.
func (m movedEnv) edit(h string, edit func(r *roleRec)) {
	m.t.Helper()
	path := filepath.Join(m.sd(), "manifest.json")
	man := readV2(m.t, m.env, path)
	edit(man.Owners[ownerFor(h)])
	m.writeJSON(path, man)
}

// named checks that the record of h names the new folder.
func (m movedEnv) named(h string) {
	m.t.Helper()
	r := readV2(m.t, m.env, filepath.Join(m.sd(), "manifest.json")).Owners[ownerFor(h)]
	if r == nil || r.Project != m.to || r.Root != filepath.Join(m.to, movedDirs[h]) || r.Home != m.home {
		m.t.Fatalf("record %+v", r)
	}
}

// noTrace checks that nothing names the old folder.
func (m movedEnv) noTrace() {
	m.t.Helper()
	quoted, err := json.Marshal(m.from)
	if err != nil {
		m.t.Fatal(err)
	}
	for p, data := range m.files() {
		if strings.Contains(data, m.from) || strings.Contains(data, strings.Trim(string(quoted), `"`)) {
			m.t.Errorf("%s names the old folder: %s", p, data)
		}
	}
}

// gone checks that nothing of the activations is left but the user's own entry.
func (m movedEnv) gone(harnesses ...string) {
	m.t.Helper()
	for _, h := range harnesses {
		root := filepath.Join(m.to, movedDirs[h])
		for rel := range removalFiles {
			if p := filepath.Join(root, filepath.FromSlash(rel)); exists(p) {
				m.t.Errorf("left %s", p)
			}
		}
		if s := m.read(filepath.Join(root, "settings.json")); strings.Contains(s, "rig ") || !strings.Contains(s, "Bash(ls)") {
			m.t.Errorf("settings %s", s)
		}
	}
	for _, p := range []string{m.gman(), m.workflow(), filepath.Join(m.sd(), "manifest.json")} {
		if exists(p) {
			m.t.Errorf("left %s", p)
		}
	}
}

func TestMoved_ApplyTakesOver(t *testing.T) {
	for h := range movedDirs {
		t.Run(h, func(t *testing.T) {
			m := newMovedEnv(t, h)
			before := m.files()
			dry, err := m.applyOwner(h, Options{DryRun: true})
			if err != nil || !dry.Changed || !reflect.DeepEqual(before, m.files()) {
				t.Fatalf("dry %+v, %v", dry, err)
			}
			res, err := m.applyOwner(h, Options{})
			if err != nil || !reflect.DeepEqual(res.Actions, dry.Actions) {
				t.Fatalf("%+v, %v", res, err)
			}
			m.named(h)
			if got := m.listed(); !slices.Equal(got, []string{m.to}) {
				t.Fatalf("listed %q", got)
			}
			m.noTrace()
			if again, err := m.applyOwner(h, Options{}); err != nil || again.Changed {
				t.Fatalf("again %+v, %v", again, err)
			}
		})
		t.Run(h+", listed already", func(t *testing.T) {
			m := newMovedEnv(t, h)
			m.list(m.to, m.from)
			if _, err := m.applyOwner(h, Options{}); err != nil {
				t.Fatal(err)
			}
			if got := m.listed(); !slices.Equal(got, []string{m.to}) {
				t.Fatalf("listed %q", got)
			}
		})
		t.Run(h+", a file edited", func(t *testing.T) {
			m := newMovedEnv(t, h)
			m.write(filepath.Join(m.to, movedDirs[h], "keep.md"), "mine")
			before := m.files()
			var conflict *ConflictError
			if _, err := m.applyOwner(h, Options{}); !errors.As(err, &conflict) || !reflect.DeepEqual(before, m.files()) {
				t.Fatalf("%v", err)
			}
		})
	}
}

func TestMoved_RemoveTakesOver(t *testing.T) {
	for h := range movedDirs {
		for _, listed := range []bool{false, true} {
			t.Run(h, func(t *testing.T) {
				m := newMovedEnv(t, h)
				if listed {
					m.list(m.to, m.from)
				}
				before := m.files()
				dry, err := m.removeOwner(h, Options{DryRun: true})
				if err != nil || !reflect.DeepEqual(before, m.files()) {
					t.Fatalf("dry %v", err)
				}
				res, err := m.removeOwner(h, Options{})
				if err != nil || !reflect.DeepEqual(res.Actions, dry.Actions) {
					t.Fatalf("%+v, %v", res, err)
				}
				m.gone(h)
				m.noTrace()
			})
		}
	}
}

func TestMoved_TwoHarnessesEitherOrder(t *testing.T) {
	for _, order := range [][]string{{"claude", "codex"}, {"codex", "claude"}} {
		first, second := order[0], order[1]
		t.Run("apply "+first+" first", func(t *testing.T) {
			m := newMovedEnv(t, "claude", "codex")
			if _, err := m.applyOwner(first, Options{}); err != nil {
				t.Fatal(err)
			}
			m.named(first)
			m.named(second)
			m.noTrace()
			if res, err := m.applyOwner(second, Options{}); err != nil || res.Changed {
				t.Fatalf("%+v, %v", res, err)
			}
		})
		t.Run("remove "+first+" first", func(t *testing.T) {
			m := newMovedEnv(t, "claude", "codex")
			if _, err := m.removeOwner(first, Options{}); err != nil {
				t.Fatal(err)
			}
			m.named(second)
			if got := m.listed(); !slices.Equal(got, []string{m.to}) {
				t.Fatalf("listed %q", got)
			}
			m.noTrace()
			if _, err := m.removeOwner(second, Options{}); err != nil {
				t.Fatal(err)
			}
			m.gone(first, second)
		})
	}
	// A record that names the old folder under another home is no proven move,
	// so it is left, and the old folder stays listed for it.
	t.Run("the other record is not proven", func(t *testing.T) {
		m := newMovedEnv(t, "claude", "codex")
		m.edit("codex", func(r *roleRec) { r.Home = m.to })
		if _, err := m.applyOwner("claude", Options{}); err != nil {
			t.Fatal(err)
		}
		r := readV2(t, m.env, filepath.Join(m.sd(), "manifest.json")).Owners[ownerFor("codex")]
		want := []string{m.from, m.to}
		slices.Sort(want)
		if r.Project != m.from || !slices.Equal(m.listed(), want) {
			t.Fatalf("record %+v, listed %q", r, m.listed())
		}
	})
}

func TestMoved_WorkflowReferenceFollows(t *testing.T) {
	refs := func(m movedEnv) []wfRef {
		var w wfManifest
		if err := json.Unmarshal([]byte(m.read(manifestPath(filepath.Dir(m.workflow())))), &w); err != nil {
			t.Fatal(err)
		}
		return w.Refs
	}
	want := func(m movedEnv, harnesses ...string) []wfRef {
		var out []wfRef
		for _, h := range harnesses {
			out = append(out, wfRef{Name: "w.json", Root: filepath.Join(m.to, movedDirs[h]), Role: ownerFor(h)})
		}
		sortRefs(out)
		return out
	}
	t.Run("both", func(t *testing.T) {
		m := newMovedEnv(t, "claude", "codex")
		if _, err := m.applyOwner("claude", Options{}); err != nil {
			t.Fatal(err)
		}
		if got := refs(m); !reflect.DeepEqual(got, want(m, "claude", "codex")) {
			t.Fatalf("refs %v", got)
		}
		if _, err := m.removeOwner("claude", Options{}); err != nil {
			t.Fatal(err)
		}
		if got := refs(m); !reflect.DeepEqual(got, want(m, "codex")) || !exists(m.workflow()) {
			t.Fatalf("refs %v", got)
		}
	})
	t.Run("the new reference is there already", func(t *testing.T) {
		m := newMovedEnv(t, "claude")
		wmp := manifestPath(filepath.Dir(m.workflow()))
		var w wfManifest
		if err := json.Unmarshal([]byte(m.read(wmp)), &w); err != nil {
			t.Fatal(err)
		}
		w.Refs = append(w.Refs, want(m, "claude")...)
		m.writeJSON(wmp, w)
		if _, err := m.applyOwner("claude", Options{}); err != nil {
			t.Fatal(err)
		}
		if got := refs(m); !reflect.DeepEqual(got, want(m, "claude")) {
			t.Fatalf("refs %v", got)
		}
	})
}

// unprovenCases make a moved record one that no run may take over.
var unprovenCases = map[string]func(t *testing.T, m movedEnv){
	"the old record is there": func(t *testing.T, m movedEnv) { m.write(m.oldRecord(), "{") },
	"the old folder is not listed": func(t *testing.T, m movedEnv) {
		m.list(filepath.Join(m.from, "x"))
	},
	"another home": func(t *testing.T, m movedEnv) { m.edit("claude", func(r *roleRec) { r.Home = m.to }) },
	"no home":      func(t *testing.T, m movedEnv) { m.edit("claude", func(r *roleRec) { r.Home = "" }) },
	"a root deeper": func(t *testing.T, m movedEnv) {
		m.edit("claude", func(r *roleRec) { r.Root = filepath.Join(m.from, "x", ".claude") })
	},
	"a root that is the state folder": func(t *testing.T, m movedEnv) {
		m.edit("claude", func(r *roleRec) { r.Root = filepath.Join(m.from, stateDir) })
	},
	"a project that is not clean": func(t *testing.T, m movedEnv) {
		p := m.from + string(filepath.Separator) + "."
		m.edit("claude", func(r *roleRec) { r.Project = p })
		m.list(p)
	},
	"a file for the old state folder": func(t *testing.T, m movedEnv) { m.write(filepath.Join(m.from, stateDir), "x") },
	"a linked old state folder": func(t *testing.T, m movedEnv) {
		target := t.TempDir()
		if err := os.MkdirAll(m.from, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(m.from, stateDir)); err != nil {
			t.Skipf("cannot make a symlink: %v", err)
		}
	},
}

func TestMoved_UnprovenIsRefused(t *testing.T) {
	for name, make := range unprovenCases {
		t.Run(name, func(t *testing.T) {
			m := newMovedEnv(t, "claude")
			make(t, m)
			before := m.files()
			for what, do := range map[string]func(string, Options) (Result, error){"apply": m.applyOwner, "remove": m.removeOwner} {
				for _, dry := range []bool{true, false} {
					_, err := do("claude", Options{DryRun: dry})
					if err == nil {
						t.Fatalf("%s: no error", what)
					}
					if strings.Contains(name, "old state folder") && !strings.Contains(err.Error(), filepath.Join(m.from, stateDir)) {
						t.Fatalf("%s: %v does not name the path", what, err)
					}
				}
			}
			if !reflect.DeepEqual(before, m.files()) {
				t.Fatal("changed something")
			}
		})
	}
}

func TestMoved_ChangedUnderLock(t *testing.T) {
	changes := map[string]func(m movedEnv){
		"the old record comes back": func(m movedEnv) { m.write(m.oldRecord(), `{"version":2,"owners":{}}`) },
		"the old folder leaves the list": func(m movedEnv) {
			m.list(filepath.Join(m.from, "x"))
		},
	}
	for name, change := range changes {
		for when, opts := range map[string]func(func()) Options{
			"before the read": func(f func()) Options { return Options{afterManifestRead: f} },
			"under the lock":  func(f func()) Options { return Options{beforeRecheck: f} },
		} {
			for what, do := range map[string]func(movedEnv, Options) (Result, error){
				"apply":  func(m movedEnv, o Options) (Result, error) { return m.applyOwner("claude", o) },
				"remove": func(m movedEnv, o Options) (Result, error) { return m.removeOwner("claude", o) },
			} {
				t.Run(what+", "+name+" "+when, func(t *testing.T) {
					m := newMovedEnv(t, "claude")
					var after map[string]string
					_, err := do(m, opts(func() {
						change(m)
						after = m.files()
					}))
					if err == nil || after == nil {
						t.Fatalf("err %v, changed %v", err, after != nil)
					}
					got := m.files()
					// The lock was held when the change was made.
					delete(after, filepath.Join(m.sd(), "lock"))
					delete(after, filepath.Join(m.home, stateDir, "lock"))
					delete(after, filepath.Join(filepath.Dir(m.workflow()), stateDir, "lock"))
					if !reflect.DeepEqual(after, got) {
						t.Fatalf("wrote: %v", got)
					}
				})
			}
		}
	}
}

// A planted record names a folder that is not listed. A link stands where its
// record would be, so that a look there would give a link error.
func TestMoved_OpensNothingUnlisted(t *testing.T) {
	m := newMovedEnv(t, "claude")
	m.list()
	if err := os.MkdirAll(m.from, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(m.from, stateDir)); err != nil {
		t.Skipf("cannot make a symlink: %v", err)
	}
	for what, do := range map[string]func(string, Options) (Result, error){"apply": m.applyOwner, "remove": m.removeOwner} {
		if _, err := do("claude", Options{}); !errors.Is(err, ErrBadActivation) {
			t.Fatalf("%s: %v", what, err)
		}
	}

	// A proven move still removes only what the hashes match.
	m = newMovedEnv(t, "claude")
	mine := filepath.Join(m.to, ".claude", "mine.md")
	m.write(mine, "mine")
	m.edit("claude", func(r *roleRec) {
		r.Files["mine.md"] = hashHex([]byte("not mine"))
		r.Files["../../old/x"] = hashHex([]byte("x"))
	})
	before := m.files()
	var conflict *ConflictError
	if _, err := m.removeOwner("claude", Options{}); !errors.As(err, &conflict) || !reflect.DeepEqual(before, m.files()) {
		t.Fatalf("%v", err)
	}
}

func TestMoved_KilledPartWay(t *testing.T) {
	for what, do := range map[string]func(movedEnv, Options) (Result, error){
		"apply":  func(m movedEnv, o Options) (Result, error) { return m.applyOwner("codex", o) },
		"remove": func(m movedEnv, o Options) (Result, error) { return m.removeOwner("codex", o) },
	} {
		t.Run(what, func(t *testing.T) {
			// Each run has its own folders, so the trees are compared without them.
			rel := func(m movedEnv) map[string]string {
				out := map[string]string{}
				for p, data := range m.files() {
					for name, dir := range map[string]string{"HOME": m.home, "OLD": m.from, "NEW": m.to} {
						quoted, err := json.Marshal(dir)
						if err != nil {
							t.Fatal(err)
						}
						data = strings.ReplaceAll(strings.ReplaceAll(data, strings.Trim(string(quoted), `"`), name), dir, name)
						p = strings.Replace(p, dir, name, 1)
					}
					out[filepath.ToSlash(p)] = strings.ReplaceAll(data, `\\`, "/")
				}
				// The kill leaves the home's state folder that held a lock, and
				// the folders of a workflow that was removed.
				for _, d := range []string{"HOME/.rig-crew", "HOME/.rig/workflows/.rig-crew"} {
					if out[d] == "<dir>" {
						delete(out, d)
					}
				}
				return out
			}
			// entries of the list are compared apart: the old one may stay.
			m := newMovedEnv(t, "codex")
			if _, err := do(m, Options{}); err != nil {
				t.Fatal(err)
			}
			want := rel(m)
			// The folder of this list is not that of the later ones.
			wantListed := strings.ReplaceAll(strings.Join(m.listed(), ","), m.to, "NEW")
			kills := 0
			for n := 1; ; n++ {
				m := newMovedEnv(t, "codex")
				killed, err := killedAt(n, func(o Options) error { _, err := do(m, o); return err })
				if err != nil {
					t.Fatal(err)
				}
				if !killed {
					break
				}
				kills++
				for _, name := range []string{"a", "b"} {
					dir := filepath.Join(m.to, ".agents", "skills", name)
					if (exists(filepath.Join(dir, "SKILL.md")) || exists(filepath.Join(dir, ".gitignore"))) && !exists(filepath.Join(dir, ".rig-crew-copy")) {
						t.Errorf("killed at %d: copy %s has files and no mark", n, name)
					}
				}
				// Never a record of the old folder with that folder off the list.
				if mp := filepath.Join(m.sd(), "manifest.json"); exists(mp) {
					if r := readV2(t, m.env, mp).Owners[ownerFor("codex")]; r.Project == m.from && !slices.Contains(m.listed(), m.from) {
						t.Errorf("killed at %d: a record of the old folder, which is not listed", n)
					}
				}
				for p := range m.files() {
					if filepath.Base(p) == "lock" {
						if err := os.Remove(p); err != nil {
							t.Fatal(err)
						}
					}
				}
				if _, err := do(m, Options{}); err != nil && !errors.Is(err, ErrNotInstalled) {
					t.Fatalf("killed at %d, run again: %v", n, err)
				}
				got := rel(m)
				// The old folder may stay on the list, as a stale entry.
				if slices.Contains(m.listed(), m.from) {
					rest := slices.DeleteFunc(m.listed(), func(p string) bool { return p == m.from })
					gm := "HOME/.rig-crew/manifest.json"
					if _, ok := want[gm]; ok {
						m.list(rest...)
						// Both are the list alone, with the folder of this run named.
						if strings.Join(m.listed(), ",") == strings.ReplaceAll(wantListed, "NEW", m.to) {
							got[gm] = want[gm]
						}
					} else if len(rest) == 0 {
						delete(got, gm)
					}
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("killed at %d, run again: got %v, want %v", n, got, want)
				}
			}
			if kills < 2 {
				t.Fatalf("only %d writes were killed", kills)
			}
		})
	}
}
