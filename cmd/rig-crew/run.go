package main

import (
	"bytes"
	"context"
	"encoding/json"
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

	"github.com/AindriuB/rig-crew/internal/activate"
	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/model"
	"github.com/AindriuB/rig-crew/internal/plan"
	"github.com/AindriuB/rig-crew/internal/rigcli"
)

// deps is everything run needs from the outside, so tests can replace it.
type deps struct {
	HomeDir  func() (string, error)
	Content  fs.FS
	Registry *harness.Registry
	Rig      rigcli.Runner
	// Cwd and Stdin are the process's own when nil.
	Cwd   func() (string, error)
	Stdin io.Reader
	// Getenv is os.Getenv when nil.
	Getenv func(string) string
}

const usage = `usage: rig-crew <command> [flags]

commands:
  version    print the version
  list       list roles, harnesses and workflows
  pack       add a pack folder, or list the packs
  profile    create, list and show profiles
  handoff    export a ready team planning item as JSON
  install    install packs (inactive), or a role with --role
  render     show what an install would write, touching nothing
  uninstall  remove installed packs, or a role with --role
  use        activate packs globally or in a project, or --off
  run        start a harness with packs for one session
  status     show installed and active packs
`

func run(ctx context.Context, args []string, stdout, stderr io.Writer, d deps) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	case "version":
		return runVersion(args[1:], stdout, stderr)
	case "handoff":
		return runHandoff(ctx, args[1:], stdout, stderr, d.Rig)
	case "list":
		return runList(args[1:], stdout, stderr, d)
	case "pack":
		return runPack(ctx, args[1:], stdout, stderr, d)
	case "profile":
		return runProfile(ctx, args[1:], stdout, stderr, d)
	case "use":
		return runUse(ctx, args[1:], stdout, stderr, d)
	case "run":
		return runSession(ctx, args[1:], stdout, stderr, d)
	case "status":
		return runStatus(ctx, args[1:], stdout, stderr, d)
	case "install", "render", "uninstall":
		if args[0] == "install" && !hasRole(args[1:]) {
			return runInstallPacks(ctx, args[1:], stdout, stderr, d)
		}
		if args[0] == "uninstall" && !hasRole(args[1:]) {
			return runUninstallPacks(ctx, args[1:], stdout, stderr, d)
		}
		return runRole(ctx, args[0], args[1:], stdout, stderr, d)
	}
	fmt.Fprintf(stderr, "rig-crew: unknown command %q\n%s", args[0], usage)
	return 2
}

// cmdFlags is the flag set of one command.
type cmdFlags struct {
	fs      *flag.FlagSet
	json    *bool
	from    *string
	role    *string
	harness *string
	wf      *string
	global  *bool
	project *string
	dryRun  *bool
}

func newFlags(name string, stderr io.Writer, withFrom, withRole, withWorkflow, withDry bool) *cmdFlags {
	f := &cmdFlags{fs: flag.NewFlagSet("rig-crew "+name, flag.ContinueOnError)}
	f.fs.SetOutput(stderr)
	f.json = f.fs.Bool("json", false, "print JSON")
	if withFrom {
		f.from = f.fs.String("from", "", "overlay catalog directory")
	}
	if withRole {
		f.role = f.fs.String("role", "", "role name")
		f.harness = f.fs.String("harness", "", "harness name")
		f.global = f.fs.Bool("global", false, "use the home directory")
		f.project = f.fs.String("project", "", "use this project directory")
	}
	if withWorkflow {
		f.wf = f.fs.String("workflow", "", "workflow name")
	}
	if withDry {
		f.dryRun = f.fs.Bool("dry-run", false, "list changes without writing")
	}
	return f
}

func (f *cmdFlags) parse(name string, args []string, stderr io.Writer) bool {
	if err := f.fs.Parse(args); err != nil {
		return false
	}
	if f.fs.NArg() > 0 {
		fmt.Fprintf(stderr, "rig-crew %s: unexpected argument %q\n", name, f.fs.Arg(0))
		return false
	}
	return true
}

func printJSON(stdout io.Writer, v any) int {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return 1
	}
	fmt.Fprintf(stdout, "%s\n", b)
	return 0
}

func runVersion(args []string, stdout, stderr io.Writer) int {
	f := newFlags("version", stderr, false, false, false, false)
	if !f.parse("version", args, stderr) {
		return 2
	}
	if *f.json {
		return printJSON(stdout, map[string]string{"version": version()})
	}
	fmt.Fprintln(stdout, version())
	return 0
}

type roleOut struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	MinRig      string   `json:"minRig"`
	Workflows   []string `json:"workflows"`
}

type listOut struct {
	Roles     []roleOut `json:"roles"`
	Harnesses []string  `json:"harnesses"`
	Workflows []string  `json:"workflows"`
}

// loadCatalog loads the embedded content, the optional overlay directory and
// the user's packs and profiles under home. An empty home has none.
func loadCatalog(d deps, home, from string) (*catalog.Catalog, error) {
	var ov *catalog.Overlay
	if from != "" {
		abs, err := filepath.Abs(from)
		if err != nil {
			return nil, err
		}
		ov = &catalog.Overlay{FS: os.DirFS(abs), Dir: abs}
	}
	var user catalog.UserRoots
	if home != "" {
		user.PacksDir = filepath.Join(home, ownState, "packs")
		user.ProfilesDir = filepath.Join(home, ownState, "profiles")
		user.Packs, user.Profiles = os.DirFS(user.PacksDir), os.DirFS(user.ProfilesDir)
	}
	return catalog.Load(d.Content, ov, catalog.WithUser(user))
}

func runList(args []string, stdout, stderr io.Writer, d deps) int {
	f := newFlags("list", stderr, true, false, false, false)
	if !f.parse("list", args, stderr) {
		return 2
	}
	home, err := d.HomeDir()
	if err != nil {
		// list still works without a home; only the user's own packs are missing.
		fmt.Fprintf(stderr, "rig-crew list: cannot find the home directory, so your own packs are not listed: %v\n", err)
		home = ""
	}
	c, err := loadCatalog(d, home, *f.from)
	if err != nil {
		fmt.Fprintf(stderr, "rig-crew list: %s\n", errText(err))
		return 1
	}
	out := listOut{Roles: []roleOut{}, Harnesses: d.Registry.Names(), Workflows: []string{}}
	for _, r := range c.RolePacks() {
		wfs := r.Workflows
		if wfs == nil {
			wfs = []string{}
		}
		out.Roles = append(out.Roles, roleOut{Name: r.Name, Description: r.Description, MinRig: r.MinRig, Workflows: wfs})
	}
	for _, w := range c.Workflows() {
		out.Workflows = append(out.Workflows, w.Name)
	}
	if *f.json {
		return printJSON(stdout, out)
	}
	fmt.Fprintln(stdout, "roles:")
	for _, r := range out.Roles {
		fmt.Fprintf(stdout, "  %s  %s\n", r.Name, r.Description)
	}
	fmt.Fprintf(stdout, "harnesses: %s\n", strings.Join(out.Harnesses, ", "))
	fmt.Fprintf(stdout, "workflows: %s\n", strings.Join(out.Workflows, ", "))
	return 0
}

type installOut struct {
	Actions []install.Action `json:"actions"`
	Changed bool             `json:"changed"`
	Reports []reportOut      `json:"reports"`
	Exports []exportOut      `json:"exports"`
}

type reportOut struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type exportOut struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type entryOut struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type mergeOut struct {
	Path   string     `json:"path"`
	Append []entryOut `json:"append"`
	Set    []entryOut `json:"set"`
}

type renderOut struct {
	Files    []string    `json:"files"`
	Merges   []mergeOut  `json:"merges"`
	Workflow string      `json:"workflow"`
	Reports  []reportOut `json:"reports"`
}

func reportsOf(p plan.Plan) []reportOut {
	out := []reportOut{}
	for _, r := range p.Reports {
		out = append(out, reportOut{Code: r.Code, Message: r.Message})
	}
	return out
}

func entriesOf(es []plan.Entry) []entryOut {
	out := []entryOut{}
	for _, e := range es {
		value := e.Value
		if value == "" && e.Raw != nil {
			var b bytes.Buffer
			if json.Compact(&b, e.Raw) != nil {
				b.Reset()
				b.Write(e.Raw) // shown as it is; the real run refuses it
			}
			value = b.String()
		}
		out = append(out, entryOut{Key: strings.Join(e.Key, "."), Value: value})
	}
	return out
}

// scopeOf resolves --global / --project into a scope; ok is false on a usage error.
func scopeOf(name string, f *cmdFlags, d deps, stderr io.Writer) (plan.Scope, bool) {
	if *f.global == (*f.project != "") {
		fmt.Fprintf(stderr, "rig-crew %s: give exactly one of --global and --project DIR\n", name)
		return plan.Scope{}, false
	}
	home, err := d.HomeDir()
	if err != nil {
		fmt.Fprintf(stderr, "rig-crew %s: cannot find the home directory: %v\n", name, err)
		return plan.Scope{}, false
	}
	if *f.global {
		return plan.Scope{Global: true, Base: home, Home: home}, true
	}
	abs, err := filepath.Abs(*f.project)
	if err != nil {
		fmt.Fprintf(stderr, "rig-crew %s: --project: %v\n", name, err)
		return plan.Scope{}, false
	}
	fi, err := os.Stat(abs)
	if err != nil {
		fmt.Fprintf(stderr, "rig-crew %s: --project %s is not an existing directory: %s\n", name, showText(*f.project), errText(err))
		return plan.Scope{}, false
	}
	if !fi.IsDir() {
		fmt.Fprintf(stderr, "rig-crew %s: --project %s is not an existing directory\n", name, showText(*f.project))
		return plan.Scope{}, false
	}
	return plan.Scope{Base: abs, Home: home}, true
}

func runRole(ctx context.Context, name string, args []string, stdout, stderr io.Writer, d deps) int {
	f := newFlags(name, stderr, name != "uninstall", true, name != "uninstall", name != "render")
	if !f.parse(name, args, stderr) {
		return 2
	}
	for _, req := range []struct{ flag, val string }{{"role", *f.role}, {"harness", *f.harness}} {
		if req.val == "" {
			fmt.Fprintf(stderr, "rig-crew %s: --%s is required\n", name, req.flag)
			return 2
		}
	}
	if f.wf != nil && *f.wf == "" {
		fmt.Fprintf(stderr, "rig-crew %s: --workflow is required\n", name)
		return 2
	}
	scope, ok := scopeOf(name, f, d, stderr)
	if !ok {
		return 2
	}
	// The activation goes under the folder's real path, as use records it.
	if name != "uninstall" && !scope.Global {
		if scope.Base, ok = projectDir(name, *f.project, scope.Home, stderr); !ok {
			return 2
		}
	}
	fail := failer(name, stderr)
	h, err := d.Registry.Lookup(*f.harness)
	if err != nil {
		return fail(err)
	}
	if name == "uninstall" {
		return uninstallRole(ctx, f, h, scope, stdout, stderr, d)
	}
	return installRole(ctx, name, f, h, scope, stdout, stderr, d)
}

// installRole is install <role> and then use <role>, or the dry run of both that
// render prints. Everything is checked before anything is written.
func installRole(ctx context.Context, name string, f *cmdFlags, h harness.Harness, scope plan.Scope, stdout, stderr io.Writer, d deps) int {
	fail := failer(name, stderr)
	home, project, level := scope.Home, "", install.LevelGlobal
	if !scope.Global {
		project, level = scope.Base, install.LevelProject
	}
	c, err := loadCatalog(d, home, *f.from)
	if err != nil {
		return fail(err)
	}
	role, err := c.RolePack(*f.role)
	if err != nil {
		return fail(err)
	}
	wf, err := c.Workflow(*f.wf)
	if err != nil {
		return fail(err)
	}
	if !contains(role.Workflows, wf.Name) {
		return fail(fmt.Errorf("workflow %q is not one of role %q's workflows (%s)", wf.Name, role.Name, strings.Join(role.Workflows, ", ")))
	}
	packs, err := closure(c, []string{role.Name})
	if err != nil {
		return fail(err)
	}
	if err := checkRoleProfile(c, role, wf.Name, packs, h.Name(), project, *f.from); err != nil {
		return fail(err)
	}
	var folders []string
	if project != "" {
		folders = []string{project}
	}
	if err := checkNoOldInstall(d.Registry, h.Name(), home, folders); err != nil {
		return fail(err)
	}
	if project != "" {
		if err := byHand(d, h, home, project, stderr); err != nil {
			return fail(err)
		}
	}
	st, err := install.ReadState(home, project)
	st = st.TakenOver()
	if err != nil {
		if blocked := usersBlockedUnread(st, h, level, scope.Base, home); blocked != nil {
			return fail(blocked)
		}
		return fail(err)
	}
	if err := checkNoOtherProfile(st, h.Name(), level, project, role.Name); err != nil {
		return fail(err)
	}
	if name == "install" {
		need := role
		need.MinRig = highestMinRig(packs)
		if code := preflight(ctx, d, need, wf, stderr, fail); code != 0 {
			return code
		}
	}

	plans, reports, err := packPlans(c, h, home, packs)
	if err != nil {
		return fail(err)
	}
	dry := install.Options{DryRun: true}
	stored, err := applyAll(ctx, plans, dry)
	if err != nil {
		return fail(err)
	}
	set, err := activate.Compose(c, []string{role.Name})
	if err != nil {
		return fail(err)
	}
	var above []install.ActivationState
	if project != "" {
		above = lessSpecific(st, h.Name(), "")
	}
	a := activator{h, c, home, st, d.Getenv}
	req, err := a.request(level, scope, set, packsOf(above), "", project)
	if err != nil {
		return fail(err)
	}
	if req.HomeFS, err = planned(home, plans); err != nil {
		return fail(err)
	}
	act, err := h.RenderActivation(c, req)
	if err != nil {
		return fail(err)
	}
	found, err := useBlocked(st, h, level, scope.Base, home)
	printReports(stderr, found)
	if err != nil {
		return fail(err)
	}
	activated, err := install.Apply(ctx, act, dry)
	if err != nil {
		return fail(err)
	}

	reports = addReports(reports, act.Reports...)
	reports = addReports(reports, a.denyReports(above, set)...)
	if project != "" {
		reports = addReports(reports, plan.Report{Code: "stored-in-home", Message: "the pack is stored in your home folder and " +
			showText(project) + " gets only the activation; model pins are read from your home folder"})
	}
	if name == "render" {
		return printRender(stdout, stderr, *f.json, together(append(plans, act), reports))
	}
	if !*f.dryRun {
		if stored, err = applyAll(ctx, plans, install.Options{}); err != nil {
			return fail(err)
		}
		if activated, err = install.Apply(ctx, act, install.Options{}); err != nil {
			return fail(err)
		}
	}
	all := results{stored}
	all.add(activated)
	refresh := []outdatedOut{}
	if scope.Global {
		refresh = refreshAfter(ctx, name, d, home, h.Name(), packNames(set), stderr)
	}
	code := printResult(stdout, stderr, *f.json, all.res, plan.Plan{Reports: reports})
	if line := recordOnly(all.res, "activation recorded, no files changed"); line != "" && !*f.json && !*f.dryRun {
		fmt.Fprintln(stdout, line)
	}
	for _, o := range refresh {
		fmt.Fprintln(stderr, o)
	}
	return code
}

// checkRoleProfile refuses unless the profile of the role's name holds the role,
// nothing it does not require, and workflow. It prints the commands that do the
// same with a profile that does.
func checkRoleProfile(c *catalog.Catalog, role model.Pack, workflow string, packs []model.Pack, harnessName, project, from string) error {
	p, err := c.Profile(role.Name)
	why := "there is no profile " + role.Name
	if err == nil {
		why = "profile " + role.Name + " holds other packs or another workflow"
		extra := slices.ContainsFunc(p.Packs, func(n string) bool {
			return !slices.ContainsFunc(packs, func(k model.Pack) bool { return k.Name == n })
		})
		same := p.Workflow == workflow || p.Workflow == "" && slices.Equal(role.Workflows, []string{workflow})
		if same && !extra && slices.Contains(p.Packs, role.Name) {
			return nil
		}
	} else if !errors.Is(err, catalog.ErrNotFound) {
		return err
	}

	name := role.Name
	for i := 1; ; i++ {
		if _, err := c.Profile(name); err != nil {
			break
		}
		name = role.Name + "-" + workflow
		if i > 1 {
			name += "-" + strconv.Itoa(i)
		}
	}
	command := "rig-crew install " + role.Name + harnessFlag(harnessName)
	if from != "" {
		// As the shell that runs it may be elsewhere.
		if abs, err := filepath.Abs(from); err == nil {
			from = abs
		}
		command += " --from " + quoteArg(from)
		why += "\n  (a role that only --from has needs its profile there, in profiles/" + role.Name + ".json)"
	}
	where := " --global"
	if project != "" {
		where = " --project " + quoteArg(project)
	}
	return ownLines(fmt.Sprintf("%s\n  to switch %s on with workflow %s, first run: rig-crew profile new %s --packs %s --workflow %s"+
		"\n  then run: %s\n  then run: %s", why, role.Name, workflow, name, role.Name, workflow,
		showCommand(command, "--from folder", from),
		showCommand("rig-crew use "+name+where+harnessFlag(harnessName), "project path", project)))
}

// checkNoOtherProfile refuses where a profile other than name is active for the
// harness at the level.
func checkNoOtherProfile(st install.State, harnessName, level, project, name string) error {
	for _, a := range activeAtLevel(st, harnessName, level, project) {
		if !slices.Equal(a.Profiles, []string{name}) {
			return ownLines("another profile is active " + activeAt(a) + "; to turn it off, run: " +
				showCommand(offCommand(level, a.Project, harnessName), "project path or harness", a.Project))
		}
	}
	return nil
}

// activeAtLevel lists the activations of the harness at the global level, or at
// the project one of project.
func activeAtLevel(st install.State, harnessName, level, project string) []install.ActivationState {
	return slices.DeleteFunc(activations(st), func(a install.ActivationState) bool {
		return a.Harness != harnessName || a.Level != level || level == install.LevelProject && !sameDir(a.Project, project)
	})
}

// together is the plans as the one that render prints.
func together(plans []plan.Plan, reports []plan.Report) plan.Plan {
	out := plan.Plan{Reports: reports}
	at := map[string]int{} // merges by path
	for _, p := range plans {
		out.Files = append(out.Files, p.Files...)
		for _, m := range p.Merges {
			i, ok := at[m.Path]
			if !ok {
				i, at[m.Path] = len(out.Merges), len(out.Merges)
				out.Merges = append(out.Merges, plan.JSONMerge{Path: m.Path})
			}
			out.Merges[i].Append = append(out.Merges[i].Append, m.Append...)
			out.Merges[i].Set = append(out.Merges[i].Set, m.Set...)
		}
		if p.Workflow != nil {
			out.Workflow = p.Workflow
		}
	}
	return out
}

// uninstallRole removes an old install of the role, else switches off the
// profile of its name and leaves the pack stored.
func uninstallRole(ctx context.Context, f *cmdFlags, h harness.Harness, scope plan.Scope, stdout, stderr io.Writer, d deps) int {
	fail := failer("uninstall", stderr)
	home, project, level := scope.Home, "", install.LevelGlobal
	atHome := false
	if !scope.Global {
		level = install.LevelProject
		if atHome = sameDir(scope.Base, home); !atHome {
			dir, err := realDir(scope.Base)
			if err != nil {
				return fail(err)
			}
			project = recordedAs(dir, home)
		}
	}
	removeOld := func(reports []plan.Report) int {
		res, err := install.Uninstall(ctx, h.Root(scope), *f.role, install.Options{DryRun: *f.dryRun})
		if err != nil {
			return fail(err)
		}
		return printResult(stdout, stderr, *f.json, res, plan.Plan{Reports: reports})
	}

	old, oldErr := install.ReadV1(h.Root(scope))
	if slices.ContainsFunc(old, func(r install.V1Role) bool { return r.Role == *f.role }) {
		var reports []plan.Report
		// A state that cannot be read does not stop the removal.
		if st, err := install.ReadState(home, project); err != nil {
			reports = append(reports, plan.Report{Code: "active-unknown", Message: "cannot check which profile is active: " + errText(err)})
		} else if !atHome {
			for _, a := range activeAtLevel(st.TakenOver(), h.Name(), level, project) {
				reports = append(reports, plan.Report{Code: "still-active", Message: "a profile is still active " + activeAt(a) +
					"; to turn it off, run: " + showCommand(offCommand(level, a.Project, h.Name()), "project path or harness", a.Project)})
			}
		}
		return removeOld(reports)
	}
	if oldErr != nil {
		return fail(oldErr)
	}
	if atHome {
		return removeOld(nil)
	}
	if project != "" {
		if err := byHand(d, h, home, project, stderr); err != nil {
			return fail(err)
		}
	}
	st, readErr := install.ReadState(home, project)
	if readErr != nil && project != "" {
		// The manifest of another project can be at fault.
		st.Activations = append(st.Activations, install.ReadProject(home, project).Records...)
	}
	active := activeAtLevel(st.TakenOver(), h.Name(), level, project)
	if len(active) == 0 {
		if readErr != nil {
			return fail(readErr)
		}
		return removeOld(nil) // says that it is not installed
	}
	a := active[0]
	if alone, err := onlyRole(d, home, *f.role, a); !alone {
		turnOff := "to turn it off, run: " + showCommand(offCommand(level, a.Project, h.Name()), "project path or harness", a.Project)
		if err != nil {
			return fail(ownLines(errText(err) + "\n  " + turnOff))
		}
		return fail(ownLines("the profile active " + activeAt(a) + " is not " + *f.role + " alone, so it stays; " + turnOff))
	}
	off, err := switchOff(ctx, "uninstall", h, home, project, "", *f.dryRun, stderr)
	if err != nil {
		return fail(err)
	}
	refresh := []outdatedOut{}
	if scope.Global {
		refresh = refreshAfter(ctx, "uninstall", d, home, h.Name(), nil, stderr)
	}
	kept := plan.Report{Code: "pack-stored", Message: fmt.Sprintf("pack %s stays stored and inactive; to remove it, run: rig-crew uninstall %s%s",
		*f.role, *f.role, harnessFlag(h.Name()))}
	code := printResult(stdout, stderr, *f.json, off.res, plan.Plan{Reports: []plan.Report{kept}})
	if line := recordOnly(off.res, "activation removed, no files changed"); line != "" && !*f.json && !*f.dryRun {
		fmt.Fprintln(stdout, line)
	}
	for _, o := range refresh {
		fmt.Fprintln(stderr, o)
	}
	return off.left("uninstall", stderr, code)
}

// onlyRole reports that a is the profile of the role's name, with no pack that
// the role does not require. A role that the catalog, read without an overlay,
// does not hold had only its own requirements, as install --role takes no other.
func onlyRole(d deps, home, role string, a install.ActivationState) (bool, error) {
	if !slices.Equal(a.Profiles, []string{role}) || !slices.Contains(a.Packs, role) {
		return false, nil
	}
	c, err := loadCatalog(d, home, "")
	if err != nil {
		return false, err
	}
	if _, err := c.Pack(role); errors.Is(err, catalog.ErrNotFound) {
		return true, nil
	}
	packs, err := closure(c, []string{role})
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(a.Packs, func(n string) bool {
		return !slices.ContainsFunc(packs, func(p model.Pack) bool { return p.Name == n })
	}), nil
}

// preflight checks the installed rig and, for an overlay workflow, validates it.
func preflight(ctx context.Context, d deps, role model.Pack, wf model.Workflow, stderr io.Writer, fail func(error) int) int {
	client := rigcli.Client{Runner: d.Rig}
	if err := client.RequireMin(ctx, role.MinRig); err != nil {
		return fail(err)
	}
	if wf.SourcePath == "" {
		return 0
	}
	v, err := client.ValidateWorkflow(ctx, wf.SourcePath)
	if err != nil {
		return fail(err)
	}
	if !v.Valid {
		fmt.Fprintf(stderr, "rig-crew: workflow %s is not valid:\n", showText(wf.SourcePath))
		for _, p := range v.Problems {
			fmt.Fprintf(stderr, "  %s: %s\n", showText(p.Path), showText(p.Message))
		}
		return 1
	}
	return 0
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// outputOf is the JSON shape of a result and its plan's reports.
func outputOf(res install.Result, p plan.Plan) installOut {
	out := installOut{Actions: res.Actions, Changed: res.Changed, Reports: reportsOf(p), Exports: []exportOut{}}
	if out.Actions == nil {
		out.Actions = []install.Action{}
	}
	for _, e := range p.Exports {
		out.Exports = append(out.Exports, exportOut{Name: e.Name, Value: e.Value})
	}
	return out
}

func printResult(stdout, stderr io.Writer, asJSON bool, res install.Result, p plan.Plan) int {
	out := outputOf(res, p)
	if asJSON {
		return printJSON(stdout, out)
	}
	for _, a := range res.Actions {
		if a.Kind != install.KindUnchanged {
			fmt.Fprintf(stdout, "%s %s\n", a.Kind, showText(a.Path))
		}
	}
	if !res.Changed {
		fmt.Fprintln(stdout, "nothing to change")
	}
	for _, e := range out.Exports {
		fmt.Fprintf(stdout, "export %s=%s\n", e.Name, e.Value)
	}
	for _, r := range out.Reports {
		fmt.Fprintf(stderr, "report %s: %s\n", r.Code, r.Message)
	}
	return 0
}

func printRender(stdout, stderr io.Writer, asJSON bool, p plan.Plan) int {
	out := renderOut{Files: []string{}, Merges: []mergeOut{}, Reports: reportsOf(p)}
	for _, f := range p.Files {
		out.Files = append(out.Files, f.Path)
	}
	for _, m := range p.Merges {
		out.Merges = append(out.Merges, mergeOut{Path: m.Path, Append: entriesOf(m.Append), Set: entriesOf(m.Set)})
	}
	if p.Workflow != nil {
		out.Workflow = p.Workflow.Path
	}
	if asJSON {
		return printJSON(stdout, out)
	}
	for _, f := range out.Files {
		fmt.Fprintf(stdout, "file %s\n", f)
	}
	for _, m := range out.Merges {
		fmt.Fprintf(stdout, "merge %s\n", m.Path)
		for _, e := range m.Append {
			fmt.Fprintf(stdout, "  append %s %s\n", e.Key, e.Value)
		}
		for _, e := range m.Set {
			fmt.Fprintf(stdout, "  set %s %s\n", e.Key, e.Value)
		}
	}
	if out.Workflow != "" {
		fmt.Fprintf(stdout, "workflow %s\n", out.Workflow)
	}
	for _, e := range p.Exports {
		fmt.Fprintf(stdout, "export %s=%s\n", e.Name, e.Value)
	}
	for _, r := range out.Reports {
		fmt.Fprintf(stderr, "report %s: %s\n", r.Code, r.Message)
	}
	return 0
}
