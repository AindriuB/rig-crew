package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/model"
	"github.com/AindriuB/rig-crew/internal/plan"
	"github.com/AindriuB/rig-crew/internal/rigcli"
)

// ownState is rig-crew's own folder under the home.
const ownState = ".rig-crew"

// hasRole reports whether args ask for the v1 --role form.
func hasRole(args []string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		n, _, _ := strings.Cut(strings.TrimPrefix(a, "-"), "=")
		return strings.HasPrefix(a, "-") && (n == "role" || n == "-role")
	})
}

// parseMixed parses flags that may come before, between or after the names.
func parseMixed(f *flag.FlagSet, args []string) ([]string, bool) {
	var names []string
	for {
		if f.Parse(args) != nil {
			return nil, false
		}
		if f.NArg() == 0 {
			return names, true
		}
		names = append(names, f.Arg(0))
		args = f.Args()[1:]
	}
}

// failer prints an error of one command and gives the exit code.
func failer(name string, stderr io.Writer) func(error) int {
	return func(err error) int {
		fmt.Fprintf(stderr, "rig-crew %s: %s\n", name, errText(err))
		return 1
	}
}

// homeOf resolves the home directory, saying so on failure.
func homeOf(name string, d deps, stderr io.Writer) (string, bool) {
	home, err := d.HomeDir()
	if err != nil {
		fmt.Fprintf(stderr, "rig-crew %s: cannot find the home directory: %v\n", name, err)
		return "", false
	}
	return home, true
}

// packCmd is the parsed command line of install or uninstall for packs.
type packCmd struct {
	cmdFlags
	names []string
	home  string
	h     harness.Harness
}

// parsePackCmd returns a non-zero exit code when the command cannot go on.
func parsePackCmd(name string, args []string, stderr io.Writer, d deps) (*packCmd, int) {
	c := &packCmd{cmdFlags: *newFlags(name, stderr, true, false, false, true)}
	c.harness = c.fs.String("harness", defaultHarness, "harness name")
	c.fs.Bool("global", false, "use the home directory (the default, and the only choice)")
	c.fs.String("project", "", "refused: packs install in the home directory only")
	names, ok := parseMixed(c.fs, args)
	if !ok {
		return nil, 2
	}
	project := false
	c.fs.Visit(func(f *flag.Flag) { project = project || f.Name == "project" })
	if project {
		fmt.Fprintf(stderr, "rig-crew %s: packs install in your home folder only; to choose packs for a project, run rig-crew use <profile> --project DIR%s\n", name, harnessFlag(*c.harness))
		return nil, 2
	}
	if len(names) == 0 {
		fmt.Fprintf(stderr, "rig-crew %s: name at least one pack\n", name)
		return nil, 2
	}
	for _, n := range names {
		if !slices.Contains(c.names, n) {
			c.names = append(c.names, n)
		}
	}
	if c.home, ok = homeOf(name, d, stderr); !ok {
		return nil, 2
	}
	h, err := d.Registry.Lookup(*c.harness)
	if err != nil {
		return nil, failer(name, stderr)(err)
	}
	c.h = h
	return c, 0
}

// closure lists the named packs and all they require, required packs first.
func closure(c *catalog.Catalog, names []string) ([]model.Pack, error) {
	var out []model.Pack
	seen := map[string]bool{}
	var add func(string) error
	add = func(n string) error {
		if seen[n] {
			return nil
		}
		seen[n] = true
		p, err := c.Pack(n)
		if err != nil {
			return err
		}
		for _, r := range p.Requires {
			if err := add(r); err != nil {
				return err
			}
		}
		out = append(out, p)
		return nil
	}
	for _, n := range names {
		if err := add(n); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// highestMinRig is the highest minRig of packs when one of them is a role pack,
// else "".
func highestMinRig(packs []model.Pack) string {
	if !slices.ContainsFunc(packs, model.Pack.IsRole) {
		return ""
	}
	// The catalog has checked every minRig is x.y.z.
	parts := func(v string) []int {
		var out []int
		for _, s := range strings.Split(v, ".") {
			n, _ := strconv.Atoi(s)
			out = append(out, n)
		}
		return out
	}
	top := ""
	for _, p := range packs {
		if p.MinRig != "" && (top == "" || slices.Compare(parts(p.MinRig), parts(top)) > 0) {
			top = p.MinRig
		}
	}
	return top
}

// results gathers the outcome of several applies or removals.
type results struct{ res install.Result }

func (r *results) add(res install.Result) {
	for _, a := range res.Actions {
		if !slices.Contains(r.res.Actions, a) {
			r.res.Actions = append(r.res.Actions, a)
		}
	}
	r.res.Changed = r.res.Changed || res.Changed
}

func runInstallPacks(ctx context.Context, args []string, stdout, stderr io.Writer, d deps) int {
	cmd, code := parsePackCmd("install", args, stderr, d)
	if code != 0 {
		return code
	}
	fail := failer("install", stderr)
	c, err := loadCatalog(d, cmd.home, *cmd.from)
	if err != nil {
		return fail(err)
	}
	packs, err := closure(c, cmd.names)
	if err != nil {
		return fail(err)
	}
	if need := highestMinRig(packs); need != "" {
		if err := (&rigcli.Client{Runner: d.Rig}).RequireMin(ctx, need); err != nil {
			return fail(err)
		}
	}
	plans, reports, err := packPlans(c, cmd.h, cmd.home, packs)
	if err != nil {
		return fail(err)
	}
	// Dry-run every plan before writing any, so a refusal writes nothing.
	res, err := applyAll(ctx, plans, install.Options{DryRun: true})
	if err == nil && !*cmd.dryRun {
		res, err = applyAll(ctx, plans, install.Options{})
	}
	if err != nil {
		return fail(err)
	}
	return printResult(stdout, stderr, *cmd.json, res, plan.Plan{Reports: reports})
}

// packPlans renders what installing packs writes; each pack's files come before
// its registration.
func packPlans(c *catalog.Catalog, h harness.Harness, home string, packs []model.Pack) ([]plan.Plan, []plan.Report, error) {
	var plans []plan.Plan
	var reports []plan.Report
	for _, p := range packs {
		files, err := h.RenderPack(c, harness.PackRequest{Pack: p, Home: home, HomeFS: os.DirFS(home)})
		if err != nil {
			return nil, nil, err
		}
		reports = addReports(reports, files.Reports...)
		plans = append(plans, files)
		if reg, ok := h.Registration(p.Name, home); ok {
			plans = append(plans, reg)
		}
	}
	return plans, reports, nil
}

// addReports adds each report that is not there yet.
func addReports(to []plan.Report, more ...plan.Report) []plan.Report {
	for _, r := range more {
		if !slices.Contains(to, r) {
			to = append(to, r)
		}
	}
	return to
}

// applyAll applies plans in order.
func applyAll(ctx context.Context, plans []plan.Plan, opts install.Options) (install.Result, error) {
	var all results
	for _, p := range plans {
		res, err := install.Apply(ctx, p, opts)
		if err != nil {
			return all.res, err
		}
		all.add(res)
	}
	return all.res, nil
}

// plannedHome is the home folder with the files of some plans laid over it, so
// that an activation can be rendered before its packs are written.
type plannedHome struct {
	fs.FS
	files map[string]plan.File // by slash path below the home
}

func planned(home string, plans []plan.Plan) (plannedHome, error) {
	out := plannedHome{os.DirFS(home), map[string]plan.File{}}
	for _, p := range plans {
		for _, f := range p.Files {
			rel, err := filepath.Rel(home, f.Path)
			if err != nil {
				return out, err
			}
			out.files[filepath.ToSlash(rel)] = f
		}
	}
	return out, nil
}

// Open gives a planned file the mode a write would leave it with.
func (h plannedHome) Open(name string) (fs.File, error) {
	f, ok := h.files[name]
	if !ok {
		return h.FS.Open(name)
	}
	info := plannedInfo{name: path.Base(name), size: int64(len(f.Data)), mode: 0o644}
	if there, err := fs.Stat(h.FS, name); err == nil {
		info.mode = there.Mode()
	}
	if f.Executable {
		info.mode |= 0o111
	}
	return &plannedFile{*bytes.NewReader(f.Data), info}, nil
}

type plannedFile struct {
	bytes.Reader
	info plannedInfo
}

func (f *plannedFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *plannedFile) Close() error               { return nil }

type plannedInfo struct {
	name string
	size int64
	mode fs.FileMode
}

func (i plannedInfo) Name() string       { return i.name }
func (i plannedInfo) Size() int64        { return i.size }
func (i plannedInfo) Mode() fs.FileMode  { return i.mode }
func (i plannedInfo) ModTime() time.Time { return time.Time{} }
func (i plannedInfo) IsDir() bool        { return false }
func (i plannedInfo) Sys() any           { return nil }

// packOwner gives the pack name of an installed pack's manifest owner.
func packOwner(owner string) (string, bool) {
	rest, ok := strings.CutPrefix(owner, "pack:")
	name, _, _ := strings.Cut(rest, ":")
	return name, ok
}

// removal is one manifest record to remove.
type removal struct {
	stateDir, owner string
	mayBeGone       bool
}

func runUninstallPacks(ctx context.Context, args []string, stdout, stderr io.Writer, d deps) int {
	cmd, code := parsePackCmd("uninstall", args, stderr, d)
	if code != 0 {
		return code
	}
	fail := failer("uninstall", stderr)
	c, err := loadCatalog(d, cmd.home, *cmd.from)
	if err != nil {
		return fail(err)
	}
	st, err := install.ReadState(cmd.home, "")
	if err != nil {
		return fail(err)
	}
	owners := installedPacks(st, cmd.h.Name())
	for _, n := range cmd.names {
		if owners[n] == "" {
			return fail(fmt.Errorf("pack %q is not installed", n))
		}
	}
	blockers, err := removalBlockers(c, st, cmd.h.Name(), cmd.names, slices.Sorted(maps.Keys(owners)))
	if err != nil {
		return fail(err)
	}
	if len(blockers) > 0 {
		return fail(ownLines("nothing removed:\n  " + strings.Join(blockers, "\n  ")))
	}

	// Dependents go before what they require, and each registration before its
	// files.
	order, err := removalOrder(c, cmd.names)
	if err != nil {
		return fail(err)
	}
	var steps []removal
	for _, n := range order {
		if reg, ok := cmd.h.Registration(n, cmd.home); ok {
			steps = append(steps, removal{reg.StateDir, reg.Owner, true})
		}
		steps = append(steps, removal{stateDir: filepath.Join(cmd.home, ownState), owner: owners[n]})
	}
	var dry, done results
	var present []removal
	for _, s := range steps {
		res, err := install.Remove(ctx, cmd.home, s.stateDir, s.owner, install.Options{DryRun: true})
		if s.mayBeGone && errors.Is(err, install.ErrNotInstalled) {
			continue
		}
		if err != nil {
			return fail(err)
		}
		dry.add(res)
		present = append(present, s)
	}
	if *cmd.dryRun {
		return printResult(stdout, stderr, *cmd.json, dry.res, plan.Plan{})
	}
	for _, s := range present {
		res, err := install.Remove(ctx, cmd.home, s.stateDir, s.owner, install.Options{})
		if err != nil {
			return fail(err)
		}
		done.add(res)
	}
	return printResult(stdout, stderr, *cmd.json, done.res, plan.Plan{})
}

// installedPacks maps each pack installed for the harness to its manifest owner.
func installedPacks(st install.State, harnessName string) map[string]string {
	out := map[string]string{}
	for _, p := range st.Packs {
		if n, ok := packOwner(p.Owner); ok && p.Scope == "global" && p.Harness == harnessName {
			out[n] = p.Owner
		}
	}
	return out
}

// removalBlockers says why the named packs of one harness cannot be removed.
func removalBlockers(c *catalog.Catalog, st install.State, harnessName string, names, installed []string) ([]string, error) {
	var out []string
	for _, n := range names {
		for _, a := range activations(st) {
			if a.Harness == harnessName && slices.Contains(a.Packs, n) {
				out = append(out, fmt.Sprintf("pack %q is active %s", n, activeAt(a))+clearHint(a))
			}
		}
	}
	for _, other := range installed {
		if slices.Contains(names, other) {
			continue
		}
		needs, err := closure(c, []string{other})
		if errors.Is(err, catalog.ErrNotFound) {
			out = append(out, fmt.Sprintf("installed pack %q is not in the catalog, so what it requires is unknown; give --from DIR, or uninstall it first or in the same command", other))
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, p := range needs {
			if slices.Contains(names, p.Name) {
				out = append(out, fmt.Sprintf("pack %q is required by installed pack %q", p.Name, other))
			}
		}
	}
	return out, nil
}

// clearHint says how to clear a session record that a killed run left.
func clearHint(a install.ActivationState) string {
	if a.Level != install.LevelSession {
		return ""
	}
	name := strings.TrimPrefix(a.Owner, "session:")
	return "; once that session has ended, run: " + showCommand(offCommand(a.Level, name, a.Harness), "session name or harness", name)
}

// activeAt names the level of an activation, with its project or session.
func activeAt(a install.ActivationState) string {
	switch a.Level {
	case "project":
		return "in project " + showText(a.Project)
	case "session":
		return "in session " + showName(strings.TrimPrefix(a.Owner, "session:"))
	}
	return "globally"
}

// removalOrder sorts names so that a pack comes before the packs it requires. A
// name the catalog no longer holds goes first.
func removalOrder(c *catalog.Catalog, names []string) ([]string, error) {
	var known, order []string
	for _, n := range names {
		_, err := c.Pack(n)
		switch {
		case errors.Is(err, catalog.ErrNotFound):
			order = append(order, n)
		case err != nil:
			return nil, err
		default:
			known = append(known, n)
		}
	}
	packs, err := closure(c, known)
	if err != nil {
		return nil, err
	}
	for _, p := range slices.Backward(packs) {
		if slices.Contains(names, p.Name) {
			order = append(order, p.Name)
		}
	}
	return order, nil
}

func runPack(ctx context.Context, args []string, stdout, stderr io.Writer, d deps) int {
	if len(args) > 0 {
		switch args[0] {
		case "add":
			return runPackAdd(ctx, args[1:], stdout, stderr, d)
		case "list":
			return runPackList(args[1:], stdout, stderr, d)
		}
	}
	fmt.Fprintln(stderr, "usage: rig-crew pack add <dir> [--dry-run] [--json] | pack list [--json]")
	return 2
}

func runPackAdd(ctx context.Context, args []string, stdout, stderr io.Writer, d deps) int {
	f := newFlags("pack add", stderr, false, false, false, true)
	dirs, ok := parseMixed(f.fs, args)
	if !ok {
		return 2
	}
	if len(dirs) != 1 || dirs[0] == "" {
		fmt.Fprintln(stderr, "usage: rig-crew pack add <dir> [--dry-run] [--json]")
		return 2
	}
	home, ok := homeOf("pack add", d, stderr)
	if !ok {
		return 2
	}
	fail := failer("pack add", stderr)
	c, err := loadCatalog(d, home, "")
	if err != nil {
		return fail(err)
	}
	dir, err := filepath.Abs(dirs[0])
	if err != nil {
		return fail(err)
	}
	// A root, unlike os.DirFS, does not follow a link out of the folder, one made after the check included.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fail(fmt.Errorf("pack folder %s: %w", dir, err))
	}
	defer root.Close()
	if err := refuseLinks(root.FS(), dir); err != nil {
		return fail(err)
	}
	pack, files, err := c.ValidatePackDir(root.FS(), filepath.Base(dir))
	if err != nil {
		return fail(fmt.Errorf("pack folder %s: %w", dir, err))
	}
	state := filepath.Join(home, ownState)
	p := plan.Plan{
		Role: pack.Name, Owner: "userpack:" + pack.Name, StateDir: state,
		Scope: plan.Scope{Global: true, Base: home, Home: home},
		Root:  filepath.Join(state, "packs", pack.Name),
	}
	for _, file := range files {
		p.Files = append(p.Files, plan.File{Path: filepath.Join(p.Root, filepath.FromSlash(file.Path)), Data: file.Data, Executable: file.Executable})
	}
	left, err := catalog.LeftOut(root.FS())
	if err != nil {
		return fail(fmt.Errorf("pack folder %s: %w", dir, err))
	}
	res, err := install.Apply(ctx, p, install.Options{DryRun: *f.dryRun})
	if err != nil {
		return fail(err)
	}
	return printResult(stdout, stderr, *f.json, res, plan.Plan{Reports: leftOutReports(pack.Name, left)})
}

// leftOutReports says which files of a pack are not copied, naming at most 20.
func leftOutReports(pack string, left []string) []plan.Report {
	if len(left) == 0 {
		return nil
	}
	const most = 20
	var names []string
	for _, n := range left[:min(len(left), most)] {
		names = append(names, showText(n))
	}
	list := strings.Join(names, ", ")
	if len(left) > most {
		list += fmt.Sprintf(" and %d more", len(left)-most)
	}
	return []plan.Report{{
		Code:    "files-left-out",
		Message: fmt.Sprintf("pack %q: left out %d whose names start with . or _: %s; rename any that the pack needs", pack, len(left), list),
	}}
}

// refuseLinks fails on anything in the pack folder that is not a regular file or a folder.
func refuseLinks(fsys fs.FS, dir string) error {
	return fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return fmt.Errorf("pack folder %s: %w", dir, err)
		case p != "." && d.Name() == ".git": // never copied
			if d.IsDir() {
				return fs.SkipDir
			}
		case d.Type()&fs.ModeSymlink != 0:
			return fmt.Errorf("%s is a symlink; a pack may hold only files and folders", filepath.Join(dir, p))
		case !d.IsDir() && !d.Type().IsRegular():
			return fmt.Errorf("%s is not a regular file or folder", filepath.Join(dir, p))
		}
		return nil
	})
}

type packOut struct {
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Source    string   `json:"source"`
	Installed []string `json:"installed"` // harness names
	InCatalog bool     `json:"inCatalog"`
}

type packListOut struct {
	Packs []packOut `json:"packs"`
}

func runPackList(args []string, stdout, stderr io.Writer, d deps) int {
	f := newFlags("pack list", stderr, false, false, false, false)
	if !f.parse("pack list", args, stderr) {
		return 2
	}
	home, ok := homeOf("pack list", d, stderr)
	if !ok {
		return 2
	}
	fail := failer("pack list", stderr)
	c, err := loadCatalog(d, home, "")
	if err != nil {
		return fail(err)
	}
	st, err := install.ReadState(home, "")
	if err != nil {
		return fail(err)
	}
	installed := map[string][]string{} // harnesses by pack name
	for _, s := range st.Packs {
		if n, ok := packOwner(s.Owner); ok && s.Scope == "global" {
			installed[n] = append(installed[n], s.Harness)
		}
	}
	out := packListOut{Packs: []packOut{}}
	for _, p := range c.Packs() {
		o := packOut{Name: p.Name, Kind: "capability", Source: "catalog", Installed: []string{}, InCatalog: true}
		if p.IsRole() {
			o.Kind = "role"
		}
		// A user pack cannot take a catalog pack's name, so its folder tells.
		_, err := os.Stat(filepath.Join(home, ownState, "packs", p.Name))
		if err == nil {
			o.Source = "user"
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fail(err)
		}
		if at := installed[p.Name]; at != nil {
			o.Installed = at
			delete(installed, p.Name)
		}
		out.Packs = append(out.Packs, o)
	}
	// What is left is installed but not loaded, so its kind and source are unknown.
	for _, n := range slices.Sorted(maps.Keys(installed)) {
		out.Packs = append(out.Packs, packOut{Name: n, Installed: installed[n]})
	}
	if *f.json {
		return printJSON(stdout, out)
	}
	for _, p := range out.Packs {
		at := "not installed"
		if len(p.Installed) > 0 {
			at = showNames(p.Installed)
		}
		if !p.InCatalog {
			fmt.Fprintf(stdout, "%s  not in the catalog  %s\n", showName(p.Name), at)
			continue
		}
		fmt.Fprintf(stdout, "%s  %s  %s  %s\n", p.Name, p.Kind, p.Source, at)
	}
	return 0
}
