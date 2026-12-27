package main

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"unicode"

	crew "github.com/AindriuB/rig-crew"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/claude"
	"github.com/AindriuB/rig-crew/internal/harness/codex"
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/plan"
)

// changedSolo is the built-in content with other bytes in the solo workflow.
type changedSolo struct{ fs.FS }

func (c changedSolo) Open(name string) (fs.File, error) {
	if name != "workflows/solo.json" {
		return c.FS.Open(name)
	}
	b, err := fs.ReadFile(c.FS, name)
	if err != nil {
		return nil, err
	}
	return fstest.MapFS{name: {Data: append(b, '\n')}}.Open(name)
}

// runChanged is run with the changed content, started in the project folder.
func (e *env) runChanged(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	d := deps{HomeDir: func() (string, error) { return e.home, nil }, Content: changedSolo{crew.Content()},
		Registry: harness.NewRegistry(claude.New(), codex.New()), Rig: e.fake,
		Cwd: func() (string, error) { return e.proj, nil }, Stdin: strings.NewReader("")}
	code := run(context.Background(), args, &out, &errb, d)
	return code, out.String(), errb.String()
}

// session records a session that was never cleared, as a killed run leaves one.
func (e *env) session(t *testing.T, name, harnessName string) {
	t.Helper()
	data, err := fs.ReadFile(crew.Content(), "workflows/solo.json")
	if err != nil {
		t.Fatal(err)
	}
	sd := filepath.Join(e.home, ownState)
	_, err = install.Apply(context.Background(), plan.Plan{Harness: harnessName, Owner: "session:" + name,
		Root: filepath.Join(sd, "claude"), StateDir: sd, Scope: homeScope(e.home),
		Activation: &plan.Activation{Harness: harnessName, Level: install.LevelSession},
		Workflow:   &plan.WorkflowFile{Name: "solo", Path: e.workflowFile(), Data: data}}, install.Options{})
	if err != nil {
		t.Fatal(err)
	}
}

func (e *env) soloProfile(t *testing.T) {
	t.Helper()
	e.pack(t, "one", spec{})
	e.ok(t, "profile", "new", "solo-one", "--packs", "one", "--workflow", "solo")
}

// spacedProject is a project whose path has to be quoted.
func spacedProject(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "my proj")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return realPath(t, dir)
}

func TestUse_WorkflowInUseNamesEachOff(t *testing.T) {
	e := newEnv(t)
	e.soloProfile(t)
	spaced := spacedProject(t)
	e.ok(t, "use", "solo-one", "--global")
	e.ok(t, "use", "solo-one", "--project", spaced)
	e.session(t, "run-9", "claude")
	e.session(t, "run-10", "codex")
	e.oldInstall(t, "developer", "claude", "solo", e.proj)

	want := []string{
		"active globally; to free it, run: rig-crew use --off --global\n",
		"active in project " + spaced + "; to free it, run: rig-crew use --off --project " + quoteArg(spaced) + "\n",
		"active in session run-9; once that session has ended, run: rig-crew use --off --session run-9\n",
		"active in session run-10; once that session has ended, run: rig-crew use --off --session run-10 --harness codex\n",
		"role developer is installed in " + filepath.Join(e.proj, ".claude") + "; remove it with rig-crew uninstall --role developer",
		e.workflowFile(),
	}
	other := t.TempDir()
	before := snapshot(t, e.home, e.proj, spaced, other)
	for _, args := range [][]string{
		{"use", "solo-one", "--project", other},
		{"use", "solo-one", "--project", other, "--dry-run"},
		{"run", "--profile", "solo-one", "--", os.Args[0]},
		{"run", "--profile", "solo-one", "--dry-run", "--", os.Args[0]},
	} {
		code, _, errs := e.runChanged(args...)
		if code != 1 {
			t.Fatalf("%v: code=%d err=%q", args, code, errs)
		}
		for _, w := range want {
			if !strings.Contains(errs, w) {
				t.Fatalf("%v: stderr %q lacks %q", args, errs, w)
			}
		}
	}
	if !reflect.DeepEqual(before, snapshot(t, e.home, e.proj, spaced, other)) {
		t.Fatal("a refusal wrote")
	}
}

// words splits a printed command as a shell would, for the quoting quoteArg does.
func words(line string) []string {
	var out []string
	var word strings.Builder
	var quote rune
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote == 0 && (r == '\'' || r == '"'):
			quote = r
		case quote == 0 && r == ' ':
			out = append(out, word.String())
			word.Reset()
		default:
			word.WriteRune(r)
		}
	}
	return append(out, word.String())
}

func TestUse_WorkflowFreedByTheNamedCommands(t *testing.T) {
	e := newEnv(t)
	e.soloProfile(t)
	spaced := spacedProject(t)
	e.ok(t, "use", "solo-one", "--global")
	e.ok(t, "use", "solo-one", "--project", spaced)
	e.session(t, "run-9", "claude")

	code, _, errs := e.runChanged("use", "solo-one", "--global")
	if code != 1 {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	ran := 0
	for _, line := range strings.Split(errs, "\n") {
		if _, command, ok := strings.Cut(line, "run: rig-crew "); ok {
			if code, _, errs := e.runChanged(words(command)...); code != 0 {
				t.Fatalf("%s: code=%d err=%q", command, code, errs)
			}
			ran++
		}
	}
	if ran != 2 { // the project and the session; the global one is being replaced
		t.Fatalf("ran %d commands of %q", ran, errs)
	}
	if code, _, errs := e.runChanged("use", "solo-one", "--global"); code != 0 {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	// The only user updates the file with a plain use.
	changed := readFile(t, e.workflowFile())
	e.ok(t, "use", "solo-one", "--global")
	if readFile(t, e.workflowFile()) == changed {
		t.Fatal("not updated")
	}
}

func TestRun_WorkflowInUseStartsNothing(t *testing.T) {
	e := newEnv(t)
	e.soloProfile(t)
	e.ok(t, "use", "solo-one", "--global")
	dir := fakeHarness(t, "exit:0")
	before := snapshot(t, e.home, e.proj)
	code, _, errs := e.runChanged("run", "--profile", "solo-one", "--", os.Args[0])
	if code != 1 || !strings.Contains(errs, "rig-crew use --off --global") {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	if len(children(t, dir)) != 0 || !reflect.DeepEqual(before, snapshot(t, e.home, e.proj)) {
		t.Fatal("a child started or something was written")
	}
	if got := e.state(t).Activations; len(got) != 1 {
		t.Fatalf("a session record was left: %+v", got)
	}
}

// An owner of no known form is not offered the old role's uninstall command.
func TestShowInUse_UnknownActivationIsNotARole(t *testing.T) {
	got := errText(&install.WorkflowInUseError{Path: "/w/solo.json", Users: []install.WorkflowUser{
		{Owner: "activation:user", Level: install.LevelUnknown, Root: "/r"}}})
	if !strings.Contains(got, "activation:user") || strings.Contains(got, "uninstall") {
		t.Fatalf("%q", got)
	}
}

// Text from a manifest neither reaches the terminal raw nor forges a line.
func TestShowInUse_HostileTextIsEscaped(t *testing.T) {
	const bad = "x\n\x1brun: rig-crew evil"
	users := []install.WorkflowUser{
		{Owner: bad, Harness: bad, Level: install.LevelGlobal, Project: bad, Root: bad},
		{Owner: bad, Harness: bad, Level: install.LevelProject, Project: bad, Root: bad},
		{Owner: "session:" + bad, Harness: bad, Level: install.LevelSession, Project: bad, Root: bad},
		{Owner: bad, Harness: bad, Level: install.LevelUnknown, Project: bad, Root: bad},
		{Owner: bad, Harness: bad, Project: bad, Root: bad},
	}
	got := errText(&install.WorkflowInUseError{Path: bad, Users: users})
	if n := strings.Count(got, "\n"); n != len(users) {
		t.Fatalf("%d line breaks for %d users: %q", n, len(users), got)
	}
	for _, line := range strings.Split(got, "\n") {
		if strings.ContainsFunc(line, unicode.IsControl) {
			t.Fatalf("raw control character: %q", line)
		}
	}
}
