package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/harness/codex"
)

// leftOut is the files-left-out messages of a run, from text or JSON output.
func leftOut(t *testing.T, e *env, asJSON bool, args ...string) []string {
	t.Helper()
	if asJSON {
		args = append(args, "--json")
	}
	out, errs := e.ok(t, args...)
	var got []string
	if !asJSON {
		for _, line := range strings.Split(errs, "\n") {
			if msg, ok := strings.CutPrefix(line, "report files-left-out: "); ok {
				got = append(got, msg)
			}
		}
		return got
	}
	var r installOut
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	for _, rep := range r.Reports {
		if rep.Code == "files-left-out" {
			got = append(got, rep.Message)
		}
	}
	return got
}

func TestPackAdd_NamesWhatItLeavesOut(t *testing.T) {
	e := newEnv(t)
	src := capPack(t, "tools", nil, nil)
	const bidi = "_x\u202ey" // reorders a line, and Windows allows it in a name
	for _, f := range []string{".env", "_lib/a", "_lib/_b", "skills/s/_h.py", "sub/.git", ".git/config", "sub/kept", bidi} {
		writeFile(t, filepath.Join(src, filepath.FromSlash(f)), "x")
	}
	writeFile(t, filepath.Join(src, "skills", "s", "SKILL.md"), "---\nname: s\ndescription: d\n---\nbody\n")

	want := `pack "tools": left out 4 whose names start with . or _: ` +
		".env, _lib/, " + strconv.Quote(bidi) + ", skills/s/_h.py; rename any that the pack needs"
	for _, run := range [][]string{{"--dry-run"}, nil, nil} {
		for _, asJSON := range []bool{false, true} {
			got := leftOut(t, e, asJSON, append([]string{"pack", "add", src}, run...)...)
			if len(got) != 1 || got[0] != want {
				t.Errorf("%v json=%v: %q, want %q", run, asJSON, got, want)
			}
		}
	}
	if exists(filepath.Join(e.home, ".rig-crew", "packs", "tools", ".env")) {
		t.Error("copied a left-out file")
	}

	clean := capPack(t, "clean", nil, nil)
	writeFile(t, filepath.Join(clean, ".git", "config"), "x")
	if got := leftOut(t, e, false, "pack", "add", clean); len(got) != 0 {
		t.Errorf("a pack with nothing left out: %q", got)
	}

	many := capPack(t, "many", nil, nil)
	var names []string
	for i := range 25 {
		name := fmt.Sprintf("_%02d", i)
		writeFile(t, filepath.Join(many, name), "x")
		names = append(names, name)
	}
	got := leftOut(t, e, false, "pack", "add", many)
	if len(got) != 1 || !strings.Contains(got[0], "left out 25 ") || !strings.Contains(got[0], ": "+strings.Join(names[:20], ", ")+" and 5 more;") {
		t.Errorf("25 names: %q", got)
	}

	linked := capPack(t, "linked", nil, nil)
	writeFile(t, filepath.Join(linked, "_lib", "a"), "x")
	if err := os.Symlink(filepath.Join(linked, "pack.json"), filepath.Join(linked, "_lib", "link")); err != nil {
		t.Skipf("no links: %v", err)
	}
	e.refused(t, 1, []string{"symlink"}, "pack", "add", linked)
}

// modeIs checks the permissions, where the system has them.
func modeIs(t *testing.T, want os.FileMode, path ...string) {
	t.Helper()
	fi, err := os.Stat(filepath.Join(path...))
	if err != nil {
		t.Error(err)
		return
	}
	if got := fi.Mode().Perm(); runtime.GOOS != "windows" && got != want {
		t.Errorf("%s: mode %o, want %o", filepath.Join(path...), got, want)
	}
}

func chmod(t *testing.T, mode os.FileMode, path ...string) {
	t.Helper()
	if err := os.Chmod(filepath.Join(path...), mode); err != nil {
		t.Fatal(err)
	}
}

func unchanged(t *testing.T, e *env, args ...string) {
	t.Helper()
	if out, _ := e.ok(t, args...); !strings.Contains(out, "nothing to change") {
		t.Errorf("%v: %q", args, out)
	}
}

func TestPackAdd_KeepsTheExecutableBit(t *testing.T) {
	e := newCodexEnv(t)
	src := capPack(t, "tools", nil, nil)
	for name, data := range map[string]string{"SKILL.md": "---\nname: runner\ndescription: d\n---\nbody\n", "run.sh": "#!/bin/sh\n", "data.txt": "d"} {
		writeFile(t, filepath.Join(src, "skills", "runner", name), data)
	}
	chmod(t, 0o755, src, "skills", "runner", "run.sh")

	add := []string{"pack", "add", src}
	e.ok(t, add...)
	stored := filepath.Join(e.home, ".rig-crew", "packs", "tools", "skills", "runner")
	modeIs(t, 0o755, stored, "run.sh")
	modeIs(t, 0o644, stored, "data.txt")
	unchanged(t, e, add...)

	// The record holds nothing about the bit.
	manifest := filepath.Join(e.home, ".rig-crew", "manifest.json")
	recorded := readFile(t, manifest)
	chmod(t, 0o644, src, "skills", "runner", "run.sh")
	unchanged(t, e, add...)
	if readFile(t, manifest) != recorded || strings.Contains(recorded, `"exec`) {
		t.Errorf("manifest: %s", readFile(t, manifest))
	}

	installs := [][]string{{"install", "tools"}, {"install", "tools", "--harness", "codex"}}
	claudeSkill := filepath.Join(e.home, ".rig-crew", "claude", "tools", "plugins", "tools", "skills", "runner")
	codexSkill := e.codexDir("tools", "skills", "runner")
	for _, args := range installs {
		e.ok(t, args...)
		unchanged(t, e, args...)
	}
	for _, dir := range []string{claudeSkill, codexSkill} {
		modeIs(t, 0o755, dir, "run.sh")
		modeIs(t, 0o644, dir, "data.txt")
	}

	e.ok(t, "profile", "new", "kit", "--packs", "tools")
	global := []string{"use", "kit", "--global", "--harness", "codex"}
	project := []string{"use", "kit", "--project", e.proj, "--harness", "codex"}
	for base, args := range map[string][]string{e.home: global, e.proj: project} {
		e.ok(t, args...)
		unchanged(t, e, args...)
		modeIs(t, 0o755, copied(base, "runner", "run.sh"))
		modeIs(t, 0o644, copied(base, "runner", "data.txt"))
		modeIs(t, 0o644, copied(base, "runner", ".rig-crew-copy"))
	}
	modeIs(t, 0o644, copied(e.proj, "runner", ".gitignore"))
	e.ok(t, "use", "--off", "--project", e.proj, "--harness", "codex")

	// A copy that lacks only the bit is listed as outdated but does not stop run.
	if runtime.GOOS != "windows" {
		if err := os.Mkdir(filepath.Join(e.proj, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		c := &codexRun{env: e, repo: realPath(t, e.proj), adapter: codex.New(), command: os.Args[0]}
		refresh := "rig-crew use kit --global --harness codex"
		if out, _ := e.ok(t, "status"); strings.Contains(out, refresh) {
			t.Errorf("outdated too early: %s", out)
		}
		chmod(t, 0o644, copied(e.home, "runner", "run.sh"))
		if out, _ := e.ok(t, "status"); !strings.Contains(out, refresh) {
			t.Errorf("status lacks %q: %s", refresh, out)
		}
		c.started(t, c.repo, "kit")
		e.ok(t, global...)
		modeIs(t, 0o755, copied(e.home, "runner", "run.sh"))
	}

	// A chmod in either direction stops nothing.
	for _, dir := range []string{stored, claudeSkill, codexSkill, filepath.Dir(copied(e.home, "runner", "run.sh"))} {
		chmod(t, 0o644, dir, "run.sh")
		chmod(t, 0o755, dir, "data.txt")
	}
	e.ok(t, global...)
	modeIs(t, 0o755, copied(e.home, "runner", "data.txt"))
	chmod(t, 0o644, copied(e.home, "runner", "run.sh"))
	e.ok(t, "use", "--off", "--global", "--harness", "codex")
	e.ok(t, "uninstall", "tools")
	e.ok(t, "uninstall", "tools", "--harness", "codex")

	// Two packs bring one skill: the bit of either counts.
	for _, name := range []string{"one", "two"} {
		e.ok(t, "pack", "add", capPack(t, name, nil, map[string]any{"skills": []string{"discover"}}))
		e.ok(t, "install", name, "--harness", "codex")
	}
	chmod(t, 0o755, e.codexDir("two", "skills", "discover", "SKILL.md"))
	e.ok(t, "profile", "new", "both", "--packs", "one,two")
	e.ok(t, "use", "both", "--global", "--harness", "codex")
	modeIs(t, 0o755, copied(e.home, "discover", "SKILL.md"))

	// install --from and install --role carry the bit too.
	from := overlaySkill(t, "Ours.")
	writeFile(t, filepath.Join(from, "pool", "skills", "discover", "run.sh"), "#!/bin/sh\n")
	chmod(t, 0o755, from, "pool", "skills", "discover", "run.sh")
	for harness, skill := range map[string]func(r *env) string{
		"claude": func(r *env) string {
			return filepath.Join(r.home, ".rig-crew", "claude", "product-owner", "plugins", "product-owner", "skills", "discover")
		},
		"codex": func(r *env) string { return copied(r.proj, "discover") },
	} {
		r := newCodexEnv(t)
		role := []string{"install", "--role", "product-owner", "--harness", harness, "--workflow", "team-handoff", "--project", r.proj, "--from", from}
		r.ok(t, role...)
		unchanged(t, r, role...)
		modeIs(t, 0o755, skill(r), "run.sh")
	}
}
