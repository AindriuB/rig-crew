package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/rigcli"
)

// rawFree fails if raw is printed as it is, or a line is forged.
func rawFree(t *testing.T, out, raw string) {
	t.Helper()
	unforged(t, out)
	if out == "" || strings.Contains(out, raw) {
		t.Fatalf("raw %q in %q", raw, out)
	}
}

func TestStatus_EscapesOnlyWhatCannotBeShown(t *testing.T) {
	for _, s := range []string{"a b", "a\u3000b", "a\u00a0b", "a\u200db", "é"} {
		if got := showText(s); got != s {
			t.Errorf("%q shown as %q", s, got)
		}
	}
	for _, r := range []string{"\n", "\t", "\x1b", "\x7f", "\u0085", "\u2028", "\u2029", "\u202a", "\u202e", "\u2066", "\u2069", "\xff"} {
		if got := showText("a" + r); got != strconv.Quote("a"+r) {
			t.Errorf("%q shown as %q", "a"+r, got)
		}
	}
}

func TestUse_MissingPacksKeepsTheInstallLine(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	e.ok(t, "uninstall", "one")
	code, _, errs := e.run("use", "one", "--global")
	if code != 1 || !strings.Contains(errs, "\nrun: rig-crew install one\n") {
		t.Fatalf("code=%d err=%q", code, errs)
	}
}

// The errors install raises from a project's manifest stay on their lines.
func TestUse_EscapesErrorsFromAProjectManifest(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	e.ok(t, "use", "one", "--project", e.proj)
	for _, field := range []string{"home", "project", "root"} {
		t.Run(field, func(t *testing.T) {
			path := filepath.Join(e.proj, ownState, "manifest.json")
			was := readFile(t, path)
			defer writeFile(t, path, was)
			editManifest(t, e.proj, func(r map[string]any) {
				r["activation:project"].(map[string]any)[field] = "/x" + forged
			})
			for _, args := range [][]string{{"use", "one", "--project", e.proj}, {"use", "--off", "--project", e.proj}} {
				code, _, errs := e.run(args...)
				if field == "root" && code == 0 {
					continue // only an apply compares the root
				}
				if code != 1 {
					t.Fatalf("%v: code=%d err=%q", args, code, errs)
				}
				rawFree(t, errs, "/x"+forged)
			}
		})
	}
}

func TestUseOff_EscapesAConflictPath(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	dir := oddProject(t)
	e.ok(t, "use", "one", "--project", dir)
	writeFile(t, filepath.Join(dir, ".claude", "x"), "changed")
	editManifest(t, dir, func(r map[string]any) {
		r["activation:project"].(map[string]any)["files"] = map[string]string{"x": "0"}
	})
	code, _, errs := e.run("use", "--off", "--project", dir)
	if code != 1 || !strings.Contains(errs, "nothing written:\n  ") {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	rawFree(t, errs, dir)
}

func TestUse_EscapesProjectArguments(t *testing.T) {
	e := newEnv(t)
	dir := oddProject(t)
	missing := filepath.Join(dir, "missing")
	file := filepath.Join(dir, "file")
	writeFile(t, file, "")
	role := []string{"install", "--role", "developer", "--harness", "claude", "--workflow", "solo", "--project"}
	for _, args := range [][]string{
		{"use", "one", "--project", missing},
		{"status", "--project", missing},
		append(slices.Clone(role), missing),
		append(slices.Clone(role), file),
		{"uninstall", "--role", "developer", "--harness", "claude", "--project", dir},
	} {
		code, _, errs := e.run(args...)
		if code == 0 {
			t.Fatalf("%v: code=0", args)
		}
		rawFree(t, errs, dir)
	}
	e.home = dir
	code, _, errs := e.run("use", "one", "--project", dir)
	if code != 2 || !strings.Contains(errs, "home directory") {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	rawFree(t, errs, dir)
}

func TestStatus_EscapesAProjectWithNothingActive(t *testing.T) {
	dir := oddProject(t)
	out, _ := newEnv(t).ok(t, "status", "--project", dir)
	rawFree(t, out, dir)
}

func TestUseOff_EscapesAProjectThatCannotBeListed(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	dir := oddProject(t)
	e.ok(t, "use", "one", "--project", dir)
	path := filepath.Join(dir, ownState, "manifest.json")
	if err := os.Rename(path, path+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".real", path); err != nil {
		t.Fatal(err)
	}
	_, errs := e.ok(t, "use", "--off", "--global")
	if !strings.Contains(errs, "cannot check which projects") {
		t.Fatalf("err=%q", errs)
	}
	rawFree(t, errs, dir)
}

func TestStatus_EscapesHarnessAndUnknownPackNames(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	e.ok(t, "use", "one", "--global")
	harness, pack := "h"+forged, "gone\noutdated /p"
	editManifest(t, e.home, func(r map[string]any) {
		r["pack:one:claude"].(map[string]any)["harness"] = harness
		r["pack:"+pack+":x"] = r["pack:one:claude"]
		r["activation:global"].(map[string]any)["activation"].(map[string]any)["packs"] = []string{pack}
	})
	out, _ := e.ok(t, "status")
	noForgery(t, out, harness, pack)
	out, _ = e.ok(t, "pack", "list")
	noForgery(t, out, harness, pack)
}

func TestRun_DryRunNamesTheWholeCommandEscaped(t *testing.T) {
	e := newEnv(t)
	e.home = oddProject(t)
	e.pack(t, "one", spec{})
	e.ok(t, "profile", "new", "flow", "--packs", "one", "--workflow", "solo")
	args := []string{"line one\nline two", "a\tb\x1b\u0085", "\u2028\u2029\u202e\u2066\xff"}
	code, out, errs := e.runIn(e.proj, "", append([]string{"run", "--profile", "flow", "--dry-run", "--", "claude", "-p"}, args...)...)
	if code != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out, errs)
	}
	rawFree(t, out, e.home)
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	for _, line := range lines {
		if !canShow(line) {
			t.Fatalf("raw character in %q", line)
		}
	}
	// The session file is named first, escaped as SessionArgs must show it.
	session := strings.TrimPrefix(lines[0], "would write ")
	want := " -p"
	for _, a := range args {
		want += " " + strconv.Quote(a)
	}
	got := lines[len(lines)-1]
	if !strings.HasPrefix(got, "would run: claude --settings "+session+" ") || !strings.HasSuffix(got, want) {
		t.Fatalf("out=%q", out)
	}
}

func TestRun_ClearingFailureEscapesTheError(t *testing.T) {
	e := newEnv(t)
	e.home = oddProject(t)
	e.pack(t, "one", spec{})
	lock := filepath.Join(e.home, ownState, "lock")
	fakeHarness(t, "lock:"+lock)
	code, _, errs := e.runIn(e.proj, "", "run", "--profile", "one", "--", os.Args[0])
	if code != 3 {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	rawFree(t, errs, e.home)
}

func TestListAndInstall_EscapeRoleAndCatalogErrors(t *testing.T) {
	e := newEnv(t)
	dir := oddProject(t)
	// The overlay is a file, so loading it fails with its path.
	broken := filepath.Join(dir, "broken")
	writeFile(t, filepath.Join(broken, "packs"), "")
	code, _, errs := e.run("list", "--from", broken)
	if code != 1 {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	rawFree(t, errs, dir)

	wf := filepath.Join(dir, "workflows", "solo.json")
	writeFile(t, wf, `{"name":"solo"}`)
	problem, err := json.Marshal(map[string]any{"valid": false, "problems": []map[string]string{{"path": "p" + forged, "message": "m" + forged}}})
	if err != nil {
		t.Fatal(err)
	}
	e.fake.On([]string{"rig", "workflow", "validate", wf, "--json"}, rigcli.Output{Stdout: problem, ExitCode: 1}, nil)
	code, _, errs = e.run(e.installArgs("--from", dir)...)
	if code != 1 || !strings.Contains(errs, "is not valid") {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	rawFree(t, errs, dir)
}

// pasted runs a printed command in sh, with rig-crew a stand-in that returns its
// arguments, and fails if the shell ran anything inside one.
func pasted(t *testing.T, out, lead string, want ...string) {
	t.Helper()
	_, rest, ok := strings.Cut(out, lead+"rig-crew ")
	if !ok {
		t.Fatalf("no %q command in %q", lead, out)
	}
	line, _, _ := strings.Cut(rest, "\n")
	bin, work := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "rig-crew"), []byte("#!/bin/sh\nfor a in \"$@\"; do printf '%s\\0' \"$a\"; done\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", "rig-crew "+line)
	cmd.Dir, cmd.Env = work, []string{"PATH=" + bin + ":/usr/bin:/bin"}
	got, err := cmd.Output()
	if err != nil {
		t.Fatalf("%q: %v", line, err)
	}
	if args := strings.Split(strings.TrimSuffix(string(got), "\x00"), "\x00"); !slices.Equal(args, want) {
		t.Fatalf("%q gave %q, want %q", line, args, want)
	}
	if left, err := os.ReadDir(work); err != nil || len(left) != 0 {
		t.Fatalf("%q ran something: %v %v", line, left, err)
	}
}

func TestStatus_PrintedCommandsReachTheShellUnchanged(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	for _, folder := range []string{"a\u3000b", "x$(touch PWNED)\u200dz", "it's `touch PWNED`"} {
		e := newEnv(t)
		e.pack(t, "one", spec{deny: []string{"task drop"}})
		e.pack(t, "two", spec{allow: []string{"task drop"}})
		dir := filepath.Join(realPath(t, t.TempDir()), folder)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		e.ok(t, "use", "one", "--project", dir)
		e.ok(t, "use", "two", "--global")
		out, _ := e.ok(t, "status")
		pasted(t, out, "refresh with: ", "use", "one", "--project", dir)

		editManifest(t, e.home, func(r map[string]any) {
			r["session:"+folder] = map[string]any{"activation": map[string]any{
				"harness": "claude", "level": "session", "packs": []string{"one"}}}
		})
		out, _ = e.ok(t, "status")
		pasted(t, out, "run: ", "use", "--off", "--session", folder)
		_, _, errs := e.run("uninstall", "one")
		pasted(t, errs, "run: ", "use", "--off", "--session", folder)

		code, out, errs := e.runIn(e.proj, "", "run", "--profile", "two", "--dry-run", "--", "rig-crew", folder)
		if code != 0 {
			t.Fatalf("code=%d err=%q", code, errs)
		}
		_, after, _ := strings.Cut(out, "--settings ")
		settings, _, _ := strings.Cut(after, " ")
		pasted(t, out, "would run: ", "--settings", strings.Trim(settings, "'"), folder)
	}
}

func TestRun_ClearingCommandReachesTheShellUnchanged(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	e := newEnv(t)
	e.pack(t, "one", spec{})
	fakeHarness(t, "lock:"+filepath.Join(e.home, ownState, "lock"))
	_, _, errs := e.runIn(e.proj, "", "run", "--profile", "one", "--", os.Args[0])
	pasted(t, errs, "run: ", "use", "--off", "--session", e.sessions(t)[0])
}

func TestStatus_JSONKeepsTheExactCommand(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{deny: []string{"task drop"}})
	e.pack(t, "two", spec{allow: []string{"task drop"}})
	dir := oddProject(t)
	e.ok(t, "use", "one", "--project", dir)
	e.ok(t, "use", "two", "--global")
	out, _ := e.ok(t, "status", "--json")
	var got statusOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Outdated) != 1 || got.Outdated[0].Command != "rig-crew use one --project "+quoteArg(dir) {
		t.Fatalf("outdated %+v", got.Outdated)
	}
}
