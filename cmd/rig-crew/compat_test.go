package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/rigcli"
)

// compatRole is the role each harness is tried with.
var compatRole = map[string]struct{ name, workflow string }{
	"claude": {"developer", "solo"},
	"codex":  {"product-owner", "team-handoff"},
}

var compatHarnesses = []string{"claude", "codex"}

// compatEnv is a codex-ready env with real paths, as the commands record them.
func compatEnv(t *testing.T) *env {
	t.Helper()
	e := newCodexEnv(t)
	t.Setenv("CODEX_HOME", filepath.Join(e.home, ".codex"))
	e.home, e.proj = realPath(t, e.home), realPath(t, e.proj)
	return e
}

func roleArgs(command, harnessName, dir string, extra ...string) []string {
	r := compatRole[harnessName]
	args := []string{command, "--role", r.name, "--harness", harnessName}
	if command != "uninstall" {
		args = append(args, "--workflow", r.workflow)
	}
	return append(append(args, where(dir)...), extra...)
}

func compatUse(profile, harnessName, dir string, extra ...string) []string {
	return append(append([]string{"use", profile, "--harness", harnessName}, where(dir)...), extra...)
}

// levels are the global level, as "", and the project of e.
func (e *env) levels() map[string]string { return map[string]string{"global": "", "project": e.proj} }

func (e *env) both(t *testing.T) map[string]string {
	t.Helper()
	return snapshot(t, e.home, e.proj)
}

func emptyDir(t *testing.T, dir string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range ents {
		removeAll(t, filepath.Join(dir, ent.Name()))
	}
}

// refusedRun runs the printed commands of a refusal.
func (e *env) refusedRun(t *testing.T, errs string) {
	t.Helper()
	commands := printed(errs)
	if len(commands) == 0 {
		t.Fatalf("no command in %q", errs)
	}
	for _, command := range commands {
		e.ok(t, shellWords(command)[1:]...)
	}
}

func TestCompat_SameAsInstallAndUse(t *testing.T) {
	for _, h := range compatHarnesses {
		for level := range compatEnv(t).levels() {
			t.Run(h+" "+level, func(t *testing.T) {
				e := compatEnv(t)
				dir := e.levels()[level]
				e.ok(t, "install", compatRole[h].name, "--harness", h)
				e.ok(t, compatUse(compatRole[h].name, h, dir)...)
				want := e.both(t)
				emptyDir(t, e.home)
				emptyDir(t, e.proj)
				checkIdempotent(t, e, roleArgs("install", h, dir))
				if got := e.both(t); !reflect.DeepEqual(want, got) {
					t.Fatalf("got %v, want %v", got, want)
				}
			})
		}
	}
}

// roleSource is a role pack folder that has no profile of its name.
func roleSource(t *testing.T, name string, requires ...string) string {
	t.Helper()
	return rolePack(t, name, []string{}, requires...)
}

func rolePack(t *testing.T, name string, allow []string, requires ...string) string {
	t.Helper()
	return capPack(t, name, requires, map[string]any{
		"actor": name, "minRig": "0.6.0", "workflows": []string{"solo", "team-handoff"},
		"agents": []string{}, "skills": []string{},
		"rig": map[string]any{"allow": allow, "deny": []string{}}, "shell": map[string]any{"allow": []string{}},
	})
}

// makerArgs is command for the role maker with workflow solo.
func makerArgs(command, harnessName, dir string, extra ...string) []string {
	args := []string{command, "--role", "maker", "--harness", harnessName}
	if command != "uninstall" {
		args = append(args, "--workflow", "solo")
	}
	return append(append(args, where(dir)...), extra...)
}

// needingRole makes the role maker, which requires the pack helper, and its
// profile: added to the home folder, or in an overlay. It gives the flags that
// install then takes.
func needingRole(t *testing.T, e *env, overlay bool) []string {
	t.Helper()
	helper, maker := capPack(t, "helper", nil, nil), roleSource(t, "maker", "helper")
	if !overlay {
		e.ok(t, "pack", "add", helper)
		e.ok(t, "pack", "add", maker)
		userProfile(t, e, "maker", "solo", "helper", "maker")
		return nil
	}
	from := t.TempDir()
	copyTree(t, helper, filepath.Join(from, "packs", "helper"))
	copyTree(t, maker, filepath.Join(from, "packs", "maker"))
	writeFile(t, filepath.Join(from, "profiles", "maker.json"), `{"name":"maker","packs":["maker"],"workflow":"solo"}`)
	return []string{"--from", from}
}

// unrecorded enables, in the settings of dir, a plugin that no record lists.
func unrecorded(t *testing.T, dir string) {
	t.Helper()
	m := map[string]any{}
	if b, err := os.ReadFile(localSettings(dir)); err == nil {
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
	}
	object(m, "enabledPlugins")[plugin("gone")] = true
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, localSettings(dir), string(b))
}

func userProfile(t *testing.T, e *env, name, workflow string, packs ...string) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"name": name, "packs": packs, "workflow": workflow})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(e.home, ownState, "profiles", name+".json"), string(b))
}

func TestCompat_InstallCases(t *testing.T) {
	t.Run("not a role or not its workflow", func(t *testing.T) {
		e := compatEnv(t)
		for _, c := range [][2]string{{"nobody", "solo"}, {"planning-core", "solo"}, {"developer", "team-handoff"}, {"developer", "nope"}} {
			e.refused(t, 1, nil, "install", "--role", c[0], "--harness", "claude", "--workflow", c[1], "--global")
		}
	})

	// Each needs a profile other than the one of the role's name; the printed
	// commands make it and switch it on.
	for name, prepare := range map[string]func(t *testing.T, e *env){
		"no profile":       func(t *testing.T, e *env) {},
		"other packs":      func(t *testing.T, e *env) { userProfile(t, e, "maker", "solo", "maker", "tester") },
		"another workflow": func(t *testing.T, e *env) { userProfile(t, e, "maker", "team-handoff", "maker") },
		"taken names": func(t *testing.T, e *env) {
			userProfile(t, e, "maker", "team-handoff", "maker")
			userProfile(t, e, "maker-solo", "team-handoff", "maker")
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := compatEnv(t)
			e.ok(t, "pack", "add", roleSource(t, "maker"))
			prepare(t, e)
			args := []string{"install", "--role", "maker", "--harness", "codex", "--workflow", "solo", "--project", e.proj}
			errs := e.refused(t, 1, []string{"rig-crew profile new", "rig-crew install maker --harness codex", "rig-crew use "}, args...)
			e.refusedRun(t, errs)
			if !exists(copied(e.proj, "rig-crew-maker", "SKILL.md")) {
				t.Fatal("not active")
			}
		})
	}

	for _, h := range compatHarnesses {
		for _, old := range compatHarnesses {
			for name, at := range map[string]struct{ old, new bool }{
				// old, new: true is the project, false the home folder.
				"global old, global": {false, false}, "global old, project": {false, true}, "project old, project": {true, true},
			} {
				t.Run(h+" beside "+old+" "+name, func(t *testing.T) {
					e := compatEnv(t)
					dirOf := func(project bool) string {
						if project {
							return e.proj
						}
						return ""
					}
					e.oldInstall(t, compatRole[old].name, old, compatRole[old].workflow, dirOf(at.old))
					args := roleArgs("install", h, dirOf(at.new))
					for _, extra := range [][]string{nil, {"--dry-run"}} {
						errs := e.refused(t, 1, []string{oldRoleSays}, append(args, extra...)...)
						wantPrinted(t, errs, "rig-crew uninstall --role "+compatRole[old].name+" --harness "+old+
							strings.Join(append([]string{""}, where(quoted(dirOf(at.old)))...), " "))
					}
					e.refused(t, 1, []string{oldRoleSays}, roleArgs("render", h, dirOf(at.new))...)
					e.refusedRun(t, e.refused(t, 1, nil, args...))
					e.ok(t, args...)
				})
			}
		}

		t.Run(h+" another profile active", func(t *testing.T) {
			for level := range compatEnv(t).levels() {
				e := compatEnv(t)
				dir := e.levels()[level]
				e.pack(t, "one", spec{})
				e.ok(t, "install", "one", "--harness", h)
				e.ok(t, compatUse("one", h, dir)...)
				args := roleArgs("install", h, dir)
				errs := e.refused(t, 1, []string{"use --off"}, args...)
				e.refused(t, 1, []string{"use --off"}, roleArgs("render", h, dir)...)
				e.refusedRun(t, errs)
				e.ok(t, args...)
			}
		})

		t.Run(h+" in the home folder", func(t *testing.T) {
			e := compatEnv(t)
			for _, command := range []string{"install", "render"} {
				e.refused(t, 2, []string{"use --global"}, roleArgs(command, h, e.home)...)
			}
		})
	}

	t.Run("codex pack with agents", func(t *testing.T) {
		e := compatEnv(t)
		for _, command := range []string{"install", "render"} {
			e.refused(t, 1, []string{"agents are not supported"}, command, "--role", "developer", "--harness", "codex", "--workflow", "solo", "--global")
		}
	})

	// A refusal of the use step leaves the pack unstored.
	t.Run("a folder in the way", func(t *testing.T) {
		e := compatEnv(t)
		writeFile(t, copied(e.proj, "discover", "mine.md"), "mine")
		for _, command := range []string{"install", "render"} {
			e.refused(t, 1, []string{"discover"}, roleArgs(command, "codex", e.proj)...)
		}
	})
	t.Run("settings that cannot be merged", func(t *testing.T) {
		e := compatEnv(t)
		writeFile(t, localSettings(e.proj), "{")
		e.refused(t, 1, []string{showText(localSettings(e.proj))}, roleArgs("install", "claude", e.proj)...)
	})

	t.Run("a required pack needs a newer rig", func(t *testing.T) {
		e := compatEnv(t)
		e.ok(t, "pack", "add", capPack(t, "helper", nil, map[string]any{"minRig": "9.0.0"}))
		e.ok(t, "pack", "add", roleSource(t, "maker", "helper"))
		userProfile(t, e, "maker", "solo", "maker")
		for _, h := range compatHarnesses {
			e.refused(t, 1, []string{"9.0.0"}, makerArgs("install", h, e.proj)...)
		}
	})

	t.Run("something no record lists", func(t *testing.T) {
		e := compatEnv(t)
		unrecorded(t, e.proj)
		for _, command := range []string{"install", "render"} {
			e.refused(t, 1, []string{"no record read here lists"}, roleArgs(command, "claude", e.proj)...)
		}
	})

	t.Run("a deny above and projects to refresh", func(t *testing.T) {
		e := compatEnv(t)
		e.ok(t, "pack", "add", rolePack(t, "maker", []string{"task move x"}))
		userProfile(t, e, "maker", "solo", "maker")
		e.pack(t, "strict", spec{deny: []string{"task move"}})
		e.ok(t, "use", "strict", "--global")
		if _, errs := e.ok(t, makerArgs("install", "claude", e.proj)...); !strings.Contains(errs, "report less-specific-deny: ") {
			t.Errorf("no deny report: %q", errs)
		}
		e.ok(t, "use", "--off", "--global")
		if _, errs := e.ok(t, makerArgs("install", "claude", "")...); !strings.Contains(errs, "refresh with: ") {
			t.Errorf("install names no outdated project: %q", errs)
		}
		e.ok(t, "use", "strict", "--project", e.proj)
		if _, errs := e.ok(t, makerArgs("uninstall", "claude", "")...); !strings.Contains(errs, "refresh with: ") {
			t.Errorf("uninstall names no outdated project: %q", errs)
		}
	})

	t.Run("from", func(t *testing.T) {
		e := compatEnv(t)
		from := overlaySkill(t, "Our own discovery.")
		e.ok(t, roleArgs("install", "codex", e.proj, "--from", from)...)
		for _, p := range []string{e.codexDir("product-owner", "skills", "discover", "SKILL.md"), copied(e.proj, "discover", "SKILL.md")} {
			if got := readFile(t, p); !strings.Contains(got, "Our own discovery.") {
				t.Errorf("%s: %q", p, got)
			}
		}
		// Without it, a second install goes back to the shipped content.
		e.ok(t, roleArgs("install", "codex", e.proj)...)
		if got := readFile(t, copied(e.proj, "discover", "SKILL.md")); strings.Contains(got, "Our own discovery.") {
			t.Errorf("kept: %q", got)
		}

		wf := filepath.Join(from, "workflows", "team-handoff.json")
		writeFile(t, wf, `{"name":"team-handoff"}`)
		e.fake.On([]string{"rig", "workflow", "validate", wf, "--json"},
			rigcli.Output{Stdout: []byte(`{"valid":false,"problems":[{"path":"$","message":"broken"}]}`), ExitCode: 1}, nil)
		e.refused(t, 1, []string{"broken"}, roleArgs("install", "codex", e.proj, "--from", from)...)
	})
}

// quoted is dir as a printed command names it.
func quoted(dir string) string {
	if dir == "" {
		return ""
	}
	return quoteArg(dir)
}

// listedBy are the paths that --dry-run and render name.
func listedBy(t *testing.T, e *env, harnessName, dir string) (dry, rendered []string) {
	t.Helper()
	out, _ := e.ok(t, roleArgs("install", harnessName, dir, "--dry-run", "--json")...)
	dry = actionPaths(t, out)
	calls := len(e.fake.Calls)
	out, _ = e.ok(t, roleArgs("render", harnessName, dir, "--json")...)
	if len(e.fake.Calls) != calls {
		t.Errorf("render called rig: %v", e.fake.Calls[calls:])
	}
	var r renderOut
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	rendered = append(rendered, r.Files...)
	for _, m := range r.Merges {
		rendered = append(rendered, m.Path)
	}
	return dry, append(rendered, r.Workflow)
}

func TestCompat_DryRunListsAll(t *testing.T) {
	for level, dir := range compatEnv(t).levels() {
		t.Run("claude values "+level, func(t *testing.T) { sameValues(t, dir) })
	}
	for _, h := range compatHarnesses {
		for level := range compatEnv(t).levels() {
			t.Run(h+" "+level, func(t *testing.T) {
				e := compatEnv(t)
				dir := e.levels()[level]
				before := e.both(t)
				dry, rendered := listedBy(t, e, h, dir)
				if !reflect.DeepEqual(before, e.both(t)) {
					t.Fatal("wrote")
				}
				out, _ := e.ok(t, roleArgs("install", h, dir, "--json")...)
				written := actionPaths(t, out)
				for p, data := range e.both(t) {
					if data != "<dir>" && filepath.Base(p) != "manifest.json" {
						written = append(written, p)
					}
				}
				for _, p := range written {
					if !slices.Contains(dry, p) {
						t.Errorf("the dry run lacks %s", p)
					}
					if !slices.Contains(rendered, p) {
						t.Errorf("render lacks %s", p)
					}
				}
			})
		}
	}
}

// sameValues checks that render, in text and in --json, gives each settings
// value of a Claude Code role as the real run writes it.
func sameValues(t *testing.T, dir string) {
	t.Helper()
	e := compatEnv(t)
	if dir != "" {
		dir = e.proj
	}
	out, _ := e.ok(t, roleArgs("render", "claude", dir, "--json")...)
	var r renderOut
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	text, _ := e.ok(t, roleArgs("render", "claude", dir)...)
	e.ok(t, roleArgs("install", "claude", dir)...)
	var flags, objects int
	for _, m := range r.Merges {
		b, err := os.ReadFile(m.Path)
		if err != nil {
			t.Fatal(err)
		}
		var settings map[string]map[string]any
		if err := json.Unmarshal(b, &settings); err != nil {
			t.Fatal(err)
		}
		for _, entry := range m.Set {
			top, sub, _ := strings.Cut(entry.Key, ".")
			// A string is given as it is, any other value as JSON.
			written := settings[top][sub]
			var got any = entry.Value
			var err error
			if _, plain := written.(string); !plain {
				err = json.Unmarshal([]byte(entry.Value), &got)
			}
			if err != nil || !reflect.DeepEqual(got, written) {
				t.Errorf("%s: render gives %q, written %v", entry.Key, entry.Value, written)
			}
			if want := "  set " + entry.Key + " " + entry.Value + "\n"; !strings.Contains(text, want) {
				t.Errorf("the text lacks %q: %s", want, text)
			}
			switch got.(type) {
			case bool:
				flags++
			case map[string]any:
				objects++
			}
		}
	}
	if flags == 0 || objects == 0 {
		t.Errorf("want true and an object: %+v", r.Merges)
	}
}

// offByHand is what stays after use --off, for comparing trees.
func offByHand(e *env, tree map[string]string) map[string]string {
	return noState(tree, e.home, e.proj)
}

func TestCompat_UninstallCases(t *testing.T) {
	uninstallByHand(t)
	for _, h := range compatHarnesses {
		role := compatRole[h].name
		t.Run(h+" active profile", func(t *testing.T) {
			for level := range compatEnv(t).levels() {
				e := compatEnv(t)
				dir := e.levels()[level]
				e.ok(t, "install", role, "--harness", h)
				stored := offByHand(e, e.both(t))
				other := realPath(t, t.TempDir())
				e.ok(t, roleArgs("install", h, other)...)
				kept := snapshot(t, other)
				e.ok(t, roleArgs("install", h, dir)...)
				active := e.both(t)
				e.ok(t, roleArgs("uninstall", h, dir, "--dry-run")...)
				if !reflect.DeepEqual(active, e.both(t)) {
					t.Fatalf("%s: dry run wrote", level)
				}
				out, errs := e.ok(t, roleArgs("uninstall", h, dir, "--json")...)
				var keys map[string]json.RawMessage
				if err := json.Unmarshal([]byte(out), &keys); err != nil || len(keys) != 4 {
					t.Fatalf("%s: json %q %v", level, out, err)
				}
				if want := "rig-crew uninstall " + role; !strings.Contains(out+errs, want) {
					t.Errorf("%s: lacks %q: %s%s", level, want, out, errs)
				}
				if !reflect.DeepEqual(kept, snapshot(t, other)) {
					t.Errorf("%s: the other project changed", level)
				}
				e.ok(t, roleArgs("install", h, other)...)
				e.ok(t, roleArgs("uninstall", h, other)...)
				after := offByHand(e, e.both(t))
				// The list of projects and the workflow folder may stay, empty.
				for _, tree := range []map[string]string{stored, after} {
					for p := range tree {
						if filepath.Base(p) == "manifest.json" || tree[p] == "<dir>" {
							delete(tree, p)
						}
					}
				}
				if !reflect.DeepEqual(stored, after) {
					t.Errorf("%s: got %v, want %v", level, after, stored)
				}
				e.refused(t, 1, []string{"not installed"}, roleArgs("uninstall", h, dir)...)
			}
		})

		t.Run(h+" old install", func(t *testing.T) {
			for level := range compatEnv(t).levels() {
				e := compatEnv(t)
				dir := e.levels()[level]
				r := compatRole[h]
				e.oldInstall(t, r.name, h, r.workflow, dir)
				_, errs := e.ok(t, roleArgs("uninstall", h, dir)...)
				if strings.Contains(errs, "use --off") {
					t.Errorf("%s: %s", level, errs)
				}
				e.refused(t, 1, []string{"not installed"}, roleArgs("uninstall", h, dir)...)
			}
		})

		t.Run(h+" old install beside an active profile", func(t *testing.T) {
			for level := range compatEnv(t).levels() {
				e := compatEnv(t)
				dir := e.levels()[level]
				r := compatRole[h]
				// Recorded only: the old Codex files and a copy cannot both be there.
				c := &clash{env: e}
				c.activate(t, h, dir)
				e.oldInstall(t, r.name, h, r.workflow, dir)
				before := e.state(t).Activations
				_, errs := e.ok(t, roleArgs("uninstall", h, dir)...)
				off := offCommand(level, dir, h)
				if !strings.Contains(errs, off) {
					t.Errorf("%s: lacks %q: %s", level, off, errs)
				}
				if got := e.state(t).Activations; !reflect.DeepEqual(before, got) {
					t.Errorf("%s: the activation changed: %+v", level, got)
				}
			}
		})

		for name, packs := range map[string][]string{"another profile": nil, "more packs": {role, "one"}} {
			t.Run(h+" "+name, func(t *testing.T) {
				for level := range compatEnv(t).levels() {
					e := compatEnv(t)
					dir := e.levels()[level]
					e.pack(t, "one", spec{})
					e.ok(t, "install", "one", role, "--harness", h)
					profile := "one"
					if packs != nil {
						profile = role
						userProfile(t, e, role, compatRole[h].workflow, packs...)
					}
					e.ok(t, compatUse(profile, h, dir)...)
					errs := e.refused(t, 1, []string{"use --off"}, roleArgs("uninstall", h, dir)...)
					wantPrinted(t, errs, offCommand(level, dir, h))
					e.refusedRun(t, errs)
				}
			})
		}

		// The profile that a refusal of install --role tells the user to make.
		t.Run(h+" another profile of the role alone", func(t *testing.T) {
			for level := range compatEnv(t).levels() {
				e := compatEnv(t)
				dir := e.levels()[level]
				e.ok(t, "pack", "add", roleSource(t, "maker"))
				userProfile(t, e, "maker-solo", "solo", "maker")
				e.ok(t, "install", "maker", "--harness", h)
				e.ok(t, compatUse("maker-solo", h, dir)...)
				errs := e.refused(t, 1, []string{"use --off"}, makerArgs("uninstall", h, dir)...)
				wantPrinted(t, errs, offCommand(level, dir, h))
				e.refusedRun(t, errs)
			}
		})

		for name, overlay := range map[string]bool{"a role that requires a pack": false, "an overlay role that requires a pack": true} {
			t.Run(h+" "+name, func(t *testing.T) {
				for level := range compatEnv(t).levels() {
					e := compatEnv(t)
					dir := e.levels()[level]
					from := needingRole(t, e, overlay)
					e.ok(t, makerArgs("install", h, dir, from...)...)
					e.ok(t, makerArgs("uninstall", h, dir, "--dry-run")...)
					out, errs := e.ok(t, makerArgs("uninstall", h, dir)...)
					if !strings.Contains(out+errs, "rig-crew uninstall maker") {
						t.Errorf("%s: %s%s", level, out, errs)
					}
					if got := e.state(t).Activations; len(got) != 0 {
						t.Errorf("%s: still active: %+v", level, got)
					}
				}
			})
		}

		t.Run(h+" a catalog that cannot be read", func(t *testing.T) {
			for level := range compatEnv(t).levels() {
				e := compatEnv(t)
				dir := e.levels()[level]
				e.ok(t, roleArgs("install", h, dir)...)
				bad := filepath.Join(e.home, ownState, "packs", "bad", "pack.json")
				writeFile(t, bad, "{")
				errs := e.refused(t, 1, []string{showText(bad), "use --off"}, roleArgs("uninstall", h, dir)...)
				if strings.Contains(errs, "alone") {
					t.Errorf("%s: wrong reason: %q", level, errs)
				}
				wantPrinted(t, errs, offCommand(level, dir, h))
				e.refusedRun(t, errs)
			}
		})

		t.Run(h+" another project's record cannot be read", func(t *testing.T) {
			e := compatEnv(t)
			r := compatRole[h]
			// Projects are read in path order, so this one is read before e.proj.
			other := filepath.Join(filepath.Dir(e.proj), "000-other")
			if err := os.Mkdir(other, 0o755); err != nil || other > e.proj {
				t.Fatal(other, err)
			}
			e.ok(t, roleArgs("install", h, other)...)
			e.ok(t, roleArgs("install", h, e.proj)...)
			old := realPath(t, t.TempDir())
			e.oldInstall(t, r.name, h, r.workflow, old)
			writeFile(t, filepath.Join(other, ownState, "manifest.json"), "{")

			e.ok(t, roleArgs("uninstall", h, e.proj)...)
			if exists(copied(e.proj, "discover", "SKILL.md")) {
				t.Error("still active")
			}
			if _, errs := e.ok(t, roleArgs("uninstall", h, old)...); !strings.Contains(errs, "report active-unknown: ") {
				t.Errorf("no report: %q", errs)
			}
		})

		t.Run(h+" neither", func(t *testing.T) {
			e := compatEnv(t)
			for _, dir := range e.levels() {
				e.refused(t, 1, []string{"not installed"}, roleArgs("uninstall", h, dir)...)
			}
		})
	}
}

// uninstallByHand holds the Claude Code cases that leave a hand step.
func uninstallByHand(t *testing.T) {
	t.Run("a record to clear by hand", func(t *testing.T) {
		e := compatEnv(t)
		e.ok(t, roleArgs("install", "claude", e.proj)...)
		writeFile(t, filepath.Join(e.proj, ownState, "manifest.json"), "{")
		e.refused(t, 1, []string{"clear it by hand"}, roleArgs("uninstall", "claude", e.proj)...)
	})
	t.Run("something no record lists is left", func(t *testing.T) {
		e := compatEnv(t)
		e.ok(t, roleArgs("install", "claude", e.proj)...)
		unrecorded(t, e.proj)
		code, _, errs := e.run(roleArgs("uninstall", "claude", e.proj)...)
		if code != 1 || !strings.Contains(errs, "that no rig-crew record lists are still there:") {
			t.Fatalf("code=%d err=%q", code, errs)
		}
	})
}

func TestCompat_ProjectReport(t *testing.T) {
	stored := func(t *testing.T, e *env, asJSON bool, args []string) int {
		t.Helper()
		if asJSON {
			args = append(args, "--json")
		}
		out, errs := e.ok(t, args...)
		if !asJSON {
			return strings.Count(errs, "report stored-in-home: ")
		}
		var r struct{ Reports []reportOut }
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("%v: %q", err, out)
		}
		n := 0
		for _, rep := range r.Reports {
			if rep.Code == "stored-in-home" {
				n++
			}
		}
		return n
	}
	for _, h := range compatHarnesses {
		for level, want := range map[string]int{"project": 1, "global": 0} {
			for _, asJSON := range []bool{false, true} {
				e := compatEnv(t)
				dir := e.levels()[level]
				for _, args := range [][]string{
					roleArgs("render", h, dir),
					roleArgs("install", h, dir, "--dry-run"),
					roleArgs("install", h, dir),
					roleArgs("install", h, dir), // nothing to change
				} {
					if got := stored(t, e, asJSON, args); got != want {
						t.Errorf("%v json=%v: %d reports, want %d", args, asJSON, got, want)
					}
				}
			}
		}
	}
}
