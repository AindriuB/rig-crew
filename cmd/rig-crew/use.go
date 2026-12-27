package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/AindriuB/rig-crew/internal/activate"
	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/model"
	"github.com/AindriuB/rig-crew/internal/plan"
	"github.com/AindriuB/rig-crew/internal/rigcli"
)

const useUsage = "usage: rig-crew use <profile>[,<profile>] (--global | --project DIR) [--harness claude] [--dry-run] [--json]\n" +
	"       rig-crew use --off (--global | --project DIR | --session NAME) [--harness claude] [--dry-run] [--json]"

type useOut struct {
	installOut
	Outdated []outdatedOut `json:"outdated"`
}

// outdatedOut is an activation to refresh (Command) or one that cannot be
// checked (Reason). Project is empty for a global one.
type outdatedOut struct {
	Level    string   `json:"level"`
	Project  string   `json:"project,omitempty"`
	Profiles []string `json:"profiles"`
	Command  string   `json:"command,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

func (o outdatedOut) String() string {
	where, what, value := showText(o.Project), "project path", o.Project
	if o.Level == install.LevelGlobal {
		where, what, value = "global", "command", o.Command
	}
	if o.Reason != "" {
		return fmt.Sprintf("outdated %s: cannot check: %s", where, showText(o.Reason))
	}
	return fmt.Sprintf("outdated %s: refresh with: %s", where, showCommand(o.Command, what, value))
}

// harnessFlag is what a printed command adds to name the harness.
func harnessFlag(harnessName string) string {
	if harnessName == defaultHarness {
		return ""
	}
	return " --harness " + quoteArg(harnessName)
}

// activator composes and renders activations of one harness.
type activator struct {
	h    harness.Harness
	c    *catalog.Catalog
	home string
	st   install.State
	// getenv is os.Getenv when nil.
	getenv func(string) string
}

func homeScope(home string) plan.Scope { return plan.Scope{Global: true, Base: home, Home: home} }

// request asks for set at one level. off may name packs of the set, which stay
// on. dir is the folder a session works in, or the project; "" when global.
func (a activator) request(level string, scope plan.Scope, set activate.Set, off []string, session, dir string) (harness.ActivationRequest, error) {
	req := harness.ActivationRequest{
		Level: level, Scope: scope, Profiles: set.Profiles, Packs: set.Packs, Actor: set.Actor,
		Allow: set.Allow, Deny: set.Deny, ShellAllow: set.ShellAllow, SessionName: session,
		HomeFS: os.DirFS(a.home), Above: activeBeside(a.st, a.h.Name(), level, dir), Getenv: a.getenv,
	}
	if req.Getenv == nil {
		req.Getenv = os.Getenv
	}
	if dir != "" {
		req.Folders = foldersFrom(a.st, dir)
	}
	for _, n := range off {
		if !slices.Contains(packNames(set), n) && !slices.Contains(req.Off, n) {
			req.Off = append(req.Off, n)
		}
	}
	if set.Workflow != "" {
		wf, err := a.c.Workflow(set.Workflow)
		if err != nil {
			return req, err
		}
		req.Workflow = wf
	}
	return req, nil
}

func packNames(set activate.Set) []string {
	var out []string
	for _, p := range set.Packs {
		out = append(out, p.Name)
	}
	return out
}

// ready composes the profiles and checks that the set can be switched on.
func (a activator) ready(ctx context.Context, d deps, st install.State, profiles []string) (activate.Set, error) {
	set, err := activate.Compose(a.c, profiles)
	if err != nil {
		return set, err
	}
	installed := installedPacks(st, a.h.Name())
	var missing []string
	for _, n := range packNames(set) {
		ok := installed[n] != ""
		if reg, has := a.h.Registration(n, a.home); has {
			ok = ok && slices.ContainsFunc(st.Packs, func(p install.PackState) bool { return p.Scope == "global" && p.Owner == reg.Owner })
		}
		if !ok {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		line := "rig-crew install " + strings.Join(missing, " ") + harnessFlag(a.h.Name())
		return set, ownLines(fmt.Sprintf("packs not installed: %s\nrun: %s", strings.Join(missing, ", "), line))
	}
	if set.MinRig != "" {
		if err := (&rigcli.Client{Runner: d.Rig}).RequireMin(ctx, set.MinRig); err != nil {
			return set, err
		}
	}
	return set, nil
}

// activations drops each record whose level does not fit the manifest it is in,
// because a project's manifest can be a cloned repo's.
func activations(st install.State) []install.ActivationState {
	return slices.DeleteFunc(slices.Clone(st.Activations), func(a install.ActivationState) bool {
		return (a.Level == install.LevelProject) != (a.Scope == "project")
	})
}

// lessSpecific lists the activations above the one being made: the global one
// and, for a session started in cwd, those of cwd and its parents.
func lessSpecific(st install.State, harnessName, cwd string) []install.ActivationState {
	var out []install.ActivationState
	for _, a := range activations(st) {
		if a.Harness != harnessName {
			continue
		}
		if a.Level == install.LevelGlobal || a.Level == install.LevelProject && cwd != "" && within(cwd, a.Project) {
			out = append(out, a)
		}
	}
	return out
}

// within reports whether dir is parent or inside it.
func within(dir, parent string) bool {
	for {
		if sameDir(dir, parent) {
			return true
		}
		up := filepath.Dir(dir)
		if up == dir {
			return false
		}
		dir = up
	}
}

func packsOf(levels []install.ActivationState) []string {
	var out []string
	for _, l := range levels {
		out = append(out, l.Packs...)
	}
	return out
}

// denyReports warns where a deny of a level above covers an allow of the set,
// because a deny at any level wins where the harness enforces denies.
func (a activator) denyReports(levels []install.ActivationState, set activate.Set) []plan.Report {
	if !a.h.Traits().EnforcesDenies {
		return nil
	}
	var out []plan.Report
	for _, l := range levels {
		where := "global"
		if l.Level == install.LevelProject {
			where = "project " + showText(l.Project)
		}
		for _, n := range l.Packs {
			p, err := a.c.Pack(n)
			if err != nil {
				out = append(out, plan.Report{Code: "less-specific-deny-unknown", Message: fmt.Sprintf(
					"pack %q, active at %s level, cannot be read, so its denies are not checked: %v", n, where, err)})
				continue
			}
			for _, o := range activate.Overlaps([]model.Pack{p}, set.Packs) {
				out = append(out, plan.Report{Code: "less-specific-deny", Message: fmt.Sprintf(
					"the %s activation's deny %q of pack %q covers allow %q of pack %q, and the deny wins",
					where, o.Deny, o.DenyPack, o.Allow, o.AllowPack)})
			}
		}
	}
	return out
}

// outdated applies recorded activations again as a dry run: each project's
// against the global activation of its harness, and the global one of a harness
// that copies packs. used, if set, is the harness whose global activation the
// command itself sets to usedPacks, or removes.
func outdated(ctx context.Context, d deps, home string, st install.State, used string, usedPacks []string) []outdatedOut {
	out := []outdatedOut{}
	st = st.TakenOver()
	c, loadErr := loadCatalog(d, home, "")
	globals := map[string][]string{} // packs by harness
	for _, a := range activations(st) {
		if a.Level == install.LevelGlobal {
			globals[a.Harness] = a.Packs
		}
	}
	if used != "" {
		globals[used] = usedPacks
	}
	for _, a := range activations(st) {
		var off []string
		switch a.Level {
		case install.LevelProject:
			off = globals[a.Harness]
		case install.LevelGlobal:
			// An unknown harness is kept, so that it is reported.
			h, err := d.Registry.Lookup(a.Harness)
			if a.Harness == used || err == nil && !h.Traits().CopiesPacks {
				continue
			}
		default:
			continue
		}
		changed, err := false, loadErr
		switch {
		case a.Unchecked != nil:
			err = a.Unchecked
		case a.Unusable:
			err = fmt.Errorf("the record %s was made for another folder or home; rig-crew use there tells what to clear",
				filepath.Join(a.Project, ownState, "manifest.json"))
		case err == nil:
			changed, err = wouldChange(ctx, d, c, home, st, a, off)
		}
		o := outdatedOut{Level: a.Level, Project: a.Project, Profiles: a.Profiles}
		switch {
		case err != nil:
			o.Reason = err.Error()
		case changed:
			where := " --global"
			if a.Level == install.LevelProject {
				where = " --project " + quoteArg(a.Project)
			}
			o.Command = "rig-crew use " + strings.Join(a.Profiles, ",") + where + harnessFlag(a.Harness)
		default:
			continue
		}
		out = append(out, o)
	}
	return out
}

func wouldChange(ctx context.Context, d deps, c *catalog.Catalog, home string, st install.State, a install.ActivationState, off []string) (bool, error) {
	h, err := d.Registry.Lookup(a.Harness)
	if err != nil {
		return false, err
	}
	set, err := activate.Compose(c, a.Profiles)
	if err != nil {
		return false, err
	}
	v := activator{h, c, home, st, d.Getenv}
	scope, project := homeScope(home), ""
	if a.Level == install.LevelProject {
		scope, project = plan.Scope{Base: a.Project, Home: home}, a.Project
	}
	req, err := v.request(a.Level, scope, set, off, "", project)
	if err != nil {
		return false, err
	}
	p, err := h.RenderActivation(c, req)
	if err != nil {
		return false, err
	}
	res, err := install.Apply(ctx, p, install.Options{DryRun: true})
	return res.Changed, err
}

var plainArg = regexp.MustCompile(`^[A-Za-z0-9_./:\\-]+$`)

// quoteArg quotes a path for a command the user copies.
func quoteArg(s string) string {
	switch {
	case plainArg.MatchString(s):
		return s
	case runtime.GOOS == "windows":
		return `"` + s + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func isRelative(path string) bool {
	return !filepath.IsAbs(path) && filepath.VolumeName(path) == "" && !strings.HasPrefix(filepath.ToSlash(path), "/")
}

// realDir is the absolute path of an existing path with its symlinks followed,
// so that two spellings of a project name it once.
func realDir(path string) (string, error) {
	// Links are followed before any cleaning, which would drop "link/..". A
	// relative path is joined by hand to the real working directory for that.
	if isRelative(path) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		if wd, err = filepath.EvalSymlinks(wd); err != nil {
			return "", err
		}
		path = wd + string(filepath.Separator) + path
	}
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(p)
}

func sameDir(a, b string) bool {
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
}

// projectDir resolves --project; false, after saying why, is a usage error.
func projectDir(name, arg, home string, stderr io.Writer) (string, bool) {
	dir, err := realDir(arg)
	if err == nil {
		var fi os.FileInfo
		if fi, err = os.Stat(dir); err == nil && !fi.IsDir() {
			err = errors.New("not a directory")
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "rig-crew %s: --project %s is not an existing directory: %s\n", name, showText(arg), errText(err))
		return "", false
	}
	if sameDir(dir, home) {
		fmt.Fprintf(stderr, "rig-crew %s: --project %s is your home directory; use --global\n", name, showText(arg))
		return "", false
	}
	return recordedAs(dir, home), true
}

// recordedAs is spelledIn over the state under home.
func recordedAs(dir, home string) string {
	st, err := install.ReadState(home, "")
	if err != nil {
		// The command's own read reports it. The listed spelling still counts.
		for _, p := range listedProjects(home) {
			if sameDir(p, dir) {
				return p
			}
		}
		return dir
	}
	return spelledIn(st, dir)
}

// spelledIn is the spelling a project was activated under, because a
// case-insensitive disk takes more than one.
func spelledIn(st install.State, dir string) string {
	known := slices.Clone(st.Stale)
	for _, a := range activations(st) {
		if a.Level == install.LevelProject {
			known = append(known, a.Project)
		}
	}
	for _, p := range known {
		if sameDir(p, dir) {
			return p
		}
	}
	return dir
}

// offHints names each other harness active at the level, after a removal that
// found nothing for harnessName.
func offHints(st install.State, level, project, harnessName string) []string {
	var out []string
	for _, a := range activations(st) {
		if a.Level != level || a.Harness == harnessName || level == install.LevelProject && !sameDir(a.Project, project) {
			continue
		}
		where := "globally"
		if level == install.LevelProject {
			where = "in project " + showText(project)
		}
		out = append(out, fmt.Sprintf("%s is active %s; to turn it off, run: %s", showName(a.Harness), where,
			showCommand(offCommand(level, project, a.Harness), "project path or harness", project)))
	}
	return out
}

// recordOnly is the line for a change that touched the record and no file.
func recordOnly(res install.Result, line string) string {
	if !res.Changed || slices.ContainsFunc(res.Actions, func(a install.Action) bool { return a.Kind != install.KindUnchanged }) {
		return ""
	}
	return line
}

// splitProfiles reads <profile>[,<profile>]; false when a name is missing.
func splitProfiles(list string) ([]string, bool) {
	names := strings.Split(list, ",")
	return names, !slices.Contains(names, "")
}

type useCmd struct {
	cmdFlags
	off     *bool
	session *string
}

func runUse(ctx context.Context, args []string, stdout, stderr io.Writer, d deps) int {
	cmd := useCmd{cmdFlags: *newFlags("use", stderr, false, false, false, true)}
	cmd.harness = cmd.fs.String("harness", defaultHarness, "harness name")
	cmd.global = cmd.fs.Bool("global", false, "the user default")
	cmd.project = cmd.fs.String("project", "", "one project directory")
	cmd.off = cmd.fs.Bool("off", false, "remove the activation of the level")
	cmd.session = cmd.fs.String("session", "", "with --off, the session record to clear")
	names, ok := parseMixed(cmd.fs, args)
	if !ok {
		return 2
	}
	set := map[string]bool{}
	cmd.fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	levels := 0
	for _, on := range []bool{*cmd.global, *cmd.project != "", *cmd.session != ""} {
		if on {
			levels++
		}
	}
	var profiles []string
	valid := levels == 1 && (*cmd.off || !set["session"])
	if *cmd.off {
		valid = valid && len(names) == 0
	} else if valid = valid && len(names) == 1; valid {
		profiles, valid = splitProfiles(names[0])
	}
	if !valid {
		fmt.Fprintln(stderr, useUsage)
		return 2
	}
	home, ok := homeOf("use", d, stderr)
	if !ok {
		return 2
	}
	fail := failer("use", stderr)
	h, err := d.Registry.Lookup(*cmd.harness)
	if err != nil {
		return fail(err)
	}
	project := ""
	if *cmd.project != "" {
		if project, ok = projectDir("use", *cmd.project, home, stderr); !ok {
			return 2
		}
	}

	// Before the other checks, which would read the record as if it were of here.
	if project != "" {
		if err := byHand(d, h, home, project, stderr); err != nil {
			return fail(err)
		}
	}

	var res install.Result
	var reports []plan.Report
	var globalPacks []string
	var off switched
	recorded := "activation recorded, no files changed"
	if *cmd.off {
		recorded = "activation removed, no files changed"
		if *cmd.session != "" {
			recorded = "session " + showName(*cmd.session) + " cleared"
		}
		if off, err = switchOff(ctx, "use", h, home, project, *cmd.session, *cmd.dryRun, stderr); err != nil {
			return fail(err)
		}
		res = off.res
	} else {
		c, err := loadCatalog(d, home, "")
		if err != nil {
			return fail(err)
		}
		st, err := install.ReadState(home, project)
		st = st.TakenOver()
		if err != nil {
			level, base := install.LevelProject, project
			if project == "" {
				level, base = install.LevelGlobal, home
			}
			if blocked := usersBlockedUnread(st, h, level, base, home); blocked != nil {
				return fail(blocked)
			}
			return fail(err)
		}
		var folders []string
		if project != "" {
			folders = []string{project}
		}
		if err := checkNoOldRole(h, home, folders); err != nil {
			return fail(err)
		}
		a := activator{h, c, home, st, d.Getenv}
		composed, err := a.ready(ctx, d, st, profiles)
		if err != nil {
			return fail(err)
		}
		level, scope, above := install.LevelGlobal, homeScope(home), []install.ActivationState(nil)
		if project != "" {
			level, scope, above = install.LevelProject, plan.Scope{Base: project, Home: home}, lessSpecific(st, h.Name(), "")
		}
		req, err := a.request(level, scope, composed, packsOf(above), "", project)
		if err != nil {
			return fail(err)
		}
		p, err := h.RenderActivation(c, req)
		if err != nil {
			return fail(err)
		}
		base := project
		if project == "" {
			base = home
		}
		found, err := useBlocked(st, h, level, base, home)
		printReports(stderr, found)
		if err != nil {
			return fail(err)
		}
		if res, err = install.Apply(ctx, p, install.Options{DryRun: *cmd.dryRun}); err != nil {
			return fail(err)
		}
		reports = append(p.Reports, a.denyReports(above, composed)...)
		globalPacks = packNames(composed)
	}

	refresh := []outdatedOut{}
	if *cmd.global {
		refresh = refreshAfter(ctx, "use", d, home, h.Name(), globalPacks, stderr)
	}
	for _, hint := range off.hints {
		fmt.Fprintln(stderr, hint)
	}
	if *cmd.json {
		printReports(stderr, reports)
		return off.left("use", stderr, printJSON(stdout, useOut{outputOf(res, plan.Plan{Reports: reports}), refresh}))
	}
	code := printResult(stdout, stderr, false, res, plan.Plan{Reports: reports})
	if line := recordOnly(res, recorded); line != "" && !*cmd.dryRun {
		fmt.Fprintln(stdout, line)
	}
	for _, o := range refresh {
		fmt.Fprintln(stderr, o)
	}
	return off.left("use", stderr, code)
}

// refreshAfter lists the activations to refresh after a change of the global one
// of harnessName. The command's own work is done, so a failure here does not
// change the exit code.
func refreshAfter(ctx context.Context, name string, d deps, home, harnessName string, packs []string, stderr io.Writer) []outdatedOut {
	st, err := install.ReadState(home, "")
	if err != nil {
		fmt.Fprintf(stderr, "rig-crew %s: cannot check which projects are outdated: %s\n", name, errText(err))
		return []outdatedOut{}
	}
	return outdated(ctx, d, home, st, harnessName, packs)
}

// switched is what switching a level, or a session, off did.
type switched struct {
	res    install.Result
	rest   []unrecordedItem // what no record lists and is still there
	advice string
	what   string // names rest
	hints  []string
}

// left gives code, or 1 with the list where something is left behind.
func (s switched) left(name string, stderr io.Writer, code int) int {
	if len(s.rest) == 0 {
		return code
	}
	fmt.Fprintln(stderr, "rig-crew "+name+": "+s.what+" that no rig-crew record lists are still there:"+itemLines(s.rest, s.advice))
	return 1
}

// switchOff removes the activation of one level, the global one when project is
// "", or the record of a session. name is the command its messages are of.
func switchOff(ctx context.Context, name string, h harness.Harness, home, project, session string, dryRun bool, stderr io.Writer) (switched, error) {
	var out switched
	level, sd, base := install.LevelGlobal, filepath.Join(home, ownState), home
	if project != "" {
		level, sd, base = install.LevelProject, filepath.Join(project, ownState), project
	}
	owner := h.ActivationOwner(level)
	if session != "" {
		owner = "session:" + session
	}
	// A user's folder stops the removal. What no record lists is left, and
	// listed. Where the record there is unusable, neither is looked for.
	var before install.State
	var readErr error
	look := false
	finder, finds := lookerOf(h)
	if finds && session == "" {
		out.what = finder.what()
		before, readErr = install.ReadState(home, project)
		before = before.TakenOver()
		look = readErr != nil || !unusableRecord(before, h.Name(), level, base, home)
		var blocked error
		switch {
		case readErr != nil:
			blocked = usersBlockedUnread(before, h, level, base, home)
		case look:
			blocked = usersBlocked(before, h, level, base)
		}
		if blocked != nil {
			return out, blocked
		}
	}
	var err error
	out.res, err = install.Remove(ctx, home, sd, owner, install.Options{DryRun: dryRun})
	if look && (err == nil || errors.Is(err, install.ErrNotInstalled)) {
		st := before
		if !dryRun {
			st, readErr = install.ReadState(home, project)
			st = st.TakenOver()
		}
		if readErr != nil {
			fmt.Fprintf(stderr, "rig-crew %s: cannot check for %s that no record lists: %s\n", name, finder.what(), errText(readErr))
		} else {
			var found []plan.Report
			out.rest, out.advice, found = leftBehind(st, finder, h.Name(), level, base, owner, out.res, dryRun)
			printReports(stderr, found)
		}
	}
	if err != nil && !errors.Is(err, install.ErrNotInstalled) {
		return out, err
	}
	if err != nil && session == "" {
		// Nothing was to be removed, so a failure here does not change the exit code.
		if st, err := install.ReadState(home, project); err != nil {
			out.hints = []string{"rig-crew " + name + ": cannot check what else is active: " + errText(err)}
		} else {
			out.hints = offHints(st, level, project, h.Name())
		}
	}
	return out, nil
}
