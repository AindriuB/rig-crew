package codex_test

import (
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/codex"
	"github.com/AindriuB/rig-crew/internal/model"
	"github.com/AindriuB/rig-crew/internal/plan"
)

var (
	repo    = filepath.Dir(proj)
	aboveIt = filepath.Dir(repo)
)

// session is a request for a session in proj, a folder of the repository repo.
func session(t *testing.T, packs []model.Pack, installed ...pk) harness.ActivationRequest {
	t.Helper()
	return harness.ActivationRequest{
		Level: "session", Scope: plan.Scope{Base: proj, Home: home}, SessionName: "s1",
		Profiles: []string{"pr"}, Packs: packs, HomeFS: homeFS(t, installed...),
		Folders: []harness.Folder{{Path: proj}, {Path: repo}}, ReplaceInstructions: true,
	}
}

func steer(req harness.ActivationRequest, pack, text string) {
	fsys := req.HomeFS.(fstest.MapFS)
	dir := ".rig-crew/codex/" + pack + "/"
	fsys[dir+"steering.md"] = &fstest.MapFile{Data: []byte(text)}
	in, _ := fs.ReadFile(fsys, dir+"installed.json")
	fsys[dir+"installed.json"] = &fstest.MapFile{Data: []byte(strings.Replace(string(in), `"steering":false`, `"steering":true`, 1))}
}

func sessionArgs(t *testing.T, req harness.ActivationRequest) []string {
	t.Helper()
	p := activation(t, req)
	args, err := codex.New().SessionArgs(p, req)
	if err != nil {
		t.Fatal(err)
	}
	return args
}

// setting is the value of -c key=value, and whether there is one.
func setting(args []string, key string) (string, bool) {
	for i := 0; i+1 < len(args); i++ {
		if v, ok := strings.CutPrefix(args[i+1], key+"="); ok && args[i] == "-c" {
			return v, true
		}
	}
	return "", false
}

var tomlString = regexp.MustCompile(`^"(?:[^"\\\x00-\x08\x0a-\x1f\x7f]|\\["\\btnfr]|\\u[0-9a-fA-F]{4})*"$`)

// decode reads a TOML basic string.
func decode(t *testing.T, s string) string {
	t.Helper()
	if !tomlString.MatchString(s) {
		t.Fatalf("not a TOML basic string: %q", s)
	}
	out, err := strconv.Unquote(strings.ReplaceAll(s, "\t", `\t`))
	if err != nil {
		t.Fatalf("%v: %q", err, s)
	}
	return out
}

var offEntry = regexp.MustCompile(`\{path=("(?:[^"\\]|\\.)*"),enabled=false\}`)

// off lists the skill files switched off.
func off(t *testing.T, args []string) []string {
	t.Helper()
	value, ok := setting(args, "skills.config")
	if !ok {
		return nil
	}
	var out, entries []string
	for _, m := range offEntry.FindAllStringSubmatch(value, -1) {
		entries = append(entries, m[0])
		out = append(out, decode(t, m[1]))
	}
	if value != "["+strings.Join(entries, ",")+"]" {
		t.Fatalf("skills.config %q", value)
	}
	return out
}

func skillAt(base, name string) string {
	return filepath.Join(base, ".agents", "skills", name, "SKILL.md")
}

// filesAt are the SKILL.md files of a recorded copy, all of which go off.
func filesAt(base, name string) []string {
	return []string{skillAt(base, name), filepath.Join(base, ".agents", "skills", name, "refs", "SKILL.md")}
}

// copies is a recorded activation holding the named skills under base.
func copies(level, base string, names ...string) harness.Active {
	a := harness.Active{Level: level}
	if level == "project" {
		a.Project = base
	}
	for _, n := range names {
		a.Files = append(a.Files, filesAt(base, n)...)
	}
	return a
}

func TestCodexSession_Arguments(t *testing.T) {
	req := session(t, []model.Pack{po, capA}, rolePack(), capability("a", "s"))
	steer(req, "po", "Role rules.\n")
	steer(req, "a", "Pack rules.\n")
	req.Actor, req.Workflow = "product-owner", model.Workflow{Name: "wf", Data: []byte("{}")}
	req.Above = []harness.Active{copies("global", home, "rig-crew-po")}
	wf := filepath.Join(home, ".rig", "workflows", "wf.json")

	args := sessionArgs(t, req)
	if len(args) != 8 || args[0] != "-c" || args[2] != "-c" || args[4] != "-c" || args[6] != "-C" || args[7] != proj {
		t.Fatalf("args %q", args)
	}
	settings := args[:6]
	text, _ := setting(settings, "developer_instructions")
	text = decode(t, text)
	if !strings.HasPrefix(text, "Role rules.\n\nPack rules.\n\n") {
		t.Errorf("steering %q", text)
	}
	for _, w := range []string{"RIG_ACTOR=product-owner", "RIG_WORKFLOW=" + wf, "Before your first rig command that writes", "stop and tell the user"} {
		if !strings.Contains(text, w) {
			t.Errorf("actor check lacks %q: %q", w, text)
		}
	}
	env, _ := setting(settings, "shell_environment_policy.set")
	if want := `{RIG_ACTOR="product-owner",RIG_WORKFLOW=` + strconv.Quote(wf) + `}`; env != want {
		t.Errorf("env %s, want %s", env, want)
	}
	if got := off(t, settings); !slices.Equal(got, filesAt(home, "rig-crew-po")) {
		t.Errorf("off %q", got)
	}

	for _, c := range []struct{ user, before, after []string }{
		{user: nil},
		{user: []string{"--cd", "x"}},
		{user: []string{"-C", "x"}},
		{user: []string{"--cd=x"}},
		{user: []string{"-Cx"}},
		{user: []string{"--profile", "p"}, after: []string{"--profile", "p"}},
		{user: []string{"exec", "do it"}, after: []string{"exec", "do it"}},
		{user: []string{"a b", "--", "-C", "y"}, after: []string{"a b", "--", "-C", "y"}},
		{user: []string{"-i", "a.png", "-C", "x", "prompt"}, before: []string{"-i", "a.png"}, after: []string{"prompt"}},
	} {
		req.Args = c.user
		want := slices.Concat(settings, c.before, []string{"-C", proj}, c.after)
		if got := sessionArgs(t, req); !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", c.user, got, want)
		}
	}
}

func TestCodexSession_PlanHasNoFiles(t *testing.T) {
	req := session(t, []model.Pack{capA}, capability("a", "s"))
	steer(req, "a", "Rules.")
	req.Deny = []string{"task drop"}
	req.Workflow = model.Workflow{Name: "wf", Data: []byte("{}")}
	req.Above = []harness.Active{copies("global", home, "s")}
	p := activation(t, req)
	if p.Owner != "session:s1" || p.StateDir != filepath.Join(home, ".rig-crew") || p.Root != filepath.Join(home, ".rig-crew", "codex") {
		t.Errorf("plan %q %q %q", p.Owner, p.StateDir, p.Root)
	}
	if len(p.Files)+len(p.OwnDirs)+len(p.Merges) != 0 {
		t.Errorf("files %v %v %v", p.Files, p.OwnDirs, p.Merges)
	}
	if p.Workflow == nil || p.Workflow.Path != filepath.Join(home, ".rig", "workflows", "wf.json") {
		t.Errorf("workflow %+v", p.Workflow)
	}
	if a := p.Activation; a == nil || a.Level != "session" || !slices.Equal(a.Packs, []string{"a"}) {
		t.Errorf("activation %+v", a)
	}
	var codes []string
	for _, r := range p.Reports {
		codes = append(codes, r.Code)
	}
	if !slices.Equal(codes, []string{"policy-not-enforced"}) {
		t.Errorf("reports %v", codes)
	}

	unknown := session(t, []model.Pack{capA}, capability("a", "s"))
	unknown.Level = "elsewhere"
	_, err := codex.New().RenderActivation(nil, unknown)
	wantWords(t, err, `"elsewhere"`)

	// Two roles are refused for a session too.
	_, err = codex.New().RenderActivation(nil, session(t, []model.Pack{po, tl}, rolePack(), pk{name: "tl", entry: "rig-crew-tl"}))
	wantWords(t, err, `"po"`, `"tl"`)
}

func TestCodexSession_SkillsSwitchedOff(t *testing.T) {
	req := session(t, []model.Pack{po}, rolePack())
	req.Above = []harness.Active{
		copies("global", home, "discover", "rig-crew-po", "other", "rig-crew-tl"),
		copies("project", repo, "rig-crew-po", "build"),
		copies("project", aboveIt, "discover", "ignored"),
		copies("project", filepath.Join(repo, "sibling"), "discover", "ignored"),
		{Level: "global", Files: []string{filepath.Join(home, "not-a-skill")}},
	}
	want := slices.Concat(
		filesAt(home, "other"), filesAt(home, "rig-crew-po"), filesAt(home, "rig-crew-tl"),
		filesAt(repo, "build"), filesAt(repo, "rig-crew-po"),
	)
	slices.Sort(want)
	if got := off(t, sessionArgs(t, req)); !slices.Equal(got, want) {
		t.Fatalf("off %q, want %q", got, want)
	}
}

func TestCodexSession_NearestCopyStays(t *testing.T) {
	req := session(t, []model.Pack{capA}, capability("a", "s"))
	global, inRepo, here := copies("global", home, "s"), copies("project", repo, "s"), copies("project", proj, "s")
	for name, c := range map[string]struct {
		above []harness.Active
		off   []string
	}{
		"global only":     {[]harness.Active{global}, nil},
		"repo and global": {[]harness.Active{global, inRepo}, filesAt(home, "s")},
		"all three":       {[]harness.Active{inRepo, global, here}, slices.Concat(filesAt(home, "s"), filesAt(repo, "s"))},
	} {
		req.Above = c.above
		slices.Sort(c.off)
		if got := off(t, sessionArgs(t, req)); !slices.Equal(got, c.off) {
			t.Errorf("%s: off %q, want %q", name, got, c.off)
		}
	}
	// The global copy is the farthest even when the walk passes the home folder.
	req.Folders = []harness.Folder{{Path: proj}, {Path: home}, {Path: repo}}
	req.Above = []harness.Active{global, inRepo}
	if got := off(t, sessionArgs(t, req)); !slices.Equal(got, filesAt(home, "s")) {
		t.Errorf("home in the walk: off %q", got)
	}
}

func TestCodexSession_NeverSwitchesOn(t *testing.T) {
	req := session(t, []model.Pack{capA}, capability("a", "s"))
	for _, above := range [][]harness.Active{nil, {copies("global", home, "s")}, {copies("global", home, "other")}} {
		req.Above = above
		args := sessionArgs(t, req)
		if strings.Contains(strings.Join(args, " "), "enabled=true") {
			t.Errorf("switched on: %q", args)
		}
		_, has := setting(args, "skills.config")
		if want := len(off(t, args)) > 0; has != want {
			t.Errorf("skills.config present %v: %q", has, args)
		}
	}
}

func TestCodexSession_TOMLText(t *testing.T) {
	const text = "say \"hi\" \\ C:\\Users\\x\r\n\ttab\x00\x01\b\f\x1b\x7f é 中 😀 \u2028 '''\"\"\" "
	req := session(t, []model.Pack{capA}, capability("a", "s"))
	steer(req, "a", text)
	req.Actor = text
	skill := `q"uo\te`
	if filepath.Separator == '\\' {
		skill = `q"uote` // a backslash separates path parts here
	}
	req.Above = []harness.Active{copies("global", home, skill)}
	args := sessionArgs(t, req)
	got, _ := setting(args, "developer_instructions")
	if decode(t, got) != text {
		t.Errorf("instructions %q", got)
	}
	env, _ := setting(args, "shell_environment_policy.set")
	value, ok := strings.CutPrefix(env, "{RIG_ACTOR=")
	value, ok2 := strings.CutSuffix(value, `,RIG_WORKFLOW=""}`)
	if !ok || !ok2 || decode(t, value) != text {
		t.Errorf("env %q", env)
	}
	if got := off(t, args); !slices.Equal(got, filesAt(home, skill)) {
		t.Errorf("off %q", got)
	}
}

func TestCodexSession_NoRoleHasNoActorCheck(t *testing.T) {
	req := session(t, []model.Pack{capA}, capability("a", "s"))
	req.ReplaceInstructions = false // nothing to replace them with
	args := sessionArgs(t, req)
	if _, ok := setting(args, "developer_instructions"); ok {
		t.Errorf("instructions with neither: %q", args)
	}
	if env, _ := setting(args, "shell_environment_policy.set"); env != `{RIG_ACTOR="",RIG_WORKFLOW=""}` {
		t.Errorf("env %q", env)
	}
	steer(req, "a", "Only rules.\n")
	req.ReplaceInstructions = true
	got, _ := setting(sessionArgs(t, req), "developer_instructions")
	if decode(t, got) != "Only rules.\n" {
		t.Errorf("instructions %q", got)
	}
}

func TestCodexSession_BlankLineBetweenTexts(t *testing.T) {
	for _, end := range []string{"", "\n"} {
		req := session(t, []model.Pack{po, capA}, rolePack(), capability("a", "s"))
		steer(req, "po", "- one"+end)
		steer(req, "a", "- two"+end)
		got, _ := setting(sessionArgs(t, req), "developer_instructions")
		if text := decode(t, got); !strings.HasPrefix(text, "- one\n\n- two\n\nBefore your first") {
			t.Errorf("ending %q: %q", end, text)
		}
	}
}

func TestCodexSession_NeedsReplaceInstructions(t *testing.T) {
	steered := session(t, []model.Pack{capA}, capability("a", "s"))
	steer(steered, "a", "Rules.")
	role := session(t, []model.Pack{po}, rolePack()) // the actor check alone
	for name, req := range map[string]harness.ActivationRequest{"steering": steered, "role": role} {
		req.ReplaceInstructions = false
		_, err := codex.New().SessionArgs(activation(t, req), req)
		t.Run(name, func(t *testing.T) { wantWords(t, err, "replaces any", "--replace-instructions") })
	}
}

func TestCodexSession_ConfigValueNotRepeated(t *testing.T) {
	const secret = "sk-secret"
	for _, args := range [][]string{
		{"-c", "-C", "developer_instructions=" + secret},
		{"--config", "--cd", secret},
		{"-c", "--cd=" + secret},
		{"x", "-c", "-C" + secret},
	} {
		_, err := codex.New().SessionDir(args, proj)
		if err == nil || strings.Contains(err.Error(), secret) || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%q: %v", args, err)
		}
	}
	if dir, err := codex.New().SessionDir([]string{"-c", "k=v", "-C", "d", "--", "-c", "-C", "e"}, proj); err != nil || dir != "d" {
		t.Errorf("%q %v", dir, err)
	}
}

// denied is a folder in which nothing can be read.
type denied struct{}

func (denied) Open(name string) (fs.File, error) {
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrPermission}
}

func TestCodexSession_UnreadableCopy(t *testing.T) {
	req := session(t, []model.Pack{capA}, capability("a", "s"))
	req.Folders[0].FS = denied{}
	req.Above = []harness.Active{copies("project", proj, "s")}
	if stale, err := codex.New().StaleCopies(req); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("stale %v, err %v", stale, err)
	}
}
