package crew

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/codex"
	"github.com/AindriuB/rig-crew/internal/model"
)

// Packs with agents are refused, so they have no golden.
func TestGolden_CodexPackInstalls(t *testing.T) {
	c, err := catalog.Load(Content(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, pack := range c.Packs() {
		if len(pack.Agents) > 0 {
			continue
		}
		p, err := codex.New().RenderPack(c, harness.PackRequest{Pack: pack, Home: goldenHome})
		if err != nil {
			t.Fatalf("%s: %v", pack.Name, err)
		}
		checkGolden(t, dump(p), "codex", pack.Name, "install-global.txt")
	}
}

// A profile with two role packs is refused, and one with a pack that has agents
// is not supported, so neither has a golden.
func TestGolden_CodexProfileActivations(t *testing.T) {
	c, err := catalog.Load(Content(), nil)
	if err != nil {
		t.Fatal(err)
	}
	h := codex.New()
	for _, pr := range c.Profiles() {
		req := profileRequest(t, c, pr)
		var roles []string
		for _, p := range req.Packs {
			if p.IsRole() {
				roles = append(roles, `"`+p.Name+`"`)
			}
		}
		if len(roles) > 1 {
			req.Level, req.Scope, req.HomeFS = "project", goldenScope(false), fstest.MapFS{}
			_, err := h.RenderActivation(c, req)
			if err == nil || !strings.Contains(err.Error(), "only one role") || !strings.Contains(err.Error(), strings.Join(roles, " and ")) {
				t.Fatalf("%s: two role packs not refused: %v", pr.Name, err)
			}
			continue
		}
		if slices.ContainsFunc(req.Packs, func(p model.Pack) bool { return len(p.Agents) > 0 }) {
			continue
		}
		home := fstest.MapFS{}
		for _, pack := range req.Packs {
			p, err := h.RenderPack(c, harness.PackRequest{Pack: pack, Home: goldenHome})
			if err != nil {
				t.Fatalf("%s: %v", pack.Name, err)
			}
			for _, f := range p.Files {
				home[strings.TrimPrefix(filepath.ToSlash(f.Path), goldenHome+"/")] = &fstest.MapFile{Data: f.Data}
			}
		}
		for _, level := range []string{"global", "project"} {
			req.Level, req.Scope, req.HomeFS = level, goldenScope(level == "global"), home
			p, err := h.RenderActivation(c, req)
			if err != nil {
				t.Fatalf("%s %s: %v", pr.Name, level, err)
			}
			checkGolden(t, dump(p), "codex", "profile-"+pr.Name, level+".txt")
		}
	}
}

// The two shipped planning roles, each as a session with nothing else active.
func TestGolden_CodexSessions(t *testing.T) {
	c, err := catalog.Load(Content(), nil)
	if err != nil {
		t.Fatal(err)
	}
	h := codex.New()
	for _, name := range []string{"product-owner", "tech-lead"} {
		i := slices.IndexFunc(c.Profiles(), func(p model.Profile) bool { return p.Name == name })
		if i < 0 {
			t.Fatalf("no profile %s", name)
		}
		req := profileRequest(t, c, c.Profiles()[i])
		home := fstest.MapFS{}
		var copied []string
		for _, pack := range req.Packs {
			p, err := h.RenderPack(c, harness.PackRequest{Pack: pack, Home: goldenHome})
			if err != nil {
				t.Fatalf("%s: %v", pack.Name, err)
			}
			for _, f := range p.Files {
				rel := strings.TrimPrefix(filepath.ToSlash(f.Path), goldenHome+"/")
				home[rel] = &fstest.MapFile{Data: f.Data}
				if _, skill, ok := strings.Cut(rel, "/skills/"); ok {
					copied = append(copied, goldenHome+"/.agents/skills/"+skill)
				}
			}
		}
		// The role is active globally, so its entry skill is switched off.
		req.Above = []harness.Active{{Level: "global", Packs: []string{name}, Files: copied}}
		req.Level, req.Scope, req.HomeFS = "session", goldenScope(false), home
		req.Folders, req.ReplaceInstructions = []harness.Folder{{Path: goldenBase}}, true
		p, err := h.RenderActivation(c, req)
		if err != nil {
			t.Fatal(err)
		}
		args, err := h.SessionArgs(p, req)
		if err != nil {
			t.Fatal(err)
		}
		got := dump(p)
		for _, a := range args {
			got += "\n== arg " + strings.ReplaceAll(a, `\\`, "/")
		}
		checkGolden(t, got+"\n", "codex", "profile-"+name, "session.txt")
	}
}
