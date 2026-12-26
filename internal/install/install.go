// Package install is the only code that writes to disk: it applies a
// plan.Plan into one scope under a manifest and removes exactly what it
// recorded.
package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/AindriuB/rig-crew/internal/plan"
)

// Activation levels.
const (
	LevelGlobal  = "global"
	LevelProject = "project"
	LevelSession = "session"
)

// Action kinds.
const (
	KindCreate    = "create"
	KindUpdate    = "update"
	KindAdopt     = "adopt"
	KindUnchanged = "unchanged"
	KindRemove    = "remove"
	KindMerge     = "merge"
	KindUnmerge   = "unmerge"
)

type Options struct {
	DryRun bool

	beforeRecheck func()                  // test seam: runs under the lock, before the re-read
	beforeWrite   func(path string) error // test seam: may fail a write

	afterManifestRead func() // test seam: runs after the scope manifest is read, before the snapshot
	noExecBit         bool   // test seam: the system has no execute bit, as on Windows
}

type Action struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

type Result struct {
	Actions []Action `json:"actions"`
	Changed bool     `json:"changed"`
	// Rewritten holds, on a dry run only, what each written file would hold.
	Rewritten map[string][]byte `json:"-"`
}

type Conflict struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type ConflictError struct{ Conflicts []Conflict }

func (e *ConflictError) Error() string {
	var b strings.Builder
	b.WriteString("refusing to continue, nothing written:")
	for _, c := range e.Conflicts {
		fmt.Fprintf(&b, "\n  %s: %s", c.Path, c.Reason)
	}
	return b.String()
}

type LockedError struct{ Path string }

func (e *LockedError) Error() string {
	return fmt.Sprintf("another install holds the lock %s; remove it if no install is running", e.Path)
}

type SymlinkError struct{ Path string }

func (e *SymlinkError) Error() string {
	return fmt.Sprintf("%s is a symlink or junction; refusing to write through it", e.Path)
}

var (
	ErrNotInstalled  = errors.New("role is not installed in this scope")
	ErrOutsideRoot   = errors.New("path is not an absolute path under the root")
	ErrUncleanPath   = errors.New("path is not in its cleaned form")
	errDuplicatePath = errors.New("path appears twice in the plan")
	ErrBadOwner      = errors.New("owner is empty or reserved")
	ErrBadActivation = errors.New("activation is not valid")
)

func relSlash(root, p string) string {
	rel, _ := filepath.Rel(root, p) // validated beforehand
	return filepath.ToSlash(rel)
}

// checkPath refuses a path that is relative or not already cleaned: the OS
// would resolve ".." through a symlink that the lexical checks never see.
func checkPath(p string) error {
	if !filepath.IsAbs(p) {
		return fmt.Errorf("%s: %w", p, ErrOutsideRoot)
	}
	if filepath.Clean(p) != p {
		return fmt.Errorf("%s: %w", p, ErrUncleanPath)
	}
	return nil
}

// below reports whether p is strictly inside dir, and not in a state directory.
func below(dir, p string) error {
	if err := checkPath(p); err != nil {
		return err
	}
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s: %w", p, ErrOutsideRoot)
	}
	return nil
}

func underRoot(root, p string) error {
	if err := below(root, p); err != nil {
		return err
	}
	rel, _ := filepath.Rel(root, p) // validated by below
	if rel == stateDir || strings.HasPrefix(rel, stateDir+string(filepath.Separator)) {
		return fmt.Errorf("%s: %w", p, ErrOutsideRoot)
	}
	return nil
}

// underHome checks a workflow path: below home, and not a state file of its directory.
func underHome(home, p string) error {
	if err := checkPath(home); err != nil {
		return fmt.Errorf("home: %w", err)
	}
	if err := below(home, p); err != nil {
		return err
	}
	if filepath.Base(p) == stateDir || filepath.Base(filepath.Dir(p)) == stateDir {
		return fmt.Errorf("%s: %w", p, ErrOutsideRoot)
	}
	return nil
}

// absRel turns a manifest path into an absolute one, refusing anything that
// is not exactly a clean path under root.
func absRel(root, rel string) (string, bool) {
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if underRoot(root, abs) != nil || relSlash(root, abs) != rel {
		return "", false
	}
	return abs, true
}

func conflictsErr(c []Conflict) error {
	sort.Slice(c, func(i, j int) bool { return c[i].Path < c[j].Path })
	return &ConflictError{Conflicts: c}
}

// readManifestAt reads the manifest at mp; base is where the symlink check starts.
func readManifestAt(mp, base string, v2 bool) (*manifest, error) {
	s, err := readSnap([]target{{path: mp, base: base}})
	if err != nil {
		return nil, err
	}
	m, err := decodeManifest(s[mp], v2)
	if err != nil {
		return nil, conflictsErr([]Conflict{{mp, err.Error()}})
	}
	return m, nil
}

func planLevel(a *plan.Activation) string {
	if a == nil {
		return ""
	}
	return a.Level
}

func recLevel(a *actRec) string {
	if a == nil {
		return ""
	}
	return a.Level
}

func v2ManifestPath(sd string) string { return filepath.Join(sd, "manifest.json") }

// globalDirOf is the global state directory a project activation is listed in.
func globalDirOf(level, home string) string {
	if level != LevelProject || home == "" {
		return ""
	}
	return filepath.Join(home, stateDir)
}

// checkRoot is the one root predicate Apply and Remove share: the root is
// non-empty, strictly below the state dir's parent, not the state dir, and the
// state dir is not inside it.
func checkRoot(root, sd string) error {
	if root == "" || root == sd || below(filepath.Dir(sd), root) != nil || below(root, sd) == nil {
		return fmt.Errorf("root %q is not strictly under %s, or overlaps the state dir %s: %w", root, filepath.Dir(sd), sd, ErrOutsideRoot)
	}
	return nil
}

// checkWorkflowDir refuses a plan whose workflow manifest would be a v2
// manifest: home's, or the plan's own state dir's.
func checkWorkflowDir(home, sd, path string) error {
	dir := filepath.Dir(path)
	same := func(a, b string) bool {
		rel, err := filepath.Rel(a, b) // ignores case on Windows
		return err == nil && rel == "."
	}
	if same(home, dir) || (sd != "" && same(sd, filepath.Join(dir, stateDir))) {
		return fmt.Errorf("workflow %s: its manifest would replace an install manifest: %w", path, ErrOutsideRoot)
	}
	return nil
}

// checkBeside refuses a workflow whose directory already holds an install
// manifest at mp: any version but 1, or version 1 whose roles are not empty.
// A version that cannot be read is left to decodeWf, which reports a conflict.
func checkBeside(mp string, s fstate) error {
	if !s.exists {
		return nil
	}
	// The version alone first: a mistyped "roles" must not hide it.
	var v struct {
		Version int `json:"version"`
	}
	if json.Unmarshal(s.data, &v) != nil {
		return nil
	}
	var d struct {
		Roles map[string]json.RawMessage `json:"roles"`
	}
	if v.Version == manifestVersion && json.Unmarshal(s.data, &d) == nil && len(d.Roles) == 0 {
		return nil
	}
	return fmt.Errorf("workflow manifest would replace the install manifest %s: %w", mp, ErrOutsideRoot)
}

// checkNesting refuses a root strictly inside, or containing, the root of
// another owner in the same manifest; equal roots are peers.
func checkNesting(m *manifest, owner, root string) error {
	for _, name := range sortedKeys(m.Roles) {
		r := m.Roles[name]
		if name == owner || r == nil || r.Root == "" {
			continue
		}
		if below(r.Root, root) == nil || below(root, r.Root) == nil {
			return fmt.Errorf("root %s overlaps the root %s of owner %s: %w", root, r.Root, name, ErrOutsideRoot)
		}
	}
	return nil
}

// checkRec refuses a v2 record whose fields name another home or project than
// the caller's: a project manifest can come from a cloned repo.
func checkRec(rec *roleRec, home, sd string) error {
	if rec.Home != "" && rec.Home != home {
		return fmt.Errorf("record names home %s, not %s: %w", rec.Home, home, ErrOutsideRoot)
	}
	if rec.Project != "" && rec.Project != filepath.Dir(sd) {
		return fmt.Errorf("record names project %s, not %s: %w", rec.Project, filepath.Dir(sd), ErrBadActivation)
	}
	if recLevel(rec.Activation) == LevelProject && sd == filepath.Join(home, stateDir) {
		return fmt.Errorf("a project activation cannot be recorded in the global state dir %s: %w", sd, ErrBadActivation)
	}
	return nil
}

// checkV2 validates the v2 fields of a plan.
func checkV2(p plan.Plan) error {
	if err := checkPath(p.StateDir); err != nil {
		return fmt.Errorf("state dir: %w", err)
	}
	if p.Owner == "" || p.Owner == userOwner {
		return fmt.Errorf("owner %q: %w", p.Owner, ErrBadOwner)
	}
	a := p.Activation
	if a == nil {
		return checkRoot(p.Root, p.StateDir)
	}
	switch a.Level {
	case LevelGlobal, LevelSession:
	case LevelProject:
		if p.Scope.Global {
			return fmt.Errorf("a project activation needs a project scope: %w", ErrBadActivation)
		}
		if err := checkPath(p.Scope.Base); err != nil {
			return fmt.Errorf("project: %w", err)
		}
		if err := checkPath(p.Scope.Home); err != nil {
			return fmt.Errorf("home: %w", err)
		}
		if p.StateDir != filepath.Join(p.Scope.Base, stateDir) {
			return fmt.Errorf("a project activation needs the state dir %s: %w", filepath.Join(p.Scope.Base, stateDir), ErrBadActivation)
		}
		if globalDirOf(a.Level, p.Scope.Home) == p.StateDir {
			return fmt.Errorf("a project activation needs its own state dir: %w", ErrBadActivation)
		}
	default:
		return fmt.Errorf("level %q: %w", a.Level, ErrBadActivation)
	}
	return checkRoot(p.Root, p.StateDir)
}

// wfTargets are the paths to read for one workflow file.
func wfTargets(home, path string) []target {
	return []target{
		{path: path, base: home, skipBase: true},
		{path: manifestPath(filepath.Dir(path)), base: home, skipBase: true},
	}
}

// Apply writes the plan into its scope.
func Apply(ctx context.Context, p plan.Plan, opts Options) (Result, error) {
	root := p.Root
	if err := checkPath(root); err != nil {
		return Result{}, fmt.Errorf("root: %w", err)
	}
	v2 := p.StateDir != ""
	role, mp, base := p.Role, manifestPath(root), root
	if v2 {
		if err := checkV2(p); err != nil {
			return Result{}, err
		}
		role, mp, base = p.Owner, v2ManifestPath(p.StateDir), p.StateDir
	}
	seen := map[string]bool{}
	check := func(path string, err error) error {
		if err != nil {
			return err
		}
		c := filepath.Clean(path)
		if seen[c] {
			return fmt.Errorf("%s: %w", path, errDuplicatePath)
		}
		seen[c] = true
		return nil
	}
	for _, f := range p.Files {
		if err := check(f.Path, underRoot(root, f.Path)); err != nil {
			return Result{}, err
		}
	}
	for _, m := range p.Merges {
		if err := check(m.Path, underRoot(root, m.Path)); err != nil {
			return Result{}, err
		}
	}
	for _, d := range p.OwnDirs {
		if err := underRoot(root, d); err != nil {
			return Result{}, fmt.Errorf("own dir: %w", err)
		}
	}
	if w := p.Workflow; w != nil {
		if err := check(w.Path, underHome(p.Scope.Home, w.Path)); err != nil {
			return Result{}, err
		}
		if err := checkWorkflowDir(p.Scope.Home, p.StateDir, w.Path); err != nil {
			return Result{}, err
		}
		wmp := manifestPath(filepath.Dir(w.Path))
		ws, err := readSnap(wfTargets(p.Scope.Home, w.Path))
		if err != nil {
			return Result{}, err
		}
		if err := checkBeside(wmp, ws[wmp]); err != nil {
			return Result{}, err
		}
	}
	old, err := readManifestAt(mp, base, v2)
	if err != nil {
		return Result{}, err
	}
	var mv *takeover
	var moved []movedRec
	if v2 {
		if mv, err = prove(old, role, p.Scope.Home, p.StateDir); err != nil {
			return Result{}, err
		}
		moved = mv.apply(old)
	}
	if v2 && old.Roles[role] != nil {
		if err := checkRec(old.Roles[role], p.Scope.Home, p.StateDir); err != nil {
			return Result{}, err
		}
	}
	if v2 {
		if err := checkNesting(old, role, root); err != nil {
			return Result{}, err
		}
	}
	if opts.afterManifestRead != nil {
		opts.afterManifestRead()
	}
	ts := []target{{path: mp, base: base}}
	for _, d := range p.OwnDirs {
		ours := old.Roles[role] != nil && hasFileUnder(old.Roles[role], root, d)
		ts = append(ts, target{path: d, base: root, dir: true, ours: ours})
	}
	for _, f := range p.Files {
		ts = append(ts, target{path: f.Path, base: root})
	}
	for _, m := range p.Merges {
		ts = append(ts, target{path: m.Path, base: root})
	}
	j := job{root: root, state: p.StateDir}
	if v2 {
		for _, gd := range projectDirs(p, old.Roles[role]) {
			ts = append(ts, target{path: v2ManifestPath(gd), base: gd})
			j.before = append(j.before, gd)
		}
	}
	if r := old.Roles[role]; r != nil {
		wfHome := r.Home
		if v2 {
			wfHome = p.Scope.Home
		}
		for rel := range r.Files {
			if abs, ok := absRel(root, rel); ok {
				ts = append(ts, target{path: abs, base: root})
			}
		}
		for _, m := range r.Merges {
			if abs, ok := absRel(root, m.Path); ok {
				ts = append(ts, target{path: abs, base: root})
			}
		}
		if r.Workflow != "" && (p.Workflow == nil || p.Workflow.Path != r.Workflow) && underHome(wfHome, r.Workflow) == nil {
			ts = append(ts, wfTargets(wfHome, r.Workflow)...)
			j.wfDirs = append(j.wfDirs, filepath.Dir(r.Workflow))
		}
	}
	ts = mv.targets(ts, &j, moved)
	if w := p.Workflow; w != nil {
		ts = append(ts, wfTargets(p.Scope.Home, w.Path)...)
		ts = append(ts, recordTargets(p.Scope.Home, w.Path)...)
		j.wfDirs = append(j.wfDirs, filepath.Dir(w.Path))
	}
	j.targets = ts
	j.compute = func(s snapshot) (*outcome, error) { return computeApply(p, root, mp, mv, s, opts.noExecBit) }
	return run(ctx, j, opts)
}

// projectDirs lists the global state directory a plan's project activation, or
// the one its owner had before, is listed in.
func projectDirs(p plan.Plan, old *roleRec) []string {
	var out []string
	if gd := globalDirOf(planLevel(p.Activation), p.Scope.Home); gd != "" {
		out = append(out, gd)
	}
	if old != nil {
		if gd := globalDirOf(recLevel(old.Activation), p.Scope.Home); gd != "" && !slices.Contains(out, gd) {
			out = append(out, gd)
		}
	}
	return out
}

// syncProject makes the global manifest in gd list each of projs exactly when
// some record of man holds a project activation for it, in one write.
func syncProject(c *collector, man *manifest, gd string, projs ...string) {
	gmp := v2ManifestPath(gd)
	cur := c.get(gmp)
	gm, err := decodeManifest(cur, true)
	if err != nil {
		c.conflict(gmp, err.Error())
		return
	}
	changed := false
	for _, proj := range projs {
		want := false
		for _, r := range man.Roles {
			if r.Activation != nil && r.Activation.Level == LevelProject && r.Project == proj {
				want = true
			}
		}
		if slices.Contains(gm.projects, proj) == want {
			continue
		}
		changed = true
		if want {
			gm.projects = append(gm.projects, proj)
			sort.Strings(gm.projects)
		} else {
			gm.projects = slices.DeleteFunc(gm.projects, func(x string) bool { return x == proj })
		}
	}
	if !changed {
		return
	}
	if len(gm.Roles) == 0 && len(gm.projects) == 0 {
		if cur.exists {
			c.out.ops = append(c.out.ops, op{path: gmp, remove: true})
			c.out.cleanup = append(c.out.cleanup, gd)
		}
		return
	}
	c.out.ops = append(c.out.ops, op{path: gmp, data: encodeManifest(gm)})
}

// collector gathers conflicts and actions while a plan is computed, and
// refuses, as a conflict, any path the snapshot does not hold.
type collector struct {
	snap      snapshot
	conflicts []Conflict
	out       *outcome
}

func (c *collector) conflict(path, reason string) {
	c.conflicts = append(c.conflicts, Conflict{path, reason})
}

func (c *collector) act(path, kind string) { c.out.actions = append(c.out.actions, Action{path, kind}) }

func (c *collector) get(path string) fstate {
	s, ok := c.snap[path]
	if !ok {
		c.conflict(path, "recorded or planned after it was read; run again")
	}
	return s
}

// wfEditor edits the manifests of the workflow directories a run touches.
type wfEditor struct {
	*collector
	root, role string
	mans       map[string]*wfManifest // by directory; nil when unreadable
	dirty      map[string]bool        // directories a drop or add changed
	inUse      *WorkflowInUseError    // why add refused to replace a file
}

func (w *wfEditor) man(dir string) *wfManifest {
	if m, ok := w.mans[dir]; ok {
		return m
	}
	wmp := manifestPath(dir)
	m, err := decodeWf(w.get(wmp))
	if err != nil {
		w.conflict(wmp, err.Error())
		m = nil
	}
	w.mans[dir] = m
	return m
}

// drop removes this role's reference to the workflow at path, and the file
// itself when it was the last reference and is unmodified.
func (w *wfEditor) drop(path string) {
	dir, name := filepath.Dir(path), filepath.Base(path)
	if !w.get(manifestPath(dir)).exists {
		return
	}
	wm := w.man(dir)
	if wm == nil {
		return
	}
	if !containsRef(wm.Refs, wfRef{Name: name, Root: w.root, Role: w.role}) {
		return // not this record's manifest: leave it alone
	}
	w.dirty[dir] = true
	var refs []wfRef
	left := false
	for _, r := range wm.Refs {
		if r.Name == name && r.Root == w.root && r.Role == w.role {
			continue
		}
		if r.Name == name {
			left = true
		}
		refs = append(refs, r)
	}
	wm.Refs = refs
	cur := w.get(path)
	switch {
	case left:
		w.act(path, KindUnchanged)
	case !cur.exists:
		delete(wm.Files, name)
	case hashHex(cur.data) != wm.Files[name]:
		w.conflict(path, "workflow file modified since rig-crew wrote it")
	default:
		delete(wm.Files, name)
		w.act(path, KindRemove)
		w.out.ops = append(w.out.ops, op{path: path, remove: true})
	}
}

// add makes the workflow file exist and records this role's reference to it.
// home and v2 are the plan's: they decide who else stops an update.
func (w *wfEditor) add(wf *plan.WorkflowFile, home string, v2 bool) {
	dir, name := filepath.Dir(wf.Path), filepath.Base(wf.Path)
	wm := w.man(dir)
	if wm == nil {
		return
	}
	w.dirty[dir] = true
	cur := w.get(wf.Path)
	ownHash, own := wm.Files[name]
	var kind string
	switch {
	case !cur.exists:
		kind = KindCreate
	case own && hashHex(cur.data) != ownHash:
		w.conflict(wf.Path, "workflow file modified since rig-crew wrote it")
	case bytesEq(cur.data, wf.Data) && own:
		kind = KindUnchanged
	case bytesEq(cur.data, wf.Data):
		kind = KindAdopt
	case own:
		if users := w.inUseBy(wm, name, home, v2); len(users) > 0 {
			w.inUse = &WorkflowInUseError{Path: wf.Path, Users: users}
			return
		}
		kind = KindUpdate
	default:
		w.conflict(wf.Path, "workflow file exists and differs")
	}
	if kind == "" {
		return
	}
	w.act(wf.Path, kind)
	if kind == KindCreate || kind == KindUpdate {
		w.out.ops = append(w.out.ops, op{path: wf.Path, data: wf.Data})
	}
	wm.Files[name] = hashHex(wf.Data)
	ref := wfRef{Name: name, Root: w.root, Role: w.role}
	if !containsRef(wm.Refs, ref) {
		wm.Refs = append(wm.Refs, ref)
	}
	sortRefs(wm.Refs)
}

// flush writes each edited workflow manifest, or removes it with its state
// directory when nothing references it any more.
func (w *wfEditor) flush() {
	var dirs []string
	for d := range w.mans {
		if w.dirty[d] {
			dirs = append(dirs, d)
		}
	}
	sort.Strings(dirs)
	for _, d := range dirs {
		wm, wmp := w.mans[d], manifestPath(d)
		if wm == nil {
			continue
		}
		cur := w.snap[wmp]
		if len(wm.Files) == 0 && len(wm.Refs) == 0 {
			if cur.exists {
				w.out.ops = append(w.out.ops, op{path: wmp, remove: true})
				w.out.cleanup = append(w.out.cleanup, filepath.Dir(wmp))
			}
			continue
		}
		if nb := encodeJSON(wm); !cur.exists || !bytesEq(nb, cur.data) {
			w.out.ops = append(w.out.ops, op{path: wmp, data: nb})
		}
	}
}

// dropMerge removes the entries role recorded in one settings file, as
// Uninstall does: entries another role also recorded stay, and a file the
// install created is deleted once only empty objects and arrays remain.
func dropMerge(c *collector, man *manifest, role string, mr mergeRec, abs string) {
	keep := map[string]bool{}
	createdAny := mr.Created
	var rest []string
	for name, r := range man.Roles {
		if name == role || !man.peer(r) {
			continue
		}
		if o := findMerge(r, mr.Path); o != nil {
			rest = append(rest, name)
			for _, e := range o.Entries {
				keep[e.id()] = true
			}
			createdAny = createdAny || o.Created
		}
	}
	if mr.Created && len(rest) > 0 {
		sort.Strings(rest)
		findMerge(man.Roles[rest[0]], mr.Path).Created = true
	}
	cur := c.get(abs)
	if !cur.exists {
		return
	}
	res := removeMerge(cur, &mr, keep, createdAny && len(rest) == 0)
	switch {
	case res.conflict != "":
		c.conflict(abs, res.conflict)
	case res.del:
		c.act(abs, KindRemove)
		c.out.ops = append(c.out.ops, op{path: abs, remove: true})
		c.out.prune = append(c.out.prune, abs)
	case res.changed:
		c.act(abs, KindUnmerge)
		c.out.ops = append(c.out.ops, op{path: abs, data: res.data})
	default:
		c.act(abs, KindUnchanged)
	}
}

func sortedKeys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// hasFileUnder reports whether r records a file under the folder d.
func hasFileUnder(r *roleRec, root, d string) bool {
	prefix := relSlash(root, d) + "/"
	return slices.ContainsFunc(sortedKeys(r.Files), func(rel string) bool { return strings.HasPrefix(rel, prefix) })
}

func computeApply(p plan.Plan, root, mpath string, mv *takeover, snap snapshot, noExecBit bool) (*outcome, error) {
	v2 := p.StateDir != ""
	role := p.Role
	if v2 {
		role = p.Owner
	}
	out := &outcome{root: root}
	c := &collector{snap: snap, out: out}
	man, err := decodeManifest(c.get(mpath), v2)
	if err != nil {
		return nil, conflictsErr([]Conflict{{mpath, err.Error()}})
	}
	man.root = root
	moved, err := mv.again(c, man)
	if err != nil {
		return nil, err
	}
	asMoved := encodeManifest(man) // before anything else changes it
	old := man.Roles[role]
	if old == nil {
		old = &roleRec{}
	}
	if w := p.Workflow; w != nil {
		// Again here: a manifest may have been created since the pre-check.
		wmp := manifestPath(filepath.Dir(w.Path))
		if err := checkBeside(wmp, c.get(wmp)); err != nil {
			return nil, err
		}
	}
	if v2 {
		// Again here: another owner may have been recorded since the pre-check.
		if err := checkNesting(man, role, root); err != nil {
			return nil, err
		}
		if err := checkRec(old, p.Scope.Home, p.StateDir); err != nil {
			return nil, err
		}
	}
	if v2 && old.Root != "" && old.Root != root {
		return nil, conflictsErr([]Conflict{{mpath, fmt.Sprintf("owner %s is recorded under root %s", role, old.Root)}})
	}
	nr := &roleRec{Files: map[string]string{}}

	// A folder is ours only when this owner's record has a file under it.
	for _, d := range p.OwnDirs {
		cur := c.get(d)
		// cur.dir is false if the record read before the snapshot had nothing there.
		if cur.exists && !(cur.dir && hasFileUnder(old, root, d)) {
			c.conflict(d, "is already there and is not part of this activation; move it away, then run again")
		}
	}
	inPlan := map[string]bool{}
	execBits := !noExecBit && runtime.GOOS != "windows"
	for _, f := range p.Files {
		rel := relSlash(root, f.Path)
		inPlan[rel] = true
		cur := c.get(f.Path)
		ownHash, own := old.Files[rel]
		others := owners(man, role, rel)
		// The bit is only ever added; the record holds the content alone.
		addBit := f.Executable && execBits && (!cur.exists || cur.mode&0o100 == 0)
		var kind string
		switch {
		case !cur.exists:
			kind = KindCreate
		case own && hashHex(cur.data) != ownHash:
			c.conflict(f.Path, "modified since rig-crew wrote it")
		case bytesEq(cur.data, f.Data) && own && addBit:
			kind = KindUpdate
		case bytesEq(cur.data, f.Data) && own:
			kind = KindUnchanged
		case bytesEq(cur.data, f.Data):
			kind = KindAdopt
		case own && len(others) == 0:
			kind = KindUpdate
		case len(others) > 0:
			c.conflict(f.Path, fmt.Sprintf("also owned by role %s and differs", others[0]))
		default:
			c.conflict(f.Path, "exists and differs from what rig-crew would write")
		}
		if kind == "" {
			continue
		}
		nr.Files[rel] = hashHex(f.Data)
		c.act(f.Path, kind)
		if kind == KindCreate || kind == KindUpdate || (kind == KindAdopt && addBit) {
			out.ops = append(out.ops, op{path: f.Path, data: f.Data, exec: addBit})
		}
	}
	first := len(out.ops)
	for _, rel := range sortedKeys(old.Files) {
		abs, ok := absRel(root, rel)
		if !ok {
			c.conflict(mpath, fmt.Sprintf("manifest lists %q, which is not a path under the root", rel))
			continue
		}
		if inPlan[rel] || len(owners(man, role, rel)) > 0 {
			continue // still in the plan, or shared: only our record goes
		}
		cur := c.get(abs)
		switch {
		case !cur.exists:
			out.prune = append(out.prune, abs) // a kill leaves its folders
		case hashHex(cur.data) != old.Files[rel]:
			c.conflict(abs, "modified since rig-crew wrote it")
		default:
			c.act(abs, KindRemove)
			out.ops = append(out.ops, op{path: abs, remove: true})
			out.prune = append(out.prune, abs)
		}
	}
	marksLast(out.ops[first:])

	planned := map[string]bool{}
	for _, m := range p.Merges {
		rel := relSlash(root, m.Path)
		planned[rel] = true
		var others []*mergeRec
		for name, r := range man.Roles {
			if name != role && man.peer(r) {
				if mr := findMerge(r, rel); mr != nil {
					others = append(others, mr)
				}
			}
		}
		res := applyMerge(c.get(m.Path), m, rel, findMerge(old, rel), others)
		if res.conflict != "" {
			c.conflict(m.Path, res.conflict)
			continue
		}
		nr.Merges = append(nr.Merges, res.rec)
		switch {
		case res.changed && res.added:
			c.act(m.Path, KindMerge)
			out.ops = append(out.ops, op{path: m.Path, data: res.data})
		case res.changed:
			c.act(m.Path, KindUnmerge)
			out.ops = append(out.ops, op{path: m.Path, data: res.data})
		case res.dropped:
			c.act(m.Path, KindUnmerge)
		case !sameRec(findMerge(old, rel), res.rec):
			c.act(m.Path, KindAdopt)
		default:
			c.act(m.Path, KindUnchanged)
		}
	}
	for _, mr := range old.Merges {
		if planned[mr.Path] {
			continue
		}
		abs, ok := absRel(root, mr.Path)
		if !ok {
			c.conflict(mpath, fmt.Sprintf("manifest lists %q, which is not a path under the root", mr.Path))
			continue
		}
		dropMerge(c, man, role, mr, abs)
	}
	sort.Slice(nr.Merges, func(i, j int) bool { return nr.Merges[i].Path < nr.Merges[j].Path })

	w := &wfEditor{collector: c, root: root, role: role, mans: map[string]*wfManifest{}, dirty: map[string]bool{}}
	mv.follow(w, moved)
	if old.Workflow != "" && (p.Workflow == nil || p.Workflow.Path != old.Workflow) {
		wfHome := old.Home
		if v2 {
			wfHome = p.Scope.Home
		}
		if err := underHome(wfHome, old.Workflow); err != nil {
			c.conflict(old.Workflow, "recorded workflow reference is not valid: "+err.Error())
		} else {
			w.drop(old.Workflow)
		}
	}
	if p.Workflow != nil {
		w.add(p.Workflow, p.Scope.Home, v2)
		nr.Workflow, nr.Home = p.Workflow.Path, p.Scope.Home
	}
	w.flush()
	man.Roles[role] = nr
	if v2 {
		nr.Root, nr.Harness, nr.Home = root, p.Harness, p.Scope.Home
		nr.UserFiles = old.UserFiles
		if a := p.Activation; a != nil {
			nr.Activation = &actRec{Harness: a.Harness, Level: a.Level, Profiles: a.Profiles, Packs: a.Packs}
			if a.Level == LevelProject {
				nr.Project = filepath.Dir(p.StateDir)
			}
		}
		for _, gd := range projectDirs(p, old) {
			syncProject(c, man, gd, mv.projects(filepath.Dir(p.StateDir))...)
		}
	}

	if len(c.conflicts) > 0 {
		return nil, conflictsErr(c.conflicts)
	}
	if w.inUse != nil {
		return nil, w.inUse
	}
	if nb := encodeManifest(man); !snap[mpath].exists || !bytesEq(nb, snap[mpath].data) {
		out.ops = append(out.ops, op{path: mpath, data: nb})
	}
	mv.recordFirst(out, mpath, asMoved)
	return out, nil
}

// Uninstall removes exactly what the role's manifest entry records.
func Uninstall(ctx context.Context, root, role string, opts Options) (Result, error) {
	if err := checkPath(root); err != nil {
		return Result{}, fmt.Errorf("root: %w", err)
	}
	return removeRec(ctx, root, "", "", role, opts)
}

// Remove deletes exactly one owner's record from the v2 manifest in stateDir:
// its files, merged entries and workflow reference, as Uninstall does for a role.
// home is the caller's home: no global path comes from the record.
func Remove(ctx context.Context, home, stateDir, owner string, opts Options) (Result, error) {
	if err := checkPath(home); err != nil {
		return Result{}, fmt.Errorf("home: %w", err)
	}
	if err := checkPath(stateDir); err != nil {
		return Result{}, fmt.Errorf("state dir: %w", err)
	}
	if owner == "" || owner == userOwner {
		return Result{}, fmt.Errorf("owner %q: %w", owner, ErrBadOwner)
	}
	return removeRec(ctx, "", home, stateDir, owner, opts)
}

// removeRec serves Uninstall (sd empty, root given) and Remove (root read from the record).
func removeRec(ctx context.Context, root, home, sd, role string, opts Options) (Result, error) {
	v2 := sd != ""
	mp, base, where := manifestPath(root), root, root
	if v2 {
		mp, base, where = v2ManifestPath(sd), sd, sd
	}
	man, err := readManifestAt(mp, base, v2)
	if err != nil {
		return Result{}, err
	}
	var mv *takeover
	var moved []movedRec
	if v2 {
		if mv, err = prove(man, role, home, sd); err != nil {
			return Result{}, err
		}
		moved = mv.apply(man)
	}
	rec := man.Roles[role]
	if rec == nil {
		return Result{}, fmt.Errorf("%s in %s: %w", role, where, ErrNotInstalled)
	}
	wfHome := rec.Home
	if v2 {
		if err := checkRec(rec, home, sd); err != nil {
			return Result{}, err
		}
		if err := checkRoot(rec.Root, sd); err != nil {
			return Result{}, err
		}
		if err := checkPath(rec.Root); err != nil {
			return Result{}, fmt.Errorf("root: %w", err)
		}
		root, wfHome = rec.Root, home
	}
	if opts.afterManifestRead != nil {
		opts.afterManifestRead()
	}
	ts := []target{{path: mp, base: base}}
	for rel := range rec.Files {
		if abs, ok := absRel(root, rel); ok {
			ts = append(ts, target{path: abs, base: root})
		}
	}
	for _, m := range rec.Merges {
		if abs, ok := absRel(root, m.Path); ok {
			ts = append(ts, target{path: abs, base: root})
		}
	}
	j := job{root: root, state: sd}
	if gd := globalDirOf(recLevel(rec.Activation), home); v2 && gd != "" {
		ts = append(ts, target{path: v2ManifestPath(gd), base: gd})
		j.before = []string{gd}
	}
	if rec.Workflow != "" && underHome(wfHome, rec.Workflow) == nil {
		ts = append(ts, wfTargets(wfHome, rec.Workflow)...)
		j.wfDirs = []string{filepath.Dir(rec.Workflow)}
	}
	j.targets = mv.targets(ts, &j, moved)
	j.compute = func(s snapshot) (*outcome, error) {
		return computeUninstall(root, role, mp, v2, mv, s, where, home, sd)
	}
	return run(ctx, j, opts)
}

func computeUninstall(root, role, mpath string, v2 bool, mv *takeover, snap snapshot, where, home, sd string) (*outcome, error) {
	out := &outcome{root: root}
	c := &collector{snap: snap, out: out}
	man, err := decodeManifest(c.get(mpath), v2)
	if err != nil {
		return nil, conflictsErr([]Conflict{{mpath, err.Error()}})
	}
	man.root = root
	moved, err := mv.again(c, man)
	if err != nil {
		return nil, err
	}
	asMoved := encodeManifest(man) // before anything else changes it
	rec := man.Roles[role]
	if rec == nil {
		return nil, fmt.Errorf("%s in %s: %w", role, where, ErrNotInstalled)
	}
	wfHome := rec.Home
	if v2 {
		if err := checkRec(rec, home, sd); err != nil {
			return nil, err
		}
		if checkRoot(rec.Root, sd) != nil || rec.Root != root {
			return nil, conflictsErr([]Conflict{{mpath, "record changed since it was read; run again"}})
		}
		wfHome = home
	}

	first := len(out.ops)
	for _, rel := range sortedKeys(rec.Files) {
		abs, ok := absRel(root, rel)
		if !ok {
			c.conflict(mpath, fmt.Sprintf("manifest lists %q, which is not a path under the root", rel))
			continue
		}
		cur := c.get(abs)
		switch {
		case len(owners(man, role, rel)) > 0:
			c.act(abs, KindUnchanged) // another role still owns it
		case !cur.exists:
			out.prune = append(out.prune, abs) // a kill leaves its folders
		case hashHex(cur.data) != rec.Files[rel]:
			c.conflict(abs, "modified since rig-crew wrote it")
		default:
			c.act(abs, KindRemove)
			out.ops = append(out.ops, op{path: abs, remove: true})
			out.prune = append(out.prune, abs)
		}
	}
	marksLast(out.ops[first:])
	for _, mr := range rec.Merges {
		abs, ok := absRel(root, mr.Path)
		if !ok {
			c.conflict(mpath, fmt.Sprintf("manifest lists %q, which is not a path under the root", mr.Path))
			continue
		}
		dropMerge(c, man, role, mr, abs)
	}
	delete(man.Roles, role)
	if gd := globalDirOf(recLevel(rec.Activation), home); v2 && gd != "" {
		syncProject(c, man, gd, mv.projects(filepath.Dir(sd))...)
	}
	w := &wfEditor{collector: c, root: root, role: role, mans: map[string]*wfManifest{}, dirty: map[string]bool{}}
	mv.follow(w, moved)
	if rec.Workflow != "" {
		if err := underHome(wfHome, rec.Workflow); err != nil {
			c.conflict(rec.Workflow, "recorded workflow reference is not valid: "+err.Error())
		} else {
			w.drop(rec.Workflow)
		}
	}
	w.flush()
	if len(c.conflicts) > 0 {
		return nil, conflictsErr(c.conflicts)
	}
	if len(man.Roles) == 0 && len(man.projects) == 0 {
		out.ops = append(out.ops, op{path: mpath, remove: true})
		out.cleanup = append(out.cleanup, filepath.Dir(mpath))
	} else {
		out.ops = append(out.ops, op{path: mpath, data: encodeManifest(man)})
	}
	mv.recordFirst(out, mpath, asMoved)
	return out, nil
}

// prove is the takeover for the record of owner in man, the manifest of the
// state dir sd, or nil where there is no proven move.
func prove(man *manifest, owner, home, sd string) (*takeover, error) {
	gd, dir := filepath.Join(home, stateDir), filepath.Dir(sd)
	r := man.Roles[owner]
	if sd == gd || r == nil || r.Project == "" || r.Project == dir {
		return nil, nil
	}
	g, err := readManifestAt(v2ManifestPath(gd), gd, true)
	if err != nil {
		return nil, err
	}
	t := claim(r, home, dir, g.projects)
	if t == nil {
		return nil, nil
	}
	if there, err := recordThere(t.from); err != nil || there {
		return nil, err
	}
	t.own = owner
	return t, nil
}

// movedRec is one record that a takeover moves.
type movedRec struct{ owner, from, to, workflow string }

// apply moves every record of man that fits, so that none is left naming the
// folder while the others have moved.
func (t *takeover) apply(man *manifest) []movedRec {
	if t == nil {
		return nil
	}
	var out []movedRec
	for _, name := range sortedKeys(man.Roles) {
		if r := man.Roles[name]; t.fits(r) {
			from := r.Root
			t.move(r)
			wf := r.Workflow
			// Another harness's record may name any path, so only a file in the
			// folder of workflows is read.
			if name != t.own && filepath.Dir(wf) != filepath.Join(t.home, ".rig", "workflows") {
				wf = ""
			}
			out = append(out, movedRec{name, from, r.Root, wf})
		}
	}
	return out
}

func (t *takeover) oldRecord() string { return v2ManifestPath(filepath.Join(t.from, stateDir)) }

// targets adds what a takeover rests on and writes: the old record, which must
// stay away, and the workflow references of the moved records.
func (t *takeover) targets(ts []target, j *job, moved []movedRec) []target {
	if t == nil {
		return ts
	}
	ts = append(ts, target{path: t.oldRecord(), base: t.from})
	for _, m := range moved {
		if m.workflow != "" && underHome(t.home, m.workflow) == nil {
			ts = append(ts, wfTargets(t.home, m.workflow)...)
			j.wfDirs = append(j.wfDirs, filepath.Dir(m.workflow))
		}
	}
	return ts
}

// again proves the move on what the run read, and applies it to man.
func (t *takeover) again(c *collector, man *manifest) ([]movedRec, error) {
	if t == nil {
		return nil, nil
	}
	gmp := v2ManifestPath(filepath.Join(t.home, stateDir))
	g, err := decodeManifest(c.get(gmp), true)
	if err != nil {
		return nil, conflictsErr([]Conflict{{gmp, err.Error()}})
	}
	if !slices.Contains(g.projects, t.from) || c.get(t.oldRecord()).exists {
		return nil, conflictsErr([]Conflict{{t.oldRecord(), "the move of this project changed while installing; run again"}})
	}
	return t.apply(man), nil
}

// follow points the workflow references of the moved records at their new roots.
func (t *takeover) follow(w *wfEditor, moved []movedRec) {
	for _, m := range moved {
		if m.workflow == "" || underHome(t.home, m.workflow) != nil {
			continue
		}
		dir := filepath.Dir(m.workflow)
		if !w.get(manifestPath(dir)).exists {
			continue
		}
		wm := w.man(dir)
		if wm == nil {
			continue
		}
		var refs []wfRef
		for _, r := range wm.Refs {
			if r.Root == m.from && r.Role == m.owner {
				r.Root, w.dirty[dir] = m.to, true
			}
			if !containsRef(refs, r) {
				refs = append(refs, r)
			}
		}
		sortRefs(refs)
		wm.Refs = refs
	}
}

// projects are the entries of the global list that a run on dir may change.
func (t *takeover) projects(dir string) []string {
	if t == nil {
		return []string{dir}
	}
	return []string{dir, t.from}
}

// recordFirst ends a takeover with the record, moved and otherwise as it was,
// then the list, then the record the run makes; a kill may leave the old folder
// listed. Without the first write a kill could leave a record of a folder that
// is off the list. The final record cannot go first: a rerun of use --off would
// find none of its own and never list D for the other harness.
func (t *takeover) recordFirst(out *outcome, mpath string, asMoved []byte) {
	if t == nil {
		return
	}
	gmp := v2ManifestPath(filepath.Join(t.home, stateDir))
	rank := func(o op) int {
		switch o.path {
		case gmp:
			return 1
		case mpath:
			return 2
		}
		return 0
	}
	slices.SortStableFunc(out.ops, func(a, b op) int { return rank(a) - rank(b) })
	i := slices.IndexFunc(out.ops, func(o op) bool { return rank(o) > 0 })
	if i < 0 {
		i = len(out.ops)
	}
	out.ops = slices.Insert(out.ops, i, op{path: mpath, data: asMoved})
}

// marksLast puts the removals of the engine's own .rig-crew- files after the
// others, so that after a kill a copy still has its mark.
func marksLast(removals []op) {
	mark := func(o op) int {
		if strings.HasPrefix(filepath.Base(o.path), ".rig-crew-") {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(removals, func(a, b op) int { return mark(a) - mark(b) })
}

func bytesEq(a, b []byte) bool { return string(a) == string(b) }

func sameRec(a *mergeRec, b mergeRec) bool {
	if a == nil {
		return len(b.Entries) == 0
	}
	return string(encodeJSON(*a)) == string(encodeJSON(b))
}

func containsRef(rs []wfRef, r wfRef) bool {
	for _, x := range rs {
		if x == r {
			return true
		}
	}
	return false
}

func sortRefs(rs []wfRef) {
	sort.Slice(rs, func(i, j int) bool {
		a, b := rs[i], rs[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Root != b.Root {
			return a.Root < b.Root
		}
		return a.Role < b.Role
	})
}
