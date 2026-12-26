package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/AindriuB/rig-crew/internal/plan"
)

// CreateFile writes a user-owned file only when path does not exist, and
// records its path, without a hash, under the reserved "user" owner of the v2
// manifest in stateDir. A path that exists and is not recorded is a conflict;
// one already recorded is left as it is.
func CreateFile(ctx context.Context, stateDir, path string, data []byte, opts Options) (Result, error) {
	if err := checkPath(stateDir); err != nil {
		return Result{}, fmt.Errorf("state dir: %w", err)
	}
	if err := checkPath(path); err != nil {
		return Result{}, err
	}
	// Only the state dir itself, its manifest and its lock are reserved.
	if path == stateDir || path == v2ManifestPath(stateDir) || path == filepath.Join(stateDir, "lock") {
		return Result{}, fmt.Errorf("%s: %w", path, ErrOutsideRoot)
	}
	// Links are checked from the state dir, or below its parent for a path beside it.
	linkBase, skipBase := stateDir, false
	if below(stateDir, path) != nil {
		linkBase, skipBase = filepath.Dir(stateDir), true
		if err := below(linkBase, path); err != nil {
			return Result{}, err
		}
	}
	mp := v2ManifestPath(stateDir)
	j := job{state: stateDir, targets: []target{
		{path: mp, base: stateDir},
		{path: path, base: linkBase, skipBase: skipBase},
	}}
	j.compute = func(snap snapshot) (*outcome, error) {
		out := &outcome{}
		c := &collector{snap: snap, out: out}
		man, err := decodeManifest(c.get(mp), true)
		if err != nil {
			return nil, conflictsErr([]Conflict{{mp, err.Error()}})
		}
		rec := man.Roles[userOwner]
		if rec == nil {
			rec = &roleRec{}
			man.Roles[userOwner] = rec
		}
		cur := c.get(path)
		recorded := slices.Contains(rec.UserFiles, path)
		switch {
		case !cur.exists:
			c.act(path, KindCreate)
			out.ops = append(out.ops, op{path: path, data: data})
		case recorded:
			c.act(path, KindUnchanged)
		default:
			c.conflict(path, "exists and is not a file rig-crew created")
		}
		if len(c.conflicts) > 0 {
			return nil, conflictsErr(c.conflicts)
		}
		if !recorded {
			rec.UserFiles = append(rec.UserFiles, path)
			sort.Strings(rec.UserFiles)
		}
		if nb := encodeManifest(man); !snap[mp].exists || !bytesEq(nb, snap[mp].data) {
			out.ops = append(out.ops, op{path: mp, data: nb})
		}
		return out, nil
	}
	return run(ctx, j, opts)
}

// V1Role is one role in a v1 manifest.
type V1Role struct {
	Role     string
	Workflow string // the workflow's name, without its .json suffix; "" when none
}

// ReadV1 lists the roles in the v1 manifest at <root>/.rig-crew/manifest.json,
// sorted by name. No manifest gives an empty list.
func ReadV1(root string) ([]V1Role, error) {
	if err := checkPath(root); err != nil {
		return nil, fmt.Errorf("root: %w", err)
	}
	man, err := readManifestAt(manifestPath(root), root, false)
	if err != nil {
		return nil, err
	}
	out := []V1Role{}
	for _, name := range sortedKeys(man.Roles) {
		r := V1Role{Role: name}
		if wf := man.Roles[name].Workflow; wf != "" {
			r.Workflow = strings.TrimSuffix(filepath.Base(wf), ".json")
		}
		out = append(out, r)
	}
	return out, nil
}

// PackState is one installed record in a v2 manifest.
type PackState struct {
	Owner   string
	Harness string
	Scope   string // "global" or "project"
	Project string // the project directory, for Scope "project"
}

// ActivationState is one recorded activation.
type ActivationState struct {
	Owner   string
	Scope   string
	Project string
	plan.Activation
	Files []string // absolute paths the record lists
	// Unplaced is set when some recorded files could not be placed in Files, or
	// the record names another folder.
	Unplaced bool
	Home     string // the home the record was made under, if recorded

	// A project record only. RecordedFor is the folder it names, when that is
	// not Project. Moved is set when that is a proven move, and Unusable when the
	// record names another folder or home and is not one.
	RecordedFor string
	Moved       bool
	Unusable    bool
	// Unchecked says why the record of RecordedFor could not be looked for.
	Unchecked error

	movedFiles    []string // Files of a proven move, placed in Project
	movedUnplaced bool
}

// TakenOver is st with the files of each proven move placed in the folder the
// record is in now. use and status judge by it; run does not.
func (st State) TakenOver() State {
	st.Activations = slices.Clone(st.Activations)
	for i := range st.Activations {
		if a := &st.Activations[i]; a.Moved {
			a.Files, a.Unplaced = a.movedFiles, a.movedUnplaced
		}
	}
	return st
}

// State is what the v2 manifests record.
type State struct {
	Packs       []PackState
	Activations []ActivationState
	Stale       []string // listed projects whose manifest is gone
}

// ReadState reads the global manifest under home, the manifest of project when
// given, and those of every project the global one lists. A listed project
// with no manifest is returned in Stale, not as an error.
func ReadState(home, project string) (State, error) {
	st := State{Packs: []PackState{}, Activations: []ActivationState{}, Stale: []string{}}
	if err := checkPath(home); err != nil {
		return st, fmt.Errorf("home: %w", err)
	}
	if project != "" {
		if err := checkPath(project); err != nil {
			return st, fmt.Errorf("project: %w", err)
		}
	}
	gdir := filepath.Join(home, stateDir)
	g, err := readManifestAt(v2ManifestPath(gdir), gdir, true)
	if err != nil {
		return st, err
	}
	collect := func(m *manifest, sd, scope, proj string) {
		for _, name := range sortedKeys(m.Roles) {
			r := m.Roles[name]
			if name == userOwner {
				continue
			}
			if len(r.Files) > 0 || len(r.Merges) > 0 || r.Workflow != "" {
				st.Packs = append(st.Packs, PackState{Owner: name, Harness: r.Harness, Scope: scope, Project: proj})
			}
			if r.Activation != nil {
				st.Activations = append(st.Activations, activationState(name, r, sd, home, scope, proj, g.projects))
			}
		}
	}
	collect(g, gdir, "global", "")
	projects := slices.Clone(g.projects)
	listed := slices.Contains(projects, project)
	if project != "" && !listed {
		projects = append(projects, project)
	}
	sort.Strings(projects)
	for _, proj := range projects {
		pdir := filepath.Join(proj, stateDir)
		s, err := readSnap([]target{{path: v2ManifestPath(pdir), base: pdir}})
		if err != nil {
			return st, err
		}
		if !s[v2ManifestPath(pdir)].exists {
			if proj != project || listed {
				st.Stale = append(st.Stale, proj)
			}
			continue
		}
		m, err := readManifestAt(v2ManifestPath(pdir), pdir, true)
		if err != nil {
			return st, err
		}
		collect(m, pdir, "project", proj)
	}
	return st, nil
}

// activationState is what the record r of owner, in the state dir sd, says.
// listed is the global list.
func activationState(owner string, r *roleRec, sd, home, scope, proj string, listed []string) ActivationState {
	a := ActivationState{Owner: owner, Scope: scope, Project: proj, Home: r.Home}
	if x := r.Activation; x != nil {
		a.Activation = plan.Activation{Harness: x.Harness, Level: x.Level, Profiles: x.Profiles, Packs: x.Packs}
	}
	a.Files = recordedFiles(r, sd)
	a.Unplaced = len(a.Files) < len(r.Files)
	if scope != "project" {
		return a
	}
	// A record of another folder has no file placed, even one below this folder.
	if a.RecordedFor = namedFolder(r, sd); a.RecordedFor != "" {
		a.Files, a.Unplaced = nil, true
	} else if r.Home == "" || r.Home == home {
		return a
	}
	t := claim(r, home, proj, listed)
	if t == nil {
		a.Unusable = true
		return a
	}
	there, err := recordThere(t.from)
	if a.Unchecked = err; err != nil || there {
		a.Unusable = true
		return a
	}
	moved := *r
	t.move(&moved)
	a.Moved = true
	a.movedFiles = recordedFiles(&moved, sd)
	a.movedUnplaced = len(a.movedFiles) < len(r.Files)
	return a
}

// namedFolder is the folder that r, a record in the state dir sd, names, or ""
// when that is the folder sd is in.
func namedFolder(r *roleRec, sd string) string {
	if r.Project != "" && r.Project != filepath.Dir(sd) {
		return r.Project
	}
	if r.Root != "" && checkRoot(r.Root, sd) != nil {
		return filepath.Dir(r.Root)
	}
	return ""
}

// ProjectFile is what the manifest in a project folder says, read by itself.
type ProjectFile struct {
	Path    string
	Invalid bool // not JSON, or it holds a null record
	// NoList is set when the global list cannot be read, so no move is proven.
	NoList bool
	// Records are all its records, those of no activation too.
	Records []ActivationState
}

// ReadProject reads the manifest in the folder dir alone, so it opens no folder
// that the manifest names but a listed one that is proven to have moved. One it
// cannot read, or of another version, gives no records: ReadState reports it.
func ReadProject(home, dir string) ProjectFile {
	sd := filepath.Join(dir, stateDir)
	f := ProjectFile{Path: v2ManifestPath(sd)}
	if checkPath(home) != nil || checkPath(dir) != nil {
		return f
	}
	s, err := readSnap([]target{{path: f.Path, base: sd}})
	if err != nil || !s[f.Path].exists {
		return f
	}
	var v struct {
		Version int `json:"version"`
	}
	if !json.Valid(s[f.Path].data) {
		f.Invalid = true
		return f
	}
	if json.Unmarshal(s[f.Path].data, &v) == nil && v.Version != manifestVersion2 {
		return f
	}
	m, err := decodeManifest(s[f.Path], true)
	if err != nil {
		f.Invalid = true
		return f
	}
	gdir := filepath.Join(home, stateDir)
	var listed []string
	if g, err := readManifestAt(v2ManifestPath(gdir), gdir, true); err != nil {
		f.NoList = true // the command's own read reports it
	} else {
		listed = g.projects
	}
	for _, name := range sortedKeys(m.Roles) {
		if name != userOwner {
			f.Records = append(f.Records, activationState(name, m.Roles[name], sd, home, "project", dir, listed))
		}
	}
	return f
}

// takeover is a move of the records of a project manifest from the folder they
// name to the one the manifest is in.
type takeover struct {
	from, to, home string
	own            string // the owner of the record the command goes by
}

// fits reports a project activation of this home, rooted directly in from.
func (t *takeover) fits(r *roleRec) bool {
	return r != nil && recLevel(r.Activation) == LevelProject && r.Project == t.from && r.Home == t.home &&
		checkPath(r.Root) == nil && filepath.Dir(r.Root) == t.from &&
		checkRoot(filepath.Join(t.to, filepath.Base(r.Root)), filepath.Join(t.to, stateDir)) == nil
}

// move makes r name the folder it is in now.
func (t *takeover) move(r *roleRec) {
	r.Project, r.Root = t.to, filepath.Join(t.to, filepath.Base(r.Root))
}

// claim is the takeover that r asks for in the folder dir, before the folder it
// names is looked at. That folder must be listed letter for letter.
func claim(r *roleRec, home, dir string, listed []string) *takeover {
	if r == nil || r.Project == dir || checkPath(r.Project) != nil || !slices.Contains(listed, r.Project) {
		return nil
	}
	t := &takeover{from: r.Project, to: dir, home: home}
	if !t.fits(r) {
		return nil
	}
	return t
}

// recordThere reports that the folder p has a manifest, of any kind. It is an
// error when that cannot be told: a link, a file for a folder, or no permission.
func recordThere(p string) (bool, error) {
	path := p
	for i, name := range []string{"", stateDir, "manifest.json"} {
		path = filepath.Join(path, name)
		fi, err := os.Lstat(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return false, nil
		case err != nil:
			return false, fmt.Errorf("checking %s: %w", path, err)
		case fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0:
			return false, &SymlinkError{Path: path}
		case i < 2 && !fi.IsDir():
			return false, fmt.Errorf("checking %s: it is not a folder", path)
		}
	}
	return true, nil
}

// recordedFiles lists the files of r, a record in the state dir sd. A project's
// manifest can be a cloned repo's, so a path outside a sound root is left out.
func recordedFiles(r *roleRec, sd string) []string {
	if checkRoot(r.Root, sd) != nil || checkPath(r.Root) != nil {
		return nil
	}
	var out []string
	for _, rel := range sortedKeys(r.Files) {
		if abs, ok := absRel(r.Root, rel); ok {
			out = append(out, abs)
		}
	}
	return out
}
