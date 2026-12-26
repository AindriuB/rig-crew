package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/frontmatter"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/model"
	"github.com/AindriuB/rig-crew/internal/plan"
)

const (
	stateDir = ".rig-crew"
	// workflowMarker stands for the workflow's name in the stored entry skill,
	// which is not known until the pack is used.
	workflowMarker = "{{rig-crew-workflow}}"
	installedFile  = "installed.json"
	steeringFile   = "steering.md"
	skillFile      = "SKILL.md"
	openaiFile     = "agents/openai.yaml"
	// noImplicit keeps Codex from starting a role by itself.
	noImplicit = "policy:\n  allow_implicit_invocation: false\n"
)

// installedPack is installed.json: the only list of what a stored pack holds.
type installedPack struct {
	Skills   []installedSkill `json:"skills"`
	Entry    string           `json:"entry,omitempty"`
	Steering bool             `json:"steering"`
}

type installedSkill struct {
	Name  string   `json:"name"`
	Files []string `json:"files"` // slash paths in the skill folder
}

// entrySkill is a role's entry skill for the named workflow.
func entrySkill(role model.Pack, workflow string) []byte {
	return []byte(fmt.Sprintf("---\nname: %s\ndescription: %q\n---\n\n"+
		"Use this role only for planning. Before Rig commands in each shell invocation, set "+
		"RIG_ACTOR=%q and RIG_WORKFLOW=\"$HOME/.rig/workflows/%s.json\". "+
		"Use the same environment for delegated skill steps; do not assume an earlier shell export persists.\n\n%s",
		"rig-crew-"+role.Name, role.Description, role.Actor, workflow, role.AlwaysSteering()))
}

// RenderPack stores one pack under ~/.rig-crew/codex, where Codex does not look.
func (h *Harness) RenderPack(c *catalog.Catalog, req harness.PackRequest) (plan.Plan, error) {
	pack := req.Pack
	if len(pack.Agents) > 0 {
		return plan.Plan{}, fmt.Errorf("codex: pack %q has agents, and Codex packs with agents are not supported yet: %w", pack.Name, errors.ErrUnsupported)
	}
	root := filepath.Join(req.Home, stateDir, "codex")
	p := plan.Plan{
		Harness: h.Name(), Role: pack.Name, Owner: "pack:" + pack.Name + ":codex",
		StateDir: filepath.Join(req.Home, stateDir),
		Scope:    plan.Scope{Global: true, Base: req.Home, Home: req.Home}, Root: root,
	}
	add := func(rel string, data []byte) {
		p.Files = append(p.Files, plan.File{Path: filepath.Join(root, pack.Name, filepath.FromSlash(rel)), Data: data})
	}

	skills := map[string][]model.File{}
	sources := map[string]string{}
	// generate adds a skill made from the pack, which must not replace another.
	generate := func(name, source string, files []model.File) error {
		if prev, ok := sources[name]; ok {
			return fmt.Errorf("codex: pack %q: two skills would be stored as %q: %s and %s", pack.Name, name, prev, source)
		}
		skills[name], sources[name] = files, source
		return nil
	}
	for _, name := range append(slices.Clone(pack.Skills), c.LocalSkills(pack.Name)...) {
		sk, err := c.Skill(name)
		if err != nil {
			return plan.Plan{}, err
		}
		skills[name], sources[name] = sk.Files, fmt.Sprintf("pool skill %q", name)
		if sk.Pack != "" {
			sources[name] = fmt.Sprintf("local skill %q of pack %q", name, sk.Pack)
		}
	}
	for _, st := range pack.Steering {
		if st.Load != "always" {
			name := "rig-crew-" + pack.Name + "-" + strings.TrimSuffix(st.File, path.Ext(st.File))
			files := []model.File{{Path: skillFile, Data: steeringSkill(name, st)}}
			if err := generate(name, fmt.Sprintf("steering file %q", st.File), files); err != nil {
				return plan.Plan{}, err
			}
		}
	}
	in := installedPack{Skills: []installedSkill{}}
	if pack.IsRole() {
		in.Entry = "rig-crew-" + pack.Name
		if err := generate(in.Entry, "the role's entry skill", []model.File{
			{Path: skillFile, Data: entrySkill(pack, workflowMarker)},
			{Path: openaiFile, Data: []byte(noImplicit)},
		}); err != nil {
			return plan.Plan{}, err
		}
	}

	if len(pack.Rig.Allow)+len(pack.Rig.Deny)+len(pack.Shell.Allow) > 0 {
		p.Reports = append(p.Reports, plan.Report{
			Code:    "policy-not-enforced",
			Message: fmt.Sprintf("pack %q: Codex does not enforce its allow and deny lists", pack.Name),
		})
	}
	names := make([]string, 0, len(skills))
	for name := range skills {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		s := installedSkill{Name: name}
		for _, f := range skills[name] {
			s.Files = append(s.Files, f.Path)
			add("skills/"+name+"/"+f.Path, f.Data)
			p.Files[len(p.Files)-1].Executable = f.Executable
		}
		in.Skills = append(in.Skills, s)
		// The pack name is left out, so a skill two packs share is reported once.
		if agents := unlistedAgents(c, skills[name]); len(agents) > 0 {
			p.Reports = append(p.Reports, plan.Report{
				Code:    "skill-names-unlisted-agent",
				Message: fmt.Sprintf("skill %q names agents the pack does not list (%s); the skill works without them", name, strings.Join(agents, ", ")),
			})
		}
	}

	if always := pack.AlwaysSteering(); always != "" {
		in.Steering = true
		add(steeringFile, []byte(always))
	}
	data, err := json.MarshalIndent(in, "", "  ")
	if err != nil {
		return plan.Plan{}, err
	}
	add(installedFile, append(data, '\n'))
	sort.Slice(p.Files, func(i, j int) bool { return filepath.ToSlash(p.Files[i].Path) < filepath.ToSlash(p.Files[j].Path) })
	return p, nil
}

func steeringSkill(name string, st model.Steering) []byte {
	desc := st.Description
	if st.Load == "paths" {
		desc += " Applies to files matching: " + strings.Join(st.Paths, ", ")
	}
	return frontmatter.Format([]frontmatter.Field{
		{Key: "name", Value: name},
		{Key: "description", Value: desc, Quoted: true},
	}, st.Body)
}

// Skill text calls an agent "the `name` agent", which may wrap over a line.
var agentRef = regexp.MustCompile("`([a-z0-9-]+)`\\s+agent")

// unlistedAgents lists the catalog's agents that the files name. A pack that
// reaches here lists none itself.
func unlistedAgents(c *catalog.Catalog, files []model.File) []string {
	var out []string
	for _, f := range files {
		for _, m := range agentRef.FindAllSubmatch(f.Data, -1) {
			name := string(m[1])
			if _, err := c.Prompt(name); err != nil {
				continue
			}
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
