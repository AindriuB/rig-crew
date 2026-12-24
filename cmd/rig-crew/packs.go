package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/model"
	"github.com/AindriuB/rig-crew/internal/plan"
	"github.com/AindriuB/rig-crew/internal/rigcli"
)

// ownState is rig-crew's own folder under the home or a project.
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
		fmt.Fprintf(stderr, "rig-crew %s: %v\n", name, err)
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
	scope plan.Scope
	h     harness.Harness
}

// parsePackCmd returns a non-zero exit code when the command cannot go on.
func parsePackCmd(name string, args []string, stderr io.Writer, d deps) (*packCmd, int) {
	c := &packCmd{cmdFlags: *newFlags(name, stderr, name == "install", false, false, true)}
	c.harness = c.fs.String("harness", "claude", "harness name")
	c.global = c.fs.Bool("global", false, "use the home directory (the default)")
	c.project = c.fs.String("project", "", "use this project directory")
	names, ok := parseMixed(c.fs, args)
	if !ok {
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
	projectSet := false
	c.fs.Visit(func(f *flag.Flag) { projectSet = projectSet || f.Name == "project" })
	if !projectSet && !*c.global {
		*c.global = true
	}
	// A directory that does not resolve is left for scopeOf to report.
	if *c.project != "" {
		if dir, err := realDir(*c.project); err == nil {
			*c.project = dir
		}
	}
	if c.scope, ok = scopeOf(name, &c.cmdFlags, d, stderr); !ok {
		return nil, 2
	}
	// The home as a project would share the global files under another name.
	if !c.scope.Global && sameDir(c.scope.Base, c.scope.Home) {
		fmt.Fprintf(stderr, "rig-crew %s: --project %s is your home directory; use --global\n", name, *c.project)
		return nil, 2
	}
	h, err := d.Registry.Lookup(*c.harness)
	if err != nil {
		return nil, failer(name, stderr)(err)
	}
	c.h = h
	return c, 0
}

// realDir is the absolute path of an existing path with its symlinks followed,
// so that two spellings of a project name it once.
func realDir(path string) (string, error) {
	// Links are followed before Abs, whose cleaning would drop "link/..".
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if p, err = filepath.Abs(p); err != nil {
		return "", err
	}
	// The working directory that Abs adds may hold links too.
	return filepath.EvalSymlinks(p)
}

func sameDir(a, b string) bool {
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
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
	c, err := loadCatalog(d, cmd.scope.Home, *cmd.from)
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
	// Each pack's files come before its registration.
	var plans []plan.Plan
	var reports []plan.Report
	for _, p := range packs {
		files, err := cmd.h.RenderPack(c, harness.PackRequest{Pack: p, Scope: cmd.scope, ScopeFS: os.DirFS(cmd.scope.Base)})
		if err != nil {
			return fail(err)
		}
		for _, r := range files.Reports {
			if !slices.Contains(reports, r) {
				reports = append(reports, r)
			}
		}
		plans = append(plans, files)
		if reg, ok := cmd.h.Registration(p.Name, cmd.scope); ok {
			plans = append(plans, reg)
		}
	}
	// Dry-run every plan before writing any, so a refusal writes nothing.
	var dry, done results
	for _, p := range plans {
		res, err := install.Apply(ctx, p, install.Options{DryRun: true})
		if err != nil {
			return fail(err)
		}
		dry.add(res)
	}
	if *cmd.dryRun {
		return printResult(stdout, stderr, *cmd.json, dry.res, plan.Plan{Reports: reports})
	}
	for _, p := range plans {
		res, err := install.Apply(ctx, p, install.Options{})
		if err != nil {
			return fail(err)
		}
		done.add(res)
	}
	return printResult(stdout, stderr, *cmd.json, done.res, plan.Plan{Reports: reports})
}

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
	scope := cmd.scope
	c, err := loadCatalog(d, scope.Home, "")
	if err != nil {
		return fail(err)
	}
	project, where := "", "globally"
	if !scope.Global {
		project, where = scope.Base, "in project "+scope.Base
	}
	st, err := install.ReadState(scope.Home, project)
	if err != nil {
		return fail(err)
	}
	owners := map[string]string{} // packs installed in this scope
	var installed []string
	for _, p := range st.Packs {
		if n, ok := packOwner(p.Owner); ok && p.Harness == cmd.h.Name() && p.Scope == scope.Name() && p.Project == project {
			owners[n] = p.Owner
			installed = append(installed, n)
		}
	}

	var blockers []string
	for _, n := range cmd.names {
		if owners[n] == "" {
			return fail(fmt.Errorf("pack %q is not installed %s", n, where))
		}
		for _, a := range st.Activations {
			if !slices.Contains(a.Packs, n) {
				continue
			}
			at := "globally"
			if a.Scope == "project" {
				at = "in project " + a.Project
			}
			blockers = append(blockers, fmt.Sprintf("pack %q is active %s", n, at))
		}
		for _, other := range installed {
			if slices.Contains(cmd.names, other) {
				continue
			}
			needs, err := closure(c, []string{other})
			if errors.Is(err, catalog.ErrNotFound) {
				continue // no longer in the catalog, so what it requires is unknown
			} else if err != nil {
				return fail(err)
			}
			if slices.ContainsFunc(needs, func(p model.Pack) bool { return p.Name == n }) {
				blockers = append(blockers, fmt.Sprintf("pack %q is required by installed pack %q", n, other))
			}
		}
	}
	if len(blockers) > 0 {
		return fail(fmt.Errorf("nothing removed:\n  %s", strings.Join(blockers, "\n  ")))
	}

	// Dependents go before what they require, and each registration before its
	// files.
	order, err := removalOrder(c, cmd.names)
	if err != nil {
		return fail(err)
	}
	var steps []removal
	for _, n := range order {
		if reg, ok := cmd.h.Registration(n, scope); ok {
			steps = append(steps, removal{reg.StateDir, reg.Owner, true})
		}
		steps = append(steps, removal{stateDir: filepath.Join(scope.Base, ownState), owner: owners[n]})
	}
	var dry, done results
	var present []removal
	for _, s := range steps {
		res, err := install.Remove(ctx, scope.Home, s.stateDir, s.owner, install.Options{DryRun: true})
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
		res, err := install.Remove(ctx, scope.Home, s.stateDir, s.owner, install.Options{})
		if err != nil {
			return fail(err)
		}
		done.add(res)
	}
	return printResult(stdout, stderr, *cmd.json, done.res, plan.Plan{})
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
	fmt.Fprintln(stderr, "usage: rig-crew pack add <dir> | pack list [--project DIR]")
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
	pack, files, err := c.ValidatePackDir(os.DirFS(dir), filepath.Base(dir))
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
		p.Files = append(p.Files, plan.File{Path: filepath.Join(p.Root, filepath.FromSlash(file.Path)), Data: file.Data})
	}
	res, err := install.Apply(ctx, p, install.Options{DryRun: *f.dryRun})
	if err != nil {
		return fail(err)
	}
	return printResult(stdout, stderr, *f.json, res, plan.Plan{})
}

type installedOut struct {
	Scope   string `json:"scope"`
	Project string `json:"project,omitempty"`
	Harness string `json:"harness"`
}

type packOut struct {
	Name      string         `json:"name"`
	Kind      string         `json:"kind"`
	Source    string         `json:"source"`
	Installed []installedOut `json:"installed"`
}

type packListOut struct {
	Packs    []packOut `json:"packs"`
	Unlisted int       `json:"unlistedProjectInstalls"`
}

func runPackList(args []string, stdout, stderr io.Writer, d deps) int {
	f := newFlags("pack list", stderr, false, false, false, false)
	f.project = f.fs.String("project", "", "also show installs in this project directory")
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
	project := ""
	if *f.project != "" {
		dir, err := realDir(*f.project)
		if err == nil {
			var fi os.FileInfo
			if fi, err = os.Stat(dir); err == nil && !fi.IsDir() {
				err = errors.New("it is a file")
			}
		}
		if err != nil {
			fmt.Fprintf(stderr, "rig-crew pack list: --project %s is not an existing directory: %v\n", *f.project, err)
			return 2
		}
		// The home's own manifest is the global one, already read.
		if !sameDir(dir, home) {
			project = dir
		}
	}
	st, err := install.ReadState(home, project)
	if err != nil {
		return fail(err)
	}
	out := packListOut{Packs: []packOut{}}
	for _, p := range c.Packs() {
		o := packOut{Name: p.Name, Kind: "capability", Source: "catalog", Installed: []installedOut{}}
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
		for _, s := range st.Packs {
			if n, ok := packOwner(s.Owner); ok && n == p.Name {
				o.Installed = append(o.Installed, installedOut{Scope: s.Scope, Project: s.Project, Harness: s.Harness})
			}
		}
		out.Packs = append(out.Packs, o)
	}
	out.Unlisted = unlistedRegistrations(d, home, st, out.Packs)
	if *f.json {
		return printJSON(stdout, out)
	}
	for _, p := range out.Packs {
		var at []string
		for _, i := range p.Installed {
			s := i.Scope
			if i.Project != "" {
				s = i.Project
			}
			at = append(at, s+" ("+i.Harness+")")
		}
		if len(at) == 0 {
			at = []string{"not installed"}
		}
		fmt.Fprintf(stdout, "%s  %s  %s  %s\n", p.Name, p.Kind, p.Source, strings.Join(at, ", "))
	}
	if out.Unlisted > 0 {
		fmt.Fprintf(stdout, "%d install(s) in projects not listed; give --project DIR to see one\n", out.Unlisted)
	}
	return 0
}

// unlistedRegistrations counts the global registrations that belong to none of
// the listed installs: the global manifest records no path for them.
func unlistedRegistrations(d deps, home string, st install.State, packs []packOut) int {
	listed := map[string]bool{}
	for _, p := range packs {
		for _, i := range p.Installed {
			h, err := d.Registry.Lookup(i.Harness)
			if err != nil {
				continue
			}
			scope := plan.Scope{Global: i.Project == "", Base: cmp.Or(i.Project, home), Home: home}
			if reg, ok := h.Registration(p.Name, scope); ok {
				listed[reg.Owner] = true
			}
		}
	}
	n := 0
	for _, s := range st.Packs {
		_, pack := packOwner(s.Owner)
		active := slices.ContainsFunc(st.Activations, func(a install.ActivationState) bool {
			return a.Scope == s.Scope && a.Owner == s.Owner
		})
		// A userpack: record is a copy made by pack add, not a registration.
		if s.Scope == "global" && !pack && !active && !strings.HasPrefix(s.Owner, "userpack:") && !listed[s.Owner] {
			n++
		}
	}
	return n
}
