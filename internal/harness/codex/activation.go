package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/plan"
)

const (
	levelGlobal  = "global"
	levelProject = "project"
	levelSession = "session"

	projectIgnore = "*\n" // the .gitignore of a project's copy
)

// RenderActivation copies the installed packs' skills to where Codex looks. A
// session copies nothing: its record has no files.
func (h *Harness) RenderActivation(_ *catalog.Catalog, req harness.ActivationRequest) (plan.Plan, error) {
	if req.Level != levelGlobal && req.Level != levelProject && req.Level != levelSession {
		return plan.Plan{}, fmt.Errorf("codex: unknown activation level %q", req.Level)
	}
	var roles []string
	for _, pk := range req.Packs {
		if pk.IsRole() {
			roles = append(roles, fmt.Sprintf("%q", pk.Name))
		}
	}
	if len(roles) > 1 {
		return plan.Plan{}, fmt.Errorf("codex: only one role can be active at a time, and the set has the role packs %s", strings.Join(roles, " and "))
	}

	home, base := req.Scope.Home, req.Scope.Base
	p := plan.Plan{
		Harness: h.Name(), Scope: req.Scope, Owner: h.ActivationOwner(req.Level),
		StateDir: filepath.Join(base, stateDir), Root: h.Root(req.Scope),
		Activation: &plan.Activation{Harness: h.Name(), Level: req.Level, Profiles: slices.Clone(req.Profiles)},
	}
	if wf := req.Workflow; wf.Name != "" {
		p.Workflow = &plan.WorkflowFile{Name: wf.Name, Path: workflowPath(home, wf.Name), Data: wf.Data}
	}
	if req.Level == levelSession {
		// The installed packs' root, which a record with no files may have.
		p.Owner = "session:" + req.SessionName
		p.StateDir, p.Root = filepath.Join(home, stateDir), filepath.Join(home, stateDir, "codex")
	}

	skills := map[string]map[string][]byte{}
	from := map[string]string{}     // the pack that first brought each skill
	executable := map[string]bool{} // by "skill/file"; the bit of any pack counts
	var steeringReports []plan.Report
	for _, pk := range req.Packs {
		p.Activation.Packs = append(p.Activation.Packs, pk.Name)
		in, err := readInstalled(req.HomeFS, pk.Name)
		if err != nil {
			return plan.Plan{}, err
		}
		// The role checks read the catalog and the files come from the install.
		if (in.Entry != "") != pk.IsRole() {
			return plan.Plan{}, fmt.Errorf("codex: pack %q: the installed pack is out of date; run: rig-crew install %s --harness codex", pk.Name, pk.Name)
		}
		for _, s := range in.Skills {
			files, err := readSkill(req.HomeFS, pk.Name, s)
			if err != nil {
				return plan.Plan{}, err
			}
			for _, f := range s.Files {
				info, err := fs.Stat(req.HomeFS, path.Join(stateDir, "codex", pk.Name, "skills", s.Name, f))
				if err != nil {
					return plan.Plan{}, err
				}
				if info.Mode()&0o100 != 0 {
					executable[s.Name+"/"+f] = true
				}
			}
			if s.Name == in.Entry && req.Workflow.Name != "" {
				files[skillFile] = markWorkflow(files[skillFile], req.Workflow.Name)
			}
			if prev, ok := skills[s.Name]; ok {
				if !maps.EqualFunc(prev, files, bytes.Equal) {
					return plan.Plan{}, fmt.Errorf("codex: packs %q and %q bring different skills named %q", from[s.Name], pk.Name, s.Name)
				}
				continue
			}
			skills[s.Name], from[s.Name] = files, pk.Name
		}
		if in.Entry == "" && in.Steering {
			steeringReports = append(steeringReports, plan.Report{
				Code:    "steering-only-through-run",
				Message: fmt.Sprintf("pack %q: its always-loaded steering reaches Codex only through rig-crew run", pk.Name),
			})
		}
	}

	if req.Level == levelSession {
		p.Reports = append(policyReports(req), configReports(req)...)
		return p, nil
	}

	names := slices.Sorted(maps.Keys(skills))
	for _, name := range names {
		files := skills[name]
		// A project's copies stay out of its repository.
		if req.Level == levelProject {
			files[".gitignore"] = []byte(projectIgnore)
		}
		dir := filepath.Join(p.Root, "skills", name)
		p.OwnDirs = append(p.OwnDirs, dir)
		// The mark goes first, so that a use that is killed leaves no unmarked SKILL.md.
		order := slices.Sorted(maps.Keys(files))
		order = append([]string{markFile}, slices.DeleteFunc(order, func(f string) bool { return f == markFile })...)
		for _, f := range order {
			p.Files = append(p.Files, plan.File{Path: filepath.Join(dir, filepath.FromSlash(f)), Data: files[f], Executable: executable[name+"/"+f]})
		}
	}

	if len(names) > 0 {
		p.Reports = append(p.Reports, plan.Report{Code: "opencode-reads-skills", Message: "OpenCode reads .agents/skills too, so it sees these skills"})
	}
	p.Reports = append(p.Reports, policyReports(req)...)
	p.Reports = append(p.Reports, steeringReports...)
	if req.Level == levelProject {
		p.Reports = append(p.Reports, widerReports(req, names)...)
	}
	return p, nil
}

func policyReports(req harness.ActivationRequest) []plan.Report {
	if len(req.Allow)+len(req.Deny)+len(req.ShellAllow) == 0 {
		return nil
	}
	return []plan.Report{{Code: "policy-not-enforced", Message: "Codex does not enforce the packs' allow and deny lists"}}
}

func workflowPath(home, name string) string {
	return filepath.Join(home, ".rig", "workflows", name+".json")
}

// readInstalled reads installed.json of a pack under ~/.rig-crew/codex.
func readInstalled(home fs.FS, pack string) (installedPack, error) {
	var in installedPack
	data, err := readPackFile(home, pack, installedFile)
	if err != nil {
		return in, err
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return in, fmt.Errorf("codex: pack %q: %s: %w", pack, installedFile, err)
	}
	return in, nil
}

// readSkill reads the files installed.json lists for one skill, and adds the mark
// of its copy.
func readSkill(home fs.FS, pack string, s installedSkill) (map[string][]byte, error) {
	// Localize refuses a backslash on Windows, where it is a separator.
	if _, err := filepath.Localize(s.Name); err != nil || s.Name == "." || strings.Contains(s.Name, "/") {
		return nil, fmt.Errorf("codex: pack %q: %s lists the skill %q, which is not a folder name", pack, installedFile, s.Name)
	}
	files := map[string][]byte{}
	for _, f := range s.Files {
		if _, err := filepath.Localize(f); err != nil {
			return nil, fmt.Errorf("codex: pack %q: %s lists %q, which is not a path in a skill", pack, installedFile, f)
		}
		data, err := readPackFile(home, pack, path.Join("skills", s.Name, f))
		if err != nil {
			return nil, err
		}
		files[f] = data
	}
	files[markFile] = markData(s.Name, files)
	return files, nil
}

func readPackFile(home fs.FS, pack, rel string) ([]byte, error) {
	name := path.Join(stateDir, "codex", pack, rel)
	data, err := fs.ReadFile(home, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("codex: pack %q: the installed file ~/%s is missing; run: rig-crew install %s --harness codex", pack, name, pack)
	}
	return data, err
}

// markWorkflow names the workflow in the first body line of an entry skill; the
// marker's text anywhere else is the pack's own.
func markWorkflow(entry []byte, workflow string) []byte {
	_, body, ok := bytes.Cut(entry, []byte("\n---\n"))
	if !ok {
		return entry
	}
	body = bytes.TrimLeft(body, "\n")
	start := len(entry) - len(body)
	line, rest, _ := bytes.Cut(body, []byte("\n"))
	out := append(slices.Clone(entry[:start]), bytes.Replace(line, []byte(workflowMarker), []byte(workflow), 1)...)
	if len(line) < len(body) {
		out = append(append(out, '\n'), rest...)
	}
	return out
}

// widerReports says what the global activation, and those of the folders above
// the project up to the repository root, add to what Codex sees there.
func widerReports(req harness.ActivationRequest, names []string) []plan.Report {
	type wider struct {
		where string
		a     harness.Active
	}
	var levels []wider
	for _, a := range req.Above {
		if a.Level == levelGlobal {
			levels = append(levels, wider{"the global activation", a})
		}
	}
	// Folders[0] is the project itself.
	for i := 1; i < len(req.Folders); i++ {
		for _, a := range req.Above {
			if a.Level == levelProject && a.Project == req.Folders[i].Path {
				levels = append(levels, wider{fmt.Sprintf("the activation of %q", a.Project), a})
			}
		}
	}

	role := ""
	for _, pk := range req.Packs {
		if pk.IsRole() {
			role = pk.Name
		}
	}
	seen := map[string]bool{}
	for _, n := range names {
		seen[n] = true
	}
	var out []plan.Report
	add := func(code, format string, args ...any) {
		out = append(out, plan.Report{Code: code, Message: fmt.Sprintf(format, args...)})
	}
	for _, l := range levels {
		var outside []string
		for _, n := range activeSkills(l.a) {
			if seen[n] {
				add("skill-listed-twice", "Codex will list the skill %q twice: %s has it too", n, l.where)
				continue
			}
			seen[n] = true
			outside = append(outside, fmt.Sprintf("%q", n))
		}
		if len(outside) > 0 {
			add("wider-skills-apply", "%s still applies here with skills outside this set: %s", l.where, strings.Join(outside, ", "))
		}
		for _, pack := range l.a.Packs {
			// A pack that cannot be read is not known to be a role.
			if in, err := readInstalled(req.HomeFS, pack); err != nil || in.Entry == "" {
				continue
			}
			if role == "" {
				role = pack
			} else if role != pack {
				add("second-role", "plain codex here would see a second role: %s has %q beside %q", l.where, pack, role)
			}
		}
	}
	return out
}

// activeSkills names the skill folders an activation wrote, sorted.
func activeSkills(a harness.Active) []string {
	const dir = "/.agents/skills/"
	var out []string
	for _, f := range a.Files {
		f = filepath.ToSlash(f)
		if i := strings.LastIndex(f, dir); i >= 0 {
			name, _, _ := strings.Cut(f[i+len(dir):], "/")
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
