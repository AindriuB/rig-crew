package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	crew "github.com/AindriuB/rig-crew"
	"github.com/AindriuB/rig-crew/internal/harness"
)

// newConfigRun has product-owner active in the repository and CODEX_HOME unset.
func newConfigRun(t *testing.T) *codexRun {
	t.Helper()
	c := newCodexRun(t)
	t.Setenv("CODEX_HOME", "")
	c.activate(t, "product-owner", c.repo)
	return c
}

func writeConfig(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// dry runs a dry run that must succeed, and gives what it printed on stderr.
func (c *codexRun) dry(t *testing.T, user ...string) string {
	t.Helper()
	code, out, errs := c.session(c.repo, "product-owner", append([]string{"--dry-run"}, replace...), user...)
	if code != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out, errs)
	}
	return errs
}

// atReport records how many children had started when the report was written.
type atReport struct {
	bytes.Buffer
	t        *testing.T
	dir      string
	children []int
}

func (w *atReport) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte("report config-")) {
		w.children = append(w.children, len(children(w.t, w.dir)))
	}
	return w.Buffer.Write(p)
}

func TestCodexRun_ReportsAnIncludeFilter(t *testing.T) {
	c := newConfigRun(t)
	before := c.started(t, c.repo, "product-owner")
	user := filepath.Join(c.home, ".codex", "config.toml")
	project := filepath.Join(c.repo, ".codex", "config.toml")
	writeConfig(t, user, "[shell_environment_policy]\ninclude_only = [\"PATH\"]\n")
	writeConfig(t, project, "shell_environment_policy.filters.HOME = \"include\"\n")
	want := []string{
		"report config-filters-rig-variables: " + user + ": shell_environment_policy.include_only keeps only PATH",
		"report config-filters-rig-variables: " + project + ": shell_environment_policy.filters keeps only HOME",
	}

	dir := fakeHarness(t, "exit:0")
	var out bytes.Buffer
	errs := &atReport{t: t, dir: dir}
	d := deps{HomeDir: func() (string, error) { return c.home, nil }, Content: crew.Content(),
		Registry: harness.NewRegistry(c.adapter), Rig: c.fake,
		Cwd: func() (string, error) { return c.repo, nil }, Stdin: strings.NewReader("")}
	args := []string{"run", "--profile", "product-owner", "--harness", "codex", "--replace-instructions", "--", c.command}
	if code := run(context.Background(), args, &out, errs, d); code != 0 {
		t.Fatalf("code=%d err=%q", code, errs.String())
	}
	if !slices.Equal(errs.children, []int{0, 0}) {
		t.Errorf("children started at each report: %v", errs.children)
	}
	saw := children(t, dir)
	if len(saw) != 1 || !slices.Equal(saw[0].Args, before) {
		t.Errorf("children %+v, want one with %q", saw, before)
	}
	for _, got := range []string{errs.String(), c.dry(t)} {
		for _, w := range want {
			if strings.Count(got, w) != 1 {
				t.Errorf("want %q once in %q", w, got)
			}
		}
	}
}

func TestCodexRun_ReportsADisabledSkill(t *testing.T) {
	c := newConfigRun(t)
	before := c.started(t, c.repo, "product-owner")
	entries, err := os.ReadDir(filepath.Join(c.repo, ".agents", "skills"))
	if err != nil {
		t.Fatal(err)
	}
	var skill string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "rig-crew-") {
			skill = e.Name()
		}
	}
	if skill == "" {
		t.Fatalf("no skill besides the role's own: %v", entries)
	}
	user := filepath.Join(c.home, ".codex", "config.toml")
	for _, selector := range []string{"name = '" + skill + "'", "path = '" + copied(c.repo, skill, "SKILL.md") + "'"} {
		writeConfig(t, user, "[[skills.config]]\n"+selector+"\nenabled = false\n")
		want := "report config-skill-off: " + user + ": skills.config switches off the skill " + skill + ","
		if errs := c.dry(t); strings.Count(errs, want) != 1 {
			t.Errorf("%s: want %q once in %q", selector, want, errs)
		}
		if got := c.started(t, c.repo, "product-owner"); !slices.Equal(got, before) {
			t.Errorf("%s: args %q, want %q", selector, got, before)
		}
	}
}

func TestCodexRun_ConfigNeverStopsIt(t *testing.T) {
	c := newConfigRun(t)
	user := filepath.Join(c.home, ".codex", "config.toml")
	project := filepath.Join(c.repo, ".codex", "config.toml")
	before := c.started(t, c.repo, "product-owner")
	// Every start is the same as with no config, apart from what the user typed.
	starts := func(name, report string, user ...string) {
		t.Helper()
		dir := fakeHarness(t, "exit:0")
		code, out, errs := c.session(c.repo, "product-owner", replace, user...)
		saw := children(t, dir)
		if code != 0 || len(saw) != 1 {
			t.Fatalf("%s: code=%d out=%q err=%q", name, code, out, errs)
		}
		if want := append(slices.Clone(before), user...); !slices.Equal(saw[0].Args, want) {
			t.Errorf("%s: args %q, want %q", name, saw[0].Args, want)
		}
		if report == "" && strings.Contains(errs, "report config-") || !strings.Contains(errs, report) {
			t.Errorf("%s: want %q in %q", name, report, errs)
		}
	}
	notChecked := "report config-not-checked: could not check "

	// A .codex that is a file holds no config.
	writeConfig(t, filepath.Join(c.repo, ".codex"), "")
	starts("a file for a folder", "")
	if err := os.Remove(filepath.Join(c.repo, ".codex")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(user, 0o755); err != nil {
		t.Fatal(err)
	}
	starts("a folder for a file", notChecked+user+": it is not a regular file")
	writeConfig(t, project, strings.Repeat("x", 1<<20+1))
	starts("huge", notChecked+project+": it is larger than 1 MiB")
	if err := os.Remove(user); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, project, "\x00\xff[[[\"'''")
	starts("garbage", "")

	// -p stays where the user typed it, after what run adds.
	dir := fakeHarness(t, "exit:0")
	code, _, errs := c.session(c.repo, "product-owner", replace, "-p", "../x")
	if code != 0 || len(children(t, dir)) != 1 || !strings.Contains(errs, notChecked+"the Codex profile ../x: ") {
		t.Errorf("profile: code=%d err=%q", code, errs)
	}

	elsewhere := t.TempDir()
	writeConfig(t, filepath.Join(elsewhere, "config.toml"), "shell_environment_policy.include_only = [\"PATH\"]")
	t.Setenv("CODEX_HOME", elsewhere)
	starts("CODEX_HOME elsewhere", notChecked+filepath.Join(elsewhere, "config.toml")+": CODEX_HOME")
	t.Setenv("CODEX_HOME", "")

	// Last, because not every system can make a link, and Windows reports a
	// link to itself in its own way.
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Remove(project); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(project, project); err != nil {
		t.Skipf("cannot make a symlink: %v", err)
	}
	starts("a link to itself", notChecked+project+": it cannot be read")
}
