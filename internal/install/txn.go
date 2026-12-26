package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
)

// execBits reports that files here have an execute bit; a test turns it off.
var execBits = runtime.GOOS != "windows"

type fstate struct {
	exists bool
	data   []byte
	dir    bool        // folder targets only: a real folder, and ours by the record
	mode   fs.FileMode // files only; a change of it alone is not a change while installing
}

type snapshot map[string]fstate

// target is a path to read, with the directory the symlink check starts from.
// skipBase leaves base itself unchecked (the check starts one component below).
type target struct {
	path, base string
	skipBase   bool
	dir        bool // a folder: only its presence and kind are read
	ours       bool // folder targets only: the owner's record has a file under it
}

type op struct {
	path   string
	data   []byte
	remove bool
	exec   bool // add the execute bit
}

// checkLinks refuses a symlink or junction at any component from base
// (inclusive unless skipBase) down to path.
func checkLinks(base, path string, skipBase bool) error {
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return fmt.Errorf("checking %s: %w", path, err)
	}
	cur := base
	parts := []string{""}
	if skipBase {
		parts = nil
	}
	if rel != "." {
		parts = append(parts, strings.Split(rel, string(filepath.Separator))...)
	}
	for _, p := range parts {
		cur = filepath.Join(cur, p)
		fi, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("checking %s: %w", cur, err)
		}
		if fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return &SymlinkError{Path: cur}
		}
	}
	return nil
}

// isUnder reports whether p is strictly inside one of dirs.
func isUnder(dirs []string, p string) bool {
	return slices.ContainsFunc(dirs, func(d string) bool { return strings.HasPrefix(p, d+string(filepath.Separator)) })
}

// readDirs records the folder targets, parents first, and returns those that
// are there and will be refused. The caller reads no file below one.
func readDirs(s snapshot, ts []target) ([]string, error) {
	dirs := slices.DeleteFunc(slices.Clone(ts), func(t target) bool { return !t.dir })
	slices.SortFunc(dirs, func(a, b target) int { return strings.Compare(a.path, b.path) })
	// opaque are the files and links: not even a folder below one is looked at.
	var blocked, opaque []string
	for _, t := range dirs {
		if isUnder(opaque, t.path) {
			s[t.path] = fstate{}
			continue
		}
		if err := checkLinks(t.base, filepath.Dir(t.path), t.skipBase); err != nil {
			return nil, err
		}
		fi, err := os.Lstat(t.path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			s[t.path] = fstate{}
		case err != nil:
			return nil, fmt.Errorf("checking %s: %w", t.path, err)
		default:
			real := fi.IsDir() && fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) == 0
			s[t.path] = fstate{exists: true, dir: real && t.ours}
			if !real {
				opaque = append(opaque, t.path)
			}
			if !real || !t.ours {
				blocked = append(blocked, t.path)
			}
		}
	}
	return blocked, nil
}

func readSnap(ts []target) (snapshot, error) {
	s := snapshot{}
	blocked, err := readDirs(s, ts)
	if err != nil {
		return nil, err
	}
	for _, t := range ts {
		if t.dir {
			continue
		}
		if isUnder(blocked, t.path) {
			// The folder is refused; reading through it would only fail first.
			s[t.path] = fstate{}
			continue
		}
		if err := checkLinks(t.base, t.path, t.skipBase); err != nil {
			return nil, err
		}
		b, err := os.ReadFile(t.path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			s[t.path] = fstate{}
		case err != nil:
			return nil, fmt.Errorf("reading %s: %w", t.path, err)
		default:
			fi, err := os.Stat(t.path)
			if err != nil {
				return nil, fmt.Errorf("reading %s: %w", t.path, err)
			}
			s[t.path] = fstate{exists: true, data: b, mode: fi.Mode().Perm()}
		}
	}
	return s, nil
}

func diffSnap(a, b snapshot) []Conflict {
	var out []Conflict
	for p, x := range a {
		y := b[p]
		if x.exists != y.exists || x.dir != y.dir || !bytes.Equal(x.data, y.data) {
			out = append(out, Conflict{Path: p, Reason: "changed while installing"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

type undoRec struct {
	path    string
	existed bool
	data    []byte
	mode    fs.FileMode
}

type txn struct {
	opts *Options
	undo []undoRec
	dirs []string // directories this run created, outermost first
}

func (t *txn) mkdirAll(dir string) error {
	var missing []string
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Lstat(d); err == nil {
			break
		}
		missing = append(missing, d)
		if filepath.Dir(d) == d {
			break
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	for i := len(missing) - 1; i >= 0; i-- {
		t.dirs = append(t.dirs, missing[i])
	}
	return nil
}

func writeAtomic(path string, data []byte, mode fs.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".rig-crew-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, mode)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp) // best effort; the write already failed
	}
	return err
}

func (t *txn) apply(o op) error {
	if t.opts.beforeWrite != nil {
		if err := t.opts.beforeWrite(o.path); err != nil {
			return err
		}
	}
	u := undoRec{path: o.path, mode: 0o644}
	if fi, err := os.Stat(o.path); err == nil {
		b, rerr := os.ReadFile(o.path)
		if rerr != nil {
			return fmt.Errorf("reading %s: %w", o.path, rerr)
		}
		u.existed, u.data, u.mode = true, b, fi.Mode().Perm()
	}
	t.undo = append(t.undo, u)
	if o.remove {
		if err := os.Remove(o.path); err != nil {
			return fmt.Errorf("removing %s: %w", o.path, err)
		}
		return nil
	}
	if err := t.mkdirAll(filepath.Dir(o.path)); err != nil {
		return err
	}
	mode := u.mode
	switch {
	case o.exec && !u.existed:
		mode = 0o755
	case o.exec: // whoever may read the file may now run it
		mode |= 0o100 | (mode&0o444)>>2
	}
	if err := writeAtomic(o.path, o.data, mode); err != nil {
		return fmt.Errorf("writing %s: %w", o.path, err)
	}
	return nil
}

// rollback restores every path touched, newest first.
func (t *txn) rollback() error {
	var first error
	for i := len(t.undo) - 1; i >= 0; i-- {
		u := t.undo[i]
		var err error
		if u.existed {
			err = writeAtomic(u.path, u.data, u.mode)
		} else if rerr := os.Remove(u.path); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			err = rerr
		}
		if err != nil && first == nil {
			first = fmt.Errorf("restoring %s: %w", u.path, err)
		}
	}
	return first
}

func (t *txn) removeCreatedDirs() {
	for i := len(t.dirs) - 1; i >= 0; i-- {
		_ = os.Remove(t.dirs[i]) // fails when not empty, which is the point
	}
}

// lock takes the exclusive lock file under dir/.rig-crew.
func (t *txn) lock(dir string) (func(), error) {
	return t.lockState(filepath.Join(dir, stateDir))
}

// lockState takes the exclusive lock file in the state directory sd.
func (t *txn) lockState(sd string) (func(), error) {
	if err := t.mkdirAll(sd); err != nil {
		return nil, err
	}
	lp := filepath.Join(sd, "lock")
	f, err := os.OpenFile(lp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return nil, &LockedError{Path: lp}
	}
	if err != nil {
		return nil, fmt.Errorf("locking %s: %w", lp, err)
	}
	_ = f.Close() // an empty file; closing cannot lose data
	// A failed remove leaves a stale lock; the next run reports it as LockedError naming the path.
	return func() { _ = os.Remove(lp) }, nil
}

type outcome struct {
	actions []Action
	ops     []op
	cleanup []string // directories to remove when empty, after the run
	prune   []string // removed files whose empty parents go too
	root    string
}

// lockDirs lists, in sorted order, the workflow directories some op writes under.
func lockDirs(dirs []string, ops []op) []string {
	var out []string
	for _, d := range dirs {
		for _, o := range ops {
			if strings.HasPrefix(o.path, d+string(filepath.Separator)) {
				out = append(out, d)
				break
			}
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func writesUnder(dir string, ops []op) bool {
	return slices.ContainsFunc(ops, func(o op) bool { return strings.HasPrefix(o.path, dir+string(filepath.Separator)) })
}

type job struct {
	root    string
	state   string   // v2: the state directory; "" is <root>/.rig-crew
	before  []string // v2: state directories locked first, each only when some op writes under it
	wfDirs  []string // workflow directories that may be written
	targets []target
	compute func(snapshot) (*outcome, error)
}

func run(ctx context.Context, j job, opts Options) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	snap, err := readSnap(j.targets)
	if err != nil {
		return Result{}, err
	}
	out, err := j.compute(snap)
	if err != nil {
		return Result{}, err
	}
	res := Result{Actions: out.actions}
	for _, a := range out.actions {
		if a.Kind != KindUnchanged {
			res.Changed = true
		}
	}
	if len(out.ops) > 0 {
		res.Changed = true // a manifest or reference changed even if no path did
	}
	if res.Actions == nil {
		res.Actions = []Action{}
	}
	if opts.DryRun {
		res.Rewritten = map[string][]byte{}
		for _, o := range out.ops {
			if !o.remove {
				res.Rewritten[o.path] = o.data
			}
		}
	}
	if opts.DryRun || len(out.ops) == 0 {
		return res, nil
	}
	tx := &txn{opts: &opts}
	var releases []func()
	fail := func(err error) (Result, error) {
		if rerr := tx.rollback(); rerr != nil {
			err = errors.Join(err, rerr)
		}
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
		tx.removeCreatedDirs()
		return Result{}, err
	}
	for _, sd := range j.before {
		if !writesUnder(sd, out.ops) {
			continue
		}
		r, err := tx.lockState(sd)
		if err != nil {
			return fail(err)
		}
		releases = append(releases, r)
	}
	primary := j.state
	if primary == "" {
		primary = filepath.Join(j.root, stateDir)
	}
	release, err := tx.lockState(primary)
	if err != nil {
		return fail(err)
	}
	releases = append(releases, release)
	for _, d := range lockDirs(j.wfDirs, out.ops) {
		r, err := tx.lock(d)
		if err != nil {
			return fail(err)
		}
		releases = append(releases, r)
	}
	if opts.beforeRecheck != nil {
		opts.beforeRecheck()
	}
	snap2, err := readSnap(j.targets)
	if err != nil {
		return fail(err)
	}
	if c := diffSnap(snap, snap2); len(c) > 0 {
		return fail(&ConflictError{Conflicts: c})
	}
	for _, o := range out.ops {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		if err := tx.apply(o); err != nil {
			return fail(err)
		}
	}
	for i := len(releases) - 1; i >= 0; i-- {
		releases[i]()
	}
	for _, p := range out.prune {
		for d := filepath.Dir(p); d != out.root && strings.HasPrefix(d, out.root); d = filepath.Dir(d) {
			// os.Remove would also delete a file or a link the user put here.
			if fi, err := os.Lstat(d); err != nil || !fi.IsDir() {
				break
			}
			if os.Remove(d) != nil { // not empty: stop
				break
			}
		}
	}
	for _, d := range out.cleanup {
		_ = os.Remove(d) // not empty means something else lives there
	}
	return res, nil
}
