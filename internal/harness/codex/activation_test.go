package codex_test

import (
	"encoding/json"
	"path/filepath"
	"reflect"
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
	proj = filepath.FromSlash("/work/repo/sub")
)

// pk is an installed pack: skill name to file path to content.
type pk struct {
	name, entry string
	steering    bool
	skills      map[string]map[string]string
}

func homeFS(t *testing.T, packs ...pk) fstest.MapFS {
	t.Helper()
	m := fstest.MapFS{}
	for _, p := range packs {
		type skill struct {
			Name  string   `json:"name"`
			Files []string `json:"files"`
		}
		var in struct {
			Skills   []skill `json:"skills"`
			Entry    string  `json:"entry,omitempty"`
			Steering bool    `json:"steering"`
		}
		in.Entry, in.Steering = p.entry, p.steering
		dir := ".rig-crew/codex/" + p.name + "/"
		for name, files := range p.skills {
			s := skill{Name: name}
			for f, data := range files {
				s.Files = append(s.Files, f)
				m[dir+"skills/"+name+"/"+f] = &fstest.MapFile{Data: []byte(data)}
			}
			slices.Sort(s.Files)
			in.Skills = append(in.Skills, s)
		}
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		m[dir+"installed.json"] = &fstest.MapFile{Data: b}
	}
	return m
}

func skillMD(text string) map[string]string { return map[string]string{"SKILL.md": text} }

const storedEntry = "---\nname: rig-crew-po\ndescription: \"d\"\n---\n\n" +
	"Set RIG_WORKFLOW=\"$HOME/.rig/workflows/{{rig-crew-workflow}}.json\".\n\nKeep {{rig-crew-workflow}} here.\n"

func rolePack() pk {
	return pk{name: "po", entry: "rig-crew-po", skills: map[string]map[string]string{
		"discover": skillMD("discover"), "rig-crew-po": {"SKILL.md": storedEntry, "agents/openai.yaml": "policy"},
	}}
}

func capability(name string, skills ...string) pk {
	p := pk{name: name, skills: map[string]map[string]string{}}
	for _, s := range skills {
		p.skills[s] = skillMD(s)
	}
	return p
}

func request(t *testing.T, level string, packs []model.Pack, installed ...pk) harness.ActivationRequest {
	t.Helper()
	base := home
	if level == "project" {
		base = proj
	}
	return harness.ActivationRequest{
		Level: level, Scope: plan.Scope{Global: level == "global", Base: base, Home: home},
		Profiles: []string{"pr"}, Packs: packs, HomeFS: homeFS(t, installed...),
	}
}

var (
	po   = model.Pack{Name: "po", Actor: "product-owner"}
	tl   = model.Pack{Name: "tl", Actor: "tech-lead"}
	capA = model.Pack{Name: "a"}
	capB = model.Pack{Name: "b"}
)

func activation(t *testing.T, req harness.ActivationRequest) plan.Plan {
	t.Helper()
	p, err := codex.New().RenderActivation(nil, req)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// files maps each planned path, relative to the root, to its content.
func files(t *testing.T, p plan.Plan) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, f := range p.Files {
		rel, err := filepath.Rel(p.Root, f.Path)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.ToSlash(rel)] = string(f.Data)
	}
	return out
}

func wantWords(t *testing.T, err error, words ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	for _, w := range words {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q lacks %q", err, w)
		}
	}
}

func TestCodexActivation_Levels(t *testing.T) {
	for _, level := range []string{"global", "project"} {
		req := request(t, level, []model.Pack{po}, rolePack())
		req.Workflow = model.Workflow{Name: "wf", Data: []byte("{}")}
		p := activation(t, req)
		base := req.Scope.Base
		if p.Root != filepath.Join(base, ".agents") || p.StateDir != filepath.Join(base, ".rig-crew") || p.Owner != "activation:"+level+":codex" {
			t.Errorf("%s: root %s state %s owner %s", level, p.Root, p.StateDir, p.Owner)
		}
		if w := p.Workflow; w == nil || w.Path != filepath.Join(home, ".rig", "workflows", "wf.json") || string(w.Data) != "{}" {
			t.Errorf("%s: workflow %+v", level, w)
		}
		wantAct := &plan.Activation{Harness: "codex", Level: level, Profiles: []string{"pr"}, Packs: []string{"po"}}
		if !reflect.DeepEqual(p.Activation, wantAct) {
			t.Errorf("%s: activation %+v", level, p.Activation)
		}
		want := []string{"skills/discover/SKILL.md", "skills/rig-crew-po/SKILL.md", "skills/rig-crew-po/agents/openai.yaml",
			"skills/discover/.rig-crew-copy", "skills/rig-crew-po/.rig-crew-copy"}
		if level == "project" {
			want = append(want, "skills/discover/.gitignore", "skills/rig-crew-po/.gitignore")
		}
		got := files(t, p)
		var paths []string
		for f, data := range got {
			paths = append(paths, f)
			if strings.HasSuffix(f, ".gitignore") && data != "*\n" {
				t.Errorf("%s holds %q", f, data)
			}
		}
		slices.Sort(paths)
		slices.Sort(want)
		if !slices.Equal(paths, want) {
			t.Errorf("%s: files %v", level, paths)
		}
		dirs := []string{filepath.Join(p.Root, "skills", "discover"), filepath.Join(p.Root, "skills", "rig-crew-po")}
		if !slices.Equal(p.OwnDirs, dirs) {
			t.Errorf("%s: own dirs %v", level, p.OwnDirs)
		}
		if len(p.Merges) != 0 || len(p.Exports) != 0 {
			t.Errorf("%s: merges or exports", level)
		}
	}
	if p := activation(t, request(t, "global", []model.Pack{capA}, capability("a"))); len(p.Files) != 0 || p.Workflow != nil || len(p.Reports) != 0 {
		t.Errorf("no skills: %+v", p)
	}
}

func TestCodexActivation_RefusesTwoRoles(t *testing.T) {
	other := pk{name: "tl", entry: "rig-crew-tl", skills: map[string]map[string]string{"rig-crew-tl": skillMD("x")}}
	for _, level := range []string{"global", "project"} {
		_, err := codex.New().RenderActivation(nil, request(t, level, []model.Pack{po, tl}, rolePack(), other))
		wantWords(t, err, `"po"`, `"tl"`, "role")
	}
	activation(t, request(t, "global", []model.Pack{po, capA, capB}, rolePack(), capability("a", "x"), capability("b", "y")))
}

func TestCodexActivation_SharedSkill(t *testing.T) {
	a, b := capability("a", "shared"), capability("b", "shared")
	got := activation(t, request(t, "global", []model.Pack{capA, capB}, a, b))
	if len(got.Files) != 2 || len(got.OwnDirs) != 1 {
		t.Fatalf("files %v dirs %v", got.Files, got.OwnDirs)
	}
	for _, files := range []map[string]string{skillMD("other"), {"SKILL.md": "shared", "more.md": "m"}} {
		b.skills["shared"] = files
		_, err := codex.New().RenderActivation(nil, request(t, "global", []model.Pack{capA, capB}, a, b))
		wantWords(t, err, `"shared"`, `"a"`, `"b"`)
	}
}

func TestCodexActivation_ReadsTheInstalledPack(t *testing.T) {
	pack := capability("a", "x")
	pack.skills["x"] = map[string]string{"SKILL.md": "installed text", "ref/more.md": "more"}
	req := request(t, "global", []model.Pack{capA}, pack)
	want := map[string]string{"skills/x/SKILL.md": "installed text", "skills/x/ref/more.md": "more",
		"skills/x/.rig-crew-copy": `{"skill":"x","files":["SKILL.md"]}` + "\n"}
	if got := files(t, activation(t, req)); !reflect.DeepEqual(got, want) {
		t.Fatalf("files %v", got)
	}
	fsys := req.HomeFS.(fstest.MapFS)
	for _, gone := range []string{".rig-crew/codex/a/skills/x/ref/more.md", ".rig-crew/codex/a/installed.json"} {
		delete(fsys, gone)
		_, err := codex.New().RenderActivation(nil, req)
		wantWords(t, err, "rig-crew install a --harness codex")
	}
}

func TestCodexActivation_WorkflowMarker(t *testing.T) {
	pack := rolePack()
	pack.skills["discover"] = skillMD("---\nname: discover\n---\n\nSay {{rig-crew-workflow}}.\n")
	req := request(t, "global", []model.Pack{po}, pack)
	req.Workflow = model.Workflow{Name: "wf"}
	got := files(t, activation(t, req))
	want := strings.Replace(storedEntry, "{{rig-crew-workflow}}", "wf", 1)
	if got["skills/rig-crew-po/SKILL.md"] != want {
		t.Errorf("entry %q", got["skills/rig-crew-po/SKILL.md"])
	}
	if got["skills/discover/SKILL.md"] != pack.skills["discover"]["SKILL.md"] {
		t.Errorf("another skill changed: %q", got["skills/discover/SKILL.md"])
	}
}

func messages(p plan.Plan, code string) []string {
	var out []string
	for _, r := range p.Reports {
		if r.Code == code {
			out = append(out, r.Message)
		}
	}
	return out
}

func TestCodexActivation_Reports(t *testing.T) {
	a, b, role := capability("a", "x"), capability("b"), rolePack()
	a.steering, role.steering = true, true
	req := request(t, "global", []model.Pack{capA, capB, po}, a, b, role)
	p := activation(t, req)
	if got := messages(p, "opencode-reads-skills"); len(got) != 1 || !strings.Contains(got[0], ".agents/skills") {
		t.Errorf("opencode: %v", got)
	}
	if got := messages(p, "policy-not-enforced"); got != nil {
		t.Errorf("no lists, but: %v", got)
	}
	if got := messages(p, "steering-only-through-run"); len(got) != 1 || !strings.Contains(got[0], `"a"`) || !strings.Contains(got[0], "run") {
		t.Errorf("steering: %v", got)
	}
	for _, set := range []func(*harness.ActivationRequest){
		func(r *harness.ActivationRequest) { r.Allow = []string{"task show"} },
		func(r *harness.ActivationRequest) { r.Deny = []string{"task finish"} },
		func(r *harness.ActivationRequest) { r.ShellAllow = []string{"gh pr view"} },
	} {
		r := req
		set(&r)
		if got := messages(activation(t, r), "policy-not-enforced"); len(got) != 1 {
			t.Errorf("lists: %v", got)
		}
	}
}

// active is a recorded activation of packs that put skills under base.
func active(level, base string, packs []string, skills ...string) harness.Active {
	a := harness.Active{Level: level, Packs: packs}
	if level == "project" {
		a.Project = base
	}
	for _, s := range skills {
		a.Files = append(a.Files, filepath.Join(base, ".agents", "skills", s, "SKILL.md"))
	}
	return a
}

func TestCodexActivation_ReportsWiderLevels(t *testing.T) {
	up := filepath.FromSlash("/work/repo")
	other := pk{name: "tl", entry: "rig-crew-tl", skills: map[string]map[string]string{"rig-crew-tl": skillMD("x")}}
	req := request(t, "project", []model.Pack{po}, rolePack(), other, capability("a", "x"), capability("b"))
	req.Folders = []harness.Folder{{Path: proj}, {Path: up}}
	req.Above = []harness.Active{
		active("project", up, []string{"po"}, "discover", "extra"),
		active("global", home, []string{"tl"}, "rig-crew-tl", "extra"),
	}
	p := activation(t, req)

	apply := strings.Join(messages(p, "wider-skills-apply"), "\n")
	if !strings.Contains(apply, `global activation`) || !strings.Contains(apply, `"extra", "rig-crew-tl"`) || strings.Contains(apply, "discover") {
		t.Errorf("apply: %q", apply)
	}
	second := messages(p, "second-role")
	if len(second) != 1 || !strings.Contains(second[0], `"po"`) || !strings.Contains(second[0], `"tl"`) {
		t.Errorf("second role: %v", second)
	}
	twice := messages(p, "skill-listed-twice")
	if len(twice) != 2 || !strings.Contains(twice[0], `"discover"`) || !strings.Contains(twice[1], `"extra"`) ||
		!strings.Contains(twice[0], strconv.Quote(up)) {
		t.Errorf("twice: %v", twice)
	}

	// The set's role differs from the only wider one.
	req.Above = []harness.Active{active("global", home, []string{"tl"}, "rig-crew-tl")}
	if got := messages(activation(t, req), "second-role"); len(got) != 1 || !strings.Contains(got[0], `"po"`) || !strings.Contains(got[0], `"tl"`) {
		t.Errorf("global role: %v", got)
	}

	// The same role at two levels is not a second role.
	req.Above = []harness.Active{active("project", up, []string{"po"}, "rig-crew-po")}
	if got := messages(activation(t, req), "second-role"); got != nil {
		t.Errorf("same role: %v", got)
	}

	// A wider pack without an entry skill is not a role.
	req.Above = []harness.Active{active("global", home, []string{"b"})}
	if got := messages(activation(t, req), "second-role"); got != nil {
		t.Errorf("wider capability: %v", got)
	}

	// With no role in the set, two wider levels can still differ.
	req.Packs = []model.Pack{capA}
	req.Above = []harness.Active{
		active("project", up, []string{"po"}, "rig-crew-po"),
		active("global", home, []string{"tl"}, "rig-crew-tl"),
	}
	if got := messages(activation(t, req), "second-role"); len(got) != 1 || !strings.Contains(got[0], `"po"`) || !strings.Contains(got[0], `"tl"`) {
		t.Errorf("two wider roles: %v", got)
	}
}

func TestCodexActivation_StopsAtTheRepositoryRoot(t *testing.T) {
	up, outside := filepath.FromSlash("/work/repo"), filepath.FromSlash("/work")
	req := request(t, "project", []model.Pack{capA}, capability("a", "x"))
	req.Folders = []harness.Folder{{Path: proj}, {Path: up}}
	req.Above = []harness.Active{
		active("project", outside, []string{"b"}, "far"),
		active("project", up, []string{"b"}, "near"),
	}
	got := strings.Join(messages(activation(t, req), "wider-skills-apply"), "\n")
	if !strings.Contains(got, `"near"`) || strings.Contains(got, `"far"`) {
		t.Fatalf("reported %q", got)
	}
}

func TestCodexActivation_RefusesAStaleRole(t *testing.T) {
	// "a" was installed with an actor that the catalog's pack no longer names.
	wasRole := pk{name: "a", entry: "rig-crew-a", skills: map[string]map[string]string{"rig-crew-a": skillMD(storedEntry)}}
	// "po" was installed before the catalog's pack named an actor.
	wasCapability := capability("po", "x")
	for name, req := range map[string]harness.ActivationRequest{
		"installed role":            request(t, "global", []model.Pack{capA}, wasRole),
		"installed role beside one": request(t, "global", []model.Pack{capA, po}, wasRole, rolePack()),
		"catalog role":              request(t, "global", []model.Pack{po}, wasCapability),
	} {
		t.Run(name, func(t *testing.T) {
			stale := req.Packs[0].Name
			_, err := codex.New().RenderActivation(nil, req)
			wantWords(t, err, "out of date", "rig-crew install "+stale+" --harness codex")
		})
	}
}

func TestCodexActivation_RefusesABadInstalledList(t *testing.T) {
	// Each case has a file where the cleaned path leads, so only the check refuses.
	for name, c := range map[string]struct{ list, at, want string }{
		"skill ..":  {`{"skills":[{"name":"..","files":["SKILL.md"]}]}`, "SKILL.md", "not a folder name"},
		"file ../x": {`{"skills":[{"name":"s","files":["../x"]}]}`, "skills/x", "not a path"},
		"not JSON":  {`not JSON`, "SKILL.md", "installed.json"},
	} {
		t.Run(name, func(t *testing.T) {
			req := request(t, "global", []model.Pack{capA})
			req.HomeFS = fstest.MapFS{
				".rig-crew/codex/a/installed.json": {Data: []byte(c.list)},
				".rig-crew/codex/a/" + c.at:        {Data: []byte("x")},
			}
			_, err := codex.New().RenderActivation(nil, req)
			wantWords(t, err, c.want)
		})
	}
}
