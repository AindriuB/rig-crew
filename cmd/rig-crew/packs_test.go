package main

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	crew "github.com/AindriuB/rig-crew"
	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/claude"
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/plan"
	"github.com/AindriuB/rig-crew/internal/rigcli"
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
	e.ok(t, "install", "developer", "tester")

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
	p, err := claude.New().RenderPack(c, harness.PackRequest{Pack: pack, Home: e.home, HomeFS: os.DirFS(e.home)})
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
	code, _, errs := e.run("install", "developer")
	if code != 1 || !strings.Contains(errs, "symlink") || strings.Contains(errs, "try --project") {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	if exists(filepath.Join(e.home, ".rig-crew")) || !reflect.DeepEqual(before, snapshot(t, e.proj, target)) {
		t.Fatal("wrote something")
	}
}

func TestInstallPack_UsageErrors(t *testing.T) {
	e := newEnv(t)
	e.refused(t, 2, nil, "install")
	e.refused(t, 2, nil, "uninstall")
}

func TestInstallPack_RefusesProject(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "install", "developer")
	for _, name := range []string{"install", "uninstall"} {
		for _, extra := range [][]string{
			{"--project", e.proj},
			{"--project", e.home},
			{"--project", ""},
			{"--global", "--project", e.proj},
		} {
			e.refused(t, 2, []string{"rig-crew use <profile> --project DIR"}, append([]string{name, "developer"}, extra...)...)
		}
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

func TestInstallPack_MinRigComparesByNumber(t *testing.T) {
	e := newEnv(t)
	for name, min := range map[string]string{"older": "0.9.0", "newer": "0.10.0"} {
		e.ok(t, "pack", "add", capPack(t, name, nil, map[string]any{
			"actor": name, "minRig": min, "workflows": []string{"solo"}, "agents": []string{}, "skills": []string{},
			"rig": map[string]any{"allow": []string{}, "deny": []string{}}, "shell": map[string]any{"allow": []string{}},
		}))
	}
	e.fake.On([]string{"rig", "version"}, rigcli.Output{Stdout: []byte("0.9.5\n")}, nil)
	e.refused(t, 1, []string{"0.10.0"}, "install", "older", "newer")
}

func TestInstallPack_CapabilityOnlySkipsRigCheck(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "pack", "add", capPack(t, "app", nil, map[string]any{"minRig": "9.0.0"}))
	e.ok(t, "install", "app")
	if len(e.fake.Calls) != 0 {
		t.Fatalf("rig called: %v", e.fake.Calls)
	}
	// With a role pack, the capability pack's minRig counts too.
	e.refused(t, 1, []string{"9.0.0"}, "install", "developer", "app")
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

// packList runs pack list --json and indexes the packs by name.
func (e *env) packList(t *testing.T) map[string]packOut {
	t.Helper()
	out, _ := e.ok(t, "pack", "list", "--json")
	var got packListOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	by := map[string]packOut{}
	for _, p := range got.Packs {
		by[p.Name] = p
	}
	return by
}

func TestPackList_ShowsKindSourceAndHarness(t *testing.T) {
	e := newEnv(t)
	e.addPacks(t)
	e.ok(t, "install", "developer", "base")
	got := e.packList(t)
	for _, w := range []packOut{
		{Name: "developer", Kind: "role", Source: "catalog", Installed: []string{"claude"}, InCatalog: true},
		{Name: "tester", Kind: "role", Source: "catalog", Installed: []string{}, InCatalog: true},
		{Name: "base", Kind: "capability", Source: "user", Installed: []string{"claude"}, InCatalog: true},
		{Name: "app", Kind: "capability", Source: "user", Installed: []string{}, InCatalog: true},
	} {
		if !reflect.DeepEqual(got[w.Name], w) {
			t.Errorf("%s: %+v want %+v", w.Name, got[w.Name], w)
		}
	}
	if text, _ := e.ok(t, "pack", "list"); !strings.Contains(text, "capability") || !strings.Contains(text, "claude") {
		t.Fatalf("text %q", text)
	}
	e.refused(t, 2, nil, "pack", "list", "--project", e.proj)
}

// overlay writes an overlay folder holding ov, which requires ovbase.
func overlay(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "packs", "ovbase", "pack.json"), `{"name":"ovbase","description":"d"}`)
	writeFile(t, filepath.Join(dir, "packs", "ov", "pack.json"), `{"name":"ov","description":"d","requires":["ovbase"]}`)
	return dir
}

func TestPackList_InstalledPackNotInTheCatalog(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "pack", "add", capPack(t, "mine", nil, nil))
	e.ok(t, "install", "mine")
	e.ok(t, "install", "ov", "--from", overlay(t))
	if err := os.RemoveAll(filepath.Join(e.home, ".rig-crew", "packs", "mine")); err != nil {
		t.Fatal(err)
	}
	got := e.packList(t)
	for _, n := range []string{"ov", "ovbase", "mine"} {
		if p := got[n]; p.InCatalog || !reflect.DeepEqual(p.Installed, []string{"claude"}) {
			t.Errorf("%s: %+v", n, p)
		}
	}
	text, _ := e.ok(t, "pack", "list")
	if n := strings.Count(text, "not in the catalog"); n != 3 {
		t.Fatalf("marked %d times: %q", n, text)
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
	reg, _ := claude.New().Registration("developer", e.home)
	if _, err := install.Remove(context.Background(), e.home, reg.StateDir, reg.Owner, install.Options{}); err != nil {
		t.Fatal(err)
	}
	e.ok(t, "uninstall", "developer")
	if exists(filepath.Join(manifestOf(e.home), "developer")) {
		t.Fatal("files remain")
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

func TestUninstallPack_UnknownInstalledPackBlocksOthers(t *testing.T) {
	e := newEnv(t)
	dir := overlay(t)
	e.ok(t, "install", "ov", "--from", dir)
	e.refused(t, 1, []string{`"ov"`, "not in the catalog", "--from DIR"}, "uninstall", "ovbase")
	e.refused(t, 1, []string{`required by installed pack "ov"`}, "uninstall", "ovbase", "--from", dir)
	e.ok(t, "uninstall", "ovbase", "ov")
	if got := e.marketplaces(t); len(got) != 0 {
		t.Fatalf("marketplaces %v", got)
	}
}

// What a gone pack required is unknown, so it blocks the others, not itself.
func TestUninstallPack_PackGoneFromTheCatalog(t *testing.T) {
	e := newEnv(t)
	e.addPacks(t)
	e.ok(t, "install", "app")
	if err := os.RemoveAll(filepath.Join(e.home, ".rig-crew", "packs", "app")); err != nil {
		t.Fatal(err)
	}
	e.refused(t, 1, []string{`"app"`}, "uninstall", "base")
	e.ok(t, "uninstall", "app", "app")
	e.ok(t, "uninstall", "base")
	if got := e.marketplaces(t); len(got) != 0 {
		t.Fatalf("marketplaces %v", got)
	}
}

func TestUninstallPack_NamesTheSessionLevel(t *testing.T) {
	e := newEnv(t)
	e.ok(t, "install", "developer")
	state := filepath.Join(e.home, ".rig-crew")
	p := plan.Plan{
		Harness: "claude", Owner: "session:s1", StateDir: state,
		Scope: plan.Scope{Global: true, Base: e.home, Home: e.home}, Root: filepath.Join(state, "claude"),
		Activation: &plan.Activation{Harness: "claude", Level: "session", Profiles: []string{"p"}, Packs: []string{"developer"}},
	}
	if _, err := install.Apply(context.Background(), p, install.Options{}); err != nil {
		t.Fatal(err)
	}
	errs := e.refused(t, 1, []string{"active in session s1"}, "uninstall", "developer")
	if strings.Contains(errs, "globally") {
		t.Fatalf("session called global: %q", errs)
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
	if _, _, errs := e.run("handoff"); !strings.Contains(errs, "[--json]") {
		t.Fatalf("usage %q", errs)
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

func TestPackAdd_RefusesLinksInThePack(t *testing.T) {
	steering := map[string]any{"steering": []map[string]string{{"file": "RULES.md", "load": "always"}}}
	for _, c := range []struct{ name, entry string }{
		{"steering file", "RULES.md"},
		{"pack.json", "pack.json"},
		{"folder", filepath.Join("skills", "helper")},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			dir := capPack(t, "linked", nil, steering)
			writeFile(t, filepath.Join(dir, "RULES.md"), "rules")
			writeFile(t, filepath.Join(dir, "skills", "helper", "SKILL.md"), "---\nname: helper\ndescription: d\n---\nbody\n")
			// The link points at the same content outside the folder, so only the link is wrong.
			entry, outside := filepath.Join(dir, c.entry), filepath.Join(t.TempDir(), "outside")
			if err := os.Rename(entry, outside); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, entry); err != nil {
				t.Skipf("symlink unsupported: %v", err)
			}
			e.refused(t, 1, []string{entry + " is a symlink"}, "pack", "add", dir)
			if exists(filepath.Join(e.home, ".rig-crew", "packs")) {
				t.Fatal("wrote a pack")
			}
		})
	}
}

func TestPackAdd_TakesALinkedPackFolder(t *testing.T) {
	e := newEnv(t)
	link := filepath.Join(t.TempDir(), "mine")
	if err := os.Symlink(capPack(t, "mine", nil, nil), link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	e.ok(t, "pack", "add", link)
	if !exists(filepath.Join(e.home, ".rig-crew", "packs", "mine", "pack.json")) {
		t.Fatal("not copied")
	}
}

// unreadableFS fails to list the folder "sub".
type unreadableFS struct{ fstest.MapFS }

func (f unreadableFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == "sub" {
		return nil, fs.ErrPermission
	}
	return f.MapFS.ReadDir(name)
}

func TestRefuseLinks_NamesWhatItCannotTake(t *testing.T) {
	for _, c := range []struct {
		name, want string
		fsys       fs.FS
	}{
		{"named pipe", filepath.Join("pack", "pipe") + " is not a regular file or folder",
			fstest.MapFS{"pipe": {Mode: fs.ModeNamedPipe}}},
		{"unreadable folder", "pack folder pack: permission denied",
			unreadableFS{fstest.MapFS{"sub/file": {}}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := refuseLinks(c.fsys, "pack"); err == nil || err.Error() != c.want {
				t.Fatalf("err %v, want %q", err, c.want)
			}
		})
	}
}

func TestPackAdd_LeavesGitAlone(t *testing.T) {
	for _, c := range []struct{ name, link string }{
		{"link inside .git", filepath.Join(".git", "link")},
		{".git is a link", ".git"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			dir := capPack(t, "cloned", nil, nil)
			link := filepath.Join(dir, c.link)
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(t.TempDir(), link); err != nil {
				t.Skipf("symlink unsupported: %v", err)
			}
			e.ok(t, "pack", "add", dir)
			added := filepath.Join(e.home, ".rig-crew", "packs", "cloned")
			if !exists(filepath.Join(added, "pack.json")) {
				t.Fatal("not added")
			}
			if _, err := os.Lstat(filepath.Join(added, ".git")); !os.IsNotExist(err) {
				t.Fatalf(".git copied: %v", err)
			}
		})
	}
}
