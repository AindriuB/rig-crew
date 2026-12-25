package codex_test

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/codex"
	"github.com/AindriuB/rig-crew/internal/plan"
)

var home = filepath.Join(string(filepath.Separator), "home", "u")

func skillDoc(name, body string) string {
	return "---\nname: " + name + "\ndescription: the " + name + " skill\n---\n" + body
}

// render loads the content and renders one of its packs.
func render(t *testing.T, content map[string]string, pack string) (plan.Plan, error) {
	t.Helper()
	m := fstest.MapFS{}
	for p, data := range content {
		m[p] = &fstest.MapFile{Data: []byte(data)}
	}
	c, err := catalog.Load(m, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.Pack(pack)
	if err != nil {
		t.Fatal(err)
	}
	return codex.New().RenderPack(c, harness.PackRequest{Pack: p, Home: home})
}

// stored maps each planned file, relative to the pack's folder, to its text.
func stored(t *testing.T, p plan.Plan, pack string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, f := range p.Files {
		rel, err := filepath.Rel(filepath.Join(home, ".rig-crew", "codex", pack), f.Path)
		if err != nil || strings.HasPrefix(rel, "..") {
			t.Fatalf("%s is outside the pack's folder", f.Path)
		}
		rel = filepath.ToSlash(rel)
		if _, ok := out[rel]; ok {
			t.Fatalf("%s planned twice", rel)
		}
		out[rel] = string(f.Data)
	}
	return out
}

type installed struct {
	Skills []struct {
		Name  string   `json:"name"`
		Files []string `json:"files"`
	} `json:"skills"`
	Entry    string `json:"entry"`
	Steering bool   `json:"steering"`
}

func installedOf(t *testing.T, files map[string]string) installed {
	t.Helper()
	var in installed
	if err := json.Unmarshal([]byte(files["installed.json"]), &in); err != nil {
		t.Fatalf("installed.json: %v", err)
	}
	return in
}

func roleContent() map[string]string {
	return map[string]string{
		"pool/skills/alpha/SKILL.md":     skillDoc("alpha", "Alpha.\n"),
		"pool/skills/alpha/ref/notes.md": "notes\n",
		"packs/po/skills/loc/SKILL.md":   skillDoc("loc", "Local.\n"),
		"packs/po/RULES.md":              "Rule one.\n",
		"packs/po/MORE.md":               "Rule two.\n",
		"packs/po/go-style.md":           "Go body.\n",
		"packs/po/notes.md":              "Notes body.\n",
		"workflows/team-handoff.json":    `{"name":"team-handoff"}`,
		"packs/po/pack.json": `{"name":"po","description":"Owns: outcomes","actor":"the-owner","minRig":"1.0.0",` +
			`"workflows":["team-handoff"],"agents":[],"rig":{"allow":[],"deny":[]},"shell":{"allow":[]},"skills":["alpha"],"steering":[` +
			`{"file":"RULES.md","load":"always"},{"file":"MORE.md","load":"always"},` +
			`{"file":"go-style.md","load":"paths","paths":["**/*.go","go.mod"],"description":"Go style."},` +
			`{"file":"notes.md","load":"on-demand","description":"Read the notes."}]}`,
	}
}

func TestCodexRenderPack_Layout(t *testing.T) {
	p, err := render(t, roleContent(), "po")
	if err != nil {
		t.Fatal(err)
	}
	if p.Harness != "codex" || p.Role != "po" || p.Owner != "pack:po:codex" || p.StateDir != filepath.Join(home, ".rig-crew") ||
		p.Root != filepath.Join(home, ".rig-crew", "codex") || !p.Scope.Global || p.Scope.Base != home || p.Scope.Home != home {
		t.Errorf("plan header: %+v", p)
	}
	if p.Workflow != nil || p.Activation != nil || len(p.Merges) != 0 || len(p.Exports) != 0 || len(p.OwnDirs) != 0 {
		t.Errorf("plan switches something on: %+v", p)
	}
	if _, ok := codex.New().Registration("po", home); ok {
		t.Error("codex registers something")
	}
	files := stored(t, p, "po")
	var names []string
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	want := []string{
		"installed.json",
		"skills/alpha/SKILL.md",
		"skills/alpha/ref/notes.md",
		"skills/loc/SKILL.md",
		"skills/rig-crew-po-go-style/SKILL.md",
		"skills/rig-crew-po-notes/SKILL.md",
		"skills/rig-crew-po/SKILL.md",
		"skills/rig-crew-po/agents/openai.yaml",
		"steering.md",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("files %q", names)
	}
	for name, text := range map[string]string{
		"skills/alpha/SKILL.md":                 skillDoc("alpha", "Alpha.\n"),
		"skills/alpha/ref/notes.md":             "notes\n",
		"skills/loc/SKILL.md":                   skillDoc("loc", "Local.\n"),
		"steering.md":                           "Rule one.\n\nRule two.\n",
		"skills/rig-crew-po/agents/openai.yaml": "policy:\n  allow_implicit_invocation: false\n",
		"skills/rig-crew-po-go-style/SKILL.md": "---\nname: rig-crew-po-go-style\n" +
			"description: \"Go style. Applies to files matching: **/*.go, go.mod\"\n---\nGo body.\n",
		"skills/rig-crew-po-notes/SKILL.md": "---\nname: rig-crew-po-notes\ndescription: Read the notes.\n---\nNotes body.\n",
		"skills/rig-crew-po/SKILL.md": "---\nname: rig-crew-po\ndescription: \"Owns: outcomes\"\n---\n\n" +
			"Use this role only for planning. Before Rig commands in each shell invocation, set " +
			"RIG_ACTOR=\"the-owner\" and RIG_WORKFLOW=\"$HOME/.rig/workflows/{{rig-crew-workflow}}.json\". " +
			"Use the same environment for delegated skill steps; do not assume an earlier shell export persists.\n\n" +
			"Rule one.\n\nRule two.\n",
	} {
		if files[name] != text {
			t.Errorf("%s: %q", name, files[name])
		}
	}
	in := installedOf(t, files)
	if in.Entry != "rig-crew-po" || !in.Steering {
		t.Errorf("installed: %+v", in)
	}
	// installed.json lists every stored skill file, and nothing else.
	listed := []string{"installed.json", "steering.md"}
	for _, s := range in.Skills {
		for _, f := range s.Files {
			listed = append(listed, "skills/"+s.Name+"/"+f)
		}
	}
	slices.Sort(listed)
	if !slices.Equal(listed, want) {
		t.Errorf("installed.json lists %q", listed)
	}
}

func TestCodexRenderPack_WithoutSkillsHasAFile(t *testing.T) {
	p, err := render(t, map[string]string{"packs/bare/pack.json": `{"name":"bare","description":"d"}`}, "bare")
	if err != nil {
		t.Fatal(err)
	}
	files := stored(t, p, "bare")
	if len(files) != 1 || files["installed.json"] != "{\n  \"skills\": [],\n  \"steering\": false\n}\n" {
		t.Fatalf("files %q", files)
	}
}

func TestCodexRenderPack_MarkerOnlyInTheGeneratedLine(t *testing.T) {
	const marker = "{{rig-crew-workflow}}"
	content := roleContent()
	content["packs/po/RULES.md"] = "Keep " + marker + " as written.\n"
	content["pool/skills/alpha/ref/notes.md"] = marker + "\n"
	p, err := render(t, content, "po")
	if err != nil {
		t.Fatal(err)
	}
	files := stored(t, p, "po")
	entry := files["skills/rig-crew-po/SKILL.md"]
	if strings.Count(entry, marker) != 2 || !strings.Contains(entry, "workflows/"+marker+".json") ||
		!strings.Contains(entry, "Keep "+marker+" as written.") || strings.Contains(entry, "team-handoff") {
		t.Errorf("entry %q", entry)
	}
	if files["skills/alpha/ref/notes.md"] != marker+"\n" || !strings.HasPrefix(files["steering.md"], "Keep "+marker+" as written.\n") {
		t.Errorf("pack text changed: %q", files)
	}
}

func TestCodexRenderPack_RefusesAgents(t *testing.T) {
	p, err := render(t, map[string]string{
		"pool/prompts/explorer.md": skillDoc("explorer", "Explore.\n"),
		"packs/dev/pack.json":      `{"name":"dev","description":"d","agents":["explorer"]}`,
	}, "dev")
	if !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("err %v", err)
	}
	if msg := err.Error(); !strings.Contains(msg, `"dev"`) || !strings.Contains(msg, "Codex packs with agents are not supported yet") {
		t.Errorf("message %q", msg)
	}
	if len(p.Files) != 0 {
		t.Errorf("files %v", p.Files)
	}
}

func TestCodexRenderPack_ReportsUnlistedAgents(t *testing.T) {
	content := map[string]string{
		"pool/prompts/explorer.md":   skillDoc("explorer", "Explore.\n"),
		"pool/prompts/researcher.md": skillDoc("researcher", "Research.\n"),
		"pool/prompts/tester.md":     skillDoc("tester", "Test.\n"),
		"pool/skills/ask/SKILL.md":   skillDoc("ask", "Use the `explorer` agent, the `nobody` agent and the `tester`.\n"),
		"pool/skills/ask/more.md":    "Send it to the `researcher`\n   agent. Then the `explorer` agent again.\n",
		"pool/skills/quiet/SKILL.md": skillDoc("quiet", "No one.\n"),
		"packs/plain/pack.json":      `{"name":"plain","description":"d","skills":["ask","quiet"]}`,
	}
	p, err := render(t, content, "plain")
	if err != nil {
		t.Fatal(err)
	}
	want := []plan.Report{{Code: "skill-names-unlisted-agent", Message: `skill "ask" names agents the pack does not list (explorer, researcher); the skill works without them`}}
	if !slices.Equal(p.Reports, want) {
		t.Errorf("reports %q", p.Reports)
	}

	for _, lists := range []string{`"rig":{"allow":["task show"],"deny":[]}`, `"rig":{"allow":[],"deny":["task move"]}`, `"shell":{"allow":["git log"]}`} {
		p, err = render(t, map[string]string{"packs/strict/pack.json": `{"name":"strict","description":"d",` + lists + `}`}, "strict")
		if err != nil {
			t.Fatal(err)
		}
		want = []plan.Report{{Code: "policy-not-enforced", Message: `pack "strict": Codex does not enforce its allow and deny lists`}}
		if !slices.Equal(p.Reports, want) {
			t.Errorf("%s: reports %q", lists, p.Reports)
		}
	}
}

func TestCodexRenderPack_RefusesSkillNameClash(t *testing.T) {
	for name, tc := range map[string]struct {
		path, listed, folder string
		sources              []string
	}{
		"entry": {
			path: "pool/skills/rig-crew-po/SKILL.md", listed: "rig-crew-po", folder: "rig-crew-po",
			sources: []string{`pool skill "rig-crew-po"`, "the role's entry skill"},
		},
		"steering": {
			path: "packs/po/skills/rig-crew-po-notes/SKILL.md", folder: "rig-crew-po-notes",
			sources: []string{`local skill "rig-crew-po-notes"`, `steering file "notes.md"`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			content := roleContent()
			content[tc.path] = skillDoc(tc.folder, "Mine.\n")
			if tc.listed != "" {
				content["packs/po/pack.json"] = strings.Replace(content["packs/po/pack.json"], `["alpha"]`, `["alpha","`+tc.listed+`"]`, 1)
			}
			p, err := render(t, content, "po")
			if err == nil {
				t.Fatal("not refused")
			}
			for _, want := range append(tc.sources, `pack "po"`, `"`+tc.folder+`"`) {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("message %q does not name %s", err, want)
				}
			}
			if len(p.Files) != 0 {
				t.Errorf("files %v", p.Files)
			}
		})
	}
}
