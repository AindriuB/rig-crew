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

// Profiles with a pack that has agents are not supported, so have no golden.
func TestGolden_CodexProfileActivations(t *testing.T) {
	c, err := catalog.Load(Content(), nil)
	if err != nil {
		t.Fatal(err)
	}
	h := codex.New()
	for _, pr := range c.Profiles() {
		req := profileRequest(t, c, pr)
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
