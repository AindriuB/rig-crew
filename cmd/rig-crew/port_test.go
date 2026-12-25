package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	crew "github.com/AindriuB/rig-crew"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/fake"
	"github.com/AindriuB/rig-crew/internal/install"
)

// probe is a fake under Claude's name, so it sees what the real adapter
// installed and activated. It stops each command once it has the request.
func probe() *fake.Harness {
	return &fake.Harness{HarnessName: "claude", Err: errors.New("probe stop")}
}

// probeRun runs args with h as the only adapter.
func (e *env) probeRun(h *fake.Harness, cwd string, args ...string) (int, string) {
	var out, errb bytes.Buffer
	d := e.deps(cwd, strings.NewReader(""))
	d.Registry, d.Content = harness.NewRegistry(h), crew.Content()
	d.Getenv = func(k string) string { return "env " + k }
	code := run(context.Background(), args, &out, &errb, d)
	return code, errb.String()
}

// requestOf is what run or use asked the adapter to render.
func (e *env) requestOf(t *testing.T, h *fake.Harness, cwd string, args ...string) harness.ActivationRequest {
	t.Helper()
	h.LastActivation = harness.ActivationRequest{}
	if code, errs := e.probeRun(h, cwd, args...); code != 1 || !strings.Contains(errs, "probe stop") {
		t.Fatalf("%v: code=%d err=%q", args, code, errs)
	}
	return h.LastActivation
}

func folderPaths(req harness.ActivationRequest) []string {
	var out []string
	for _, f := range req.Folders {
		out = append(out, f.Path)
	}
	return out
}

func mkdir(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPort_FoldersStopAtTheRepositoryRoot(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	for _, gitIsDir := range []bool{true, false} {
		repo := filepath.Join(realPath(t, t.TempDir()), "Repo")
		sub := filepath.Join(repo, "a")
		deep := mkdir(t, filepath.Join(sub, "b"))
		if gitIsDir {
			mkdir(t, filepath.Join(repo, ".git"))
		} else {
			writeFile(t, filepath.Join(repo, ".git"), "gitdir: elsewhere\n")
		}
		writeFile(t, filepath.Join(sub, "marker"), "m")
		want := []string{deep, sub, repo}
		run := []string{"run", "--profile", "one", "--", "x"}
		req := e.requestOf(t, probe(), deep, run...)
		if got := folderPaths(req); !reflect.DeepEqual(got, want) {
			t.Fatalf("session folders %q, want %q", got, want)
		}
		if b, err := fs.ReadFile(req.Folders[1].FS, "marker"); err != nil || string(b) != "m" {
			t.Fatalf("folder view: %q %v", b, err)
		}
		use := e.requestOf(t, probe(), e.proj, "use", "one", "--project", deep)
		if got := folderPaths(use); !reflect.DeepEqual(got, want) {
			t.Fatalf("project folders %q, want %q", got, want)
		}

		// A case-insensitive disk takes a second spelling of the recorded one.
		e.ok(t, "use", "one", "--project", repo)
		other := filepath.Join(filepath.Dir(repo), "repo", "a", "b")
		if _, err := os.Stat(other); err == nil {
			if got := folderPaths(e.requestOf(t, probe(), other, run...)); got[len(got)-1] != repo {
				t.Fatalf("folders %q, want the recorded %q", got, repo)
			}
		}
	}
	if got := e.requestOf(t, probe(), e.proj, "use", "one", "--global").Folders; len(got) != 0 {
		t.Fatalf("global folders %+v", got)
	}
}

func TestPort_FoldersFollowAMovedProject(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	root := realPath(t, t.TempDir())
	old, repo := mkdir(t, filepath.Join(root, "old", "p")), mkdir(t, filepath.Join(root, "repo"))
	mkdir(t, filepath.Join(repo, ".git"))
	e.ok(t, "use", "one", "--project", old)
	moved := filepath.Join(repo, "p")
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	e.symlink(t, moved, old)
	req := e.requestOf(t, probe(), e.proj, "use", "one", "--project", moved)
	if got, want := folderPaths(req), []string{old, repo}; !reflect.DeepEqual(got, want) {
		t.Fatalf("folders %q, want %q", got, want)
	}
}

func TestPort_FoldersWithoutARepository(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	deep := mkdir(t, filepath.Join(realPath(t, t.TempDir()), "a", "b"))
	req := e.requestOf(t, probe(), deep, "run", "--profile", "one", "--", "x")
	if got := folderPaths(req); !reflect.DeepEqual(got, []string{deep}) {
		t.Fatalf("folders %q", got)
	}
}

func TestPort_AboveIsUnfiltered(t *testing.T) {
	e := newEnv(t)
	for _, n := range []string{"g", "near", "far", "foreign", "s"} {
		e.pack(t, n, spec{paths: "rules"})
	}
	near, far, foreign := realPath(t, e.proj), realPath(t, t.TempDir()), realPath(t, t.TempDir())
	e.ok(t, "use", "g", "--global")
	e.ok(t, "use", "near", "--project", near)
	e.ok(t, "use", "far", "--project", far)
	e.ok(t, "use", "foreign", "--project", foreign)
	claims := realPath(t, t.TempDir())
	e.ok(t, "use", "g", "--project", claims)
	cp := filepath.Join(claims, ownState, "manifest.json")
	writeFile(t, cp, strings.ReplaceAll(readFile(t, cp), `"level": "project"`, `"level": "global"`))
	mp := filepath.Join(foreign, ownState, "manifest.json")
	writeFile(t, mp, strings.ReplaceAll(readFile(t, mp), `"claude"`, `"codex"`))
	// A session whose record could not be cleared.
	lock := filepath.Join(e.home, ownState, "lock")
	fakeHarness(t, "lock:"+lock)
	if code, _, errs := e.runIn(near, "", "run", "--profile", "s", "--", os.Args[0]); code != 3 || len(e.sessions(t)) != 1 {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}

	levels := func(req harness.ActivationRequest) []string {
		var out []string
		for _, a := range req.Above {
			out = append(out, a.Level+" "+a.Project+" "+strings.Join(a.Profiles, ",")+" "+strings.Join(a.Packs, ","))
		}
		slices.Sort(out)
		return out
	}
	global, nearly, farly := "global  g g", "project "+near+" near near", "project "+far+" far far"
	sorted := func(s ...string) []string { slices.Sort(s); return s }

	req := e.requestOf(t, probe(), near, "run", "--profile", "s", "--", "x")
	if got, want := levels(req), sorted(global, nearly, farly); !reflect.DeepEqual(got, want) {
		t.Fatalf("session above %q, want %q", got, want)
	}
	if !slices.Equal(req.Off, []string{"g", "near"}) {
		t.Fatalf("off %q", req.Off)
	}
	rule := filepath.Join(e.home, ".claude", "rules", "rig-crew-g-g-paths.md")
	if i := slices.IndexFunc(req.Above, func(a harness.Active) bool { return a.Level == "global" }); !slices.Equal(req.Above[i].Files, []string{rule}) {
		t.Fatalf("global files %q, want %q", req.Above[i].Files, rule)
	}
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"use", "s", "--global"}, sorted(nearly, farly)},
		{[]string{"use", "s", "--project", near}, sorted(global, farly)},
	} {
		if got := levels(e.requestOf(t, probe(), near, tc.args...)); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%v: above %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestPort_SessionFolderComesFromTheAdapter(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	e.pack(t, "there", spec{})
	cwd := realPath(t, t.TempDir())
	target := mkdir(t, filepath.Join(realPath(t, t.TempDir()), "target"))
	e.ok(t, "use", "there", "--project", target)
	e.symlink(t, target, filepath.Join(cwd, "link"))
	writeFile(t, filepath.Join(e.home, "marker"), "m")

	h := probe()
	h.Dir = "link"
	req := e.requestOf(t, h, cwd, "run", "--profile", "one", "--", "x", "-a", "b")
	if !slices.Equal(h.LastDirArgs, []string{"-a", "b"}) || !slices.Equal(req.Args, []string{"-a", "b"}) {
		t.Fatalf("args %q and %q", h.LastDirArgs, req.Args)
	}
	if got := folderPaths(req); !reflect.DeepEqual(got, []string{target}) {
		t.Fatalf("folders %q, want %q", got, target)
	}
	if !slices.Equal(req.Off, []string{"there"}) {
		t.Fatalf("off %q", req.Off)
	}
	if b, err := fs.ReadFile(req.HomeFS, "marker"); err != nil || string(b) != "m" {
		t.Fatalf("home view: %q %v", b, err)
	}
	if req.Getenv == nil || req.Getenv("K") != "env K" {
		t.Fatal("no environment")
	}

	h = probe()
	h.DirErr = errors.New("bad arguments")
	code, errs := e.probeRun(h, cwd, "run", "--profile", "one", "--", "x")
	if code != 1 || !strings.Contains(errs, "bad arguments") || h.LastActivation.Level != "" {
		t.Fatalf("code=%d err=%q", code, errs)
	}
}

// Production leaves deps.Getenv nil.
func TestPort_GetenvDefaultsToTheEnvironment(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	t.Setenv("RIG_CREW_PORT_TEST", "set")
	h := probe()
	d := e.deps(e.proj, strings.NewReader(""))
	d.Registry = harness.NewRegistry(h)
	var out, errb bytes.Buffer
	run(context.Background(), []string{"run", "--profile", "one", "--", "x"}, &out, &errb, d)
	get := h.LastActivation.Getenv
	if get == nil || get("RIG_CREW_PORT_TEST") != "set" {
		t.Fatalf("no environment: %q", errb.String())
	}
}

// use --global asks this of each project, to say which are outdated.
func TestPort_OutdatedCheckGetsTheProjectFolders(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	proj := realPath(t, e.proj)
	e.ok(t, "use", "one", "--project", proj)
	h := probe()
	d := e.deps(e.proj, strings.NewReader(""))
	d.Registry = harness.NewRegistry(h)
	c, err := loadCatalog(d, e.home, "")
	if err != nil {
		t.Fatal(err)
	}
	st, err := install.ReadState(e.home, "")
	if err != nil || len(st.Activations) != 1 {
		t.Fatalf("state %+v %v", st.Activations, err)
	}
	if _, err := wouldChange(context.Background(), d, c, e.home, st, st.Activations[0], nil); !errors.Is(err, h.Err) {
		t.Fatal(err)
	}
	req := h.LastActivation
	if got := folderPaths(req); !reflect.DeepEqual(got, []string{proj}) || len(req.Above) != 0 {
		t.Fatalf("folders %q, above %+v", got, req.Above)
	}
}

func TestPort_MissingSessionFolderIsRefused(t *testing.T) {
	e := newEnv(t)
	writeFile(t, filepath.Join(e.proj, "file"), "")
	// Neither can be read, so reading either first would report it instead.
	mkdir(t, filepath.Join(e.home, ownState, "packs", "broken"))
	writeFile(t, filepath.Join(e.home, ownState, "packs", "broken", "pack.json"), "{")
	writeFile(t, filepath.Join(e.home, ownState, "manifest.json"), "{")
	before := snapshot(t, e.home, e.proj)
	for dir, want := range map[string]string{"gone": "gone", "file": "not a directory"} {
		h := probe()
		h.Dir = dir
		code, errs := e.probeRun(h, e.proj, "run", "--profile", "nobody", "--", os.Args[0])
		if code != 1 || !strings.Contains(errs, "session folder") || !strings.Contains(errs, want) {
			t.Fatalf("%s: code=%d err=%q", dir, code, errs)
		}
	}
	if !reflect.DeepEqual(before, snapshot(t, e.home, e.proj)) {
		t.Fatal("wrote something")
	}
}
