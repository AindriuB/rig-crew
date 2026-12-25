package install

import (
	"fmt"
	"path/filepath"
	"strings"
)

// LevelUnknown is the level of an activation owner of no known form. It has no
// record to look up, so it always counts as in use.
const LevelUnknown = "unknown"

// WorkflowUser is one other reference to a workflow file: an activation or a
// session, or, with no Level, an old install --role whose name is Owner.
type WorkflowUser struct {
	Owner, Harness, Level, Project, Root string
}

// WorkflowInUseError refuses to replace a workflow file that others use.
type WorkflowInUseError struct {
	Path  string
	Users []WorkflowUser
}

// Error is one line: what comes from a manifest is quoted.
func (e *WorkflowInUseError) Error() string {
	users := make([]string, len(e.Users))
	for i, u := range e.Users {
		switch u.Level {
		case "":
			users[i] = fmt.Sprintf("role %q in %q", u.Owner, u.Root)
		case LevelProject:
			users[i] = fmt.Sprintf("%q in %q", u.Owner, u.Project)
		default:
			users[i] = fmt.Sprintf("%q", u.Owner)
		}
	}
	name := strings.TrimSuffix(filepath.Base(e.Path), ".json")
	return fmt.Sprintf("workflow %q is in use by %s; nothing written", name, strings.Join(users, ", "))
}

// ownerLevel is the level of an activation or session owner, "" for a role. An
// activation is activation:<level> or activation:<level>:<harness>.
func ownerLevel(owner string) string {
	if strings.HasPrefix(owner, "session:") {
		return LevelSession
	}
	rest, ok := strings.CutPrefix(owner, "activation:")
	if !ok {
		return ""
	}
	level, harness, named := strings.Cut(rest, ":")
	if (level != LevelGlobal && level != LevelProject) || named && (harness == "" || strings.Contains(harness, ":")) {
		return LevelUnknown
	}
	return level
}

// recordTarget is the manifest the owner of r would have written its record to.
func recordTarget(home string, r wfRef) target {
	dir, base := filepath.Join(r.Root, stateDir), r.Root
	switch ownerLevel(r.Role) {
	case LevelGlobal, LevelSession:
		dir = filepath.Join(home, stateDir)
		base = dir
	case LevelProject:
		dir = filepath.Join(filepath.Dir(r.Root), stateDir)
		base = dir
	}
	return target{path: filepath.Join(dir, "manifest.json"), base: base}
}

// recordTargets lists the records behind the references to the workflow at
// path, so that a change to one under the lock is seen. One that cannot be read
// is left out: it counts as in use.
func recordTargets(home, path string) []target {
	wmp := manifestPath(filepath.Dir(path))
	s, err := readSnap(wfTargets(home, path))
	if err != nil {
		return nil // run reads the same paths and reports it
	}
	wm, err := decodeWf(s[wmp])
	if err != nil {
		return nil // computeApply reports it as a conflict
	}
	var out []target
	for _, r := range wm.Refs {
		if r.Name != filepath.Base(path) {
			continue
		}
		if ownerLevel(r.Role) == LevelUnknown {
			continue
		}
		t := recordTarget(home, r)
		if _, err := readSnap([]target{t}); err == nil {
			out = append(out, t)
		}
	}
	return out
}

// user looks up the record behind r. Only a record that is not there frees the
// reference: a manifest that cannot be read counts as in use.
func (w *wfEditor) user(home string, r wfRef) (WorkflowUser, bool) {
	level := ownerLevel(r.Role)
	u := WorkflowUser{Owner: r.Role, Level: level, Root: r.Root}
	if level == LevelProject {
		u.Project = filepath.Dir(r.Root)
	}
	if level == LevelUnknown || checkPath(r.Root) != nil {
		return u, true
	}
	t := recordTarget(home, r)
	s, ok := w.snap[t.path]
	if !ok {
		read, err := readSnap([]target{t})
		if err != nil {
			return u, true
		}
		s = read[t.path]
	}
	if !s.exists {
		return u, false
	}
	m, err := decodeManifest(s, level != "")
	if err != nil {
		return u, true
	}
	rec := m.Roles[r.Role]
	if rec == nil {
		return u, false
	}
	if level != "" {
		u.Harness = rec.Harness
	}
	return u, true
}

// inUseBy lists who stops this plan from replacing the workflow called name. An
// old install --role plan is stopped only by an activation or a session.
func (w *wfEditor) inUseBy(wm *wfManifest, name, home string, v2 bool) []WorkflowUser {
	var out []WorkflowUser
	blocked := false
	for _, r := range wm.Refs {
		if r.Name != name || r.Root == w.root && r.Role == w.role {
			continue
		}
		u, live := w.user(home, r)
		if !live {
			continue
		}
		out = append(out, u)
		blocked = blocked || v2 || u.Level != ""
	}
	if !blocked {
		return nil
	}
	return out
}
