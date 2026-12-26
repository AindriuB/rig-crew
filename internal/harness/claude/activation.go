package claude

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/plan"
)

const (
	levelGlobal  = "global"
	levelProject = "project"
	levelSession = "session"
)

// Traits: Claude enforces denies and loads packs from their installed copy.
func (*Harness) Traits() harness.Traits { return harness.Traits{EnforcesDenies: true} }

// ActivationOwner is activation:<level>.
func (*Harness) ActivationOwner(level string) string { return "activation:" + level }

// SessionDir is cwd: no Claude argument is read for it.
func (*Harness) SessionDir(_ []string, cwd string) (string, error) { return cwd, nil }

// RenderActivation switches installed packs on at one level through settings.
func (h *Harness) RenderActivation(_ *catalog.Catalog, req harness.ActivationRequest) (plan.Plan, error) {
	enabled, err := enabledPlugins(req)
	if err != nil {
		return plan.Plan{}, err
	}
	home := req.Scope.Home
	p := plan.Plan{
		Harness: h.Name(), Scope: req.Scope, Owner: h.ActivationOwner(req.Level),
		Activation: &plan.Activation{Harness: h.Name(), Level: req.Level, Profiles: slices.Clone(req.Profiles)},
	}
	for _, pk := range req.Packs {
		p.Activation.Packs = append(p.Activation.Packs, pk.Name)
	}
	var wfPath string
	if wf := req.Workflow; wf.Name != "" {
		wfPath = filepath.Join(home, ".rig", "workflows", wf.Name+".json")
		p.Workflow = &plan.WorkflowFile{Name: wf.Name, Path: wfPath, Data: wf.Data}
	}
	// Project and session write empty values so a less specific level's do not apply.
	env := map[string]string{}
	for k, v := range map[string]string{"RIG_WORKFLOW": wfPath, "RIG_ACTOR": req.Actor} {
		if v != "" || req.Level != levelGlobal {
			env[k] = v
		}
	}
	allow, deny := []string{}, []string{}
	for _, e := range req.Allow {
		allow = append(allow, "Bash(rig "+e+" *)")
	}
	for _, e := range req.ShellAllow {
		allow = append(allow, "Bash("+e+" *)")
	}
	for _, e := range req.Deny {
		deny = append(deny, "Bash(rig "+e+" *)")
	}

	if len(req.Off) > 0 {
		var off []string
		for _, o := range req.Off {
			off = append(off, strconv.Quote(o))
		}
		slices.Sort(off)
		p.Reports = append(p.Reports, plan.Report{
			Code:    "less-specific-still-applies",
			Message: fmt.Sprintf("off packs %s: permissions and user-level paths rules written for them at a less specific level still apply here", strings.Join(slices.Compact(off), ", ")),
		})
	}

	var settings string
	switch req.Level {
	case levelGlobal:
		p.Root, p.StateDir = filepath.Join(home, ".claude"), filepath.Join(home, stateDir)
		settings = "settings.json"
	case levelProject:
		p.Root, p.StateDir = filepath.Join(req.Scope.Base, ".claude"), filepath.Join(req.Scope.Base, stateDir)
		settings = "settings.local.json"
	case levelSession:
		return sessionPlan(h, p, req, enabled, allow, deny, env)
	default:
		return plan.Plan{}, fmt.Errorf("claude: unknown activation level %q", req.Level)
	}

	m := plan.JSONMerge{Path: filepath.Join(p.Root, settings)}
	for _, e := range allow {
		m.Append = append(m.Append, plan.Entry{Key: []string{"permissions", "allow"}, Value: e})
	}
	for _, e := range deny {
		m.Append = append(m.Append, plan.Entry{Key: []string{"permissions", "deny"}, Value: e})
	}
	names := make([]string, 0, len(enabled))
	for n := range enabled {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		m.Set = append(m.Set, plan.Entry{Key: []string{"enabledPlugins", n}, Raw: []byte(strconv.FormatBool(enabled[n]))})
	}
	for _, k := range []string{"RIG_WORKFLOW", "RIG_ACTOR"} {
		if v, ok := env[k]; ok {
			m.Set = append(m.Set, plan.Entry{Key: []string{"env", k}, Value: v})
		}
	}
	p.Merges = []plan.JSONMerge{m}
	p.Files, err = pathsRules(req)
	if err != nil {
		return plan.Plan{}, err
	}
	return p, nil
}

// enabledPlugins maps each <pack>@<marketplace> to whether it is on.
func enabledPlugins(req harness.ActivationRequest) (map[string]bool, error) {
	if req.Level == levelGlobal && len(req.Off) > 0 {
		return nil, errors.New("claude: a global activation cannot turn packs off")
	}
	out := map[string]bool{}
	for _, pk := range req.Packs {
		out[pk.Name+"@"+marketplace(pk.Name)] = true
	}
	for _, o := range req.Off {
		key := o + "@" + marketplace(o)
		if out[key] {
			return nil, fmt.Errorf("claude: plugin %s is both active and off", key)
		}
		out[key] = false
	}
	return out, nil
}

// sessionPlan writes one settings file that is passed to the harness on start.
func sessionPlan(h *Harness, p plan.Plan, req harness.ActivationRequest, enabled map[string]bool, allow, deny []string, env map[string]string) (plan.Plan, error) {
	name := req.SessionName
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return plan.Plan{}, fmt.Errorf("claude: session name %q is not a file name", name)
	}
	p.Owner = "session:" + name
	p.StateDir = filepath.Join(req.Scope.Home, stateDir)
	p.Root = filepath.Join(p.StateDir, "claude")

	known := map[string]marketplaceSource{}
	for _, pk := range req.Packs {
		known[marketplace(pk.Name)] = knownMarketplace(pk.Name, req.Scope.Home)
		for _, st := range pk.Steering {
			if st.Load == "paths" {
				p.Reports = append(p.Reports, plan.Report{
					Code:    "paths-steering-fallback",
					Message: fmt.Sprintf("pack %q: a session has no rules files, so %q is served as a skill", pk.Name, st.File),
				})
			}
		}
	}
	if req.ReplaceInstructions {
		p.Reports = append(p.Reports, plan.Report{
			Code:    "replace-instructions-unused",
			Message: "Claude adds the session's steering beside your instructions, so replacing them has no effect",
		})
	}
	switchOffUnrecorded(h, req, enabled)
	type permissions struct {
		Allow []string `json:"allow"`
		Deny  []string `json:"deny"`
	}
	data, err := encodeJSON(struct {
		Marketplaces map[string]marketplaceSource `json:"extraKnownMarketplaces"`
		Enabled      map[string]bool              `json:"enabledPlugins"`
		Permissions  permissions                  `json:"permissions"`
		Env          map[string]string            `json:"env"`
	}{known, enabled, permissions{allow, deny}, env})
	if err != nil {
		return plan.Plan{}, err
	}
	p.Files = []plan.File{{Path: filepath.Join(p.Root, "sessions", name+".json"), Data: data}}
	return p, nil
}

// switchOffUnrecorded turns off, for the session, each plugin that a settings
// file has on and no record has. The caller reports them.
func switchOffUnrecorded(h *Harness, req harness.ActivationRequest, enabled map[string]bool) {
	home := req.Scope.Home
	off := func(at harness.Folder, isHome bool) {
		for _, key := range unrecordedPlugins(h, at, isHome, req.Above) {
			if _, has := enabled[key]; !has {
				enabled[key] = false
			}
		}
	}
	for _, at := range req.Folders {
		if !same(at.Path, home) {
			off(at, false)
		}
	}
	off(harness.Folder{Path: home, FS: req.HomeFS}, true)
}

// pathsRules writes each paths steering file as a rules file at project or
// global level.
func pathsRules(req harness.ActivationRequest) ([]plan.File, error) {
	var files []plan.File
	seen := map[string]string{}
	add := func(path, data string) error {
		if prev, ok := seen[path]; ok {
			if prev != data {
				return fmt.Errorf("claude: two steering files render as %s", path)
			}
			return nil
		}
		seen[path] = data
		files = append(files, plan.File{Path: path, Data: []byte(data)})
		return nil
	}
	for _, pk := range req.Packs {
		for _, st := range pk.Steering {
			if st.Load != "paths" {
				continue
			}
			var b strings.Builder
			b.WriteString("---\npaths:\n")
			for _, glob := range st.Paths {
				b.WriteString("  - " + strconv.Quote(glob) + "\n")
			}
			b.WriteString("---\n" + st.Body)
			name := pk.Name + "-" + st.File
			var path string
			if req.Level == levelGlobal {
				// Directly in rules/: only that layout was tested at user level.
				path = filepath.Join(req.Scope.Home, ".claude", "rules", "rig-crew-"+name)
			} else {
				dir := filepath.Join(req.Scope.Base, ".claude", "rules", "rig-crew")
				if err := add(filepath.Join(dir, ".gitignore"), "*\n"); err != nil {
					return nil, err
				}
				path = filepath.Join(dir, name)
			}
			if err := add(path, b.String()); err != nil {
				return nil, err
			}
		}
	}
	sortFiles(files)
	return files, nil
}

// SessionArgs passes the session file with --settings, before the user's
// arguments; other plans add nothing. Claude keeps only the last --settings, so
// a session refuses one in them.
func (*Harness) SessionArgs(p plan.Plan, req harness.ActivationRequest) ([]string, error) {
	if p.Activation == nil || p.Activation.Level != levelSession || len(p.Files) != 1 {
		return req.Args, nil
	}
	for _, a := range req.Args {
		if a == "--" {
			break
		}
		if a == "--settings" || strings.HasPrefix(a, "--settings=") {
			// The value is left out: inline JSON can hold a secret.
			return nil, errors.New("Claude keeps only the last --settings, so the profile's denies, packs and environment would be dropped; " +
				"put your settings in .claude/settings.local.json or ~/.claude/settings.json, which Claude combines with the session's")
		}
	}
	return append([]string{"--settings", p.Files[0].Path}, req.Args...), nil
}
