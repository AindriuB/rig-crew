package main

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/rigcli"
)

// newCodexEnv has a rig new enough for the planning roles.
func newCodexEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	t.Setenv("HOME", e.home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	e.fake = rigcli.NewFake()
	e.fake.On([]string{"rig", "version"}, rigcli.Output{Stdout: []byte("1.1.0\n")}, nil)
	return e
}

func (e *env) codexDir(elem ...string) string {
	return filepath.Join(append([]string{e.home, ".rig-crew", "codex"}, elem...)...)
}

func TestCodexInstall_TwiceThenUninstall(t *testing.T) {
	e := newCodexEnv(t)
	homeBefore, projBefore := snapshot(t, e.home), snapshot(t, e.proj)
	install := []string{"install", "product-owner", "--harness", "codex"}
	checkIdempotent(t, e, install)
	if !exists(e.codexDir("product-owner", "installed.json")) {
		t.Fatal("no installed.json")
	}
	own := filepath.Join(e.home, ".rig-crew")
	for p := range snapshot(t, e.home) {
		if _, ok := homeBefore[p]; !ok && p != own && !strings.HasPrefix(p, own+string(filepath.Separator)) {
			t.Errorf("wrote outside ~/.rig-crew: %s", p)
		}
	}
	e.ok(t, "uninstall", "product-owner", "--harness", "codex")
	// Uninstall keeps the empty state folders, as it does for Claude Code.
	after := snapshot(t, e.home)
	delete(after, own)
	delete(after, e.codexDir())
	if !reflect.DeepEqual(homeBefore, after) || !reflect.DeepEqual(projBefore, snapshot(t, e.proj)) {
		t.Fatalf("not as it was: %v", after)
	}
}

func TestCodexInstall_RefusesAPackWithAgents(t *testing.T) {
	e := newCodexEnv(t)
	agents := capPack(t, "helpers", nil, map[string]any{"agents": []string{"explorer"}})
	e.ok(t, "pack", "add", capPack(t, "clean", nil, nil))
	e.ok(t, "pack", "add", agents)
	e.ok(t, "pack", "add", capPack(t, "app", []string{"helpers"}, nil))
	words := []string{`"helpers"`, "Codex packs with agents are not supported yet"}
	e.refused(t, 1, words, "install", "helpers", "--harness", "codex")
	e.refused(t, 1, words, "install", "clean", "app", "--harness", "codex")
}

func TestCodexInstall_EmptyPackCounts(t *testing.T) {
	e := newCodexEnv(t)
	e.ok(t, "pack", "add", capPack(t, "bare", nil, nil))
	e.ok(t, "install", "bare", "--harness", "codex")
	if got := e.packList(t)["bare"].Installed; !slices.Equal(got, []string{"codex"}) {
		t.Fatalf("pack list: %v", got)
	}
	if out, _ := e.ok(t, "status", "--json"); !strings.Contains(strings.Join(strings.Fields(out), ""), `{"name":"bare","harnesses":["codex"]}`) {
		t.Fatalf("status: %s", out)
	}
	e.ok(t, "uninstall", "bare", "--harness", "codex")
	if got := e.packList(t)["bare"].Installed; len(got) != 0 || exists(e.codexDir("bare")) {
		t.Fatalf("after uninstall: %v", got)
	}
}

func TestCodexInstall_KeepsTheOverlayText(t *testing.T) {
	e := newCodexEnv(t)
	dir := t.TempDir()
	skill := "---\nname: discover\ndescription: ours\n---\nOur own discovery.\n"
	writeFile(t, filepath.Join(dir, "pool", "skills", "discover", "SKILL.md"), skill)
	e.ok(t, "install", "product-owner", "--harness", "codex", "--from", dir)
	if got := readFile(t, e.codexDir("product-owner", "skills", "discover", "SKILL.md")); got != skill {
		t.Fatalf("stored %q", got)
	}
}

func TestCodexInstall_BesideClaude(t *testing.T) {
	for _, gone := range []string{"codex", "claude"} {
		e := newCodexEnv(t)
		claudeFile := filepath.Join(e.home, ".rig-crew", "claude", "planning-core", "plugins", "planning-core", "skills", "research", "SKILL.md")
		codexFile := e.codexDir("planning-core", "skills", "research", "SKILL.md")
		e.ok(t, "install", "planning-core", "--harness", "claude")
		e.ok(t, "install", "planning-core", "--harness", "codex")
		e.ok(t, "uninstall", "planning-core", "--harness", gone)
		kept, removed, left := claudeFile, codexFile, "claude"
		if gone == "claude" {
			kept, removed, left = codexFile, claudeFile, "codex"
		}
		if _, err := os.Stat(kept); err != nil || exists(removed) {
			t.Errorf("uninstall %s: kept %v, removed still there %v", gone, err, exists(removed))
		}
		if got := e.packList(t)["planning-core"].Installed; !slices.Equal(got, []string{left}) {
			t.Errorf("uninstall %s: installed %v", gone, got)
		}
	}
}

func TestCodexInstall_ReportsResearch(t *testing.T) {
	e := newCodexEnv(t)
	// A second pack that lists research must not repeat the report.
	e.ok(t, "pack", "add", capPack(t, "more", []string{"planning-core"}, map[string]any{
		"skills": []string{"research"}, "rig": map[string]any{"allow": []string{"task show"}, "deny": []string{}},
	}))
	_, errs := e.ok(t, "install", "more", "--harness", "codex")
	want := `report skill-names-unlisted-agent: skill "research" names agents the pack does not list (explorer, researcher); the skill works without them` + "\n" +
		`report policy-not-enforced: pack "more": Codex does not enforce its allow and deny lists` + "\n"
	if errs != want {
		t.Fatalf("stderr %q", errs)
	}
}
