// Package codex renders Crew's skills-only profiles for Codex.
package codex

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/plan"
)

type Harness struct{}

func New() *Harness                       { return &Harness{} }
func (*Harness) Name() string             { return "codex" }
func (*Harness) Root(s plan.Scope) string { return filepath.Join(s.Base, ".agents") }

// Traits: denies are not enforced, and activations copy packs into the folders
// an old role install uses.
func (*Harness) Traits() harness.Traits {
	return harness.Traits{CopiesPacks: true, RoleInstallClashes: true}
}

// ActivationOwner names the harness, to stay apart from Claude's record.
func (*Harness) ActivationOwner(level string) string { return "activation:" + level + ":codex" }

// SessionDir is cwd: the arguments are not read yet.
func (*Harness) SessionDir(_ []string, cwd string) (string, error) { return cwd, nil }

// RenderPack is not supported: packs are not rendered for Codex yet.
func (*Harness) RenderPack(*catalog.Catalog, harness.PackRequest) (plan.Plan, error) {
	return plan.Plan{}, fmt.Errorf("codex: installing a pack is not supported: %w", errors.ErrUnsupported)
}

// Registration reports that Codex registers nothing.
func (*Harness) Registration(string, string) (plan.Plan, bool) { return plan.Plan{}, false }

// RenderActivation is not supported.
func (*Harness) RenderActivation(*catalog.Catalog, harness.ActivationRequest) (plan.Plan, error) {
	return plan.Plan{}, fmt.Errorf("codex: activating packs is not supported: %w", errors.ErrUnsupported)
}

// SessionArgs passes the user's arguments on.
func (*Harness) SessionArgs(_ plan.Plan, req harness.ActivationRequest) ([]string, error) {
	return req.Args, nil
}

func (h *Harness) Render(c *catalog.Catalog, req harness.Request) (plan.Plan, error) {
	root := h.Root(req.Scope)
	role := req.Pack
	p := plan.Plan{Harness: h.Name(), Role: role.Name, Scope: req.Scope, Root: root}
	if len(role.Agents) > 0 {
		return p, fmt.Errorf("codex: role %q needs agents; this adapter only supports skills-only roles", role.Name)
	}
	for _, name := range role.Skills {
		skill, err := c.Skill(name)
		if err != nil {
			return p, err
		}
		for _, f := range skill.Files {
			p.Files = append(p.Files, plan.File{Path: filepath.Join(root, "skills", name, filepath.FromSlash(f.Path)), Data: f.Data})
		}
	}
	wfPath := filepath.Join(req.Scope.Home, ".rig", "workflows", req.Workflow.Name+".json")
	name := "rig-crew-" + role.Name
	entry := fmt.Sprintf("---\nname: %s\ndescription: %q\n---\n\n"+
		"Use this role only for planning. Before Rig commands in each shell invocation, set "+
		"RIG_ACTOR=%q and RIG_WORKFLOW=\"$HOME/.rig/workflows/%s.json\". "+
		"Use the same environment for delegated skill steps; do not assume an earlier shell export persists.\n\n%s",
		name, role.Description, role.Actor, req.Workflow.Name, role.AlwaysSteering())
	p.Files = append(p.Files, plan.File{Path: filepath.Join(root, "skills", name, "SKILL.md"), Data: []byte(entry)})
	sort.Slice(p.Files, func(i, j int) bool { return p.Files[i].Path < p.Files[j].Path })
	p.Workflow = &plan.WorkflowFile{Name: req.Workflow.Name, Path: wfPath, Data: req.Workflow.Data}
	p.Exports = []plan.EnvVar{{Name: "RIG_WORKFLOW", Value: wfPath}, {Name: "RIG_ACTOR", Value: role.Actor}}
	p.Reports = []plan.Report{{Code: "policy-not-enforced", Message: "Codex role instructions do not enforce Crew command permissions; Rig still checks workflow transitions."}}
	for _, st := range role.Steering {
		if st.Load != "always" {
			p.Reports = append(p.Reports, plan.Report{Code: "steering-not-rendered", Message: fmt.Sprintf("pack %q: Codex skipped %q (load %s)", role.Name, st.File, st.Load)})
		}
	}
	return p, nil
}
