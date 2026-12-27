package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	crew "github.com/AindriuB/rig-crew"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/claude"
	"github.com/AindriuB/rig-crew/internal/harness/codex"
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/plan"
)

// oldInstall installs a role as the older install --role did; no dir is --global.
func (e *env) oldInstall(t *testing.T, role, harnessName, workflow, dir string) {
	t.Helper()
	d := deps{Content: crew.Content(), Registry: harness.NewRegistry(claude.New(), codex.New())}
	c, err := loadCatalog(d, e.home, "")
	if err != nil {
		t.Fatal(err)
	}
	h, err := d.Registry.Lookup(harnessName)
	if err != nil {
		t.Fatal(err)
	}
	pack, err := c.RolePack(role)
	if err != nil {
		t.Fatal(err)
	}
	wf, err := c.Workflow(workflow)
	if err != nil {
		t.Fatal(err)
	}
	scope := plan.Scope{Global: true, Base: e.home, Home: e.home}
	if dir != "" {
		base, err := filepath.Abs(dir)
		if err != nil {
			t.Fatal(err)
		}
		scope = plan.Scope{Base: base, Home: e.home}
	}
	p, err := h.Render(c, harness.Request{Pack: pack, Workflow: wf, Scope: scope, ScopeFS: os.DirFS(scope.Base)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := install.Apply(context.Background(), p, install.Options{}); err != nil {
		t.Fatal(err)
	}
}
