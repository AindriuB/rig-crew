// Package codex renders Crew's skills-only profiles for Codex.
package codex

import (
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

// SessionDir is the folder the user's arguments choose, or cwd.
func (*Harness) SessionDir(args []string, cwd string) (string, error) {
	if err := checkConfigValue(args); err != nil {
		return "", err
	}
	dir, _, _, _, err := readArgs(args, cwd)
	return dir, err
}

// checkConfigValue refuses -c with the folder option as its value: what
// follows would be read as the folder, and an error would repeat it.
func checkConfigValue(args []string) error {
	for i := 1; i < len(args) && args[i-1] != "--"; i++ {
		a := args[i]
		if args[i-1] != "-c" && args[i-1] != "--config" {
			continue
		}
		if _, ok := attached(a, "-C", "--cd"); ok || a == "-C" || a == "--cd" {
			return fmt.Errorf("codex: %s needs a key=value before -C or --cd", args[i-1])
		}
	}
	return nil
}

// Registration reports that Codex registers nothing.
func (*Harness) Registration(string, string) (plan.Plan, bool) { return plan.Plan{}, false }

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
			p.Files = append(p.Files, plan.File{Path: filepath.Join(root, "skills", name, filepath.FromSlash(f.Path)), Data: f.Data, Executable: f.Executable})
		}
	}
	wfPath := filepath.Join(req.Scope.Home, ".rig", "workflows", req.Workflow.Name+".json")
	name := "rig-crew-" + role.Name
	entry := entrySkill(role, req.Workflow.Name)
	p.Files = append(p.Files, plan.File{Path: filepath.Join(root, "skills", name, "SKILL.md"), Data: entry})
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
