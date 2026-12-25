package activate

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/model"
)

type obj = map[string]any

// role returns a role pack.json; extra keys replace the defaults.
func role(name string, extra obj) obj {
	p := obj{
		"name": name, "description": "d", "actor": name + "-actor", "minRig": "0.5.0",
		"agents": []string{}, "skills": []string{}, "workflows": []string{"team"},
		"rig": rig(nil, nil), "shell": obj{"allow": []string{}},
	}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func capability(name string, extra obj) obj {
	p := obj{"name": name, "description": "d"}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func rig(allow, deny []string) obj {
	return obj{"allow": append([]string{}, allow...), "deny": append([]string{}, deny...)}
}

func profile(name, workflow string, packs ...string) obj {
	p := obj{"name": name, "packs": packs}
	if workflow != "" {
		p["workflow"] = workflow
	}
	return p
}

// load builds an in-memory catalog with workflows team, solo and pair. Steering
// files a pack lists are created with the body "<pack>/<file>".
func load(t *testing.T, packs []obj, profiles ...obj) *catalog.Catalog {
	t.Helper()
	f := fstest.MapFS{}
	put := func(path string, v any) {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		f[path] = &fstest.MapFile{Data: data}
	}
	for _, w := range []string{"team", "solo", "pair"} {
		put("workflows/"+w+".json", obj{"name": w})
	}
	for _, p := range packs {
		dir := "packs/" + p["name"].(string)
		put(dir+"/pack.json", p)
		if st, ok := p["steering"].([]obj); ok {
			for _, s := range st {
				file := s["file"].(string)
				f[dir+"/"+file] = &fstest.MapFile{Data: []byte(p["name"].(string) + "/" + file)}
			}
		}
	}
	for _, p := range profiles {
		put("profiles/"+p["name"].(string)+".json", p)
	}
	c, err := catalog.Load(f, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func composed(t *testing.T, c *catalog.Catalog, names ...string) Set {
	t.Helper()
	s, err := Compose(c, names)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func packNames(s Set) []string {
	out := []string{}
	for _, p := range s.Packs {
		out = append(out, p.Name)
	}
	return out
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", what, got, want)
	}
}

func unionCatalog(t *testing.T) *catalog.Catalog {
	return load(t, []obj{
		role("dev", obj{
			"requires": []string{"go"}, "minRig": "0.9.0",
			"rig":   rig([]string{"task list", "pr open"}, []string{"release"}),
			"shell": obj{"allow": []string{"go test", "ls"}},
			"steering": []obj{
				{"file": "rules.md", "load": "always"},
				{"file": "go-code.md", "load": "paths", "paths": []string{"*.go"}, "description": "d"},
			},
		}),
		capability("go", obj{
			"requires": []string{"base"}, "minRig": "0.10.0",
			"rig":      rig([]string{"task list"}, []string{"release", "merge"}),
			"shell":    obj{"allow": []string{"ls"}},
			"steering": []obj{{"file": "howto.md", "load": "on-demand", "description": "d"}},
		}),
		capability("base", obj{"steering": []obj{{"file": "base.md", "load": "always"}}}),
	},
		profile("a", "", "dev"),
		profile("b", "", "go", "dev"),
	)
}

func TestCompose_UnionsPacksPermissionsAndSteering(t *testing.T) {
	s := composed(t, unionCatalog(t), "a", "b")
	equal(t, "Profiles", s.Profiles, []string{"a", "b"})
	equal(t, "Packs", packNames(s), []string{"base", "dev", "go"})
	equal(t, "Workflow", s.Workflow, "team")
	equal(t, "Actor", s.Actor, "dev-actor")
	equal(t, "Allow", s.Allow, []string{"pr open", "task list"})
	equal(t, "Deny", s.Deny, []string{"merge", "release"})
	equal(t, "ShellAllow", s.ShellAllow, []string{"go test", "ls"})
	equal(t, "MinRig", s.MinRig, "0.10.0")
	brief := func(l []SteeringFile) []string {
		out := []string{}
		for _, f := range l {
			if f.Bytes != len(f.Body) {
				t.Errorf("%s/%s: Bytes %d, body %d", f.Pack, f.File, f.Bytes, len(f.Body))
			}
			out = append(out, f.Body)
		}
		return out
	}
	equal(t, "Always", brief(s.Always), []string{"base/base.md", "dev/rules.md"})
	equal(t, "Paths", brief(s.Paths), []string{"dev/go-code.md"})
	equal(t, "OnDemand", brief(s.OnDemand), []string{"go/howto.md"})
	equal(t, "Always pack", s.Always[0].Pack, "base")
	equal(t, "AlwaysBytes", s.AlwaysBytes, len("base/base.md")+len("dev/rules.md"))
}

func TestCompose_ProfileOrderDoesNotMatter(t *testing.T) {
	c := unionCatalog(t)
	equal(t, "b,a", composed(t, c, "b", "a"), composed(t, c, "a", "b"))
}

func refused[E error](t *testing.T, c *catalog.Catalog, names ...string) E {
	t.Helper()
	var want E
	if _, err := Compose(c, names); !errors.As(err, &want) {
		t.Fatalf("Compose(%v) error = %v, want %T", names, err, want)
	}
	return want
}

func TestCompose_DenyOverlappingAnotherPacksAllowIsRefused(t *testing.T) {
	for _, tc := range []struct{ deny, allow string }{
		{"pr open", "pr open"}, {"pr", "pr open"}, {"pr open", "pr"},
	} {
		// The denying pack sorts after the allowing one in one case and before in the other.
		for _, names := range [][2]string{{"aa", "zz"}, {"zz", "aa"}} {
			c := load(t, []obj{
				capability(names[0], obj{"rig": rig(nil, []string{tc.deny})}),
				capability(names[1], obj{"rig": rig([]string{tc.allow}, nil)}),
			}, profile("p", "", names[0], names[1]))
			e := refused[*OverlapError](t, c, "p")
			equal(t, "error", *e, OverlapError{DenyPack: names[0], Deny: tc.deny, AllowPack: names[1], Allow: tc.allow})
		}
	}
}

func TestCompose_DenyWithoutWholeWordOverlapIsAccepted(t *testing.T) {
	c := load(t, []obj{
		// A pack may narrow its own allow with a deny.
		capability("aa", obj{"rig": rig([]string{"pr"}, []string{"pr", "task"})}),
		capability("zz", obj{"rig": rig([]string{"tasks"}, nil)}),
	}, profile("p", "", "aa", "zz"))
	composed(t, c, "p")
}

func TestCompose_ProfilesNamingDifferentWorkflowsAreRefused(t *testing.T) {
	c := load(t, []obj{capability("ui", nil)}, profile("a", "team", "ui"), profile("b", "solo", "ui"))
	e := refused[*WorkflowError](t, c, "a", "b")
	equal(t, "Workflows", e.Workflows, []string{"solo", "team"})
}

func TestCompose_NamedWorkflowMustBeListedByEveryRolePack(t *testing.T) {
	c := load(t, []obj{
		role("dev", obj{"workflows": []string{"team", "solo"}}),
		role("qa", nil),
	}, profile("a", "solo", "dev", "qa"), profile("b", "solo", "dev"), profile("c", "", "qa"))
	e := refused[*WorkflowError](t, c, "a")
	equal(t, "Packs", e.Packs, []string{"qa"})
	equal(t, "Lists", e.Lists, [][]string{{"team"}})
	equal(t, "Workflows", e.Workflows, []string{"solo"})
	refused[*WorkflowError](t, c, "b", "c")
	equal(t, "Workflow", composed(t, c, "b").Workflow, "solo")
}

func TestCompose_UnnamedWorkflowNeedsExactlyOneShared(t *testing.T) {
	c := load(t, []obj{
		role("dev", obj{"workflows": []string{"team", "solo"}}),
		role("qa", obj{"workflows": []string{"pair", "solo"}}),
		role("po", obj{"workflows": []string{"pair"}}),
		role("sm", obj{"workflows": []string{"solo", "team"}}),
	}, profile("one", "", "dev", "qa"), profile("none", "", "dev", "po"), profile("two", "", "dev", "sm"))
	equal(t, "Workflow", composed(t, c, "one").Workflow, "solo")
	e := refused[*WorkflowError](t, c, "none")
	equal(t, "Packs", e.Packs, []string{"dev", "po"})
	equal(t, "Lists", e.Lists, [][]string{{"team", "solo"}, {"pair"}})
	refused[*WorkflowError](t, c, "two")
}

func TestCompose_NoRolePackHasNoWorkflowOrActor(t *testing.T) {
	c := load(t, []obj{capability("ui", nil)}, profile("named", "team", "ui"), profile("unnamed", "", "ui"))
	for name, want := range map[string]string{"named": "team", "unnamed": ""} {
		s := composed(t, c, name)
		equal(t, "Workflow", s.Workflow, want)
		equal(t, "Actor", s.Actor, "")
	}
}

func TestCompose_SeveralRolePacksLeaveActorEmpty(t *testing.T) {
	c := load(t, []obj{role("dev", nil), role("qa", nil)}, profile("p", "", "dev", "qa"))
	equal(t, "Actor", composed(t, c, "p").Actor, "")
}

type fakeLookup map[string]model.Profile

func (f fakeLookup) Profile(name string) (model.Profile, error) { return f[name], nil }
func (f fakeLookup) Pack(name string) (model.Pack, error) {
	return model.Pack{}, fmt.Errorf("pack %q: %w", name, catalog.ErrNotFound)
}

func TestCompose_UnknownNamesWrapErrNotFound(t *testing.T) {
	c := load(t, []obj{capability("ui", nil)})
	if _, err := Compose(c, []string{"nope"}); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("unknown profile: %v", err)
	}
	// catalog.Load rejects such a profile, so only a fake can hold one.
	_, err := compose(fakeLookup{"p": {Name: "p", Packs: []string{"gone"}}}, []string{"p"})
	if !errors.Is(err, catalog.ErrNotFound) || !strings.Contains(err.Error(), `profile "p"`) {
		t.Errorf("profile naming a missing pack: %v", err)
	}
}

func TestCompose_DenyOverlappingRigShellAllow(t *testing.T) {
	packs := func(deny, shell string) *catalog.Catalog {
		return load(t, []obj{
			capability("aa", obj{"rig": rig(nil, []string{deny})}),
			capability("zz", obj{"shell": obj{"allow": []string{shell}}}),
		}, profile("p", "", "aa", "zz"))
	}
	for _, tc := range []struct{ deny, shell string }{
		{"pr open", "rig pr open"}, {"pr open", "rig pr"}, {"pr open", "rig"}, {"pr", "rig pr open"},
	} {
		e := refused[*OverlapError](t, packs(tc.deny, tc.shell), "p")
		equal(t, "error", *e, OverlapError{DenyPack: "aa", Deny: tc.deny, AllowPack: "zz", Allow: tc.shell})
	}
	composed(t, packs("pr open", "right pr open"), "p")
	composed(t, packs("pr open", "rig task list"), "p")
	composed(t, packs("pr", "rig prx"), "p")
}

func TestOverlaps_EveryPairOfDistinctPacks(t *testing.T) {
	deny := []model.Pack{
		{Name: "strict", Rig: model.RigPolicy{Deny: []string{"task move"}, Allow: []string{"task move x"}}},
	}
	allow := []model.Pack{
		deny[0], // a pack never overlaps itself
		{Name: "a", Rig: model.RigPolicy{Allow: []string{"task", "task moved"}}},
		{Name: "b", Shell: model.ShellPolicy{Allow: []string{"make", "rig task move y"}}},
	}
	equal(t, "overlaps", Overlaps(deny, allow), []OverlapError{
		{DenyPack: "strict", Deny: "task move", AllowPack: "a", Allow: "task"},
		{DenyPack: "strict", Deny: "task move", AllowPack: "b", Allow: "rig task move y"},
	})
}
