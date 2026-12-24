package claude_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/claude"
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/model"
	"github.com/AindriuB/rig-crew/internal/plan"
)

var (
	homeScope = plan.Scope{Global: true, Base: fakeHome, Home: fakeHome}
	projScope = plan.Scope{Base: fakeBase, Home: fakeHome}
)

// hash8 is the first 8 hex digits of the SHA-256 of a slash-form path.
func hash8(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:])[:8]
}

const pathsPack = `{"name":"dev","description":"Builds tasks","actor":"developer","minRig":"0.5.0",
"steering":[{"file":"go.md","load":"paths","paths":["**/*.go","go.mod"],"description":"Go rules"},
{"file":"release.md","load":"on-demand","description":"How to release"}],
"agents":["planner"],"skills":["tdd"],"workflows":["team"],
"rig":{"allow":[],"deny":[]},"shell":{"allow":[]}}`

func pathsFixture(t *testing.T) *catalog.Catalog {
	return fixture(t, map[string]string{
		"packs/dev/pack.json":              pathsPack,
		"packs/dev/go.md":                  "Use gofmt.\n",
		"packs/dev/release.md":             "Tag it.\n",
		"packs/dev/skills/local/SKILL.md":  "---\nname: local\ndescription: Local skill\n---\nLocal.\n",
		"harnesses/claude/agents/extra.md": "---\nmodel: fast\n---\n",
	})
}

func renderPack(t *testing.T, c *catalog.Catalog, s plan.Scope) plan.Plan {
	t.Helper()
	pk, err := c.Pack("dev")
	if err != nil {
		t.Fatal(err)
	}
	p, err := claude.New().RenderPack(c, harness.PackRequest{Pack: pk, Scope: s})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// activation is a request for the dev pack installed at installed.
func activation(t *testing.T, c *catalog.Catalog, level string, installed plan.Scope) harness.ActivationRequest {
	t.Helper()
	pk, err := c.Pack("dev")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := c.Workflow("team")
	if err != nil {
		t.Fatal(err)
	}
	s := projScope
	if level == "global" {
		s = homeScope
	}
	return harness.ActivationRequest{
		Level: level, Scope: s, Profiles: []string{"developer"},
		Packs:    []harness.ActivePack{{Pack: pk, Scope: installed}},
		Workflow: wf, Actor: "developer",
		Allow: []string{"context"}, Deny: []string{"task new"}, ShellAllow: []string{"gh search"},
		SessionName: "s1",
	}
}

func activate(t *testing.T, c *catalog.Catalog, req harness.ActivationRequest) plan.Plan {
	t.Helper()
	p, err := claude.New().RenderActivation(c, req)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func paths(p plan.Plan) []string {
	var out []string
	for _, f := range p.Files {
		out = append(out, filepath.ToSlash(f.Path))
	}
	return out
}

func entries(es []plan.Entry) []string {
	var out []string
	for _, e := range es {
		v := filepath.ToSlash(e.Value)
		if e.Raw != nil {
			v = string(e.Raw)
		}
		out = append(out, strings.Join(e.Key, ".")+"="+v)
	}
	return out
}

func marketplaceRaw(dir ...string) string {
	path := filepath.Join(dir...)
	return `{"source":{"source":"directory","path":"` + strings.ReplaceAll(path, `\`, `\\`) + `"}}`
}

func TestRegistration_NamesDifferPerInstall(t *testing.T) {
	scopes := []plan.Scope{homeScope, projScope, {Base: "/work/other", Home: fakeHome}}
	want := []string{"rig-crew-dev", "rig-crew-dev-" + hash8("/work/proj"), "rig-crew-dev-" + hash8("/work/other")}
	seen := map[string]bool{}
	for i, s := range scopes {
		p, ok := claude.New().Registration("dev", s)
		if !ok {
			t.Fatal("no registration")
		}
		if p.Owner != "registration:"+want[i]+":claude" {
			t.Errorf("owner %q, want marketplace %q", p.Owner, want[i])
		}
		seen[p.Owner] = true
		if p.Root != filepath.Join(fakeHome, ".claude") || p.StateDir != filepath.Join(fakeHome, ".rig-crew") || !p.Scope.Global {
			t.Errorf("root %s state %s scope %+v", p.Root, p.StateDir, p.Scope)
		}
		if len(p.Files) != 0 || p.Workflow != nil || p.Activation != nil || len(p.Merges) != 1 {
			t.Fatalf("plan %+v", p)
		}
		m := p.Merges[0]
		if m.Path != filepath.Join(fakeHome, ".claude", "settings.json") || len(m.Append) != 0 {
			t.Errorf("merge %+v", m)
		}
		wantEntry := "extraKnownMarketplaces." + want[i] + "=" + marketplaceRaw(s.Base, ".rig-crew", "claude", "dev")
		if got := entries(m.Set); !reflect.DeepEqual(got, []string{wantEntry}) {
			t.Errorf("set %v, want %v", got, wantEntry)
		}
	}
	if len(seen) != 3 {
		t.Fatalf("owners %v", seen)
	}
}

func TestRenderPack_Layout(t *testing.T) {
	p := renderPack(t, pathsFixture(t), projScope)
	root := filepath.Join(fakeBase, ".rig-crew", "claude")
	if p.Root != root || p.StateDir != filepath.Join(fakeBase, ".rig-crew") || p.Owner != "pack:dev:claude" {
		t.Fatalf("root %s state %s owner %s", p.Root, p.StateDir, p.Owner)
	}
	if len(p.Merges) != 0 || p.Workflow != nil || p.Activation != nil {
		t.Fatalf("plan %+v", p)
	}
	m := "/work/proj/.rig-crew/claude/dev/"
	want := []string{
		m + ".claude-plugin/marketplace.json",
		m + "plugins/dev/.claude-plugin/plugin.json",
		m + "plugins/dev/agents/planner.md",
		m + "plugins/dev/skills/go/SKILL.md",
		m + "plugins/dev/skills/local/SKILL.md",
		m + "plugins/dev/skills/release/SKILL.md",
		m + "plugins/dev/skills/tdd/SKILL.md",
		m + "plugins/dev/skills/tdd/extra/notes.md",
	}
	if got := paths(p); !reflect.DeepEqual(got, want) {
		t.Fatalf("files %v", got)
	}
	name := "rig-crew-dev-" + hash8("/work/proj")
	if got := file(t, p, "marketplace.json"); !strings.Contains(got, `"name":"`+name+`"`) || !strings.Contains(got, `"source":"./plugins/dev"`) {
		t.Errorf("marketplace %s", got)
	}
	if got := file(t, p, "skills/release/SKILL.md"); got != "---\nname: release\ndescription: How to release\n---\nTag it.\n" {
		t.Errorf("skill %q", got)
	}
}

// A pack may list its own local skill; it must still render once.
func TestRenderPack_ListedLocalSkillOnce(t *testing.T) {
	c := fixture(t, map[string]string{
		"packs/dev/pack.json":             strings.Replace(pathsPack, `"skills":["tdd"]`, `"skills":["local","tdd"]`, 1),
		"packs/dev/go.md":                 "Use gofmt.\n",
		"packs/dev/release.md":            "Tag it.\n",
		"packs/dev/skills/local/SKILL.md": "---\nname: local\ndescription: Local skill\n---\nLocal.\n",
	})
	n := 0
	for _, f := range paths(renderPack(t, c, projScope)) {
		if strings.HasSuffix(f, "skills/local/SKILL.md") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("skills/local/SKILL.md planned %d times", n)
	}
}

func TestRenderPack_AlwaysSteeringHook(t *testing.T) {
	p := renderPack(t, fixture(t, nil), homeScope)
	if got := file(t, p, "plugins/dev/steering.md"); got != "Dev rules.\n" {
		t.Errorf("steering %q", got)
	}
	want := `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"cat \"${CLAUDE_PLUGIN_ROOT}/steering.md\""}]}]}}` + "\n"
	if got := file(t, p, "plugins/dev/hooks/hooks.json"); got != want {
		t.Errorf("hooks %q", got)
	}
	for _, f := range paths(renderPack(t, pathsFixture(t), homeScope)) {
		if strings.HasSuffix(f, "steering.md") || strings.HasSuffix(f, "hooks.json") {
			t.Errorf("pack without always steering has %s", f)
		}
	}
}

func TestRenderPack_AlwaysSteeringBodiesSeparated(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{
		"packs/developer/pack.json":    `{"name":"developer","description":"d","steering":[{"file":"A.md","load":"always"},{"file":"B.md","load":"always"}]}`,
		"packs/developer/A.md":         "Rule A",
		"packs/developer/B.md":         "# Heading B\n",
		"harnesses/claude/models.json": `{"fast":"f","strong":"s"}`,
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c, err := catalog.Load(os.DirFS(dir), nil)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := c.Pack("developer")
	if err != nil {
		t.Fatal(err)
	}
	p, err := claude.New().RenderPack(c, harness.PackRequest{Pack: pk, Scope: homeScope})
	if err != nil {
		t.Fatal(err)
	}
	if got := file(t, p, "plugins/developer/steering.md"); !strings.Contains(got, "Rule A\n\n# Heading B\n") {
		t.Fatalf("steering %q", got)
	}
}

func TestRenderPack_AlwaysSteeringLimit(t *testing.T) {
	c := fixture(t, nil)
	pk, err := c.Pack("dev")
	if err != nil {
		t.Fatal(err)
	}
	// Two bytes per character, so a byte count fails the case at the limit.
	for n, over := range map[int]bool{10000: false, 10001: true} {
		pk.Steering = []model.Steering{{File: "a.md", Load: "always", Body: strings.Repeat("é", n)}}
		p, err := claude.New().RenderPack(c, harness.PackRequest{Pack: pk, Scope: homeScope})
		if err != nil {
			t.Fatal(err)
		}
		file(t, p, "hooks/hooks.json")
		if !over {
			if len(p.Reports) != 0 {
				t.Errorf("%d characters: reports %+v", n, p.Reports)
			}
			continue
		}
		if len(p.Reports) != 1 || p.Reports[0].Code != "always-steering-truncated" ||
			!strings.Contains(p.Reports[0].Message, `"dev"`) || !strings.Contains(p.Reports[0].Message, "10,000") {
			t.Errorf("%d characters: reports %+v", n, p.Reports)
		}
	}
}

func TestRenderPack_ModelPins(t *testing.T) {
	c := fixture(t, nil)
	pk, err := c.Pack("dev")
	if err != nil {
		t.Fatal(err)
	}
	p, err := claude.New().RenderPack(c, harness.PackRequest{Pack: pk, Scope: projScope, ScopeFS: fstest.MapFS{
		".claude/rig-crew-models.json": {Data: []byte(`{"planner":"pinned-model","ghost":"x"}`)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := file(t, p, "agents/planner.md"); !strings.Contains(got, "model: pinned-model\n") {
		t.Errorf("planner %q", got)
	}
	if len(p.Reports) != 1 || p.Reports[0].Code != "model-pin-unknown-agent" || !strings.Contains(p.Reports[0].Message, `"ghost"`) {
		t.Errorf("reports %+v", p.Reports)
	}
}

func TestRenderActivation_Levels(t *testing.T) {
	c := fixture(t, nil)
	wf := "/home/u/.rig/workflows/team.json"
	allow := []string{"permissions.allow=Bash(rig context *)", "permissions.allow=Bash(gh search *)", "permissions.deny=Bash(rig task new *)"}

	for _, tc := range []struct {
		level, root, state, settings string
		installed                    plan.Scope
		key                          string
	}{
		{"global", "/home/u/.claude", "/home/u/.rig-crew", "/home/u/.claude/settings.json", homeScope, "dev@rig-crew-dev"},
		{"project", "/work/proj/.claude", "/work/proj/.rig-crew", "/work/proj/.claude/settings.local.json", projScope,
			"dev@rig-crew-dev-" + hash8("/work/proj")},
	} {
		t.Run(tc.level, func(t *testing.T) {
			p := activate(t, c, activation(t, c, tc.level, tc.installed))
			if filepath.ToSlash(p.Root) != tc.root || filepath.ToSlash(p.StateDir) != tc.state || p.Owner != "activation:"+tc.level {
				t.Errorf("root %s state %s owner %s", p.Root, p.StateDir, p.Owner)
			}
			a := &plan.Activation{Harness: "claude", Level: tc.level, Profiles: []string{"developer"}, Packs: []string{"dev"}}
			if !reflect.DeepEqual(p.Activation, a) {
				t.Errorf("activation %+v", p.Activation)
			}
			if len(p.Files) != 0 || len(p.Merges) != 1 || filepath.ToSlash(p.Merges[0].Path) != tc.settings {
				t.Fatalf("plan %+v", p)
			}
			if got := entries(p.Merges[0].Append); !reflect.DeepEqual(got, allow) {
				t.Errorf("append %v", got)
			}
			set := []string{"enabledPlugins." + tc.key + "=true", "env.RIG_WORKFLOW=" + wf, "env.RIG_ACTOR=developer"}
			if got := entries(p.Merges[0].Set); !reflect.DeepEqual(got, set) {
				t.Errorf("set %v", got)
			}
			if p.Workflow == nil || p.Workflow.Name != "team" || filepath.ToSlash(p.Workflow.Path) != wf || len(p.Workflow.Data) == 0 {
				t.Errorf("workflow %+v", p.Workflow)
			}
		})
	}

	t.Run("session", func(t *testing.T) {
		p := activate(t, c, activation(t, c, "session", homeScope))
		if p.Root != filepath.Join(fakeHome, ".rig-crew", "claude") || p.StateDir != filepath.Join(fakeHome, ".rig-crew") || p.Owner != "session:s1" {
			t.Errorf("root %s state %s owner %s", p.Root, p.StateDir, p.Owner)
		}
		file1 := filepath.Join(fakeHome, ".rig-crew", "claude", "sessions", "s1.json")
		if len(p.Merges) != 0 || len(p.Files) != 1 || p.Files[0].Path != file1 {
			t.Fatalf("plan %+v", p)
		}
		var got map[string]any
		if err := json.Unmarshal(p.Files[0].Data, &got); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{
			"extraKnownMarketplaces": map[string]any{"rig-crew-dev": map[string]any{"source": map[string]any{
				"source": "directory", "path": filepath.Join(fakeHome, ".rig-crew", "claude", "dev")}}},
			"enabledPlugins": map[string]any{"dev@rig-crew-dev": true},
			"permissions": map[string]any{
				"allow": []any{"Bash(rig context *)", "Bash(gh search *)"},
				"deny":  []any{"Bash(rig task new *)"}},
			"env": map[string]any{"RIG_WORKFLOW": filepath.Join(fakeHome, ".rig", "workflows", "team.json"), "RIG_ACTOR": "developer"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("session file %v", got)
		}
		if p.Workflow == nil {
			t.Error("no workflow")
		}
		if got := claude.New().SessionArgs(p); !reflect.DeepEqual(got, []string{"--settings", file1}) {
			t.Errorf("args %q", got)
		}
	})
}

func TestRenderActivation_SessionNameMustBeAFileName(t *testing.T) {
	c := fixture(t, nil)
	for _, name := range []string{"", ".", "..", "a/b", "../x"} {
		req := activation(t, c, "session", homeScope)
		req.SessionName = name
		if _, err := claude.New().RenderActivation(c, req); err == nil {
			t.Errorf("%q accepted", name)
		}
	}
}

func TestRenderActivation_PathsSteering(t *testing.T) {
	c := pathsFixture(t)
	body := "---\npaths:\n  - \"**/*.go\"\n  - \"go.mod\"\n---\nUse gofmt.\n"

	p := activate(t, c, activation(t, c, "project", projScope))
	want := []string{"/work/proj/.claude/rules/rig-crew/.gitignore", "/work/proj/.claude/rules/rig-crew/dev-go.md"}
	if got := paths(p); !reflect.DeepEqual(got, want) {
		t.Fatalf("project files %v", got)
	}
	if got := file(t, p, ".gitignore"); got != "*\n" {
		t.Errorf("gitignore %q", got)
	}
	if got := file(t, p, "dev-go.md"); got != body {
		t.Errorf("rules %q", got)
	}
	if len(p.Reports) != 0 {
		t.Errorf("reports %+v", p.Reports)
	}

	p = activate(t, c, activation(t, c, "global", homeScope))
	want = []string{"/home/u/.claude/rules/rig-crew-dev-go.md"}
	if got := paths(p); !reflect.DeepEqual(got, want) {
		t.Fatalf("global files %v", got)
	}
	if got := file(t, p, "rig-crew-dev-go.md"); got != body {
		t.Errorf("rules %q", got)
	}

	p = activate(t, c, activation(t, c, "session", homeScope))
	if got := paths(p); len(got) != 1 || !strings.HasSuffix(got[0], "/sessions/s1.json") {
		t.Fatalf("session files %v", got)
	}
	if len(p.Reports) != 1 || p.Reports[0].Code != "paths-steering-fallback" || !strings.Contains(p.Reports[0].Message, `"go.md"`) {
		t.Errorf("reports %+v", p.Reports)
	}
}

func TestSessionArgs_NotASessionPlan(t *testing.T) {
	c := pathsFixture(t)
	p := activate(t, c, activation(t, c, "global", homeScope))
	if len(p.Files) != 1 {
		t.Fatalf("files %v", paths(p))
	}
	if got := claude.New().SessionArgs(p); got != nil {
		t.Errorf("args %q", got)
	}
}

// Pack a with b-c.md and pack a-b with c.md both name the rules file a-b-c.md.
func TestRenderActivation_RulesFileNameCollision(t *testing.T) {
	c := fixture(t, nil)
	pack := func(name, file string) harness.ActivePack {
		st := model.Steering{File: file, Load: "paths", Paths: []string{"*.go"}, Body: name + "\n"}
		return harness.ActivePack{Pack: model.Pack{Name: name, Steering: []model.Steering{st}}, Scope: homeScope}
	}
	for _, level := range []string{"global", "project"} {
		req := activation(t, c, level, homeScope)
		req.Packs = []harness.ActivePack{pack("a", "b-c.md"), pack("a-b", "c.md")}
		if _, err := claude.New().RenderActivation(c, req); err == nil || !strings.Contains(err.Error(), "a-b-c.md") {
			t.Errorf("%s: err %v", level, err)
		}
	}
}

func TestRenderActivation_ReplacesLessSpecific(t *testing.T) {
	c := fixture(t, nil)
	local := "rig-crew-dev-" + hash8("/work/proj")
	off := func(name string, s plan.Scope) harness.OffPack { return harness.OffPack{Name: name, Scope: s} }
	enabled := func(p plan.Plan) []string {
		var out []string
		for _, e := range entries(p.Merges[0].Set) {
			if k, ok := strings.CutPrefix(e, "enabledPlugins."); ok {
				out = append(out, k)
			}
		}
		slices.Sort(out)
		return out
	}

	t.Run("project turns off a global pack", func(t *testing.T) {
		req := activation(t, c, "project", homeScope)
		req.Off = []harness.OffPack{off("ui", homeScope)}
		p := activate(t, c, req)
		want := []string{"dev@rig-crew-dev=true", "ui@rig-crew-ui=false"}
		if got := enabled(p); !reflect.DeepEqual(got, want) {
			t.Errorf("enabled %v", got)
		}
		if !reflect.DeepEqual(p.Activation.Packs, []string{"dev"}) {
			t.Errorf("packs %v", p.Activation.Packs)
		}
	})
	t.Run("project turns off the global copy of its own install", func(t *testing.T) {
		req := activation(t, c, "project", projScope)
		req.Off = []harness.OffPack{off("dev", homeScope)}
		want := []string{"dev@" + local + "=true", "dev@rig-crew-dev=false"}
		if got := enabled(activate(t, c, req)); !reflect.DeepEqual(got, want) {
			t.Errorf("enabled %v", got)
		}
	})
	t.Run("session turns off a global and a project install", func(t *testing.T) {
		req := activation(t, c, "session", homeScope)
		req.Off = []harness.OffPack{off("ui", homeScope), off("dev", projScope)}
		var got struct {
			Enabled      map[string]bool `json:"enabledPlugins"`
			Marketplaces map[string]any  `json:"extraKnownMarketplaces"`
		}
		p := activate(t, c, req)
		if err := json.Unmarshal(p.Files[0].Data, &got); err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{"dev@rig-crew-dev": true, "ui@rig-crew-ui": false, "dev@" + local: false}
		if !reflect.DeepEqual(got.Enabled, want) {
			t.Errorf("enabled %v", got.Enabled)
		}
		if len(got.Marketplaces) != 1 || !reflect.DeepEqual(p.Activation.Packs, []string{"dev"}) {
			t.Errorf("marketplaces %v packs %v", got.Marketplaces, p.Activation.Packs)
		}
	})
	t.Run("reports what off cannot replace", func(t *testing.T) {
		for _, level := range []string{"project", "session"} {
			req := activation(t, c, level, homeScope)
			reports := func() []string {
				var out []string
				for _, r := range activate(t, c, req).Reports {
					if r.Code == "less-specific-still-applies" {
						out = append(out, r.Message)
					}
				}
				return out
			}
			if got := reports(); got != nil {
				t.Errorf("%s with nothing off: %v", level, got)
			}
			req.Off = []harness.OffPack{off("ui", homeScope), off("dev", projScope), off("ui", projScope)}
			got := reports()
			if len(got) != 1 || !strings.Contains(got[0], `"dev", "ui":`) || strings.Count(got[0], `"ui"`) != 1 {
				t.Errorf("%s: %q", level, got)
			}
		}
	})
	t.Run("global with an off item fails", func(t *testing.T) {
		req := activation(t, c, "global", homeScope)
		req.Off = []harness.OffPack{off("ui", homeScope)}
		p, err := claude.New().RenderActivation(c, req)
		if err == nil || !reflect.DeepEqual(p, plan.Plan{}) {
			t.Errorf("plan %+v err %v", p, err)
		}
	})
	t.Run("off and active with one name fails", func(t *testing.T) {
		req := activation(t, c, "project", homeScope)
		req.Off = []harness.OffPack{off("dev", homeScope)}
		p, err := claude.New().RenderActivation(c, req)
		if err == nil || !reflect.DeepEqual(p, plan.Plan{}) {
			t.Errorf("plan %+v err %v", p, err)
		}
	})
	t.Run("empty env at project and session", func(t *testing.T) {
		req := activation(t, c, "project", homeScope)
		req.Workflow, req.Actor = model.Workflow{}, ""
		p := activate(t, c, req)
		got := entries(p.Merges[0].Set)
		if !slices.Contains(got, "env.RIG_WORKFLOW=") || !slices.Contains(got, "env.RIG_ACTOR=") || p.Workflow != nil {
			t.Errorf("project set %v workflow %v", got, p.Workflow)
		}
		req.Level = "session"
		var file struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal(activate(t, c, req).Files[0].Data, &file); err != nil {
			t.Fatal(err)
		}
		if want := map[string]string{"RIG_WORKFLOW": "", "RIG_ACTOR": ""}; !reflect.DeepEqual(file.Env, want) {
			t.Errorf("session env %v", file.Env)
		}
	})
	t.Run("no env keys at global", func(t *testing.T) {
		req := activation(t, c, "global", homeScope)
		req.Workflow, req.Actor = model.Workflow{}, ""
		for _, e := range entries(activate(t, c, req).Merges[0].Set) {
			if strings.HasPrefix(e, "env.") {
				t.Errorf("global set %s", e)
			}
		}
	})
}

// The plans must pass the install engine's root and nesting checks.
func TestPlansApply(t *testing.T) {
	c := pathsFixture(t)
	home, proj := t.TempDir(), t.TempDir()
	global := plan.Scope{Global: true, Base: home, Home: home}
	local := plan.Scope{Base: proj, Home: home}
	apply := func(p plan.Plan) {
		t.Helper()
		for run := 1; run <= 2; run++ {
			res, err := install.Apply(context.Background(), p, install.Options{})
			if err != nil {
				t.Fatalf("%s run %d: %v", p.Owner, run, err)
			}
			if run == 2 && res.Changed {
				t.Errorf("%s: second apply changed %+v", p.Owner, res.Actions)
			}
		}
	}
	for _, s := range []plan.Scope{global, local} {
		apply(renderPack(t, c, s))
		r, _ := claude.New().Registration("dev", s)
		apply(r)
	}
	for _, level := range []string{"global", "project", "session"} {
		req := activation(t, c, level, global)
		req.Scope = local
		if level == "global" {
			req.Scope = global
		}
		apply(activate(t, c, req))
	}
}
