package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	crew "github.com/AindriuB/rig-crew"
	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/claude"
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/plan"
)

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (e *env) ok(t *testing.T, args ...string) (string, string) {
	t.Helper()
	code, out, errs := e.run(args...)
	if code != 0 {
		t.Fatalf("%v: code=%d out=%q err=%q", args, code, out, errs)
	}
	return out, errs
}

// refused runs args and checks for the exit code, the words on stderr and that
// nothing under the home or the project changed.
func (e *env) refused(t *testing.T, want int, words []string, args ...string) string {
	t.Helper()
	before := snapshot(t, e.home, e.proj)
	code, out, errs := e.run(args...)
	if code != want {
		t.Fatalf("%v: code=%d want %d out=%q err=%q", args, code, want, out, errs)
	}
	for _, w := range words {
		if !strings.Contains(errs, w) {
			t.Fatalf("%v: stderr %q lacks %q", args, errs, w)
		}
	}
	if !reflect.DeepEqual(before, snapshot(t, e.home, e.proj)) {
		t.Fatalf("%v: wrote something", args)
	}
	return errs
}

// capPack writes a capability pack source folder and returns it.
func capPack(t *testing.T, name string, requires []string, extra map[string]any) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	m := map[string]any{"name": name, "description": "the " + name + " pack"}
	if requires != nil {
		m["requires"] = requires
	}
	for k, v := range extra {
		m[k] = v
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "pack.json"), string(b))
	return dir
}

// addPacks adds "base" and "app", where app requires base.
func (e *env) addPacks(t *testing.T) {
	t.Helper()
	e.ok(t, "pack", "add", capPack(t, "base", nil, nil))
	e.ok(t, "pack", "add", capPack(t, "app", []string{"base"}, nil))
}

func (e *env) userSettings() string { return filepath.Join(e.home, ".claude", "settings.json") }

// marketplaces are the names registered in the user settings.
func (e *env) marketplaces(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(e.userSettings())
	if os.IsNotExist(err) {
		return nil
	}
	var s struct {
		M map[string]json.RawMessage `json:"extraKnownMarketplaces"`
	}
	if err != nil || json.Unmarshal(b, &s) != nil {
		t.Fatalf("settings: %v %s", err, b)
	}
	var out []string
	for k := range s.M {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func manifestOf(base string) string { return filepath.Join(base, ".rig-crew", "claude") }

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func actionPaths(t *testing.T, out string) []string {
	t.Helper()
	var r installOut
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	var paths []string
	for _, a := range r.Actions {
		paths = append(paths, a.Path)
	}
	return paths
}

func TestInstallPack_TwiceIsUnchanged(t *testing.T) {
	e := newEnv(t)
	checkIdempotent(t, e, []string{"install", "developer", "tester"})
	for _, p := range []string{"developer", "tester"} {
		if !exists(filepath.Join(manifestOf(e.home), p)) {
			t.Fatalf("%s not installed", p)
		}
	}
	if got := e.marketplaces(t); !reflect.DeepEqual(got, []string{"rig-crew-developer", "rig-crew-tester"}) {
		t.Fatalf("marketplaces %v", got)
	}
}

func TestInstallPack_InstallsRequiredPacks(t *testing.T) {
	e := newEnv(t)
	e.addPacks(t)
	e.ok(t, "install", "app", "--global")
	if got := e.marketplaces(t); !reflect.DeepEqual(got, []string{"rig-crew-app", "rig-crew-base"}) {
		t.Fatalf("marketplaces %v", got)
	}
	if !exists(filepath.Join(manifestOf(e.home), "base")) {
		t.Fatal("base not installed")
	}
}

func TestInstallPack_FilesComeBeforeRegistration(t *testing.T) {
	e := newEnv(t)
	out, _ := e.ok(t, "install", "developer", "--json")
	paths := actionPaths(t, out)
	if len(paths) < 2 || paths[len(paths)-1] != e.userSettings() {
		t.Fatalf("paths %v", paths)
	}
}

func TestInstallPack_RegistrationIsTheOnlySettingsChange(t *testing.T) {
	e := newEnv(t)
	mine := `{"model": "x", "enabledPlugins": {"a@b": true}}`
	writeFile(t, e.userSettings(), mine)
	writeFile(t, filepath.Join(e.proj, ".claude", "settings.local.json"), `{"model": "y"}`)
	writeFile(t, filepath.Join(e.proj, ".claude", "settings.json"), `{"model": "z"}`)
	projClaude := snapshot(t, filepath.Join(e.proj, ".claude"))
	e.ok(t, "install", "developer")
	e.ok(t, "install", "tester", "--project", e.proj)

	var got, want map[string]any
	if err := json.Unmarshal([]byte(readFile(t, e.userSettings())), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(mine), &want); err != nil {
		t.Fatal(err)
	}
	if n := len(e.marketplaces(t)); n != 2 {
		t.Fatalf("marketplaces %d", n)
	}
	delete(got, "extraKnownMarketplaces")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("settings %v want %v", got, want)
	}
	if !reflect.DeepEqual(projClaude, snapshot(t, filepath.Join(e.proj, ".claude"))) {
		t.Fatal("project settings changed")
	}
}

func TestInstallPack_InterruptedBeforeRegistrationConverges(t *testing.T) {
	e := newEnv(t)
	c, err := catalog.Load(crew.Content(), nil)
	if err != nil {
		t.Fatal(err)
	}
	pack, err := c.Pack("developer")
	if err != nil {
		t.Fatal(err)
	}
	scope := plan.Scope{Global: true, Base: e.home, Home: e.home}
	p, err := claude.New().RenderPack(c, harness.PackRequest{Pack: pack, Scope: scope, ScopeFS: os.DirFS(e.home)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := install.Apply(context.Background(), p, install.Options{}); err != nil {
		t.Fatal(err)
	}
	if len(e.marketplaces(t)) != 0 {
		t.Fatal("registered too early")
	}
	e.ok(t, "install", "developer")
	if got := e.marketplaces(t); !reflect.DeepEqual(got, []string{"rig-crew-developer"}) {
		t.Fatalf("marketplaces %v", got)
	}
	if out, _ := e.ok(t, "install", "developer"); !strings.Contains(out, "nothing to change") {
		t.Fatalf("out %q", out)
	}
}

func TestInstallPack_RefusedRegistrationWritesNothing(t *testing.T) {
	e := newEnv(t)
	writeFile(t, e.userSettings(), "not json")
	e.refused(t, 1, []string{e.userSettings()}, "install", "developer")
	e.refused(t, 1, []string{e.userSettings()}, "install", "developer", "--project", e.proj)
}

func TestInstallPack_ChangedFileWritesNothing(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "install", "tester")
	changed := filepath.Join(manifestOf(e.home), "tester", ".claude-plugin", "marketplace.json")
	writeFile(t, changed, "mine")
	e.refused(t, 1, []string{changed}, "install", "developer", "tester")
}

func TestInstallPack_SymlinkedClaudeDirWritesNothing(t *testing.T) {
	e := newEnv(t)
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(e.home, ".claude")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	before := snapshot(t, e.proj, target)
	for _, extra := range [][]string{nil, {"--project", e.proj}} {
		code, _, errs := e.run(append([]string{"install", "developer"}, extra...)...)
		if code != 1 || !strings.Contains(errs, "symlink") || strings.Contains(errs, "try --project") {
			t.Fatalf("%v: code=%d err=%q", extra, code, errs)
		}
	}
	if exists(filepath.Join(e.home, ".rig-crew")) || !reflect.DeepEqual(before, snapshot(t, e.proj, target)) {
		t.Fatal("wrote something")
	}
}

func TestInstallPack_GlobalAndProjectRegistrationsCoexist(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "install", "developer")
	global := readFile(t, e.userSettings())
	globalFiles := snapshot(t, manifestOf(e.home))
	e.ok(t, "install", "developer", "--project", e.proj)
	got := e.marketplaces(t)
	if len(got) != 2 || got[0] != "rig-crew-developer" || !strings.HasPrefix(got[1], "rig-crew-developer-") {
		t.Fatalf("marketplaces %v", got)
	}
	if !exists(filepath.Join(manifestOf(e.proj), "developer")) || !reflect.DeepEqual(globalFiles, snapshot(t, manifestOf(e.home))) {
		t.Fatal("project install touched the global files")
	}
	var before, after struct {
		M map[string]any `json:"extraKnownMarketplaces"`
	}
	if json.Unmarshal([]byte(global), &before) != nil || json.Unmarshal([]byte(readFile(t, e.userSettings())), &after) != nil {
		t.Fatal("settings")
	}
	if !reflect.DeepEqual(before.M["rig-crew-developer"], after.M["rig-crew-developer"]) {
		t.Fatal("global registration changed")
	}
	both := readFile(t, e.userSettings())
	e.ok(t, "install", "developer")
	if readFile(t, e.userSettings()) != both {
		t.Fatal("global rerun changed the project's registration")
	}
}

func TestInstallPack_RefusesHomeAsProject(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "install", "developer")
	link := filepath.Join(t.TempDir(), "home")
	paths := []string{e.home, e.home + string(filepath.Separator)}
	if err := os.Symlink(e.home, link); err == nil {
		paths = append(paths, link)
	}
	for _, p := range paths {
		e.refused(t, 2, []string{"--global"}, "install", "developer", "--project", p)
		e.refused(t, 2, []string{"--global"}, "uninstall", "developer", "--project", p)
	}
}

func TestInstallPack_UsageErrors(t *testing.T) {
	e := newEnv(t)
	for _, args := range [][]string{
		{"install"},
		{"install", "developer", "--global", "--project", e.proj},
		{"install", "developer", "--project", ""},
		{"uninstall"},
		{"uninstall", "developer", "--global", "--project", e.proj},
	} {
		e.refused(t, 2, nil, args...)
	}
}

func TestInstallPack_UnknownPackNamed(t *testing.T) {
	e := newEnv(t)
	e.refused(t, 1, []string{`"nope"`}, "install", "developer", "nope")
	e.refused(t, 1, []string{`"vim"`}, "install", "developer", "--harness", "vim")
}

func TestInstallPack_RigTooOldForHighestMinRig(t *testing.T) {
	e := newEnv(t)
	dir := capPack(t, "newer", nil, map[string]any{
		"actor": "newer", "minRig": "9.1.0", "workflows": []string{"solo"}, "agents": []string{}, "skills": []string{},
		"rig": map[string]any{"allow": []string{}, "deny": []string{}}, "shell": map[string]any{"allow": []string{}},
	})
	e.ok(t, "pack", "add", dir)
	e.refused(t, 1, []string{"9.1.0"}, "install", "developer", "newer")
}

func TestInstallPack_CapabilityOnlySkipsRigCheck(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "pack", "add", capPack(t, "app", nil, map[string]any{"minRig": "9.0.0"}))
	e.ok(t, "install", "app")
	if len(e.fake.Calls) != 0 {
		t.Fatalf("rig called: %v", e.fake.Calls)
	}
}

func TestInstallPack_DryRunAndReports(t *testing.T) {
	e := newEnv(t)
	dir := capPack(t, "big", nil, map[string]any{"steering": []map[string]string{{"file": "BIG.md", "load": "always"}}})
	writeFile(t, filepath.Join(dir, "BIG.md"), strings.Repeat("x", 10_001))
	e.ok(t, "pack", "add", dir)
	before := snapshot(t, e.home, e.proj)
	out, errs := e.ok(t, "install", "big", "--dry-run")
	if !strings.Contains(out, e.userSettings()) || !strings.Contains(out, "steering.md") {
		t.Fatalf("out %q", out)
	}
	if !strings.Contains(errs, "always-steering-truncated") {
		t.Fatalf("err %q", errs)
	}
	if !reflect.DeepEqual(before, snapshot(t, e.home, e.proj)) {
		t.Fatal("dry run wrote")
	}
	out, _ = e.ok(t, "install", "big", "--json")
	var r installOut
	if err := json.Unmarshal([]byte(out), &r); err != nil || !r.Changed || len(r.Reports) != 1 || r.Reports[0].Code != "always-steering-truncated" {
		t.Fatalf("json %v %q", err, out)
	}
}

func TestPackAdd_CopiesAndUpdates(t *testing.T) {
	e := newEnv(t)
	dir := capPack(t, "mine", nil, map[string]any{"steering": []map[string]string{{"file": "A.md", "load": "always"}}})
	writeFile(t, filepath.Join(dir, "A.md"), "one")
	checkIdempotent(t, e, []string{"pack", "add", dir})
	copied := filepath.Join(e.home, ".rig-crew", "packs", "mine", "A.md")
	if readFile(t, copied) != "one" {
		t.Fatal("not copied")
	}
	writeFile(t, filepath.Join(dir, "A.md"), "two")
	before := snapshot(t, e.home)
	if out, _ := e.ok(t, "pack", "add", dir, "--dry-run"); !strings.Contains(out, copied) || !reflect.DeepEqual(before, snapshot(t, e.home)) {
		t.Fatalf("dry run: %q", out)
	}
	e.ok(t, "pack", "add", dir)
	if readFile(t, copied) != "two" {
		t.Fatal("not updated")
	}
	writeFile(t, copied, "edited")
	e.refused(t, 1, []string{copied}, "pack", "add", dir)
}

func TestPackAdd_InvalidFolderRefused(t *testing.T) {
	e := newEnv(t)
	dir := capPack(t, "bad", []string{"nope"}, nil)
	e.refused(t, 1, []string{"nope"}, "pack", "add", dir)
	e.refused(t, 1, []string{"catalog pack"}, "pack", "add", capPack(t, "developer", nil, nil))
	e.refused(t, 2, nil, "pack", "add")
	e.refused(t, 2, nil, "pack")
	e.refused(t, 2, nil, "pack", "bogus")
}

func TestPackList_ShowsKindSourceAndScopes(t *testing.T) {
	e := newEnv(t)
	e.addPacks(t)
	e.ok(t, "install", "developer")
	e.ok(t, "install", "base", "--project", e.proj)
	// Only an activated project is listed in the global state.
	e.activate(t, "project", "base")
	out, _ := e.ok(t, "pack", "list", "--json")
	var got packListOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	by := map[string]packOut{}
	for _, p := range got.Packs {
		by[p.Name] = p
	}
	want := map[string]packOut{
		"developer": {Name: "developer", Kind: "role", Source: "catalog", Installed: []installedOut{{Scope: "global", Harness: "claude"}}},
		"tester":    {Name: "tester", Kind: "role", Source: "catalog", Installed: []installedOut{}},
		"base":      {Name: "base", Kind: "capability", Source: "user", Installed: []installedOut{{Scope: "project", Project: e.proj, Harness: "claude"}}},
		"app":       {Name: "app", Kind: "capability", Source: "user", Installed: []installedOut{}},
	}
	for n, w := range want {
		if !reflect.DeepEqual(by[n], w) {
			t.Errorf("%s: %+v want %+v", n, by[n], w)
		}
	}
	text, _ := e.ok(t, "pack", "list")
	if !strings.Contains(text, e.proj) || !strings.Contains(text, "capability") {
		t.Fatalf("text %q", text)
	}
}

func TestProfile_NewListShow(t *testing.T) {
	e := newEnv(t)
	e.addPacks(t)
	path := filepath.Join(e.home, ".rig-crew", "profiles", "work.json")
	args := []string{"profile", "new", "work", "--packs", "developer,app", "--workflow", "solo"}
	before := snapshot(t, e.home)
	if out, _ := e.ok(t, append(args, "--dry-run")...); !strings.Contains(out, path) || !reflect.DeepEqual(before, snapshot(t, e.home)) {
		t.Fatalf("dry run %q", out)
	}
	e.ok(t, args...)
	e.refused(t, 1, []string{path}, args...)

	out, _ := e.ok(t, "profile", "show", "work", "--json")
	var got profileOut
	want := profileOut{Name: "work", Packs: []string{"developer", "app"}, Workflow: "solo", Source: "user"}
	if err := json.Unmarshal([]byte(out), &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("show %v %q", err, out)
	}
	if text, _ := e.ok(t, "profile", "show", "work"); !strings.Contains(text, "developer, app") || !strings.Contains(text, "solo") || !strings.Contains(text, "user") {
		t.Fatalf("show %q", text)
	}
	out, _ = e.ok(t, "profile", "list", "--json")
	var list profileListOut
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatal(err)
	}
	src := map[string]string{}
	for _, p := range list.Profiles {
		src[p.Name] = p.Source
	}
	if src["work"] != "user" || src["developer"] != "catalog" {
		t.Fatalf("list %q", out)
	}
	if text, _ := e.ok(t, "profile", "list"); !strings.Contains(text, "work") {
		t.Fatalf("list %q", text)
	}
	e.refused(t, 1, []string{"nope"}, "profile", "show", "nope")
}

func TestProfile_NewChecksNames(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		word string
		args []string
	}{
		{"nope", []string{"work", "--packs", "developer,nope"}},
		{"nope", []string{"work", "--packs", "developer", "--workflow", "nope"}},
		{"../work", []string{"../work", "--packs", "developer"}},
		{"Work", []string{"Work", "--packs", "developer"}},
	} {
		e.refused(t, 1, []string{c.word}, append([]string{"profile", "new"}, c.args...)...)
	}
	e.refused(t, 2, nil, "profile", "new", "work")
	e.refused(t, 2, nil, "profile", "new", "--packs", "developer")
	e.refused(t, 2, nil, "profile")
}

// activate records an activation of pack without switching anything on.
func (e *env) activate(t *testing.T, level, pack string) {
	t.Helper()
	scope := plan.Scope{Global: true, Base: e.home, Home: e.home}
	if level == "project" {
		scope = plan.Scope{Base: e.proj, Home: e.home}
	}
	p := plan.Plan{
		Harness: "claude", Owner: "activation:claude", StateDir: filepath.Join(scope.Base, ".rig-crew"),
		Scope: scope, Root: filepath.Join(scope.Base, ".claude"),
		Activation: &plan.Activation{Harness: "claude", Level: level, Profiles: []string{"p"}, Packs: []string{pack}},
	}
	if _, err := install.Apply(context.Background(), p, install.Options{}); err != nil {
		t.Fatal(err)
	}
}

func TestUninstallPack_RemovesAndRerunIsRefused(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "install", "developer", "tester")
	before := snapshot(t, e.home)
	out, _ := e.ok(t, "uninstall", "developer", "developer", "--dry-run")
	if !strings.Contains(out, e.userSettings()) || !reflect.DeepEqual(before, snapshot(t, e.home)) {
		t.Fatalf("dry run %q", out)
	}
	e.refused(t, 1, []string{"not installed"}, "uninstall", "developer", "--harness", "codex")
	out, _ = e.ok(t, "uninstall", "developer", "developer", "--json")
	if paths := actionPaths(t, out); len(paths) < 2 || paths[0] != e.userSettings() {
		t.Fatalf("registration must go first: %v", paths)
	}
	if exists(filepath.Join(manifestOf(e.home), "developer")) || !exists(filepath.Join(manifestOf(e.home), "tester")) {
		t.Fatal("wrong files removed")
	}
	if got := e.marketplaces(t); !reflect.DeepEqual(got, []string{"rig-crew-tester"}) {
		t.Fatalf("marketplaces %v", got)
	}
	e.refused(t, 1, []string{"developer", "not installed"}, "uninstall", "developer")
}

func TestUninstallPack_InterruptedAfterRegistrationConverges(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "install", "developer")
	reg, _ := claude.New().Registration("developer", plan.Scope{Global: true, Base: e.home, Home: e.home})
	if _, err := install.Remove(context.Background(), e.home, reg.StateDir, reg.Owner, install.Options{}); err != nil {
		t.Fatal(err)
	}
	e.ok(t, "uninstall", "developer")
	if exists(filepath.Join(manifestOf(e.home), "developer")) {
		t.Fatal("files remain")
	}
}

func TestUninstallPack_KeepsTheOtherScopesRegistration(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "install", "developer")
	e.ok(t, "install", "developer", "--project", e.proj)
	e.ok(t, "uninstall", "developer", "--project", e.proj)
	if got := e.marketplaces(t); !reflect.DeepEqual(got, []string{"rig-crew-developer"}) {
		t.Fatalf("marketplaces %v", got)
	}
	if exists(filepath.Join(manifestOf(e.proj), "developer")) || !exists(filepath.Join(manifestOf(e.home), "developer")) {
		t.Fatal("wrong files removed")
	}
	e.ok(t, "install", "developer", "--project", e.proj)
	e.ok(t, "uninstall", "developer", "--global")
	if got := e.marketplaces(t); len(got) != 1 || !strings.HasPrefix(got[0], "rig-crew-developer-") {
		t.Fatalf("marketplaces %v", got)
	}
}

func TestUninstallPack_RefusedRegistrationRemovalWritesNothing(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "install", "developer", "tester")
	writeFile(t, e.userSettings(), "not json")
	e.refused(t, 1, []string{e.userSettings()}, "uninstall", "developer")
}

func TestUninstallPack_RefusedFileRemovalWritesNothing(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "install", "developer", "tester")
	changed := filepath.Join(manifestOf(e.home), "tester", ".claude-plugin", "marketplace.json")
	writeFile(t, changed, "mine")
	e.refused(t, 1, []string{changed}, "uninstall", "developer", "tester")
}

func TestUninstallPack_RefusedWhileActive(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "install", "developer")
	e.activate(t, "global", "developer")
	e.activate(t, "project", "developer")
	e.refused(t, 1, []string{"developer", "active globally", "active in project " + e.proj}, "uninstall", "developer")
}

func TestUninstallPack_RefusedWhileRequired(t *testing.T) {
	e := newEnv(t)
	e.addPacks(t)
	e.ok(t, "install", "app")
	e.refused(t, 1, []string{"base", "app"}, "uninstall", "base")
	out, _ := e.ok(t, "uninstall", "base", "app", "--json")
	paths := actionPaths(t, out)
	first := func(part string) int {
		return slices.IndexFunc(paths, func(p string) bool { return strings.Contains(p, filepath.Join("claude", part)) })
	}
	if first("app") < 0 || first("app") > first("base") {
		t.Fatalf("app must be removed before base: %v", paths)
	}
	if len(e.marketplaces(t)) != 0 {
		t.Fatalf("marketplaces %v", e.marketplaces(t))
	}
}

func TestProfile_EveryCommandLoadsUserRoots(t *testing.T) {
	e := newEnv(t)
	writeFile(t, filepath.Join(e.home, ".rig-crew", "profiles", "bad.json"), "{")
	for _, args := range [][]string{
		{"list"}, {"profile", "list"}, {"pack", "list"}, {"install", "developer"}, {"uninstall", "developer"},
		{"pack", "add", capPack(t, "mine", nil, nil)},
		{"render", "--role", "developer", "--harness", "claude", "--workflow", "solo", "--global"},
		e.installArgs(),
	} {
		e.refused(t, 1, []string{"bad.json"}, args...)
	}
}

func TestPackList_UsageListsNewCommandsAndHandoffTakesJSON(t *testing.T) {
	for _, w := range []string{"  pack ", "  profile "} {
		if !strings.Contains(usage, w) {
			t.Errorf("usage lacks %q", w)
		}
	}
	e := newEnv(t)
	_, _, errs := e.run("handoff", "--json", "--task", "x")
	if strings.Contains(errs, "flag provided but not defined") {
		t.Fatalf("err %q", errs)
	}
}

func TestInstallPack_SharedActionsAndReportsAppearOnce(t *testing.T) {
	e := newEnv(t)
	writeFile(t, filepath.Join(e.home, ".claude", "rig-crew-models.json"), `{"nobody": "opus"}`)
	out, _ := e.ok(t, "install", "developer", "tester", "--json")
	var r installOut
	if err := json.Unmarshal([]byte(out), &r); err != nil || len(r.Reports) != 1 {
		t.Fatalf("reports %v %+v", err, r.Reports)
	}
	n := 0
	for _, p := range actionPaths(t, out) {
		if p == e.userSettings() {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("settings listed %d times", n)
	}
}

func TestUninstallPack_RequiresCountOnlyInTheSameScope(t *testing.T) {
	e := newEnv(t)
	e.addPacks(t)
	e.ok(t, "install", "app")
	e.ok(t, "install", "base", "--project", e.proj)
	e.ok(t, "uninstall", "base", "--project", e.proj)
}

func TestUninstallPack_PackGoneFromTheCatalog(t *testing.T) {
	e := newEnv(t)
	e.addPacks(t)
	e.ok(t, "install", "app")
	if err := os.RemoveAll(filepath.Join(e.home, ".rig-crew", "packs", "app")); err != nil {
		t.Fatal(err)
	}
	// What a gone pack required is unknown, so it blocks nothing.
	e.ok(t, "uninstall", "base")
	e.ok(t, "uninstall", "app", "app")
	if len(e.marketplaces(t)) != 0 {
		t.Fatalf("marketplaces %v", e.marketplaces(t))
	}
}

// linkTo makes a symlink to dir, skipping where the OS cannot.
func linkTo(t *testing.T, dir string) string {
	t.Helper()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	return link
}

func TestUninstallPack_ProjectThroughASymlink(t *testing.T) {
	e := newEnv(t)
	link := linkTo(t, e.proj)
	for _, spell := range [][2]string{{link, e.proj}, {e.proj, link}} {
		e.ok(t, "install", "developer", "--project", spell[0])
		if out, _ := e.ok(t, "install", "developer", "--project", spell[1]); !strings.Contains(out, "nothing to change") {
			t.Fatalf("second spelling: %q", out)
		}
		if got := e.marketplaces(t); len(got) != 1 {
			t.Fatalf("marketplaces %v", got)
		}
		e.ok(t, "uninstall", "developer", "--project", spell[1])
		if got := e.marketplaces(t); len(got) != 0 {
			t.Fatalf("registration left: %v", got)
		}
	}
}

func TestPackList_ProjectInstallWithoutActivation(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "install", "developer", "--project", e.proj)
	out, _ := e.ok(t, "pack", "list", "--project", linkTo(t, e.proj), "--json")
	var got packListOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	want := []installedOut{{Scope: "project", Project: e.proj, Harness: "claude"}}
	for _, p := range got.Packs {
		if p.Name == "developer" && !reflect.DeepEqual(p.Installed, want) {
			t.Fatalf("installed %+v want %+v", p.Installed, want)
		}
	}
	if text, _ := e.ok(t, "pack", "list", "--project", e.proj); !strings.Contains(text, e.proj) {
		t.Fatalf("text %q", text)
	}
	// unlisted runs pack list and gives the count in --json, checked against the text.
	unlisted := func(args ...string) int {
		t.Helper()
		out, _ := e.ok(t, append([]string{"pack", "list", "--json"}, args...)...)
		var got struct {
			N *int `json:"unlistedProjectInstalls"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil || got.N == nil {
			t.Fatalf("no unlistedProjectInstalls in %q: %v", out, err)
		}
		text, _ := e.ok(t, append([]string{"pack", "list"}, args...)...)
		if strings.Contains(text, "not listed") != (*got.N > 0) ||
			*got.N > 0 && !strings.Contains(text, fmt.Sprintf("\n%d install(s) in projects not listed; give --project DIR", *got.N)) {
			t.Fatalf("count %d, text %q", *got.N, text)
		}
		return *got.N
	}
	count := func(want int, args ...string) {
		t.Helper()
		if n := unlisted(args...); n != want {
			t.Fatalf("%v: unlisted %d want %d", args, n, want)
		}
	}
	count(1)
	count(0, "--project", e.proj)
	// The same pack in a second project: giving one leaves the other.
	second, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.ok(t, "install", "developer", "--project", second)
	count(2)
	count(1, "--project", e.proj)
	// An active project is listed by the global manifest, and a global install is listed.
	e.activate(t, "project", "developer")
	count(1)
	count(0, "--project", second)
	e.ok(t, "pack", "add", capPack(t, "base", nil, nil))
	e.ok(t, "install", "tester")
	count(1)
	// The home holds the global manifest, so it is not listed a second time.
	if text, _ := e.ok(t, "pack", "list", "--project", e.home); strings.Contains(text, e.home) {
		t.Fatalf("home shown as a project: %q", text)
	}
	e.refused(t, 2, []string{"not an existing directory"}, "pack", "list", "--project", filepath.Join(e.proj, "gone"))
}
