package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	crew "github.com/AindriuB/rig-crew"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/claude"
	"github.com/AindriuB/rig-crew/internal/harness/codex"
)

// codexRun is a home with both planning roles installed and a repository.
type codexRun struct {
	*env
	repo string // the project's real path
}

func newCodexRun(t *testing.T) *codexRun {
	t.Helper()
	e := newCodexEnv(t)
	e.ok(t, "install", "product-owner", "tech-lead", "--harness", "codex")
	if err := os.Mkdir(filepath.Join(e.proj, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &codexRun{env: e, repo: realPath(t, e.proj)}
}

// session is rig-crew run in cwd; user is what follows the command name.
func (c *codexRun) session(cwd, profile string, flags []string, user ...string) (int, string, string) {
	var out, errb bytes.Buffer
	d := deps{HomeDir: func() (string, error) { return c.home, nil }, Content: crew.Content(),
		Registry: harness.NewRegistry(claude.New(), codex.New()), Rig: c.fake,
		Cwd: func() (string, error) { return cwd, nil }, Stdin: strings.NewReader("")}
	args := append([]string{"run", "--profile", profile, "--harness", "codex"}, flags...)
	args = append(append(args, "--", os.Args[0]), user...)
	code := run(context.Background(), args, &out, &errb, d)
	return code, out.String(), errb.String()
}

var replace = []string{"--replace-instructions"}

// started runs a session that must start, and gives what the child got.
func (c *codexRun) started(t *testing.T, cwd, profile string, user ...string) []string {
	t.Helper()
	dir := fakeHarness(t, "exit:0")
	code, out, errs := c.session(cwd, profile, replace, user...)
	saw := children(t, dir)
	if code != 0 || len(saw) != 1 {
		t.Fatalf("%q: code=%d out=%q err=%q", user, code, out, errs)
	}
	return saw[0].Args
}

// stopped runs a session that must exit 1, on a dry run too, writing and
// starting nothing.
func (c *codexRun) stopped(t *testing.T, cwd, profile string, words []string, user ...string) string {
	t.Helper()
	dir := fakeHarness(t, "exit:0")
	var errs string
	for _, flags := range [][]string{replace, append([]string{"--dry-run"}, replace...)} {
		before := snapshot(t, c.home, c.proj)
		code, out, got := c.session(cwd, profile, flags, user...)
		errs = got
		if code != 1 {
			t.Fatalf("%q: code=%d out=%q err=%q", user, code, out, errs)
		}
		for _, w := range words {
			if !strings.Contains(errs, w) {
				t.Fatalf("%q: stderr lacks %q: %q", user, w, errs)
			}
		}
		if len(children(t, dir)) != 0 || !reflect.DeepEqual(before, snapshot(t, c.home, c.proj)) {
			t.Fatalf("%q: started or wrote", user)
		}
	}
	return errs
}

func (c *codexRun) activate(t *testing.T, profile, dir string) {
	t.Helper()
	c.ok(t, append([]string{"use", profile, "--harness", "codex"}, where(dir)...)...)
}

// switchedOff is the value of the skills.config argument, or "".
func switchedOff(args []string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "skills.config="); ok {
			return v
		}
	}
	return ""
}

// listed reports that the skill's copy under base is switched off.
func listed(args []string, base, skill string) bool {
	path := copied(base, skill, "SKILL.md")
	return strings.Contains(switchedOff(args), `{path="`+strings.ReplaceAll(path, `\`, `\\`)+`",enabled=false}`)
}

func TestCodexRun_FolderSpellings(t *testing.T) {
	c := newCodexRun(t)
	c.activate(t, "product-owner", c.repo)
	spaced := filepath.Join(c.repo, "a b")
	if err := os.Mkdir(spaced, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(spaced, link); err != nil {
		link = spaced // no symlinks here
	}
	elsewhere := t.TempDir()
	for _, tc := range []struct {
		cwd                 string
		user, before, after []string
		dir                 string
	}{
		{cwd: c.repo, dir: c.repo},
		{cwd: elsewhere, user: []string{"--cd", c.repo}, dir: c.repo},
		{cwd: elsewhere, user: []string{"-C", spaced}, dir: spaced},
		{cwd: elsewhere, user: []string{"--cd=" + link}, dir: spaced},
		{cwd: c.repo, user: []string{"--profile", "p"}, after: []string{"--profile", "p"}, dir: c.repo},
		{cwd: c.repo, user: []string{"exec", "do it"}, after: []string{"exec", "do it"}, dir: c.repo},
		{cwd: elsewhere, user: []string{"-i", "a.png", "-C", c.repo, "prompt"}, before: []string{"-i", "a.png"}, after: []string{"prompt"}, dir: c.repo},
	} {
		got := c.started(t, tc.cwd, "product-owner", tc.user...)
		tail := slices.Concat(tc.before, []string{"-C", tc.dir}, tc.after)
		n := len(got) - len(tail)
		if n != 6 || !slices.Equal(got[n:], tail) {
			t.Fatalf("%q: got %q, want settings then %q", tc.user, got, tail)
		}
		for i, key := range []string{"developer_instructions=", "shell_environment_policy.set=", "skills.config="} {
			// Three settings: the role's entry skill is switched off.
			if got[2*i] != "-c" || !strings.HasPrefix(got[2*i+1], key) {
				t.Fatalf("%q: setting %d of %q", tc.user, i, got)
			}
		}
	}
}

func TestCodexRun_OtherWorktreeDecidesThePacks(t *testing.T) {
	c := newCodexRun(t)
	other := realPath(t, t.TempDir())
	c.activate(t, "tech-lead", c.repo)
	c.activate(t, "product-owner", other)
	args := c.started(t, c.repo, "product-owner", "-C", other)
	if !listed(args, other, "rig-crew-product-owner") || strings.Contains(switchedOff(args), "tech-lead") {
		t.Fatalf("off %s", switchedOff(args))
	}
	c.stopped(t, other, "product-owner", []string{"product-owner", "not active"}, "-C", c.repo)
}

func TestCodexRun_InactivePackRefused(t *testing.T) {
	c := newCodexRun(t)
	// Neither another harness's activation nor a session's record counts.
	c.ok(t, "install", "product-owner")
	c.ok(t, "use", "product-owner", "--global")
	(&two{env: c.env}).leftSession(t, "s1", "codex", "product-owner")
	errs := c.stopped(t, c.repo, "product-owner", []string{"product-owner", "not active"})
	wantPrinted(t, errs, "rig-crew use product-owner --project "+quoteArg(c.repo)+" --harness codex")
	home := realPath(t, c.home)
	errs = c.stopped(t, home, "product-owner", []string{"not active"})
	wantPrinted(t, errs, "rig-crew use product-owner --global --harness codex")
	c.ok(t, shellWords(printed(errs)[0])[1:]...)
	c.started(t, home, "product-owner")
}

func (c *codexRun) newer(t *testing.T, packs ...string) {
	t.Helper()
	c.ok(t, append(append([]string{"install"}, packs...), "--harness", "codex", "--from", overlaySkill(t, "Newer."))...)
}

func TestCodexRun_OutdatedCopyRefused(t *testing.T) {
	c := newCodexRun(t)
	c.activate(t, "product-owner", "")
	c.newer(t, "product-owner")
	errs := c.stopped(t, c.repo, "product-owner", []string{"out of date"})
	wantPrinted(t, errs, "rig-crew use product-owner --global --harness codex")
	c.ok(t, shellWords(printed(errs)[0])[1:]...)
	c.started(t, c.repo, "product-owner")
}

// A skill two packs bring is used from the nearer copy, whichever pack wrote it.
func TestCodexRun_NearerSharedCopyIsChecked(t *testing.T) {
	c := newCodexRun(t)
	for _, name := range []string{"one", "two"} {
		c.ok(t, "pack", "add", capPack(t, name, nil, map[string]any{"skills": []string{"discover"}}))
		c.ok(t, "install", name, "--harness", "codex")
		c.ok(t, "profile", "new", name, "--packs", name)
	}
	c.activate(t, "one", "")
	c.activate(t, "two", c.repo)
	c.newer(t, "one", "two")
	c.activate(t, "one", "") // the farther copy is fresh, the nearer one is not
	errs := c.stopped(t, c.repo, "one", []string{"out of date"})
	wantPrinted(t, errs, "rig-crew use two --project "+quoteArg(c.repo)+" --harness codex")
}

func TestCodexRun_EditedCopyRefused(t *testing.T) {
	c := newCodexRun(t)
	c.activate(t, "product-owner", c.repo)
	file := copied(c.repo, "discover", "SKILL.md")
	writeFile(t, file, "edited")
	errs := c.stopped(t, c.repo, "product-owner", []string{showText(file), "modified"})
	wantPrinted(t, errs)
}

func TestCodexRun_FartherCopyDoesNotMatter(t *testing.T) {
	c := newCodexRun(t)
	c.activate(t, "product-owner", "")
	c.activate(t, "product-owner", c.repo)
	c.newer(t, "product-owner")
	c.activate(t, "product-owner", c.repo) // the global copy is now stale
	c.started(t, c.repo, "product-owner")
	writeFile(t, copied(c.home, "requirements", "SKILL.md"), "edited")
	c.started(t, c.repo, "product-owner")
}

func TestCodexRun_TwoRolesOneShown(t *testing.T) {
	c := newCodexRun(t)
	// The repository sits under a folder with its own activation.
	above := realPath(t, t.TempDir())
	repo := filepath.Join(above, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	c.activate(t, "product-owner", "")
	c.activate(t, "tech-lead", repo)
	c.activate(t, "tech-lead", above)
	for role, shown := range map[string]struct{ mine, theirs, myBase, theirBase string }{
		"product-owner": {"discover", "rig-crew-tech-lead", realPath(t, c.home), repo},
		"tech-lead":     {"rig-crew-tech-lead", "discover", repo, realPath(t, c.home)},
	} {
		args := c.started(t, repo, role)
		off := switchedOff(args)
		// Records hold the home as given, which may not be its real path.
		if role == "product-owner" {
			shown.myBase = c.home
		} else {
			shown.theirBase = c.home
		}
		if !listed(args, shown.theirBase, shown.theirs) || !listed(args, repo, "rig-crew-tech-lead") ||
			!listed(args, c.home, "rig-crew-product-owner") {
			t.Errorf("%s: other role or an entry skill left on: %s", role, off)
		}
		if role == "product-owner" && listed(args, shown.myBase, shown.mine) {
			t.Errorf("%s: own skill off: %s", role, off)
		}
		if strings.Contains(off, strings.ReplaceAll(copied(above), `\`, `\\`)) {
			t.Errorf("%s: above the repository: %s", role, off)
		}
	}
	c.stopped(t, repo, "product-owner,tech-lead", []string{`"product-owner"`, `"tech-lead"`})
}

func TestCodexRun_ReplaceInstructionsRequired(t *testing.T) {
	c := newCodexRun(t)
	c.activate(t, "product-owner", "")
	dir := fakeHarness(t, "exit:0")
	before := snapshot(t, c.home, c.proj)
	for _, flags := range [][]string{nil, {"--dry-run"}} {
		code, out, errs := c.session(c.repo, "product-owner", flags)
		if code != 1 || !strings.Contains(errs, "replaces any") || !strings.Contains(errs, "--replace-instructions") {
			t.Fatalf("code=%d out=%q err=%q", code, out, errs)
		}
	}
	code, out, errs := c.session(c.repo, "product-owner", append([]string{"--dry-run"}, replace...))
	if code != 0 || !strings.Contains(out, "would run: ") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errs)
	}
	if len(children(t, dir)) != 0 || !reflect.DeepEqual(before, snapshot(t, c.home, c.proj)) {
		t.Fatal("started or wrote")
	}
}

func TestCodexRun_ResumeRefused(t *testing.T) {
	c := newCodexRun(t)
	c.activate(t, "product-owner", "")
	for _, word := range []string{"resume", "fork"} {
		c.stopped(t, c.repo, "product-owner", []string{word + " is refused"}, word)
	}
	c.stopped(t, c.repo, "product-owner", []string{"--worktree is refused"}, "--worktree")
	errs := c.stopped(t, c.repo, "product-owner", []string{"-c needs a key=value"}, "-c", "-C", "developer_instructions=sk-secret")
	if strings.Contains(errs, "sk-secret") {
		t.Fatal(errs)
	}
}

func TestCodexRun_LinkedAgentsFolderRefused(t *testing.T) {
	for _, at := range []string{"home", "project"} {
		t.Run(at, func(t *testing.T) {
			c := newCodexRun(t)
			base := c.home
			if at == "project" {
				base = c.repo
			}
			link := filepath.Join(base, ".agents")
			c.symlink(t, t.TempDir(), link)
			words := []string{showText(link), "cannot check for an older install --role behind", "real folder"}
			// snapshot cannot read a link to a folder, so what is looked at is
			// the record, the child and the folder behind the link.
			dir := fakeHarness(t, "exit:0")
			for _, flags := range [][]string{replace, append([]string{"--dry-run"}, replace...)} {
				code, _, errs := c.session(c.repo, "product-owner", flags)
				for _, w := range words {
					if code != 1 || !strings.Contains(errs, w) || strings.Contains(errs, "write through") {
						t.Fatalf("code=%d err=%q lacks %q", code, errs, w)
					}
				}
			}
			// A link further in is not .agents, and keeps its own message.
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(link, 0o755); err != nil {
				t.Fatal(err)
			}
			inner := filepath.Join(link, ownState)
			c.symlink(t, t.TempDir(), inner)
			if code, _, errs := c.session(c.repo, "product-owner", replace); code != 1 || !strings.Contains(errs, showText(inner)) || strings.Contains(errs, "older install --role behind") {
				t.Fatalf("code=%d err=%q", code, errs)
			}
			behind, err := os.ReadDir(inner + string(filepath.Separator))
			if err != nil || len(behind) != 0 || len(children(t, dir)) != 0 || len(c.sessions(t)) != 0 {
				t.Fatalf("wrote or started: %v %v", behind, err)
			}
		})
	}
}

func TestCodexRun_RecordClearedAfterwards(t *testing.T) {
	c := newCodexRun(t)
	c.activate(t, "product-owner", "")
	kept := func() map[string]string {
		return snapshot(t, c.codexDir(), filepath.Join(c.home, ".agents"))
	}
	before := kept()
	c.started(t, c.repo, "product-owner")
	if s := c.sessions(t); len(s) != 0 || !reflect.DeepEqual(before, kept()) {
		t.Fatalf("sessions %v, or files changed", s)
	}
	// The child leaves the lock held, so the record made before it stays.
	lock := filepath.Join(c.home, ownState, "lock")
	fakeHarness(t, "lock:"+lock)
	code, _, errs := c.session(c.repo, "product-owner", replace)
	s := c.sessions(t)
	if code != 3 || len(s) != 1 || !strings.Contains(errs, "rig-crew use --off --session "+s[0]) {
		t.Fatalf("code=%d sessions=%v err=%q", code, s, errs)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	out, _ := c.ok(t, "use", "--off", "--session", s[0])
	if !strings.Contains(out, "session "+s[0]+" cleared") || len(c.sessions(t)) != 0 || !reflect.DeepEqual(before, kept()) {
		t.Fatalf("out %q", out)
	}
}

func TestRun_ReplaceInstructionsUnusedForClaude(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	fakeHarness(t, "exit:0")
	code, _, errs := e.runIn(e.proj, "", "run", "--profile", "one", "--replace-instructions", "--", os.Args[0])
	if code != 0 || !strings.Contains(errs, "report replace-instructions-unused") {
		t.Fatalf("code=%d err=%q", code, errs)
	}
}
