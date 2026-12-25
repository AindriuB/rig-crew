package codex

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/plan"
)

// SessionArgs puts the session's settings before the user's arguments, and -C,
// naming req.Scope.Base, where their folder option stood. Other plans add nothing.
func (*Harness) SessionArgs(p plan.Plan, req harness.ActivationRequest) ([]string, error) {
	if p.Activation == nil || p.Activation.Level != levelSession {
		return req.Args, nil
	}
	_, _, rest, at, err := readArgs(req.Args, req.Scope.Base)
	if err != nil {
		return nil, err
	}

	var texts []string
	skills, entries := map[string]bool{}, map[string]bool{}
	for _, pk := range req.Packs {
		in, err := readInstalled(req.HomeFS, pk.Name)
		if err != nil {
			return nil, err
		}
		for _, s := range in.Skills {
			skills[s.Name] = true
		}
		entries[in.Entry] = true
		if in.Steering {
			data, err := readPackFile(req.HomeFS, pk.Name, steeringFile)
			if err != nil {
				return nil, err
			}
			texts = append(texts, string(data))
		}
	}
	wf := ""
	if req.Workflow.Name != "" {
		wf = workflowPath(req.Scope.Home, req.Workflow.Name)
	}
	for _, pk := range req.Packs {
		if pk.IsRole() {
			texts = append(texts, actorCheck(req.Actor, wf))
			break
		}
	}

	var out []string
	add := func(key, value string) { out = append(out, "-c", key+"="+value) }
	if len(texts) > 0 {
		if !req.ReplaceInstructions {
			return nil, errors.New("codex: the session sends developer_instructions, which replaces any you have set; " +
				"add --replace-instructions before -- to accept that")
		}
		// Each stored file ends its last line, so this leaves a blank line between.
		add("developer_instructions", tomlString(strings.Join(texts, "\n")))
	}
	add("shell_environment_policy.set", "{RIG_ACTOR="+tomlString(req.Actor)+",RIG_WORKFLOW="+tomlString(wf)+"}")
	if off := switchedOff(req, skills, entries); len(off) > 0 {
		for i, path := range off {
			off[i] = "{path=" + tomlString(path) + ",enabled=false}"
		}
		add("skills.config", "["+strings.Join(off, ",")+"]")
	}
	out = append(append(out, rest[:at]...), "-C", req.Scope.Base)
	return append(out, rest[at:]...), nil
}

// actorCheck asks the model to look; nothing makes it do so.
func actorCheck(actor, workflow string) string {
	return "Before your first rig command that writes, print the environment variables RIG_ACTOR and RIG_WORKFLOW in your shell. " +
		"Expected:\nRIG_ACTOR=" + actor + "\nRIG_WORKFLOW=" + workflow +
		"\nIf either is missing or differs, stop and tell the user."
}

// switchedOff lists the skill files, of those the records place where Codex
// looks from the session's folder, that the session does not show: skills of
// other packs, entry skills, and all but the nearest copy of the rest.
func switchedOff(req harness.ActivationRequest, skills, entries map[string]bool) []string {
	// How far each folder's copies are; the global ones are the farthest.
	ranks := map[string]int{}
	for i, f := range req.Folders {
		ranks[filepath.Clean(f.Path)] = i
	}
	ranks[filepath.Clean(req.Scope.Home)] = len(req.Folders)

	type skillCopy struct {
		path, name string
		rank       int
	}
	var copies []skillCopy
	nearest := map[string]int{}
	for _, a := range req.Above {
		for _, f := range a.Files {
			const dir = "/.agents/skills/"
			slashed := filepath.ToSlash(f)
			i := strings.LastIndex(slashed, dir)
			if i < 0 {
				continue
			}
			name, file, _ := strings.Cut(slashed[i+len(dir):], "/")
			rank, searched := ranks[filepath.Clean(filepath.FromSlash(slashed[:i]))]
			if file != skillFile || !searched {
				continue
			}
			copies = append(copies, skillCopy{f, name, rank})
			if n, ok := nearest[name]; !ok || rank < n {
				nearest[name] = rank
			}
		}
	}
	off := map[string]bool{}
	for _, c := range copies {
		if !skills[c.name] || entries[c.name] || c.rank > nearest[c.name] {
			off[c.path] = true
		}
	}
	return slices.Sorted(maps.Keys(off))
}

// tomlString writes s as a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
