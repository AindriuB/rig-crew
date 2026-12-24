package crew

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/claude"
	"github.com/AindriuB/rig-crew/internal/harness/codex"
	"github.com/AindriuB/rig-crew/internal/model"
	"github.com/AindriuB/rig-crew/internal/plan"
)

var update = flag.Bool("update", false, "rewrite golden files")

const (
	goldenHome = "/home/u"
	goldenBase = "/work/proj"
)

func dump(p plan.Plan) string {
	var b strings.Builder
	n := filepath.ToSlash
	fmt.Fprintf(&b, "harness: %s\nrole: %s\nscope: %s\nroot: %s\n", p.Harness, p.Role, p.Scope.Name(), n(p.Root))
	for _, f := range p.Files {
		data := string(f.Data)
		if filepath.Ext(f.Path) == ".json" {
			data = slashJSON(data)
		}
		fmt.Fprintf(&b, "\n== file %s\n%s", n(f.Path), data)
	}
	for _, m := range p.Merges {
		fmt.Fprintf(&b, "\n== merge %s\n", n(m.Path))
		for _, e := range m.Append {
			fmt.Fprintf(&b, "append %s %s\n", strings.Join(e.Key, "."), e.Value)
		}
		for _, e := range m.Set {
			value := n(e.Value)
			switch {
			case e.Raw != nil:
				value = slashJSON(string(e.Raw))
			case value == "":
				value = `""`
			}
			fmt.Fprintf(&b, "set %s %s\n", strings.Join(e.Key, "."), value)
		}
	}
	if w := p.Workflow; w != nil {
		fmt.Fprintf(&b, "\n== workflow %s %s\n", w.Name, n(w.Path))
	}
	for _, e := range p.Exports {
		value := e.Value
		if e.Name == "RIG_WORKFLOW" {
			value = n(value)
		}
		fmt.Fprintf(&b, "\n== export %s=%s\n", e.Name, value)
	}
	for _, r := range p.Reports {
		fmt.Fprintf(&b, "\n== report %s: %s\n", r.Code, r.Message)
	}
	return b.String()
}

// slashJSON turns the escaped Windows separators in JSON text into slashes.
func slashJSON(s string) string {
	if filepath.Separator == '\\' {
		return strings.ReplaceAll(s, `\\`, "/")
	}
	return s
}

func checkGolden(t *testing.T, got string, elem ...string) {
	t.Helper()
	path := filepath.Join(append([]string{"testdata", "golden"}, elem...)...)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs; run go test . -update and review the diff", path)
	}
}

func goldenScope(global bool) plan.Scope {
	if global {
		return plan.Scope{Global: true, Base: goldenHome, Home: goldenHome}
	}
	return plan.Scope{Base: goldenBase, Home: goldenHome}
}

func TestGolden_ClaudePackInstalls(t *testing.T) {
	c, err := catalog.Load(Content(), nil)
	if err != nil {
		t.Fatal(err)
	}
	h := claude.New()
	for _, pack := range c.Packs() {
		for _, global := range []bool{false, true} {
			s := goldenScope(global)
			p, err := h.RenderPack(c, harness.PackRequest{Pack: pack, Scope: s})
			if err != nil {
				t.Fatalf("%s %s: %v", pack.Name, s.Name(), err)
			}
			reg, ok := h.Registration(pack.Name, s)
			if !ok {
				t.Fatalf("%s %s: no registration", pack.Name, s.Name())
			}
			checkGolden(t, dump(p)+"\n== registration "+reg.Owner+"\n"+dump(reg), "claude", pack.Name, "install-"+s.Name()+".txt")
		}
	}
}

// profileRequest composes a shipped profile: its packs and what they require,
// all installed globally.
func profileRequest(t *testing.T, c *catalog.Catalog, pr model.Profile) harness.ActivationRequest {
	t.Helper()
	req := harness.ActivationRequest{Profiles: []string{pr.Name}, SessionName: "golden"}
	queue := slices.Clone(pr.Packs)
	seen := map[string]bool{}
	var actors []string
	for i := 0; i < len(queue); i++ {
		if seen[queue[i]] {
			continue
		}
		seen[queue[i]] = true
		p, err := c.Pack(queue[i])
		if err != nil {
			t.Fatal(err)
		}
		queue = append(queue, p.Requires...)
		req.Packs = append(req.Packs, harness.ActivePack{Pack: p, Scope: goldenScope(true)})
		req.Allow = append(req.Allow, p.Rig.Allow...)
		req.Deny = append(req.Deny, p.Rig.Deny...)
		req.ShellAllow = append(req.ShellAllow, p.Shell.Allow...)
		if p.IsRole() {
			actors = append(actors, p.Actor)
		}
	}
	for _, l := range []*[]string{&req.Allow, &req.Deny, &req.ShellAllow} {
		slices.Sort(*l)
		*l = slices.Compact(*l)
	}
	if len(actors) == 1 {
		req.Actor = actors[0]
	}
	if pr.Workflow != "" {
		wf, err := c.Workflow(pr.Workflow)
		if err != nil {
			t.Fatal(err)
		}
		req.Workflow = wf
	}
	return req
}

func TestGolden_ClaudeProfileActivations(t *testing.T) {
	c, err := catalog.Load(Content(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, pr := range c.Profiles() {
		for _, level := range []string{"global", "project", "session"} {
			req := profileRequest(t, c, pr)
			req.Level, req.Scope = level, goldenScope(level == "global")
			p, err := claude.New().RenderActivation(c, req)
			if err != nil {
				t.Fatalf("%s %s: %v", pr.Name, level, err)
			}
			checkGolden(t, dump(p), "claude", "profile-"+pr.Name, level+".txt")
		}
	}
}

func TestGolden_EveryRoleEveryHarness(t *testing.T) {
	c, err := catalog.Load(Content(), nil)
	if err != nil {
		t.Fatal(err)
	}
	reg := harness.NewRegistry(claude.New(), codex.New())
	for _, hn := range reg.Names() {
		h, err := reg.Lookup(hn)
		if err != nil {
			t.Fatal(err)
		}
		for _, role := range c.RolePacks() {
			if hn == "codex" && len(role.Agents) > 0 {
				continue
			}
			for _, wn := range role.Workflows {
				// Claude solo roles are covered by the pack and profile goldens.
				if hn == "claude" && wn == "solo" {
					continue
				}
				wf, err := c.Workflow(wn)
				if err != nil {
					t.Fatal(err)
				}
				for _, global := range []bool{false, true} {
					s := plan.Scope{Global: global, Base: goldenBase, Home: goldenHome}
					if global {
						s.Base = goldenHome
					}
					p, err := h.Render(c, harness.Request{Pack: role, Workflow: wf, Scope: s})
					if err != nil {
						t.Fatalf("%s %s %s %s: %v", hn, role.Name, wn, s.Name(), err)
					}
					checkGolden(t, dump(p), hn, role.Name, wn+"-"+s.Name()+".txt")
				}
			}
		}
	}
}
