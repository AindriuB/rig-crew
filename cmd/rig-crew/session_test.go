package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	crew "github.com/AindriuB/rig-crew"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/claude"
)

const (
	childEnv = "RIG_CREW_TEST_CHILD" // what the child does
	childDir = "RIG_CREW_TEST_DIR"   // where it reports
)

// childSaw is what the fake harness found when it ran.
type childSaw struct {
	Args     []string
	Settings string
}

// init turns the test binary into the fake harness. It runs before the test
// flags are parsed, so the harness arguments reach it untouched.
func init() {
	mode := os.Getenv(childEnv)
	if mode == "" {
		return
	}
	dir := os.Getenv(childDir)
	saw := childSaw{Args: os.Args[1:]}
	if len(os.Args) > 2 && os.Args[1] == "--settings" {
		b, _ := os.ReadFile(os.Args[2])
		saw.Settings = string(b)
	}
	b, _ := json.Marshal(saw)
	_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("saw-%d", os.Getpid())), b, 0o644)
	verb, arg, _ := strings.Cut(mode, ":")
	switch verb {
	case "exit":
		in, _ := io.ReadAll(os.Stdin)
		fmt.Fprintf(os.Stdout, "out %s", in)
		fmt.Fprint(os.Stderr, "err")
		n, _ := strconv.Atoi(arg)
		os.Exit(n)
	case "lock": // another rig-crew holds the lock when the child ends
		_ = os.WriteFile(arg, nil, 0o644)
		os.Exit(3)
	case "wait": // until the test says so
		for range 2000 {
			if _, err := os.Stat(filepath.Join(dir, "release")); err == nil {
				os.Exit(0)
			}
			time.Sleep(5 * time.Millisecond)
		}
		os.Exit(9)
	}
	childSignals(verb, dir)
	os.Exit(9)
}

// runIn is env.run with a working directory and stdin.
func (e *env) runIn(cwd, stdin string, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	d := deps{HomeDir: func() (string, error) { return e.home, nil }, Content: crew.Content(), Registry: harness.NewRegistry(claude.New()), Rig: e.fake,
		Cwd: func() (string, error) { return cwd, nil }, Stdin: strings.NewReader(stdin)}
	code := run(context.Background(), args, &out, &errb, d)
	return code, out.String(), errb.String()
}

// fakeHarness sets what the child does and returns where it reports.
func fakeHarness(t *testing.T, mode string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(childEnv, mode)
	t.Setenv(childDir, dir)
	return dir
}

func children(t *testing.T, dir string) []childSaw {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "saw-*"))
	var out []childSaw
	for _, f := range files {
		var s childSaw
		if json.Unmarshal([]byte(readFile(t, f)), &s) == nil {
			out = append(out, s)
		}
	}
	return out
}

func sessionSettings(t *testing.T, s childSaw) settingsFile {
	t.Helper()
	var f settingsFile
	if err := json.Unmarshal([]byte(s.Settings), &f); err != nil {
		t.Fatalf("%v: %q", err, s.Settings)
	}
	return f
}

// cleared fails unless no session record or file is left.
func (e *env) cleared(t *testing.T) {
	t.Helper()
	if a := e.sessions(t); len(a) != 0 {
		t.Fatalf("session records left: %v", a)
	}
	if files, _ := filepath.Glob(filepath.Join(e.home, ownState, "claude", "sessions", "*")); len(files) != 0 {
		t.Fatalf("session files left: %v", files)
	}
}

func (e *env) sessions(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, a := range e.state(t).Activations {
		if a.Level == "session" {
			out = append(out, strings.TrimPrefix(a.Owner, "session:"))
		}
	}
	return out
}

func TestRun_StartsTheCommandWithTheSession(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{deny: []string{"task drop"}})
	for range 2 {
		dir := fakeHarness(t, "exit:4")
		code, out, errs := e.runIn(e.proj, "ping", "run", "--profile", "one", "--", os.Args[0], "a b", "$(x); y", "--profile", "--")
		if code != 4 || out != "out ping" || errs != "err" {
			t.Fatalf("code=%d out=%q err=%q", code, out, errs)
		}
		saw := children(t, dir)
		if len(saw) != 1 || saw[0].Args[0] != "--settings" || !slices.Equal(saw[0].Args[2:], []string{"a b", "$(x); y", "--profile", "--"}) {
			t.Fatalf("saw %+v", saw)
		}
		f := sessionSettings(t, saw[0])
		if !f.Enabled[plugin("one")] || !slices.Equal(f.Permissions.Deny, []string{"Bash(rig task drop *)"}) {
			t.Fatalf("settings %+v", f)
		}
		e.cleared(t)
	}
}

func TestRun_CommandUsageErrors(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	for _, args := range [][]string{
		{"run", "--", "x"},
		{"run", "--profile", "", "--", "x"},
		{"run", "--profile", "one"},
		{"run", "--profile", "one", "x"},
		{"run", "--profile", "one", "--"},
		{"run", "--profile", "one", "x", "--", "y"},
		{"run", "--profile", "--", "x"},
		{"run", "--bogus", "--", "x"},
	} {
		e.refused(t, 2, nil, args...)
	}
}

func TestRun_RunsTheSameChecks(t *testing.T) {
	e := newEnv(t)
	dir := fakeHarness(t, "exit:0")
	e.pack(t, "one", spec{allow: []string{"task drop"}})
	e.pack(t, "two", spec{deny: []string{"task drop"}})
	e.ok(t, "pack", "add", capPack(t, "loose", nil, nil))
	e.ok(t, "profile", "new", "loose", "--packs", "loose")
	e.refused(t, 1, []string{"overlaps"}, "run", "--profile", "one,two", "--", os.Args[0])
	e.refused(t, 1, []string{"rig-crew install loose"}, "run", "--profile", "loose", "--", os.Args[0])
	if len(children(t, dir)) != 0 {
		t.Fatal("the command ran")
	}
}

func TestRun_TurnsOffAndWarnsForTheLevelsAbove(t *testing.T) {
	e := newEnv(t)
	for _, n := range []string{"global", "parent", "here", "other", "mine"} {
		s := spec{deny: []string{"task " + n}}
		if n == "mine" {
			s = spec{allow: []string{"task global", "task parent", "task here", "task other"}}
		}
		e.pack(t, n, s)
	}
	outer := t.TempDir()
	parent := filepath.Join(outer, "p")
	here := filepath.Join(parent, "here")
	cwd := filepath.Join(here, "deep")
	other := filepath.Join(outer, "other")
	for _, d := range []string{cwd, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.ok(t, "use", "global", "--global")
	e.ok(t, "use", "parent", "--project", parent)
	e.ok(t, "use", "here", "--project", here)
	e.ok(t, "use", "other", "--project", other)
	link := filepath.Join(t.TempDir(), "cwd")
	e.symlink(t, cwd, link)
	dir := fakeHarness(t, "exit:0")
	code, out, errs := e.runIn(link, "", "run", "--profile", "mine", "--", os.Args[0])
	if code != 0 || out != "out " {
		t.Fatalf("code=%d out=%q err=%q", code, out, errs)
	}
	want := map[string]bool{plugin("mine"): true, plugin("global"): false, plugin("parent"): false, plugin("here"): false}
	if got := sessionSettings(t, children(t, dir)[0]).Enabled; !reflect.DeepEqual(got, want) {
		t.Fatalf("enabled %v", got)
	}
	for _, w := range []string{`"task global"`, `"task parent"`, `"task here"`, "project " + realPath(t, here)} {
		if !strings.Contains(errs, w) {
			t.Fatalf("stderr lacks %s: %q", w, errs)
		}
	}
	if strings.Contains(errs, `"task other"`) {
		t.Fatalf("warned for another project: %q", errs)
	}
}

func TestRun_CommandThatCannotStartClears(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	code, _, errs := e.runIn(e.proj, "", "run", "--profile", "one", "--", filepath.Join(e.proj, "no-such-command"))
	if code != 1 || !strings.Contains(errs, "no-such-command") {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	e.cleared(t)
}

func TestRun_ClearingFailureKeepsTheChildExitCode(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	lock := filepath.Join(e.home, ownState, "lock")
	fakeHarness(t, "lock:"+lock)
	code, _, errs := e.runIn(e.proj, "", "run", "--profile", "one", "--", os.Args[0])
	s := e.sessions(t)
	if code != 3 || len(s) != 1 || !strings.Contains(errs, "lock") || !strings.Contains(errs, "rig-crew use --off --session "+s[0]) {
		t.Fatalf("code=%d sessions=%v err=%q", code, s, errs)
	}
	// The command it prints clears what was left.
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	checkIdempotent(t, e, []string{"use", "--off", "--session", s[0]})
	e.cleared(t)
}

// waitFor polls, failing after ten seconds.
func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 2000 {
		if done() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestRun_TwoAtOnceLeaveEachOtherAlone(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	dir := fakeHarness(t, "wait")
	done := make(chan int, 2)
	start := func() {
		code, _, _ := e.runIn(e.proj, "", "run", "--profile", "one", "--", os.Args[0])
		done <- code
	}
	go start()
	waitFor(t, "the first child", func() bool { return len(children(t, dir)) == 1 })
	go start()
	waitFor(t, "the second child", func() bool { return len(children(t, dir)) == 2 })
	if s := e.sessions(t); len(s) != 2 {
		t.Fatalf("sessions %v", s)
	}
	saw := children(t, dir)
	if saw[0].Args[1] == saw[1].Args[1] {
		t.Fatalf("one session file for both: %v", saw[0].Args)
	}
	writeFile(t, filepath.Join(dir, "release"), "")
	for range 2 {
		// Clearing at the same moment may meet the other's lock, which run reports.
		if code := <-done; code != 0 {
			t.Fatalf("code=%d", code)
		}
	}
}
