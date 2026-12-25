package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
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
	repo    string          // the project's real path
	adapter harness.Harness // the Codex adapter run uses
	command string          // what run starts
}

func newCodexRun(t *testing.T) *codexRun {
	t.Helper()
	e := newCodexEnv(t)
	e.ok(t, "install", "product-owner", "tech-lead", "--harness", "codex")
	if err := os.Mkdir(filepath.Join(e.proj, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &codexRun{env: e, repo: realPath(t, e.proj), adapter: codex.New(), command: os.Args[0]}
}

// session is rig-crew run in cwd; user is what follows the command name.
func (c *codexRun) session(cwd, profile string, flags []string, user ...string) (int, string, string) {
	var out, errb bytes.Buffer
	d := deps{HomeDir: func() (string, error) { return c.home, nil }, Content: crew.Content(),
		Registry: harness.NewRegistry(claude.New(), c.adapter), Rig: c.fake,
		Cwd: func() (string, error) { return cwd, nil }, Stdin: strings.NewReader("")}
	args := append([]string{"run", "--profile", profile, "--harness", "codex"}, flags...)
	args = append(append(args, "--", c.command), user...)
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
		// The real home, because snapshot cannot read a link to a folder.
		home := realPath(t, c.home)
		before := snapshot(t, home, c.proj)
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
		if len(children(t, dir)) != 0 || !reflect.DeepEqual(before, snapshot(t, home, c.proj)) {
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

// withCaps adds the capability packs one [discover] and two [discover,
// requirements], installed, each with a profile of its name.
func withCaps(t *testing.T) *codexRun {
	t.Helper()
	c := newCodexRun(t)
	for name, skills := range map[string][]string{"one": {"discover"}, "two": {"discover", "requirements"}} {
		c.addPack(t, name, map[string]any{"skills": skills})
	}
	return c
}

func (c *codexRun) addPack(t *testing.T, name string, extra map[string]any) {
	t.Helper()
	c.ok(t, "pack", "add", capPack(t, name, nil, extra))
	c.install(t, "", name)
	c.ok(t, "profile", "new", name, "--packs", name)
}

// install installs the packs again, with the overlay from if it is not "".
func (c *codexRun) install(t *testing.T, from string, packs ...string) {
	t.Helper()
	args := append(append([]string{"install"}, packs...), "--harness", "codex")
	if from != "" {
		args = append(args, "--from", from)
	}
	c.ok(t, args...)
}

// poolOverlay holds pool skill files, named as skill/file.
func poolOverlay(t *testing.T, files ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, f := range files {
		skill, file, _ := strings.Cut(f, "/")
		text := "Newer.\n"
		if file == "SKILL.md" {
			text = "---\nname: " + skill + "\ndescription: ours\n---\nNewer.\n"
		}
		writeFile(t, filepath.Join(dir, "pool", "skills", skill, filepath.FromSlash(file)), text)
	}
	return dir
}

// rewrite changes a file of an added pack and installs the pack again.
func (c *codexRun) rewrite(t *testing.T, pack, file, text string) {
	t.Helper()
	writeFile(t, filepath.Join(c.home, ownState, "packs", pack, file), text)
	c.install(t, "", pack)
}

func (c *codexRun) rewriteSkills(t *testing.T, pack string, skills ...string) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"name": pack, "description": "the " + pack + " pack", "skills": skills})
	if err != nil {
		t.Fatal(err)
	}
	c.rewrite(t, pack, "pack.json", string(b))
}

// use is the command run prints; dir "" is the global level.
func use(profile, dir string) string {
	level := " --global"
	if dir != "" {
		level = " --project " + quoteArg(dir)
	}
	return "rig-crew use " + profile + level + " --harness codex"
}

// refuses checks that a session in the repository stops and prints commands.
func (c *codexRun) refuses(t *testing.T, profile string, commands []string, words ...string) string {
	t.Helper()
	errs := c.stopped(t, c.repo, profile, words)
	wantPrinted(t, errs, commands...)
	return errs
}

func (c *codexRun) follow(t *testing.T, errs string) {
	t.Helper()
	c.ok(t, shellWords(printed(errs)[0])[1:]...)
}

// record edits, in base's manifest, the records of the harness's activations.
func (c *codexRun) record(t *testing.T, base, harnessName string, edit func(rec map[string]any)) {
	t.Helper()
	path := filepath.Join(base, ownState, "manifest.json")
	var m map[string]any
	if err := json.Unmarshal([]byte(readFile(t, path)), &m); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range m["owners"].(map[string]any) {
		rec := v.(map[string]any)
		if a, ok := rec["activation"].(map[string]any); ok && a["harness"] == harnessName {
			edit(rec)
			found = true
		}
	}
	b, err := json.Marshal(m)
	if err != nil || !found {
		t.Fatalf("no %s activation in %s: %v", harnessName, path, err)
	}
	writeFile(t, path, string(b))
}

// movedHome makes a record one made under another home folder.
func movedHome(home string) func(map[string]any) {
	return func(rec map[string]any) {
		rec["home"], rec["root"] = home, filepath.Join(home, ".agents")
	}
}

// badPath adds a file that cannot be placed to a record's good ones.
func badPath(rec map[string]any) {
	rec["files"].(map[string]any)["../out"] = "x"
}

// noHomeAdvice checks a refusal that must not speak of the home folder.
func noHomeAdvice(t *testing.T, errs string) {
	t.Helper()
	if strings.Contains(errs, "home path") || strings.Contains(errs, "home folder") {
		t.Fatalf("home advice: %s", errs)
	}
}

// noStale is the Codex adapter without StaleCopies.
type noStale struct{ harness.Harness }

// The numbers are those of the task's case table. G is the global level and R
// the repository, where the session runs.
func TestCodexRun_FreshnessCases(t *testing.T) {
	const g = ""
	// levels activates one profile globally and one in R.
	levels := func(t *testing.T, global, project string) *codexRun {
		c := withCaps(t)
		c.activate(t, global, g)
		c.activate(t, project, c.repo)
		return c
	}
	// active is one profile active at one level.
	active := func(t *testing.T, profile string, project bool) (*codexRun, string) {
		c := withCaps(t)
		dir, base := g, c.home
		if project {
			dir, base = c.repo, c.repo
		}
		c.activate(t, profile, dir)
		return c, base
	}
	discover := poolOverlay(t, "discover/SKILL.md")
	for _, tc := range []struct {
		name string
		run  func(t *testing.T)
	}{
		{"1 nearer copy of another pack is older", func(t *testing.T) {
			c := levels(t, "one", "two")
			c.install(t, discover, "one")
			c.activate(t, "one", g)
			errs := c.refuses(t, "one", []string{use("one", c.repo)}, "out of date", "replaces profiles two")
			c.follow(t, errs)
			c.started(t, c.repo, "one")
		}},
		{"2 the recorded profile fixes it", func(t *testing.T) {
			c := levels(t, "one", "two")
			c.install(t, discover, "one", "two")
			c.activate(t, "one", g)
			errs := c.refuses(t, "one", []string{use("two", c.repo)}, "out of date")
			if strings.Contains(errs, "replaces") {
				t.Fatal(errs)
			}
		}},
		{"3 farther used skill edited", func(t *testing.T) {
			c := levels(t, "two", "one")
			writeFile(t, copied(c.home, "discover", "SKILL.md"), "edited")
			c.started(t, c.repo, "two")
		}},
		{"4 farther used skill out of date", func(t *testing.T) {
			c := levels(t, "two", "one")
			c.install(t, discover, "one", "two")
			c.activate(t, "one", c.repo)
			c.started(t, c.repo, "two")
		}},
		{"5 nearer skill outside the session edited", func(t *testing.T) {
			c := levels(t, "one", "two")
			writeFile(t, copied(c.repo, "requirements", "SKILL.md"), "edited")
			c.started(t, c.repo, "one")
		}},
		{"6 farther only copy edited", func(t *testing.T) {
			c := levels(t, "two", "one")
			file := copied(c.home, "requirements", "SKILL.md")
			writeFile(t, file, "edited")
			c.refuses(t, "two", nil, showText(file), "modified")
		}},
		{"7 one activation out of date", func(t *testing.T) {
			c, _ := active(t, "one", false)
			c.install(t, discover, "one")
			errs := c.refuses(t, "one", []string{use("one", g)}, "out of date")
			c.follow(t, errs)
			c.started(t, c.repo, "one")
		}},
		{"8 nearest used copy edited", func(t *testing.T) {
			c := levels(t, "one", "one")
			file := copied(c.repo, "discover", "SKILL.md")
			writeFile(t, file, "edited")
			c.refuses(t, "one", nil, showText(file), "modified")
		}},
		{"9 entry skill edited", func(t *testing.T) {
			c := newCodexRun(t)
			c.activate(t, "product-owner", c.repo)
			writeFile(t, copied(c.repo, "rig-crew-product-owner", "SKILL.md"), "edited")
			c.started(t, c.repo, "product-owner")
		}},
		{"10 only steering updated", func(t *testing.T) {
			c := withCaps(t)
			dir := capPack(t, "ruled", nil, map[string]any{"skills": []string{"discover"},
				"steering": []map[string]string{{"file": "RULES.md", "load": "always"}}})
			writeFile(t, filepath.Join(dir, "RULES.md"), "- old rule\n")
			c.ok(t, "pack", "add", dir)
			c.install(t, "", "ruled")
			c.ok(t, "profile", "new", "ruled", "--packs", "ruled")
			c.activate(t, "ruled", g)
			c.rewrite(t, "ruled", "RULES.md", "- new rule\n")
			if args := c.started(t, c.repo, "ruled"); !strings.Contains(strings.Join(args, " "), "- new rule") {
				t.Fatalf("args %q", args)
			}
		}},
		{"11 gitignore of a used copy edited", func(t *testing.T) {
			c, _ := active(t, "one", true)
			file := copied(c.repo, "discover", ".gitignore")
			writeFile(t, file, "edited")
			c.refuses(t, "one", nil, showText(file), "modified")
		}},
		{"12 global copy has no gitignore", func(t *testing.T) {
			c, _ := active(t, "one", false)
			if exists(copied(c.home, "discover", ".gitignore")) {
				t.Fatal("a global .gitignore")
			}
			c.started(t, c.repo, "one")
		}},
		{"13 file of a used copy deleted", func(t *testing.T) {
			c, _ := active(t, "one", true)
			if err := os.Remove(copied(c.repo, "discover", "SKILL.md")); err != nil {
				t.Fatal(err)
			}
			c.follow(t, c.refuses(t, "one", []string{use("one", c.repo)}, "out of date"))
			c.started(t, c.repo, "one")
		}},
		{"14 pack gained a skill", func(t *testing.T) {
			c, _ := active(t, "one", true)
			c.rewriteSkills(t, "one", "discover", "requirements")
			c.follow(t, c.refuses(t, "one", []string{use("one", c.repo)}, "out of date"))
			c.started(t, c.repo, "one")
		}},
		{"14 skill gained a file", func(t *testing.T) {
			c, _ := active(t, "one", false)
			c.install(t, poolOverlay(t, "discover/SKILL.md", "discover/refs/more.md"), "one")
			c.follow(t, c.refuses(t, "one", []string{use("one", g)}, "out of date"))
			c.started(t, c.repo, "one")
		}},
		{"15 skill lost a file", func(t *testing.T) {
			c := withCaps(t)
			c.install(t, poolOverlay(t, "discover/SKILL.md", "discover/refs/more.md"), "one")
			c.activate(t, "one", c.repo)
			c.install(t, discover, "one")
			c.follow(t, c.refuses(t, "one", []string{use("one", c.repo)}, "out of date"))
			c.started(t, c.repo, "one")
		}},
		{"16 pack lost a skill", func(t *testing.T) {
			c, _ := active(t, "two", true)
			c.rewriteSkills(t, "two", "discover")
			c.started(t, c.repo, "two")
		}},
		{"17 pack with only steering updated", func(t *testing.T) {
			c := newCodexRun(t)
			dir := capPack(t, "rules", nil, map[string]any{"steering": []map[string]string{{"file": "RULES.md", "load": "always"}}})
			writeFile(t, filepath.Join(dir, "RULES.md"), "- old rule\n")
			c.ok(t, "pack", "add", dir)
			c.install(t, "", "rules")
			c.ok(t, "profile", "new", "rules", "--packs", "rules")
			c.activate(t, "rules", g)
			c.rewrite(t, "rules", "RULES.md", "- new rule\n")
			c.started(t, c.repo, "rules")
		}},
		{"18 pack with no skills not active", func(t *testing.T) {
			c := newCodexRun(t)
			c.addPack(t, "bare", nil)
			c.refuses(t, "bare", []string{use("bare", c.repo)}, "not active")
		}},
		{"19 both dry runs refuse", func(t *testing.T) {
			c := levels(t, "one", "two")
			c.install(t, discover, "one", "two")
			c.activate(t, "one", g)
			file := copied(c.repo, "requirements", "SKILL.md")
			writeFile(t, file, "edited")
			c.refuses(t, "one", nil, showText(copied(c.repo, "discover", "SKILL.md")), showText(file), "modified")
		}},
		{"20 recorded profile deleted", func(t *testing.T) {
			c := levels(t, "one", "two")
			c.install(t, discover, "one")
			c.activate(t, "one", g)
			if err := os.Remove(filepath.Join(c.home, ownState, "profiles", "two.json")); err != nil {
				t.Fatal(err)
			}
			c.follow(t, c.refuses(t, "one", []string{use("one", c.repo)}, "replaces profiles two"))
			c.started(t, c.repo, "one")
		}},
		{"21 out of date at both levels", func(t *testing.T) {
			c := levels(t, "two", "one")
			c.install(t, poolOverlay(t, "discover/SKILL.md", "requirements/SKILL.md"), "one", "two")
			c.follow(t, c.refuses(t, "two", []string{use("one", c.repo)}, "out of date"))
			c.follow(t, c.refuses(t, "two", []string{use("two", g)}, "out of date"))
			c.started(t, c.repo, "two")
		}},
		{"22 out of date above the repository", func(t *testing.T) {
			c := withCaps(t)
			above := realPath(t, t.TempDir())
			repo := filepath.Join(above, "repo")
			if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			c.activate(t, "one", above)
			c.install(t, discover, "one")
			c.activate(t, "one", repo)
			c.started(t, repo, "one")
		}},
		{"23 edited by hand to the installed text", func(t *testing.T) {
			c, _ := active(t, "one", true)
			c.install(t, discover, "one")
			writeFile(t, copied(c.repo, "discover", "SKILL.md"), readFile(t, c.codexDir("one", "skills", "discover", "SKILL.md")))
			c.started(t, c.repo, "one")
		}},
		{"24 harness cannot list stale copies", func(t *testing.T) {
			c, _ := active(t, "one", true)
			c.adapter = noStale{codex.New()}
			c.refuses(t, "one", nil, "cannot check")
		}},
		{"25 a missing skill counts from the nearest activation", func(t *testing.T) {
			c := levels(t, "one", "one")
			c.rewriteSkills(t, "one", "discover", "requirements")
			c.follow(t, c.refuses(t, "one", []string{use("one", c.repo)}, "out of date"))
			c.started(t, c.repo, "one")
		}},
		{"26 a missing skill skips an activation without its pack", func(t *testing.T) {
			c := withCaps(t)
			c.addPack(t, "other", map[string]any{"skills": []string{"decision-record"}})
			c.activate(t, "one", g)
			c.activate(t, "other", c.repo)
			c.rewriteSkills(t, "one", "discover", "requirements")
			c.follow(t, c.refuses(t, "one", []string{use("one", g)}, "out of date"))
			c.started(t, c.repo, "one")
		}},
		{"27 the recorded profile keeps a file that should be gone", func(t *testing.T) {
			c := withCaps(t)
			c.install(t, poolOverlay(t, "discover/SKILL.md", "discover/refs/more.md"), "one", "two")
			c.activate(t, "one", g)
			c.activate(t, "two", c.repo)
			c.install(t, discover, "one")
			c.follow(t, c.refuses(t, "one", []string{use("one", c.repo)}, "out of date", "replaces profiles two"))
			c.started(t, c.repo, "one")
		}},
		{"28 home given as a link", func(t *testing.T) {
			c := newCodexRun(t)
			c.activate(t, "tech-lead", g)
			c.activate(t, "product-owner", c.repo)
			home := c.home
			link := filepath.Join(t.TempDir(), "home")
			c.symlink(t, home, link)
			c.home = link
			c.refuses(t, "product-owner", nil, "globally", "different home path", showText(home), "home folder")
			c.home = home
			c.started(t, c.repo, "product-owner")
		}},
		{"29 record made under another home", func(t *testing.T) {
			c := levels(t, "two", "one")
			other := t.TempDir()
			c.record(t, c.home, "codex", movedHome(other))
			c.refuses(t, "one", nil, "globally", "different home path", showText(other), "home folder")
		}},
		{"30 project files outside the project", func(t *testing.T) {
			c, _ := active(t, "one", true)
			c.record(t, c.repo, "codex", movedHome(t.TempDir()))
			// Session two is not active anywhere: this reason comes first.
			for _, profile := range []string{"one", "two"} {
				noHomeAdvice(t, c.refuses(t, profile, nil, "lie outside "+showText(c.repo)))
			}
		}},
		{"31 one global file cannot be placed", func(t *testing.T) {
			c, _ := active(t, "one", false)
			c.record(t, c.home, "codex", badPath)
			noHomeAdvice(t, c.refuses(t, "one", nil, "globally", "lie outside "+showText(c.home)))
		}},
		{"32 unplaced files off the search path", func(t *testing.T) {
			c := withCaps(t)
			above := realPath(t, t.TempDir())
			repo := filepath.Join(above, "repo")
			if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			c.activate(t, "one", above)
			c.activate(t, "one", repo)
			c.record(t, above, "codex", badPath)
			c.ok(t, "install", "product-owner")
			c.ok(t, "use", "product-owner", "--global")
			c.record(t, c.home, "claude", func(rec map[string]any) {
				rec["root"] = t.TempDir()
				rec["files"] = map[string]any{"a": "x"}
			})
			c.started(t, repo, "one")
		}},
	} {
		t.Run(tc.name, tc.run)
	}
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

func TestRun_BatchFileDecision(t *testing.T) {
	added := []string{"-c", `k="v"`}
	own := []string{`say "hi"`}
	for _, tc := range []struct {
		name, goos, file string
		user, final      []string
		want             bool
	}{
		{"cmd", "windows", `C:\x\codex.cmd`, nil, added, true},
		{"bat", "windows", `C:\x\codex.bat`, nil, added, true},
		{"any case", "windows", `C:\x\codex.CmD`, nil, added, true},
		{"trailing dots", "windows", `C:\x\codex.cmd..`, nil, added, true},
		{"trailing spaces", "windows", `C:\x\codex.bat  `, nil, added, true},
		{"trailing both", "windows", `C:\x\codex.cmd . `, nil, added, true},
		{"added among the user's", "windows", `codex.cmd`, own, append(slices.Clone(added), own...), true},
		{"linux", "linux", `/x/codex.cmd`, nil, added, false},
		{"darwin", "darwin", `/x/codex.bat`, nil, added, false},
		{"exe", "windows", `C:\x\codex.exe`, nil, added, false},
		{"not an extension", "windows", `C:\x\codexcmd`, nil, added, false},
		{"no path", "windows", "", nil, added, false},
		{"only the user's quote", "windows", `codex.cmd`, own, append([]string{"-C", "d"}, own...), false},
		{"no quote", "windows", `codex.cmd`, nil, []string{"--settings", "f"}, false},
	} {
		if got := unsafeBatchFile(tc.goos, tc.file, tc.user, tc.final); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCodexRun_BatchFileRefused(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows runs batch files")
	}
	c := newCodexRun(t)
	c.activate(t, "product-owner", "")
	bin, ran := t.TempDir(), filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(bin, "codex.cmd")
	writeFile(t, script, "@echo off\r\necho ran>\""+ran+"\"\r\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	// The script does leave its mark, so a missing one means it never ran.
	if err := exec.Command(script).Run(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(ran); err != nil {
		t.Fatal(err)
	}
	// What run resolves, spelt as PATH spells it.
	file, err := exec.LookPath("codex")
	if err != nil || !strings.EqualFold(file, script) {
		t.Fatalf("codex is %q (%v), want %q", file, err, script)
	}
	c.command = "codex"
	errs := c.stopped(t, c.repo, "product-owner", []string{showText(file), "batch file", "real executable"})
	if strings.Contains(errs, "RIG_ACTOR") {
		t.Fatalf("pack text printed: %q", errs)
	}
	if _, err := os.Stat(ran); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the batch file ran: %v", err)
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
