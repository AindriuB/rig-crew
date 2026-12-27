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
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/plan"
	"github.com/AindriuB/rig-crew/internal/rigcli"
)

const (
	oldRoleSays   = "older install --role"
	activeSays    = "another profile is active"
	pastOldRole   = "packs not installed" // the check after this one
	codexActive   = "rig-crew use --off --global --harness codex"
	codexOldSkill = "uninstall --role product-owner --harness codex"
)

// clash is an env with the pack "one", whose profile Codex has not installed.
type clash struct {
	*env
	real string // the project's real path
}

func newClash(t *testing.T) *clash {
	t.Helper()
	e := newEnv(t)
	t.Setenv("HOME", e.home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(e.home, "xdg"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(e.home, "gitconfig"))
	e.fake = rigcli.NewFake()
	e.fake.On([]string{"rig", "version"}, rigcli.Output{Stdout: []byte("1.1.0\n")}, nil)
	e.pack(t, "one", spec{})
	return &clash{env: e, real: realPath(t, e.proj)}
}

// old installs a role as the older command did; no dir is --global.
func (c *clash) old(t *testing.T, role, harnessName, workflow, dir string) {
	t.Helper()
	c.oldInstall(t, role, harnessName, workflow, dir)
}

func (c *clash) oldCodex(t *testing.T, dir string) {
	t.Helper()
	c.old(t, "product-owner", "codex", "team-handoff", dir)
}

func where(dir string) []string {
	if dir == "" {
		return []string{"--global"}
	}
	return []string{"--project", dir}
}

// activate records an activation, which Codex cannot make yet; no dir is global.
func (c *clash) activate(t *testing.T, harnessName, dir string) {
	t.Helper()
	level, base, root := install.LevelGlobal, c.home, ".agents"
	if dir != "" {
		level, base = install.LevelProject, dir
	}
	h, err := harness.NewRegistry(claude.New(), codex.New()).Lookup(harnessName)
	if err != nil {
		t.Fatal(err)
	}
	_, err = install.Apply(context.Background(), plan.Plan{Harness: harnessName, Owner: h.ActivationOwner(level),
		Root: filepath.Join(base, root), StateDir: filepath.Join(base, ownState),
		Scope:      plan.Scope{Global: dir == "", Base: base, Home: c.home},
		Activation: &plan.Activation{Harness: harnessName, Level: level, Profiles: []string{"one"}, Packs: []string{"one"}}}, install.Options{})
	if err != nil {
		t.Fatal(err)
	}
}

// runFrom is rig-crew run for Codex in cwd. Its command is never started.
func (c *clash) runFrom(cwd, harnessName string, extra ...string) (int, string, string) {
	var out, errb bytes.Buffer
	d := deps{HomeDir: func() (string, error) { return c.home, nil }, Content: crew.Content(),
		Registry: harness.NewRegistry(claude.New(), codex.New()), Rig: c.fake,
		Cwd: func() (string, error) { return cwd, nil }, Stdin: strings.NewReader("")}
	args := append([]string{"run", "--profile", "one", "--harness", harnessName}, extra...)
	code := run(context.Background(), append(args, "--", "no-such-command-for-rig-crew"), &out, &errb, d)
	return code, out.String(), errb.String()
}

func (c *clash) use(dir string, extra ...string) (int, string, string) {
	args := append([]string{"use", "one", "--harness", "codex"}, where(dir)...)
	return c.run(append(args, extra...)...)
}

// refusedBy runs cmd, which must exit 1 saying says and write nothing.
func (c *clash) refusedBy(t *testing.T, says string, cmd func() (int, string, string), roots ...string) string {
	t.Helper()
	roots = append(roots, c.home, c.proj)
	before := snapshot(t, roots...)
	code, out, errs := cmd()
	if code != 1 || !strings.Contains(errs, says) {
		t.Fatalf("code=%d out=%q err=%q", code, out, errs)
	}
	if !reflect.DeepEqual(before, snapshot(t, roots...)) {
		t.Fatal("something was written")
	}
	return errs
}

// past runs cmd, which must get as far as the check after the old role one.
func past(t *testing.T, cmd func() (int, string, string)) {
	t.Helper()
	code, out, errs := cmd()
	if code != 1 || !strings.Contains(errs, pastOldRole) || strings.Contains(errs, oldRoleSays) {
		t.Fatalf("code=%d out=%q err=%q", code, out, errs)
	}
}

// printed lists the commands after "run: " in what a refusal said.
func printed(errs string) []string {
	var out []string
	for _, line := range strings.Split(errs, "\n") {
		if _, command, ok := strings.Cut(line, "run: rig-crew "); ok {
			out = append(out, "rig-crew "+command)
		}
	}
	return out
}

// shellWords splits a printed command as a shell would, undoing quoteArg.
func shellWords(command string) []string {
	var out []string
	var word strings.Builder
	var quote rune
	started, escaped := false, false
	for _, r := range command {
		switch {
		case escaped:
			// Only quoteArg's \' is an escape: Windows paths hold backslashes.
			if r != '\'' {
				word.WriteRune('\\')
			}
			word.WriteRune(r)
			escaped = false
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, started = r, true
		case r == '\\':
			escaped, started = true, true
		case r == ' ':
			if started {
				out = append(out, word.String())
				word.Reset()
				started = false
			}
		default:
			word.WriteRune(r)
			started = true
		}
	}
	if started {
		out = append(out, word.String())
	}
	return out
}

func wantPrinted(t *testing.T, errs string, want ...string) {
	t.Helper()
	if got := printed(errs); !slices.Equal(got, want) {
		t.Fatalf("commands %q, want %q\n%s", got, want, errs)
	}
}

func TestOldRole_UseRefused(t *testing.T) {
	t.Run("project", func(t *testing.T) {
		c := newClash(t)
		c.oldCodex(t, c.real)
		for _, extra := range [][]string{nil, {"--dry-run"}, {"--json"}} {
			errs := c.refusedBy(t, oldRoleSays, func() (int, string, string) { return c.use(c.real, extra...) })
			wantPrinted(t, errs, "rig-crew "+codexOldSkill+" --project "+quoteArg(c.real))
		}
		past(t, func() (int, string, string) { return c.use("") })
		other := realPath(t, t.TempDir())
		past(t, func() (int, string, string) { return c.use(other) })
	})
	t.Run("home", func(t *testing.T) {
		c := newClash(t)
		c.oldCodex(t, "")
		for _, dir := range []string{"", c.real} {
			errs := c.refusedBy(t, oldRoleSays, func() (int, string, string) { return c.use(dir) })
			wantPrinted(t, errs, "rig-crew "+codexOldSkill+" --global")
		}
		c.refusedBy(t, oldRoleSays, func() (int, string, string) { return c.use("", "--dry-run") })
	})
}

func TestOldRole_RunRefused(t *testing.T) {
	c := newClash(t)
	above := realPath(t, t.TempDir())
	repo := filepath.Join(above, "repo")
	sub := filepath.Join(repo, "sub")
	for _, dir := range []string{filepath.Join(repo, ".git"), sub} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runSub := func(extra ...string) func() (int, string, string) {
		return func() (int, string, string) { return c.runFrom(sub, "codex", extra...) }
	}
	// Above the repository is none of the session's folders.
	c.oldCodex(t, above)
	past(t, runSub())
	for _, dir := range []string{sub, repo} {
		c.oldCodex(t, dir)
		for _, extra := range [][]string{nil, {"--dry-run"}} {
			errs := c.refusedBy(t, oldRoleSays, runSub(extra...), above)
			if !strings.Contains(errs, codexOldSkill+" --project "+quoteArg(dir)+"\n") {
				t.Fatal(errs)
			}
		}
		c.ok(t, "uninstall", "--role", "product-owner", "--harness", "codex", "--project", dir)
		past(t, runSub())
	}
	c.oldCodex(t, "")
	errs := c.refusedBy(t, oldRoleSays, runSub(), above)
	wantPrinted(t, errs, "rig-crew "+codexOldSkill+" --global")
	// In the home folder the session's folder is the home, named once.
	errs = c.refusedBy(t, oldRoleSays, func() (int, string, string) { return c.runFrom(realPath(t, c.home), "codex") })
	wantPrinted(t, errs, "rig-crew "+codexOldSkill+" --global")
}

func TestOldRole_InstallRoleRefused(t *testing.T) {
	install := func(c *clash, dir string, extra ...string) func() (int, string, string) {
		return func() (int, string, string) {
			args := []string{"install", "--role", "product-owner", "--harness", "codex", "--workflow", "team-handoff"}
			return c.run(append(append(args, where(dir)...), extra...)...)
		}
	}
	allowed := func(t *testing.T, cmd func() (int, string, string)) {
		t.Helper()
		if code, out, errs := cmd(); code != 0 {
			t.Fatalf("code=%d out=%q err=%q", code, out, errs)
		}
	}
	t.Run("project activation", func(t *testing.T) {
		c := newClash(t)
		c.activate(t, "codex", c.real)
		command := "rig-crew use --off --project " + quoteArg(c.real) + " --harness codex"
		for _, extra := range [][]string{nil, {"--dry-run"}} {
			wantPrinted(t, c.refusedBy(t, activeSays, install(c, c.real, extra...)), command)
		}
		allowed(t, install(c, "", "--dry-run"))
		allowed(t, install(c, realPath(t, t.TempDir()), "--dry-run"))
	})
	t.Run("global activation", func(t *testing.T) {
		c := newClash(t)
		c.activate(t, "codex", "")
		wantPrinted(t, c.refusedBy(t, activeSays, install(c, "")), codexActive)
		// The level of the project has none.
		allowed(t, install(c, c.real, "--dry-run"))
	})
	t.Run("another harness or a session", func(t *testing.T) {
		c := newClash(t)
		c.activate(t, "claude", "")
		c.activate(t, "claude", c.real)
		(&two{env: c.env}).leftSession(t, "s1", "codex", "one")
		allowed(t, install(c, c.real))
		allowed(t, install(c, ""))
	})
	t.Run("a record the home does not list", func(t *testing.T) {
		c := newClash(t)
		writeFile(t, filepath.Join(c.real, ownState, "manifest.json"),
			`{"version":2,"owners":{"activation:project:codex":{"activation":{"harness":"codex","level":"project"}}}}`)
		c.refusedBy(t, activeSays, install(c, c.real))
	})
	t.Run("a project record posing as global", func(t *testing.T) {
		c := newClash(t)
		writeFile(t, filepath.Join(c.real, ownState, "manifest.json"),
			`{"version":2,"owners":{"activation:global:codex":{"activation":{"harness":"codex","level":"global"}}}}`)
		allowed(t, install(c, c.real, "--dry-run"))
	})
}

func TestOldRole_PrintedCommandsClearTheWay(t *testing.T) {
	clear := func(t *testing.T, c *clash, errs string, n int) {
		t.Helper()
		commands := printed(errs)
		if len(commands) != n {
			t.Fatalf("%d commands, want %d: %s", len(commands), n, errs)
		}
		for _, command := range commands {
			c.ok(t, shellWords(command)[1:]...)
		}
	}
	for name, cmd := range map[string]func(*clash) (int, string, string){
		"use": func(c *clash) (int, string, string) { return c.use(c.real) },
		"run": func(c *clash) (int, string, string) { return c.runFrom(c.real, "codex") },
	} {
		t.Run(name, func(t *testing.T) {
			c := newClash(t)
			for _, dir := range []string{c.real, ""} {
				c.oldCodex(t, dir)
				c.old(t, "tech-lead", "codex", "team-handoff", dir)
			}
			refused := func() (int, string, string) { return cmd(c) }
			clear(t, c, c.refusedBy(t, oldRoleSays, refused), 4)
			past(t, refused)
		})
	}
	t.Run("install --role", func(t *testing.T) {
		c := newClash(t)
		c.activate(t, "codex", c.real)
		c.activate(t, "codex", "")
		for _, dir := range []string{c.real, ""} {
			install := append([]string{"install", "--role", "product-owner", "--harness", "codex", "--workflow", "team-handoff"}, where(dir)...)
			clear(t, c, c.refusedBy(t, activeSays, func() (int, string, string) { return c.run(install...) }), 1)
			c.ok(t, install...)
		}
	})
}

func TestOldRole_LinkedProjectIsTheSame(t *testing.T) {
	t.Run("old role installed through a link", func(t *testing.T) {
		c := newClash(t)
		link := filepath.Join(t.TempDir(), "link")
		c.symlink(t, c.real, link)
		c.oldCodex(t, link)
		for _, dir := range []string{c.real, link} {
			c.refusedBy(t, oldRoleSays, func() (int, string, string) { return c.use(dir) })
			c.refusedBy(t, oldRoleSays, func() (int, string, string) { return c.runFrom(dir, "codex") })
		}
	})
	t.Run("activation recorded under the real path", func(t *testing.T) {
		c := newClash(t)
		link := filepath.Join(t.TempDir(), "link")
		c.symlink(t, c.real, link)
		c.activate(t, "codex", c.real)
		for _, dir := range []string{c.real, link} {
			errs := c.refusedBy(t, activeSays, func() (int, string, string) {
				return c.run("install", "--role", "product-owner", "--harness", "codex", "--workflow", "team-handoff", "--project", dir)
			})
			// Under the recorded spelling, whichever way the folder was named.
			wantPrinted(t, errs, "rig-crew use --off --project "+quoteArg(c.real)+" --harness codex")
		}
	})
}

func TestOldRole_UnreadableManifestStops(t *testing.T) {
	broken := func(t *testing.T, base string) {
		t.Helper()
		writeFile(t, filepath.Join(base, ".agents", ownState, "manifest.json"), "{")
	}
	const says = "manifest is not valid"
	t.Run("home", func(t *testing.T) {
		c := newClash(t)
		broken(t, c.home)
		c.refusedBy(t, says, func() (int, string, string) { return c.use("") })
		c.refusedBy(t, says, func() (int, string, string) { return c.use(c.real) })
		c.refusedBy(t, says, func() (int, string, string) { return c.runFrom(c.real, "codex") })
	})
	t.Run("project", func(t *testing.T) {
		c := newClash(t)
		broken(t, c.real)
		c.refusedBy(t, says, func() (int, string, string) { return c.use(c.real) })
		c.refusedBy(t, says, func() (int, string, string) { return c.runFrom(c.real, "codex") })
	})
	t.Run("activations", func(t *testing.T) {
		c := newClash(t)
		writeFile(t, filepath.Join(c.real, ownState, "manifest.json"), "{")
		// The activation record there is refused as use refuses it.
		c.refusedBy(t, "not a record that rig-crew can read", func() (int, string, string) {
			return c.run("install", "--role", "product-owner", "--harness", "codex", "--workflow", "team-handoff", "--project", c.real)
		})
	})
}

func TestOldRole_RemovalNeverRefused(t *testing.T) {
	c := newClash(t)
	for _, dir := range []string{c.real, ""} {
		c.oldCodex(t, dir)
		c.activate(t, "codex", dir)
	}
	c.ok(t, "status")
	// render is the dry run of install --role, so it refuses as that does.
	c.refusedBy(t, oldRoleSays, func() (int, string, string) {
		return c.run("render", "--role", "product-owner", "--harness", "codex", "--workflow", "team-handoff", "--project", c.real)
	})
	// Whether the pack install works is not this check's business, only that it is not refused.
	code, out, errs := c.run("install", "one", "--harness", "codex")
	if strings.Contains(errs, oldRoleSays) || strings.Contains(errs, activeSays) {
		t.Fatalf("install one: code=%d out=%q err=%q", code, out, errs)
	}
	c.ok(t, "use", "--off", "--project", c.real, "--harness", "codex")
	c.ok(t, "uninstall", "--role", "product-owner", "--harness", "codex", "--project", c.real)
	c.ok(t, "uninstall", "--role", "product-owner", "--harness", "codex", "--global")
	c.ok(t, "use", "--off", "--global", "--harness", "codex")
}

func TestOldRole_ClaudeUnchanged(t *testing.T) {
	c := newClash(t)
	// The developer pack, or Claude's settings would disagree with the role's.
	c.ok(t, "install", "developer")
	for _, dir := range []string{c.real, ""} {
		c.old(t, "developer", "claude", "solo", dir)
	}
	c.ok(t, "use", "developer", "--project", c.real)
	c.ok(t, "use", "developer", "--global")
	if code, out, errs := c.runFrom(c.real, "claude", "--profile", "developer", "--dry-run"); code != 0 {
		t.Fatalf("run: code=%d out=%q err=%q", code, out, errs)
	}
	c.old(t, "developer", "claude", "solo", c.real)
	c.old(t, "developer", "claude", "solo", "")
}

func TestOldRole_HostileTextIsEscaped(t *testing.T) {
	const bad = "x\n  run: rig-crew forged\x1b[2K"
	safe := func(t *testing.T, errs string) {
		t.Helper()
		if strings.Contains(errs, "\x1b") || strings.Contains(errs, "\n  run: rig-crew forged") {
			t.Fatalf("raw text: %q", errs)
		}
	}
	hostileDir := func(t *testing.T) string {
		t.Helper()
		dir := filepath.Join(realPath(t, t.TempDir()), bad)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Skipf("cannot make the folder: %v", err)
		}
		return dir
	}
	t.Run("role name", func(t *testing.T) {
		c := newClash(t)
		writeFile(t, filepath.Join(c.real, ".agents", ownState, "manifest.json"),
			`{"version":1,"roles":{"x\n  run: rig-crew forged\u001b[2K":{}}}`)
		errs := c.refusedBy(t, oldRoleSays, func() (int, string, string) { return c.use(c.real) })
		safe(t, errs)
		if !strings.Contains(errs, "(no command: the role name holds") {
			t.Fatal(errs)
		}
	})
	t.Run("a plain role name with a space", func(t *testing.T) {
		c := newClash(t)
		writeFile(t, filepath.Join(c.real, ".agents", ownState, "manifest.json"), `{"version":1,"roles":{"a; b":{}}}`)
		errs := c.refusedBy(t, oldRoleSays, func() (int, string, string) { return c.use(c.real) })
		if !strings.Contains(errs, `role "a; b"`) || !strings.Contains(errs, "--role "+quoteArg("a; b")+" ") {
			t.Fatal(errs)
		}
	})
	t.Run("a folder with a space", func(t *testing.T) {
		c := newClash(t)
		dir := filepath.Join(realPath(t, t.TempDir()), "a b")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		c.oldCodex(t, dir)
		errs := c.refusedBy(t, oldRoleSays, func() (int, string, string) { return c.use(dir) }, dir)
		wantPrinted(t, errs, "rig-crew "+codexOldSkill+" --project "+quoteArg(dir))
	})
	t.Run("old role's folder", func(t *testing.T) {
		c := newClash(t)
		dir := hostileDir(t)
		c.oldCodex(t, dir)
		errs := c.refusedBy(t, oldRoleSays, func() (int, string, string) { return c.use(dir) }, dir)
		safe(t, errs)
		if !strings.Contains(errs, "(no command: the project path holds") {
			t.Fatal(errs)
		}
	})
	t.Run("active project", func(t *testing.T) {
		c := newClash(t)
		dir := hostileDir(t)
		c.activate(t, "codex", dir)
		errs := c.refusedBy(t, activeSays, func() (int, string, string) {
			return c.run("install", "--role", "product-owner", "--harness", "codex", "--workflow", "team-handoff", "--project", dir)
		}, dir)
		safe(t, errs)
		if !strings.Contains(errs, "(no command: the project path or harness holds") {
			t.Fatal(errs)
		}
	})
}
