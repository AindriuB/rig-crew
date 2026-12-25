package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	crew "github.com/AindriuB/rig-crew"
	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/claude"
	"github.com/AindriuB/rig-crew/internal/harness/fake"
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/plan"
)

// two is an env with the real Claude adapter beside a fake one, which writes one
// file per activation under its own root unless noFiles is set.
type two struct {
	*env
	fk      *fake.Harness
	version string // what the fake's activation file starts with
	noFiles bool
}

func newTwo(t *testing.T) *two {
	t.Helper()
	w := &two{env: newEnv(t), version: "v1"}
	t.Setenv("HOME", w.home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(w.home, "xdg"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(w.home, "gitconfig"))
	w.fk = &fake.Harness{}
	w.fk.RenderPackFunc = func(_ *catalog.Catalog, req harness.PackRequest) (plan.Plan, error) {
		root := filepath.Join(req.Home, ".fakepacks", req.Pack.Name)
		return plan.Plan{Harness: "fake", Scope: homeScope(req.Home), Owner: "pack:" + req.Pack.Name + ":fake",
			StateDir: filepath.Join(req.Home, ownState), Root: root,
			Files: []plan.File{{Path: filepath.Join(root, "pack.txt"), Data: []byte("x")}}}, nil
	}
	w.fk.RenderActivationFunc = func(_ *catalog.Catalog, req harness.ActivationRequest) (plan.Plan, error) {
		root := filepath.Join(req.Scope.Base, ".fake")
		p := plan.Plan{Harness: "fake", Scope: req.Scope, Owner: w.fk.ActivationOwner(req.Level),
			StateDir: filepath.Join(req.Scope.Base, ownState), Root: root,
			Activation: &plan.Activation{Harness: "fake", Level: req.Level, Profiles: req.Profiles}}
		for _, pk := range req.Packs {
			p.Activation.Packs = append(p.Activation.Packs, pk.Name)
		}
		if !w.noFiles {
			data := w.version + " " + strings.Join(p.Activation.Packs, ",") + " off " + strings.Join(req.Off, ",")
			p.Files = []plan.File{{Path: filepath.Join(root, req.Level+".txt"), Data: []byte(data)}}
		}
		return p, nil
	}
	return w
}

// pack is env.pack, installed for both harnesses.
func (w *two) pack(t *testing.T, name string, s spec) {
	t.Helper()
	w.env.pack(t, name, s)
	w.ok(t, "install", name, "--harness", "fake")
}

func (w *two) runWith(reg *harness.Registry, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	d := deps{HomeDir: func() (string, error) { return w.home, nil }, Content: crew.Content(), Registry: reg, Rig: w.fake}
	code := run(context.Background(), args, &out, &errb, d)
	return code, out.String(), errb.String()
}

func (w *two) run(args ...string) (int, string, string) {
	return w.runWith(harness.NewRegistry(claude.New(), w.fk), args...)
}

func (w *two) ok(t *testing.T, args ...string) (string, string) {
	t.Helper()
	code, out, errs := w.run(args...)
	if code != 0 {
		t.Fatalf("%v: code=%d out=%q err=%q", args, code, out, errs)
	}
	return out, errs
}

// jsonStatus is what status --json prints, as far as these tests read it.
type jsonStatus struct {
	Global   []levelOut `json:"global"`
	Projects []levelOut `json:"projects"`
	Sessions []struct {
		Name, Harness, Command string
	} `json:"sessions"`
	Outdated []jsonOutdated `json:"outdated"`
}

type jsonOutdated struct {
	Level, Project, Command, Reason string
}

func (w *two) jsonStatus(t *testing.T) jsonStatus {
	t.Helper()
	out, _ := w.ok(t, "status", "--json")
	var s jsonStatus
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	return s
}

func (w *two) outdated(t *testing.T, args ...string) []jsonOutdated {
	t.Helper()
	out, _ := w.ok(t, append(args, "--json")...)
	var s jsonStatus
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	return s.Outdated
}

// records lists "harness level" of every activation, sorted.
func (w *two) records(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, a := range w.state(t).Activations {
		out = append(out, a.Harness+" "+a.Level)
	}
	slices.Sort(out)
	return out
}

func (w *two) wantRecords(t *testing.T, want ...string) {
	t.Helper()
	if got := w.records(t); !slices.Equal(got, want) {
		t.Fatalf("records %v, want %v", got, want)
	}
}

// leftSession records a session that was never cleared.
func (w *two) leftSession(t *testing.T, name, harnessName string, packs ...string) {
	t.Helper()
	sd := filepath.Join(w.home, ownState)
	_, err := install.Apply(context.Background(), plan.Plan{Harness: harnessName, Owner: "session:" + name,
		Root: filepath.Join(sd, "sessions"), StateDir: sd, Scope: homeScope(w.home),
		Activation: &plan.Activation{Harness: harnessName, Level: install.LevelSession, Packs: packs}}, install.Options{})
	if err != nil {
		t.Fatal(err)
	}
}

func (w *two) fakeFile(base, level string) string {
	return filepath.Join(base, ".fake", level+".txt")
}

func TestHarnessLevel_TwoHarnessesAtOneLevel(t *testing.T) {
	w := newTwo(t)
	w.pack(t, "one", spec{})
	w.pack(t, "two", spec{})
	proj := realPath(t, w.proj)
	for level, c := range map[string]struct {
		args             []string
		settings, record string
	}{
		"global":  {[]string{"--global"}, w.userSettings(), w.home},
		"project": {[]string{"--project", proj}, localSettings(proj), proj},
	} {
		w.ok(t, append([]string{"use", "one"}, c.args...)...)
		before := snapshot(t, filepath.Dir(c.settings))
		w.ok(t, append([]string{"use", "two", "--harness", "fake"}, c.args...)...)
		if !exists(w.fakeFile(c.record, level)) {
			t.Fatalf("%s: no fake file", level)
		}
		if !settingsAt(t, c.settings).Enabled[plugin("one")] {
			t.Fatalf("%s: claude turned off", level)
		}
		w.ok(t, append([]string{"use", "--off", "--harness", "fake"}, c.args...)...)
		if exists(w.fakeFile(c.record, level)) {
			t.Fatalf("%s: fake file left", level)
		}
		w.ok(t, append([]string{"use", "two", "--harness", "fake"}, c.args...)...)
		for p, want := range before {
			if got := snapshot(t, filepath.Dir(c.settings))[p]; got != want && p != filepath.Dir(c.settings) {
				t.Fatalf("%s: %s changed", level, p)
			}
		}
	}
	w.wantRecords(t, "claude global", "claude project", "fake global", "fake project")
}

func TestHarnessLevel_OffRemovesOnlyItsOwn(t *testing.T) {
	w := newTwo(t)
	w.pack(t, "one", spec{})
	proj := realPath(t, w.proj)
	for _, h := range []string{"claude", "fake"} {
		w.ok(t, "use", "one", "--global", "--harness", h)
		w.ok(t, "use", "one", "--project", proj, "--harness", h)
	}
	w.ok(t, "use", "--off", "--global", "--harness", "fake")
	if exists(w.fakeFile(w.home, "global")) || !settingsAt(t, w.userSettings()).Enabled[plugin("one")] {
		t.Fatal("removed the wrong harness")
	}
	w.wantRecords(t, "claude global", "claude project", "fake project")
	w.ok(t, "use", "--off", "--project", proj) // claude by default
	if !exists(w.fakeFile(proj, "project")) || settingsAt(t, localSettings(proj)).Enabled[plugin("one")] {
		t.Fatal("removed the wrong harness")
	}
	w.wantRecords(t, "claude global", "fake project")

	w.leftSession(t, "s1", "fake")
	w.ok(t, "use", "--off", "--session", "s1")
	w.wantRecords(t, "claude global", "fake project")
}

func TestHarnessLevel_OffNamesTheOtherHarness(t *testing.T) {
	w := newTwo(t)
	w.pack(t, "one", spec{})
	proj, other := spacedProject(t), realPath(t, t.TempDir())
	quiet := func(args ...string) {
		t.Helper()
		out, errs := w.ok(t, args...)
		if !strings.Contains(out, "nothing to change") || errs != "" {
			t.Fatalf("%v: out=%q err=%q", args, out, errs)
		}
	}
	names := func(want string, args ...string) {
		t.Helper()
		before := snapshot(t, w.home, proj)
		out, errs := w.ok(t, args...)
		if !strings.Contains(out, "nothing to change") || errs != want+"\n" {
			t.Fatalf("%v: out=%q err=%q want %q", args, out, errs, want)
		}
		if len(before) != len(snapshot(t, w.home, proj)) {
			t.Fatalf("%v: wrote", args)
		}
	}
	quiet("use", "--off", "--global")
	// A record under another owner is not named as another harness.
	w.activate(t, "global", "one")
	quiet("use", "--off", "--global")
	w.remove(t, "activation:claude")

	w.ok(t, "use", "one", "--global", "--harness", "fake")
	w.ok(t, "use", "one", "--project", other, "--harness", "fake")
	names("fake is active globally; to turn it off, run: rig-crew use --off --global --harness fake", "use", "--off", "--global")
	// a session is at no level, so nothing else is named
	quiet("use", "--off", "--session", "gone")
	// neither the global activation nor another project's is at this level
	quiet("use", "--off", "--project", proj)

	w.ok(t, "use", "one", "--project", proj, "--harness", "fake")
	names("fake is active in project "+proj+"; to turn it off, run: rig-crew use --off --project "+quoteArg(proj)+" --harness fake",
		"use", "--off", "--project", proj)

	w.ok(t, "use", "--off", "--global", "--harness", "fake")
	w.ok(t, "use", "one", "--global")
	names("claude is active globally; to turn it off, run: rig-crew use --off --global", "use", "--off", "--global", "--harness", "fake")

	// A harness name comes from a cloned project's manifest, so it cannot forge a line.
	forgedName := "h" + forged
	editManifest(t, proj, func(r map[string]any) {
		r["activation:project:fake"].(map[string]any)["activation"].(map[string]any)["harness"] = forgedName
	})
	_, forgedErrs := w.ok(t, "use", "--off", "--project", proj)
	noForgery(t, forgedErrs, forgedName)

	// A project manifest that cannot be read does not fail a removal of nothing.
	writeFile(t, filepath.Join(other, ownState, "manifest.json"), "{")
	out, errs := w.ok(t, "use", "--off", "--global", "--harness", "fake")
	if !strings.Contains(out, "nothing to change") || !strings.Contains(errs, "cannot check what else is active") {
		t.Fatalf("out=%q err=%q", out, errs)
	}
}

func TestHarnessLevel_RecordOnlyChangeIsReported(t *testing.T) {
	w := newTwo(t)
	w.pack(t, "one", spec{})
	w.ok(t, "profile", "new", "alias", "--packs", "one")
	says := func(want string, args ...string) {
		t.Helper()
		if out, _ := w.ok(t, args...); out != want {
			t.Fatalf("%v: out=%q want %q", args, out, want)
		}
	}
	lacks := func(args ...string) {
		t.Helper()
		if out, _ := w.ok(t, args...); strings.Contains(out, "no files changed") || strings.Contains(out, "cleared") {
			t.Fatalf("%v: out=%q", args, out)
		}
	}
	lacks("use", "one", "--global", "--harness", "fake") // a file is written
	// The record changes and the file is listed as unchanged.
	says("activation recorded, no files changed\n", "use", "alias", "--global", "--harness", "fake")
	says("nothing to change\n", "use", "alias", "--global", "--harness", "fake")
	lacks("use", "--off", "--global", "--harness", "fake") // a file is removed

	w.noFiles = true
	lacks("use", "one", "--global", "--harness", "fake", "--dry-run")
	lacks("use", "one", "--global", "--harness", "fake", "--json")
	lacks("use", "--off", "--global", "--harness", "fake", "--json")
	says("activation recorded, no files changed\n", "use", "one", "--global", "--harness", "fake")
	lacks("use", "--off", "--global", "--harness", "fake", "--dry-run")
	says("activation removed, no files changed\n", "use", "--off", "--global", "--harness", "fake")

	w.leftSession(t, "s1", "fake")
	lacks("use", "--off", "--session", "s1", "--dry-run")
	says("session s1 cleared\n", "use", "--off", "--session", "s1")
	says("nothing to change\n", "use", "--off", "--session", "s1")
}

func TestHarnessLevel_StatusListsEach(t *testing.T) {
	w := newTwo(t)
	w.pack(t, "one", spec{})
	proj := realPath(t, w.proj)
	if out, _ := w.ok(t, "status", "--json"); !strings.Contains(out, `"global": []`) {
		t.Fatalf("out %q", out)
	}
	if out, _ := w.ok(t, "status"); !strings.Contains(out, "global: nothing active\n") {
		t.Fatalf("out %q", out)
	}
	for _, h := range []string{"claude", "fake"} {
		w.ok(t, "use", "one", "--global", "--harness", h)
		w.ok(t, "use", "one", "--project", proj, "--harness", h)
	}
	w.leftSession(t, "s1", "fake")
	s := w.jsonStatus(t)
	if len(s.Global) != 2 || s.Global[0].Harness != "claude" || s.Global[1].Harness != "fake" || len(s.Projects) != 2 {
		t.Fatalf("%+v", s)
	}
	if len(s.Sessions) != 1 || s.Sessions[0].Harness != "fake" {
		t.Fatalf("sessions %+v", s.Sessions)
	}
	out, _ := w.ok(t, "status")
	var got []string
	for _, line := range strings.Split(out, "\n") {
		if kind, _, ok := strings.Cut(line, " "); ok && (kind == "global:" || kind == "project" || kind == "session") {
			for _, h := range []string{"claude", "fake"} {
				if strings.Contains(line, "  harness "+h) {
					got = append(got, kind+" "+h)
				}
			}
		}
	}
	slices.Sort(got)
	if want := []string{"global: claude", "global: fake", "project claude", "project fake", "session fake"}; !slices.Equal(got, want) {
		t.Fatalf("lines %v, want %v: %q", got, want, out)
	}

	// A harness name comes from a manifest, so it cannot forge a line.
	forgedName := "h" + forged
	editManifest(t, w.home, func(r map[string]any) {
		r["activation:global:fake"].(map[string]any)["activation"].(map[string]any)["harness"] = forgedName
		r["session:s1"].(map[string]any)["activation"].(map[string]any)["harness"] = forgedName
	})
	out, _ = w.ok(t, "status")
	noForgery(t, out, forgedName)
}

func TestHarnessLevel_OutdatedComparesWithItsOwnGlobal(t *testing.T) {
	w := newTwo(t)
	w.pack(t, "one", spec{})
	w.pack(t, "two", spec{})
	cp, fp := realPath(t, t.TempDir()), realPath(t, t.TempDir())
	// Each project turns off the pack of its own harness's global activation.
	w.ok(t, "use", "one", "--global")
	w.ok(t, "use", "two", "--global", "--harness", "fake")
	w.ok(t, "use", "two", "--project", cp)
	w.ok(t, "use", "one", "--project", fp, "--harness", "fake")
	if got := w.outdated(t, "status"); len(got) != 0 {
		t.Fatalf("status %+v", got)
	}
	if got := w.outdated(t, "use", "two", "--global", "--harness", "fake"); len(got) != 0 {
		t.Fatalf("use %+v", got)
	}
	// What the command would make the global activation is compared with.
	for _, args := range [][]string{
		{"use", "one", "--global", "--harness", "fake", "--dry-run"},
		{"use", "--off", "--global", "--harness", "fake", "--dry-run"},
	} {
		got := w.outdated(t, args...)
		if len(got) != 1 || got[0].Project != fp || got[0].Level != "project" {
			t.Fatalf("%v: %+v", args, got)
		}
	}
}

func TestHarnessLevel_OutdatedGlobalOfACopyingHarness(t *testing.T) {
	w := newTwo(t)
	w.pack(t, "one", spec{})
	w.fk.TraitsValue.CopiesPacks = true
	w.ok(t, "use", "one", "--global")
	w.ok(t, "use", "one", "--global", "--harness", "fake")
	if got := w.outdated(t, "status"); len(got) != 0 {
		t.Fatalf("fresh %+v", got)
	}
	w.version = "v2"
	want := []jsonOutdated{{Level: "global", Command: "rig-crew use one --global --harness fake"}}
	if got := w.outdated(t, "status"); !slices.Equal(got, want) {
		t.Fatalf("status %+v", got)
	}
	if out, _ := w.ok(t, "status"); !strings.Contains(out, "outdated global: refresh with: "+want[0].Command+"\n") {
		t.Fatalf("out %q", out)
	}
	if got := w.outdated(t, "use", "one", "--global"); !slices.Equal(got, want) {
		t.Fatalf("use of the other harness %+v", got)
	}
	// The harness being used is what the command itself writes or removes.
	for _, args := range [][]string{
		{"use", "one", "--global", "--harness", "fake", "--dry-run"},
		{"use", "--off", "--global", "--harness", "fake", "--dry-run"},
	} {
		if got := w.outdated(t, args...); len(got) != 0 {
			t.Fatalf("%v: %+v", args, got)
		}
	}
	// A harness that is gone cannot be asked whether it copies.
	_, out, _ := w.runWith(harness.NewRegistry(claude.New()), "status", "--json")
	var s jsonStatus
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatal(err)
	}
	if len(s.Outdated) != 1 || s.Outdated[0].Level != "global" || !strings.Contains(s.Outdated[0].Reason, "unknown harness") {
		t.Fatalf("unknown %+v", s.Outdated)
	}
	w.fk.TraitsValue.CopiesPacks = false
	if got := w.outdated(t, "status"); len(got) != 0 {
		t.Fatalf("not copying %+v", got)
	}
}

func TestHarnessLevel_UninstallIgnoresTheOther(t *testing.T) {
	w := newTwo(t)
	w.pack(t, "one", spec{})
	w.ok(t, "use", "one", "--global")
	w.leftSession(t, "c1", "claude", "one")
	w.ok(t, "uninstall", "one", "--harness", "fake", "--dry-run")
	w.ok(t, "use", "--off", "--global")
	w.ok(t, "use", "--off", "--session", "c1")

	w.ok(t, "use", "one", "--global", "--harness", "fake")
	w.ok(t, "use", "one", "--project", w.proj, "--harness", "fake")
	w.leftSession(t, "f1", "fake", "one")
	code, _, errs := w.run("uninstall", "one", "--harness", "fake")
	for _, want := range []string{"globally", "in project", "in session f1"} {
		if code != 1 || !strings.Contains(errs, want) {
			t.Fatalf("code=%d err=%q lacks %q", code, errs, want)
		}
	}
	w.ok(t, "uninstall", "one")
}

func TestHarnessLevel_CommandsNameTheHarness(t *testing.T) {
	w := newTwo(t)
	w.env.pack(t, "one", spec{}) // claude only
	w.pack(t, "two", spec{})
	line := func(text, want string) {
		t.Helper()
		if !strings.Contains(text+"\n", want+"\n") {
			t.Fatalf("lacks line end %q: %q", want, text)
		}
	}
	_, _, errs := w.run("use", "one", "--global", "--harness", "fake")
	line(errs, "run: rig-crew install one --harness fake")
	_, _, errs = w.run("install", "two", "--project", w.proj, "--harness", "fake")
	line(errs, "run rig-crew use <profile> --project DIR --harness fake")
	_, _, errs = w.run("install", "two", "--project", w.proj)
	line(errs, "run rig-crew use <profile> --project DIR")
	_, _, errs = w.run("use")
	if !strings.Contains(errs, "--off (--global | --project DIR | --session NAME) [--harness claude]") {
		t.Fatalf("usage %q", errs)
	}

	proj := realPath(t, w.proj)
	w.ok(t, "use", "two", "--project", proj)
	w.ok(t, "use", "two", "--project", proj, "--harness", "fake")
	// Both projects are now out of date with a global activation of "one".
	w.ok(t, "install", "one", "--harness", "fake")
	w.ok(t, "use", "one", "--global")
	w.ok(t, "use", "one", "--global", "--harness", "fake")
	var commands []string
	for _, o := range w.outdated(t, "status") {
		commands = append(commands, o.Command)
	}
	base := "rig-crew use two --project " + quoteArg(proj)
	if !slices.Equal(commands, []string{base, base + " --harness fake"}) {
		t.Fatalf("outdated %q", commands)
	}

	w.leftSession(t, "c1", "claude", "two")
	w.leftSession(t, "f1", "fake", "two")
	got := map[string]string{}
	for _, s := range w.jsonStatus(t).Sessions {
		got[s.Name] = s.Command
	}
	if got["c1"] != "rig-crew use --off --session c1" || got["f1"] != "rig-crew use --off --session f1 --harness fake" {
		t.Fatalf("sessions %v", got)
	}
	_, _, errs = w.run("uninstall", "two")
	line(errs, "once that session has ended, run: rig-crew use --off --session c1")
	_, _, errs = w.run("uninstall", "two", "--harness", "fake")
	line(errs, "once that session has ended, run: rig-crew use --off --session f1 --harness fake")
}

func TestHarnessLevel_NoDenyWarningWhenNotEnforced(t *testing.T) {
	w := newTwo(t)
	w.pack(t, "one", spec{deny: []string{"task drop"}})
	w.pack(t, "two", spec{allow: []string{"task drop"}})
	w.ok(t, "use", "one", "--global", "--harness", "fake")
	for _, enforces := range []bool{false, true} {
		w.fk.TraitsValue.EnforcesDenies = enforces
		_, errs := w.ok(t, "use", "two", "--project", w.proj, "--harness", "fake")
		if strings.Contains(errs, "less-specific-deny") != enforces {
			t.Fatalf("enforces=%v: err=%q", enforces, errs)
		}
	}
}
