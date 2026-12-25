package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/install"
)

func (e *env) status(t *testing.T, args ...string) statusOut {
	t.Helper()
	out, _ := e.ok(t, append([]string{"status", "--json"}, args...)...)
	var s statusOut
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	return s
}

func TestStatus_NothingInstalled(t *testing.T) {
	e := newEnv(t)
	s := e.status(t)
	if len(s.Installed)+len(s.Projects)+len(s.Stale)+len(s.Outdated)+len(s.Sessions) != 0 || len(s.Global) != 0 {
		t.Fatalf("%+v", s)
	}
	e.ok(t, "status")
	e.refused(t, 2, nil, "status", "extra")
}

func TestStatus_ShowsInstalledActiveAndSizes(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{always: "12345"})
	e.pack(t, "two", spec{always: "123", paths: "not counted"})
	e.ok(t, "use", "one,two", "--global")
	e.ok(t, "use", "two", "--project", e.proj)
	other := t.TempDir()
	e.ok(t, "use", "one", "--project", other)

	s := e.status(t)
	if !reflect.DeepEqual(s.Installed, []installedOut{{"one", []string{"claude"}}, {"two", []string{"claude"}}}) {
		t.Fatalf("installed %+v", s.Installed)
	}
	if len(s.Global) != 1 {
		t.Fatalf("global %+v", s.Global)
	}
	g := s.Global[0]
	if !reflect.DeepEqual(g.Profiles, []string{"one", "two"}) || !reflect.DeepEqual(g.Packs, []string{"one", "two"}) || g.AlwaysBytes != 8 {
		t.Fatalf("global %+v", g)
	}
	if len(s.Projects) != 2 {
		t.Fatalf("projects %+v", s.Projects)
	}
	s = e.status(t, "--project", e.proj)
	if len(s.Projects) != 1 || s.Projects[0].Project != realPath(t, e.proj) || s.Projects[0].AlwaysBytes != 3 {
		t.Fatalf("projects %+v", s.Projects)
	}
	out, _ := e.ok(t, "status", "--project", e.proj)
	for _, w := range []string{"one  claude", "global: profiles one, two  packs one, two  always-on steering 8 bytes", "project " + realPath(t, e.proj), "3 bytes"} {
		if !strings.Contains(out, w) {
			t.Fatalf("lacks %q: %q", w, out)
		}
	}
	if out, _ := e.ok(t, "status", "--project", t.TempDir()); !strings.Contains(out, "nothing active") {
		t.Fatalf("out %q", out)
	}
}

func TestStatus_NamesAPackMissingFromTheCatalog(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{always: "12345"})
	e.ok(t, "use", "one", "--global")
	if err := os.RemoveAll(filepath.Join(e.home, ownState, "packs", "one")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(e.home, ownState, "profiles", "one.json")); err != nil {
		t.Fatal(err)
	}
	if g := e.status(t).Global; len(g) != 1 || !reflect.DeepEqual(g[0].Unknown, []string{"one"}) {
		t.Fatalf("global %+v", g)
	}
	out, _ := e.ok(t, "status")
	if !strings.Contains(out, "not in the catalog: one") {
		t.Fatalf("out %q", out)
	}
}

func TestStatus_StaleAndOutdatedProjects(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	e.pack(t, "two", spec{})
	e.ok(t, "use", "one", "--project", e.proj)
	stale := t.TempDir()
	e.ok(t, "use", "one", "--project", stale)
	if err := os.RemoveAll(filepath.Join(stale, ".rig-crew")); err != nil {
		t.Fatal(err)
	}
	e.ok(t, "use", "two", "--global")
	before := snapshot(t, e.home, e.proj)
	// Outdated projects are checked whichever project is shown.
	s := e.status(t, "--project", t.TempDir())
	if !reflect.DeepEqual(s.Stale, []string{realPath(t, stale)}) {
		t.Fatalf("stale %v", s.Stale)
	}
	want := "rig-crew use one --project " + quoteArg(realPath(t, e.proj))
	if len(s.Outdated) != 1 || s.Outdated[0].Command != want {
		t.Fatalf("outdated %+v", s.Outdated)
	}
	out, _ := e.ok(t, "status")
	if !strings.Contains(out, "stale "+realPath(t, stale)) || !strings.Contains(out, want) {
		t.Fatalf("out %q", out)
	}
	if !reflect.DeepEqual(before, snapshot(t, e.home, e.proj)) {
		t.Fatal("status wrote")
	}
}

func TestStatus_ListsSessionsAndUninstallPrintsTheClear(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	// A record that a killed run left.
	lock := filepath.Join(e.home, ownState, "lock")
	fakeHarness(t, "lock:"+lock)
	e.runIn(e.proj, "", "run", "--profile", "one", "--", os.Args[0])
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	names := e.sessions(t)
	if len(names) != 1 {
		t.Fatalf("sessions %v", names)
	}
	cmd := "rig-crew use --off --session " + names[0]
	s := e.status(t)
	if len(s.Sessions) != 1 || s.Sessions[0].Name != names[0] || s.Sessions[0].Command != cmd || !reflect.DeepEqual(s.Sessions[0].Profiles, []string{"one"}) {
		t.Fatalf("sessions %+v", s.Sessions)
	}
	out, _ := e.ok(t, "status")
	for _, w := range []string{names[0], cmd, "only once that session has ended"} {
		if !strings.Contains(out, w) {
			t.Fatalf("lacks %q: %q", w, out)
		}
	}
	e.refused(t, 1, []string{cmd, "once that session has ended"}, "uninstall", "one")
	e.ok(t, "use", "--off", "--session", names[0])
	e.ok(t, "uninstall", "one")
	if st, err := install.ReadState(e.home, ""); err != nil || len(st.Activations) != 0 {
		t.Fatal(err, st)
	}
}
