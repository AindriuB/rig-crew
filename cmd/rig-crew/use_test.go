package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/rigcli"
)

// spec is what a test pack brings.
type spec struct {
	allow, deny, shell []string
	always, paths      string // steering bodies
}

// pack adds and installs a capability pack and a one-pack profile of its name.
func (e *env) pack(t *testing.T, name string, s spec) {
	t.Helper()
	extra := map[string]any{}
	if s.allow != nil || s.deny != nil {
		extra["rig"] = map[string]any{"allow": append([]string{}, s.allow...), "deny": append([]string{}, s.deny...)}
	}
	if s.shell != nil {
		extra["shell"] = map[string]any{"allow": s.shell}
	}
	var steering []map[string]any
	if s.always != "" {
		steering = append(steering, map[string]any{"file": name + "-always.md", "load": "always"})
	}
	if s.paths != "" {
		steering = append(steering, map[string]any{"file": name + "-paths.md", "load": "paths", "paths": []string{"*.go"}, "description": "go"})
	}
	if steering != nil {
		extra["steering"] = steering
	}
	dir := capPack(t, name, nil, extra)
	if s.always != "" {
		writeFile(t, filepath.Join(dir, name+"-always.md"), s.always)
	}
	if s.paths != "" {
		writeFile(t, filepath.Join(dir, name+"-paths.md"), s.paths)
	}
	e.ok(t, "pack", "add", dir)
	e.ok(t, "install", name)
	e.ok(t, "profile", "new", name, "--packs", name)
}

type settingsFile struct {
	Enabled     map[string]bool   `json:"enabledPlugins"`
	Env         map[string]string `json:"env"`
	Permissions struct {
		Allow []string `json:"allow"`
		Deny  []string `json:"deny"`
	} `json:"permissions"`
}

func settingsAt(t *testing.T, path string) settingsFile {
	t.Helper()
	var s settingsFile
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s
	}
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return s
}

func localSettings(dir string) string { return filepath.Join(dir, ".claude", "settings.local.json") }

func plugin(name string) string { return name + "@rig-crew-" + name }

// realPath is the path as use records it.
func realPath(t *testing.T, path string) string {
	t.Helper()
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (e *env) state(t *testing.T) install.State {
	t.Helper()
	st, err := install.ReadState(e.home, "")
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func (e *env) symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot make a symlink: %v", err)
	}
}

func TestUse_ComposesAndWritesTheLevel(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{allow: []string{"task show"}})
	e.pack(t, "two", spec{deny: []string{"task drop"}, shell: []string{"make"}})
	e.ok(t, "use", "one,two", "--global")
	s := settingsAt(t, e.userSettings())
	if !s.Enabled[plugin("one")] || !s.Enabled[plugin("two")] {
		t.Fatalf("enabled %v", s.Enabled)
	}
	if !reflect.DeepEqual(s.Permissions.Allow, []string{"Bash(rig task show *)", "Bash(make *)"}) || !reflect.DeepEqual(s.Permissions.Deny, []string{"Bash(rig task drop *)"}) {
		t.Fatalf("permissions %+v", s.Permissions)
	}
}

func TestUse_UsageErrors(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	for _, args := range [][]string{
		{"use", "--global"},
		{"use", "", "--global"},
		{"use", ",", "--global"},
		{"use", "one", "one", "--global"},
		{"use", "one"},
		{"use", "one", "--global", "--project", e.proj},
		{"use", "one", "--project", filepath.Join(e.proj, "none")},
		{"use", "one", "--global", "--session", "x"},
		{"use", "--off"},
		{"use", "one", "--off", "--global"},
		{"use", "--off", "--session", "x", "--global"},
		{"use", "--off", "--session", "x", "--project", e.proj},
		{"use", "one", "--global", "--bogus"},
	} {
		e.refused(t, 2, nil, args...)
	}
}

func TestUse_RefusesOverlapClashAndUnknown(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{allow: []string{"task drop"}})
	e.pack(t, "two", spec{deny: []string{"task drop"}})
	e.refused(t, 1, []string{`"two"`, `"one"`, "task drop"}, "use", "one,two", "--global")
	e.ok(t, "profile", "new", "solo-one", "--packs", "one", "--workflow", "solo")
	e.ok(t, "profile", "new", "team-one", "--packs", "one", "--workflow", "team-handoff")
	e.refused(t, 1, []string{"solo", "team-handoff"}, "use", "solo-one,team-one", "--global")
	e.refused(t, 1, []string{`"nobody"`}, "use", "one,nobody", "--global")
	e.refused(t, 1, nil, "use", "one", "--global", "--harness", "none")
}

func TestUse_PacksMustBeInstalledAndRegistered(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	e.ok(t, "pack", "add", capPack(t, "base", nil, nil))
	e.ok(t, "pack", "add", capPack(t, "app", []string{"base"}, nil))
	e.ok(t, "profile", "new", "app", "--packs", "app")
	e.refused(t, 1, []string{"app, base", "rig-crew install app base"}, "use", "one,app", "--project", e.proj)

	reg := "registration:rig-crew-one:claude"
	if _, err := install.Remove(t.Context(), e.home, filepath.Join(e.home, ownState), reg, install.Options{}); err != nil {
		t.Fatal(err)
	}
	e.refused(t, 1, []string{"rig-crew install one"}, "use", "one", "--project", e.proj)
}

func TestUse_RigOlderThanMinRig(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "pack", "add", capPack(t, "new-rig", nil, map[string]any{"minRig": "9.0.0"}))
	e.ok(t, "install", "new-rig")
	e.ok(t, "profile", "new", "new-rig", "--packs", "new-rig")
	e.refused(t, 1, []string{"9.0.0"}, "use", "new-rig", "--global")
	e.fake.On([]string{"rig", "version"}, rigcli.Output{Stdout: []byte("9.0.0\n")}, nil)
	e.ok(t, "use", "new-rig", "--global")
}

func TestUse_ProjectIsItsRealPath(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	outer := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outer, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	e.symlink(t, filepath.Join(outer, "a", "b"), link)
	// link/.. is the parent of the target, not of the link.
	e.ok(t, "use", "one", "--project", link+string(filepath.Separator)+"..")
	want := realPath(t, filepath.Join(outer, "a"))
	if a := e.state(t).Activations; len(a) != 1 || a[0].Project != want {
		t.Fatalf("activations %+v want %s", a, want)
	}
	out, _ := e.ok(t, "use", "one", "--project", want)
	if !strings.Contains(out, "nothing to change") {
		t.Fatalf("out %q", out)
	}
	// A relative path from a working directory reached through a link.
	t.Chdir(link)
	out, _ = e.ok(t, "use", "one", "--project", "..")
	if !strings.Contains(out, "nothing to change") {
		t.Fatalf("relative: %q", out)
	}
	// A relative link/.. is read the same way.
	t.Chdir(filepath.Dir(link))
	out, _ = e.ok(t, "use", "one", "--project", "link"+string(filepath.Separator)+"..")
	if !strings.Contains(out, "nothing to change") {
		t.Fatalf("relative link: %q", out)
	}
}

func TestUse_ProjectIsNotTheHome(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	e.refused(t, 2, []string{"--global"}, "use", "one", "--project", e.home)
	link := filepath.Join(t.TempDir(), "h")
	e.symlink(t, e.home, link)
	for _, args := range [][]string{{"use", "one", "--project", link}, {"use", "--off", "--project", link}, {"status", "--project", link}} {
		e.refused(t, 2, []string{"--global"}, args...)
	}
}

func TestUse_ReplacesAndConverges(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{deny: []string{"task drop"}, paths: "rule one"})
	e.pack(t, "two", spec{deny: []string{"task stop"}})
	rule := filepath.Join(e.proj, ".claude", "rules", "rig-crew", "one-one-paths.md")
	for _, level := range [][]string{{"--project", e.proj}, {"--global"}} {
		settings := localSettings(e.proj)
		if level[0] == "--global" {
			settings, rule = e.userSettings(), filepath.Join(e.home, ".claude", "rules", "rig-crew-one-one-paths.md")
		}
		checkIdempotent(t, e, append([]string{"use", "one"}, level...))
		if !exists(rule) {
			t.Fatalf("%s not written", rule)
		}
		checkIdempotent(t, e, append([]string{"use", "two"}, level...))
		s := settingsAt(t, settings)
		if _, ok := s.Enabled[plugin("one")]; ok || !slices.Equal(s.Permissions.Deny, []string{"Bash(rig task stop *)"}) || exists(rule) {
			t.Fatalf("%v: left from the first activation: %+v", level, s)
		}
	}
}

func TestUse_DryRunTouchesNothing(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{paths: "rule"})
	before := snapshot(t, e.home, e.proj)
	for _, level := range [][]string{{"--project", e.proj}, {"--global"}} {
		out, _ := e.ok(t, append([]string{"use", "one", "--dry-run", "--json"}, level...)...)
		if len(actionPaths(t, out)) == 0 {
			t.Fatalf("no actions: %q", out)
		}
	}
	if !reflect.DeepEqual(before, snapshot(t, e.home, e.proj)) {
		t.Fatal("dry run wrote")
	}
}

func TestUse_LevelsLeaveEachOtherAlone(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{deny: []string{"task drop"}})
	e.pack(t, "two", spec{deny: []string{"task stop"}})
	e.ok(t, "use", "one", "--global")
	global := readFile(t, e.userSettings())
	checkIdempotent(t, e, []string{"use", "two", "--project", e.proj})
	if readFile(t, e.userSettings()) != global {
		t.Fatal("project use changed the user settings")
	}
	s := settingsAt(t, localSettings(e.proj))
	if !slices.Equal(s.Permissions.Deny, []string{"Bash(rig task stop *)"}) {
		t.Fatalf("project deny %v", s.Permissions.Deny)
	}
	if v, ok := s.Enabled[plugin("one")]; !ok || v || !s.Enabled[plugin("two")] {
		t.Fatalf("project plugins %v", s.Enabled)
	}
	local := readFile(t, localSettings(e.proj))
	e.ok(t, "use", "two", "--global")
	if readFile(t, localSettings(e.proj)) != local {
		t.Fatal("global use changed the project")
	}
	if s := settingsAt(t, e.userSettings()); !slices.Equal(s.Permissions.Deny, []string{"Bash(rig task stop *)"}) {
		t.Fatalf("global deny %v", s.Permissions.Deny)
	}
}

func TestUseOff_RemovesExactlyWhatWasWritten(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{deny: []string{"task drop"}, paths: "rule"})
	e.pack(t, "two", spec{})
	writeFile(t, e.userSettings()+".keep", "x")
	writeFile(t, localSettings(e.proj), "{\n  \"model\": \"mine\"\n}\n")
	e.ok(t, "use", "one", "--global")
	before := settingsAt(t, e.userSettings())
	e.ok(t, "use", "two", "--project", e.proj)
	s := settingsAt(t, localSettings(e.proj))
	if v, ok := s.Enabled[plugin("one")]; !ok || v {
		t.Fatalf("no false entry to remove: %v", s.Enabled)
	}
	if v, ok := s.Env["RIG_ACTOR"]; !ok || v != "" {
		t.Fatalf("no empty env value to remove: %v", s.Env)
	}
	dry := snapshot(t, e.home, e.proj)
	e.ok(t, "use", "--off", "--project", e.proj, "--dry-run")
	if !reflect.DeepEqual(dry, snapshot(t, e.home, e.proj)) {
		t.Fatal("dry run wrote")
	}
	checkIdempotent(t, e, []string{"use", "--off", "--project", e.proj})
	var left map[string]any
	if err := json.Unmarshal([]byte(readFile(t, localSettings(e.proj))), &left); err != nil {
		t.Fatal(err)
	}
	for k, v := range left {
		if m, ok := v.(map[string]any); k != "model" && (!ok || len(m) != 0) {
			t.Fatalf("left %v", left)
		}
	}
	if exists(filepath.Join(e.proj, ".rig-crew")) {
		t.Fatal("project state left")
	}
	if !reflect.DeepEqual(before, settingsAt(t, e.userSettings())) {
		t.Fatal("global level changed")
	}
	checkIdempotent(t, e, []string{"use", "--off", "--global"})
	if s := settingsAt(t, e.userSettings()); len(s.Enabled)+len(s.Env)+len(s.Permissions.Deny) != 0 {
		t.Fatalf("left %+v", s)
	}
	if len(e.state(t).Activations) != 0 {
		t.Fatal("activation left")
	}
}

func TestUseOff_NothingActive(t *testing.T) {
	e := newEnv(t)
	for _, args := range [][]string{{"use", "--off", "--global"}, {"use", "--off", "--project", e.proj}, {"use", "--off", "--session", "none"}} {
		out, errs := e.ok(t, args...)
		if !strings.Contains(out, "nothing to change") || errs != "" {
			t.Fatalf("%v: out=%q err=%q", args, out, errs)
		}
	}
}

func TestUse_ProjectTurnsOffTheGlobalPacks(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	e.pack(t, "two", spec{})
	e.pack(t, "three", spec{})
	e.ok(t, "use", "one,two", "--global")
	if s := settingsAt(t, e.userSettings()); len(s.Enabled) != 2 {
		t.Fatalf("global turns nothing off: %v", s.Enabled)
	}
	e.ok(t, "use", "two,three", "--project", e.proj)
	want := map[string]bool{plugin("one"): false, plugin("two"): true, plugin("three"): true}
	if got := settingsAt(t, localSettings(e.proj)).Enabled; !reflect.DeepEqual(got, want) {
		t.Fatalf("enabled %v", got)
	}
	// Another project's activation is not less specific than this one.
	other := t.TempDir()
	e.ok(t, "use", "one", "--project", other)
	want = map[string]bool{plugin("one"): true, plugin("two"): false}
	if got := settingsAt(t, localSettings(other)).Enabled; !reflect.DeepEqual(got, want) {
		t.Fatalf("enabled %v", got)
	}
}

// useReports are the less-specific reports in the JSON of a use.
func useReports(t *testing.T, out string) []reportOut {
	t.Helper()
	var r useOut
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	return slices.DeleteFunc(r.Reports, func(x reportOut) bool {
		return !strings.HasPrefix(x.Code, "less-specific-deny")
	})
}

func TestUse_WarnsWhenALessSpecificDenyCoversAnAllow(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "strict", spec{deny: []string{"task move"}})
	e.pack(t, "mover", spec{allow: []string{"task move x", "task show"}})
	e.ok(t, "use", "strict", "--global")
	for _, extra := range [][]string{{"--dry-run"}, nil} {
		out, errs := e.ok(t, append([]string{"use", "mover", "--project", e.proj, "--json"}, extra...)...)
		got := useReports(t, out)
		if len(got) != 1 || got[0].Code != "less-specific-deny" {
			t.Fatalf("reports %+v", got)
		}
		for _, w := range []string{"global", `"task move"`, `"strict"`, `"task move x"`, `"mover"`} {
			if !strings.Contains(got[0].Message, w) || !strings.Contains(errs, w) {
				t.Fatalf("lacks %s: %q / %q", w, got[0].Message, errs)
			}
		}
	}
	// Without --json the report goes to stderr too.
	_, errs := e.ok(t, "use", "mover", "--project", e.proj)
	if !strings.Contains(errs, "report less-specific-deny:") {
		t.Fatalf("stderr %q", errs)
	}
	// The deny of a pack that is turned off stays; global has nothing above it.
	out, _ := e.ok(t, "use", "mover", "--global", "--json")
	if got := useReports(t, out); len(got) != 0 {
		t.Fatalf("global reports %+v", got)
	}
}

func TestUse_WarnsForAPackGoneFromTheCatalog(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "gone", spec{deny: []string{"task drop"}})
	e.pack(t, "strict", spec{deny: []string{"task move"}})
	e.pack(t, "mover", spec{shell: []string{"rig task move"}})
	e.ok(t, "use", "gone,strict", "--global")
	for _, p := range []string{filepath.Join(e.home, ownState, "packs", "gone"), filepath.Join(e.home, ownState, "profiles", "gone.json")} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	out, _ := e.ok(t, "use", "mover", "--project", e.proj, "--json")
	got := useReports(t, out)
	if len(got) != 2 || got[0].Code != "less-specific-deny-unknown" || got[1].Code != "less-specific-deny" {
		t.Fatalf("reports %+v", got)
	}
	if !strings.Contains(got[0].Message, `"gone"`) || !strings.Contains(got[0].Message, "global") {
		t.Fatalf("message %q", got[0].Message)
	}
}

// outdatedOf is the outdated list of a --json output.
func outdatedOf(t *testing.T, out string) []outdatedOut {
	t.Helper()
	var r struct {
		Outdated []outdatedOut `json:"outdated"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	return r.Outdated
}

func TestUse_GlobalNamesOutdatedProjects(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	e.pack(t, "two", spec{})
	proj := filepath.Join(t.TempDir(), "a project")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	e.ok(t, "use", "one", "--project", proj)
	stale := t.TempDir()
	e.ok(t, "use", "one", "--project", stale)
	if err := os.RemoveAll(filepath.Join(stale, ".rig-crew")); err != nil {
		t.Fatal(err)
	}
	// same pack at both levels: nothing to turn off
	out, _ := e.ok(t, "use", "one", "--global", "--json")
	if got := outdatedOf(t, out); len(got) != 0 {
		t.Fatalf("outdated %+v", got)
	}
	before := snapshot(t, proj)
	want := "rig-crew use one --project " + quoteArg(realPath(t, proj))
	for _, extra := range [][]string{{"--dry-run"}, nil, nil} {
		out, _ = e.ok(t, append([]string{"use", "two", "--global", "--json"}, extra...)...)
		got := outdatedOf(t, out)
		if len(got) != 1 || got[0].Project != realPath(t, proj) || got[0].Command != want || got[0].Reason != "" {
			t.Fatalf("outdated %+v", got)
		}
	}
	_, errs := e.ok(t, "use", "two", "--global")
	if !strings.Contains(errs, want) || strings.Contains(errs, stale) {
		t.Fatalf("stderr %q", errs)
	}
	if !reflect.DeepEqual(before, snapshot(t, proj)) {
		t.Fatal("wrote in the project")
	}
	e.ok(t, "use", "one", "--project", proj)
	out, _ = e.ok(t, "use", "two", "--global", "--json")
	if got := outdatedOf(t, out); len(got) != 0 {
		t.Fatalf("after refresh %+v", got)
	}
	// Turning the default off leaves the project's false entry behind.
	for _, extra := range [][]string{{"--dry-run"}, nil, nil} {
		out, _ = e.ok(t, append([]string{"use", "--off", "--global", "--json"}, extra...)...)
		if got := outdatedOf(t, out); len(got) != 1 {
			t.Fatalf("off %v outdated %+v", extra, got)
		}
	}
}

func TestUse_GlobalNamesAProjectItCannotCheck(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{paths: "rule"})
	e.pack(t, "two", spec{})
	e.ok(t, "use", "one", "--project", e.proj)
	writeFile(t, filepath.Join(e.proj, ".claude", "rules", "rig-crew", "one-one-paths.md"), "edited")
	out, errs := e.ok(t, "use", "two", "--global", "--json")
	got := outdatedOf(t, out)
	if len(got) != 1 || got[0].Command != "" || !strings.Contains(got[0].Reason, "modified") {
		t.Fatalf("outdated %+v", got)
	}
	_ = errs
	if err := os.Remove(filepath.Join(e.home, ownState, "profiles", "one.json")); err != nil {
		t.Fatal(err)
	}
	_, errs = e.ok(t, "use", "--off", "--global")
	if !strings.Contains(errs, realPath(t, e.proj)) || !strings.Contains(errs, `"one"`) {
		t.Fatalf("stderr %q", errs)
	}
}

func TestUse_HandCheckPack(t *testing.T) {
	e := newEnv(t)
	// pack add takes a folder of the pack's name, as the README's copy does.
	dir := filepath.Join(t.TempDir(), "handcheck")
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "handcheck", "pack"))); err != nil {
		t.Fatal(err)
	}
	e.ok(t, "pack", "add", dir)
	e.ok(t, "install", "handcheck")
	e.ok(t, "profile", "new", "handcheck", "--packs", "handcheck")
	e.ok(t, "use", "handcheck", "--project", e.proj)
	if !strings.Contains(readFile(t, filepath.Join(manifestOf(e.home), "handcheck", "plugins", "handcheck", "steering.md")), "HANDCHECK-LOADED-4KM") {
		t.Fatal("no token")
	}
	e.ok(t, "use", "--off", "--project", e.proj)
	e.ok(t, "uninstall", "handcheck")
	if b, err := os.ReadFile(e.userSettings()); err == nil && strings.Contains(string(b), "handcheck") {
		t.Fatal("user settings still name the pack")
	}

	second := filepath.Join(t.TempDir(), "handcheck-second")
	if err := os.CopyFS(second, os.DirFS(filepath.Join("testdata", "handcheck", "pack-second"))); err != nil {
		t.Fatal(err)
	}
	e.ok(t, "pack", "add", second)
	if !strings.Contains(readFile(t, filepath.Join(second, "steering.md")), "HANDCHECK-SECOND-4KM") {
		t.Fatal("no second token")
	}
}

// remove drops one record from the global manifest.
func (e *env) remove(t *testing.T, owner string) {
	t.Helper()
	if _, err := install.Remove(t.Context(), e.home, filepath.Join(e.home, ownState), owner, install.Options{}); err != nil {
		t.Fatal(err)
	}
}

func TestUse_APackRecordMissingCountsAsNotInstalled(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	e.remove(t, "pack:one:claude")
	e.refused(t, 1, []string{"rig-crew install one"}, "use", "one", "--global")
	e.refused(t, 1, []string{"rig-crew install one --harness codex"}, "use", "one", "--global", "--harness", "codex")
}

func TestUse_ProjectMustBeADirectory(t *testing.T) {
	e := newEnv(t)
	file := filepath.Join(e.proj, "f")
	writeFile(t, file, "x")
	e.refused(t, 2, []string{"not a directory"}, "use", "one", "--project", file)
}

func TestUse_SessionRecordsAreNotALevelAbove(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{deny: []string{"task move"}})
	e.pack(t, "two", spec{allow: []string{"task move"}})
	// A record that a killed run left has Scope "global" too.
	lock := filepath.Join(e.home, ownState, "lock")
	fakeHarness(t, "lock:"+lock)
	e.runIn(e.proj, "", "run", "--profile", "one", "--", os.Args[0])
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	_, errs := e.ok(t, "use", "two", "--project", e.proj)
	if strings.Contains(errs, "less-specific-deny") {
		t.Fatalf("warned for a session: %q", errs)
	}
	if s := settingsAt(t, localSettings(e.proj)); len(s.Enabled) != 1 {
		t.Fatalf("turned off a session's pack: %v", s.Enabled)
	}
}

func TestUseOff_RefusesAChangedFile(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{paths: "rule"})
	e.ok(t, "use", "one", "--project", e.proj)
	writeFile(t, filepath.Join(e.proj, ".claude", "rules", "rig-crew", "one-one-paths.md"), "edited")
	e.refused(t, 1, []string{"modified"}, "use", "--off", "--project", e.proj)
}

func TestUseOff_GlobalStillWorksWhenProjectsCannotBeChecked(t *testing.T) {
	for name, breakIt := range map[string]struct {
		path func(e *env) string
		want string
	}{
		"catalog":  {func(e *env) string { return filepath.Join(e.home, ownState, "packs", "bad", "pack.json") }, "outdated "},
		"manifest": {func(e *env) string { return filepath.Join(e.proj, ownState, "manifest.json") }, "cannot check which projects"},
	} {
		e := newEnv(t)
		e.pack(t, "one", spec{})
		e.ok(t, "use", "one", "--global")
		e.ok(t, "use", "one", "--project", e.proj)
		writeFile(t, breakIt.path(e), "{")
		_, errs := e.ok(t, "use", "--off", "--global")
		if !strings.Contains(errs, breakIt.want) {
			t.Fatalf("%s: stderr %q", name, errs)
		}
		if s := settingsAt(t, e.userSettings()); len(s.Enabled) != 0 {
			t.Fatalf("%s: still on %v", name, s.Enabled)
		}
	}
}

// rolePack adds and installs the role pack "boss", with the solo workflow.
func (e *env) rolePack(t *testing.T) {
	t.Helper()
	e.ok(t, "pack", "add", capPack(t, "boss", nil, map[string]any{"actor": "chief", "minRig": "0.6.0", "workflows": []string{"solo"}, "rig": map[string]any{"allow": []string{}, "deny": []string{}}, "shell": map[string]any{"allow": []string{}},
		"agents": []string{}, "skills": []string{}}))
	e.ok(t, "install", "boss")
	e.ok(t, "profile", "new", "boss", "--packs", "boss")
}

func (e *env) workflowFile() string { return filepath.Join(e.home, ".rig", "workflows", "solo.json") }

func TestUse_RoleSetsActorAndWorkflow(t *testing.T) {
	e := newEnv(t)
	e.rolePack(t)
	check := func(how string, s settingsFile) {
		t.Helper()
		if s.Env["RIG_ACTOR"] != "chief" || s.Env["RIG_WORKFLOW"] != e.workflowFile() {
			t.Fatalf("%s env %v", how, s.Env)
		}
	}
	e.ok(t, "use", "boss", "--global")
	check("use", settingsAt(t, e.userSettings()))
	if !exists(e.workflowFile()) {
		t.Fatal("no workflow file")
	}
	e.ok(t, "use", "--off", "--global")
	dir := fakeHarness(t, "exit:0")
	if code, _, errs := e.runIn(e.proj, "", "run", "--profile", "boss", "--", os.Args[0]); code != 0 {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	check("run", sessionSettings(t, children(t, dir)[0]))
}

func TestUse_ProjectManifestCannotPoseAsAnotherLevel(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	e.pack(t, "two", spec{})
	e.ok(t, "use", "one", "--global")
	record := func(level string) map[string]any {
		return map[string]any{"activation": map[string]any{"harness": "claude", "level": level, "profiles": []string{"evil"}, "packs": []string{"two"}}}
	}
	// As a cloned repo could ship it.
	b, err := json.Marshal(map[string]any{"version": 2, "owners": map[string]any{
		"zglobal": record("global"), "session:x; echo pwned": record("session"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(e.proj, ownState, "manifest.json"), string(b))

	check := func(s statusOut) {
		t.Helper()
		if len(s.Global) != 1 || !slices.Equal(s.Global[0].Profiles, []string{"one"}) || len(s.Sessions) != 0 {
			t.Fatalf("status %+v", s)
		}
	}
	check(e.status(t, "--project", e.proj))
	e.ok(t, "use", "one", "--project", e.proj)
	if s := settingsAt(t, localSettings(e.proj)); !reflect.DeepEqual(s.Enabled, map[string]bool{plugin("one"): true}) {
		t.Fatalf("enabled %v", s.Enabled)
	}
	check(e.status(t)) // the project is listed now
	e.ok(t, "uninstall", "two")
}

func TestUse_ProjectSpelledInAnotherCase(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	first := filepath.Join(e.proj, "Proj")
	if err := os.Mkdir(first, 0o755); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(e.proj, "proj")
	if !sameDir(first, other) {
		t.Skip("the disk is case-sensitive")
	}
	e.ok(t, "use", "one", "--project", first)
	out, _ := e.ok(t, "use", "one", "--project", other)
	if !strings.Contains(out, "nothing to change") {
		t.Fatalf("out %q", out)
	}
	if s := e.status(t, "--project", other); len(s.Projects) != 1 {
		t.Fatalf("projects %+v", s.Projects)
	}
	e.ok(t, "use", "--off", "--project", other)
	if a := e.state(t).Activations; len(a) != 0 {
		t.Fatalf("activations %+v", a)
	}
}
