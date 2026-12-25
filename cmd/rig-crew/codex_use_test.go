package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var codexRole = []string{"discover", "requirements", "rig-crew-product-owner"}

func (e *env) codexUse(where ...string) []string {
	return append([]string{"use", "product-owner", "--harness", "codex"}, where...)
}

func codexOff(where ...string) []string {
	return append([]string{"use", "--off", "--harness", "codex"}, where...)
}

// copied is a file of an active skill under base.
func copied(base string, elem ...string) string {
	return filepath.Join(append([]string{base, ".agents", "skills"}, elem...)...)
}

// noState drops the state and root folders that stay after --off, empty.
func noState(tree map[string]string, bases ...string) map[string]string {
	for _, base := range bases {
		for _, d := range []string{".agents", ".rig-crew", ".rig", filepath.Join(".rig", "workflows")} {
			if tree[filepath.Join(base, d)] == "<dir>" {
				delete(tree, filepath.Join(base, d))
			}
		}
	}
	return tree
}

func (e *env) tree(t *testing.T) map[string]string {
	t.Helper()
	return noState(snapshot(t, e.home, e.proj), e.home, e.proj)
}

func TestCodexUse_OnTwiceOff(t *testing.T) {
	e := newCodexEnv(t)
	e.ok(t, "install", "product-owner", "tech-lead", "--harness", "codex")
	e.refused(t, 1, []string{`"product-owner"`, `"tech-lead"`}, "use", "product-owner,tech-lead", "--global", "--harness", "codex")
	for _, level := range []struct {
		base  string
		where []string
	}{{e.home, []string{"--global"}}, {realPath(t, e.proj), []string{"--project", e.proj}}} {
		before := e.tree(t)
		checkIdempotent(t, e, e.codexUse(level.where...))
		for _, s := range codexRole {
			if !exists(copied(level.base, s, "SKILL.md")) {
				t.Errorf("%v: no skill %s", level.where, s)
			}
			if got := exists(copied(level.base, s, ".gitignore")); got != (level.base != e.home) {
				t.Errorf("%v: .gitignore in %s: %v", level.where, s, got)
			}
		}
		entry := readFile(t, copied(level.base, "rig-crew-product-owner", "SKILL.md"))
		if !strings.Contains(entry, "/.rig/workflows/team-handoff.json") || strings.Contains(entry, "{{rig-crew-workflow}}") {
			t.Errorf("%v: entry %q", level.where, entry)
		}
		if !exists(filepath.Join(e.home, ".rig", "workflows", "team-handoff.json")) {
			t.Errorf("%v: no workflow", level.where)
		}
		if exists(filepath.Join(e.home, ".codex")) || exists(filepath.Join(e.proj, ".codex")) {
			t.Errorf("%v: wrote under .codex", level.where)
		}
		e.ok(t, codexOff(level.where...)...)
		if after := e.tree(t); !reflect.DeepEqual(before, after) {
			t.Errorf("%v: not as it was: %v", level.where, after)
		}
	}
	// Levels may differ.
	other := t.TempDir()
	e.ok(t, e.codexUse("--global")...)
	e.ok(t, "use", "tech-lead", "--harness", "codex", "--project", e.proj)
	e.ok(t, e.codexUse("--project", other)...)
}

func TestCodexUse_NoSkillsRecordsOnly(t *testing.T) {
	e := newCodexEnv(t)
	e.ok(t, "pack", "add", capPack(t, "bare", nil, nil))
	e.ok(t, "install", "bare", "--harness", "codex")
	e.ok(t, "profile", "new", "bare", "--packs", "bare")
	out, _ := e.ok(t, "use", "bare", "--global", "--harness", "codex")
	if !strings.Contains(out, "activation recorded, no files changed") || exists(filepath.Join(e.home, ".agents")) {
		t.Fatalf("out %q", out)
	}
}

func TestCodexUse_ExistingFolderRefused(t *testing.T) {
	const says = "is already there and is not part of this activation; move it away, then run again"
	e := newCodexEnv(t)
	e.ok(t, "install", "product-owner", "--harness", "codex")
	// Identical files do not make the folder rig-crew's.
	writeFile(t, copied(e.home, "discover", "SKILL.md"), readFile(t, e.codexDir("product-owner", "skills", "discover", "SKILL.md")))
	e.refused(t, 1, []string{says, showText(copied(e.home, "discover"))}, e.codexUse("--global")...)
	if err := os.RemoveAll(copied(e.home, "discover")); err != nil {
		t.Fatal(err)
	}
	// --off keeps a folder the user added to, and use then refuses it.
	e.ok(t, e.codexUse("--global")...)
	writeFile(t, copied(e.home, "discover", "notes.md"), "mine")
	e.ok(t, codexOff("--global")...)
	e.refused(t, 1, []string{says}, e.codexUse("--global")...)
}

func TestCodexUse_EditedCopyStops(t *testing.T) {
	e := newCodexEnv(t)
	e.ok(t, "install", "product-owner", "--harness", "codex")
	e.ok(t, e.codexUse("--global")...)
	file := copied(e.home, "discover", "SKILL.md")
	writeFile(t, file, "edited")
	e.refused(t, 1, []string{showText(file), "modified"}, e.codexUse("--global")...)
	e.refused(t, 1, []string{showText(file), "modified"}, codexOff("--global")...)
}

func overlaySkill(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pool", "skills", "discover", "SKILL.md"), "---\nname: discover\ndescription: ours\n---\n"+body+"\n")
	return dir
}

func TestCodexUse_OverlayText(t *testing.T) {
	e := newCodexEnv(t)
	e.ok(t, "install", "product-owner", "--harness", "codex", "--from", overlaySkill(t, "Our own discovery."))
	e.ok(t, e.codexUse("--global")...)
	if got := readFile(t, copied(e.home, "discover", "SKILL.md")); !strings.Contains(got, "Our own discovery.") {
		t.Fatalf("copy %q", got)
	}
	if err := os.Remove(e.codexDir("product-owner", "skills", "discover", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	e.refused(t, 1, []string{"rig-crew install product-owner --harness codex"}, e.codexUse("--global")...)
}

func TestCodexUse_OutdatedAfterInstall(t *testing.T) {
	e := newCodexEnv(t)
	e.ok(t, "install", "product-owner", "--harness", "codex")
	before := e.tree(t)
	project := []string{"--project", realPath(t, e.proj)}
	e.ok(t, e.codexUse("--global")...)
	e.ok(t, e.codexUse(project...)...)
	e.ok(t, "install", "product-owner", "--harness", "codex", "--from", overlaySkill(t, "Newer."))
	out, _ := e.ok(t, "status")
	for _, command := range []string{
		"rig-crew use product-owner --global --harness codex",
		"rig-crew use product-owner --project " + quoteArg(project[1]) + " --harness codex",
	} {
		if !strings.Contains(out, command) {
			t.Errorf("status lacks %q: %s", command, out)
		}
	}
	for _, where := range [][]string{{"--global"}, project} {
		e.ok(t, e.codexUse(where...)...)
		if out, _ := e.ok(t, e.codexUse(where...)...); !strings.Contains(out, "nothing to change") {
			t.Errorf("%v: %q", where, out)
		}
	}
	if got := readFile(t, copied(e.proj, "discover", "SKILL.md")); !strings.Contains(got, "Newer.") {
		t.Errorf("not refreshed: %q", got)
	}
	if out, _ := e.ok(t, "status"); strings.Contains(out, "outdated") {
		t.Errorf("still outdated: %s", out)
	}
	e.ok(t, codexOff(project...)...)
	e.ok(t, codexOff("--global")...)
	// The install differs from the first one, but it is all under .rig-crew/codex.
	after := e.tree(t)
	for _, tree := range []map[string]string{before, after} {
		for p := range tree {
			if strings.HasPrefix(p, filepath.Join(e.home, ".rig-crew")) {
				delete(tree, p)
			}
		}
	}
	if !reflect.DeepEqual(before, after) {
		t.Errorf("not as it was: %v", after)
	}
}

func TestCodexUse_IgnoredByGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	e := newCodexEnv(t) // sets HOME, XDG_CONFIG_HOME and GIT_CONFIG_GLOBAL
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", e.proj}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return string(out)
	}
	git("init")
	e.ok(t, "install", "product-owner", "--harness", "codex")
	e.ok(t, e.codexUse("--project", e.proj)...)
	if !exists(copied(e.proj, "discover", "SKILL.md")) {
		t.Fatal("nothing copied")
	}
	if out := git("status", "--porcelain", ".agents"); out != "" {
		t.Fatalf("git sees %q", out)
	}
}

func TestCodexUse_BesideClaude(t *testing.T) {
	for _, gone := range []string{"codex", "claude"} {
		e := newCodexEnv(t)
		e.ok(t, "install", "product-owner", "--harness", "claude")
		e.ok(t, "install", "product-owner", "--harness", "codex")
		for _, where := range [][]string{{"--global"}, {"--project", e.proj}} {
			e.ok(t, append([]string{"use", "product-owner", "--harness", "claude"}, where...)...)
			e.ok(t, e.codexUse(where...)...)
			e.ok(t, append([]string{"use", "--off", "--harness", gone}, where...)...)
		}
		codexThere := exists(copied(e.home, "discover", "SKILL.md")) && exists(copied(e.proj, "discover", "SKILL.md"))
		var active []string
		for _, a := range e.state(t).Activations {
			active = append(active, a.Harness)
		}
		left := "claude"
		if gone == "claude" {
			left = "codex"
		}
		for _, h := range active {
			if h != left {
				t.Errorf("off %s: %v active", gone, active)
			}
		}
		if len(active) == 0 || codexThere != (left == "codex") {
			t.Errorf("off %s: active %v, codex copies %v", gone, active, codexThere)
		}
		if !exists(filepath.Join(e.home, ".rig", "workflows", "team-handoff.json")) {
			t.Errorf("off %s: the workflow went", gone)
		}
	}
}
