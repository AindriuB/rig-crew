package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/plan"
)

const runUsage = "usage: rig-crew run --profile <profile>[,<profile>] [--harness claude] [--dry-run] [--replace-instructions] -- <cmd> [args...]"

// clearCommand clears the record of a session that run could not.
func clearCommand(name string) string { return "rig-crew use --off --session " + quoteArg(name) }

// runSession starts a harness for one session and clears up after it.
func runSession(ctx context.Context, args []string, stdout, stderr io.Writer, d deps) int {
	usageErr := func() int {
		fmt.Fprintln(stderr, runUsage)
		return 2
	}
	at := slices.Index(args, "--")
	if at < 0 || at == len(args)-1 {
		return usageErr()
	}
	command := args[at+1:]
	f := flag.NewFlagSet("rig-crew run", flag.ContinueOnError)
	f.SetOutput(stderr)
	list := f.String("profile", "", "comma-separated profile names")
	harnessName := f.String("harness", defaultHarness, "harness name")
	dryRun := f.Bool("dry-run", false, "check and print, write and start nothing")
	replace := f.Bool("replace-instructions", false, "let the session replace your own developer instructions")
	if f.Parse(args[:at]) != nil || f.NArg() > 0 {
		return usageErr()
	}
	profiles, ok := splitProfiles(*list)
	if !ok {
		return usageErr()
	}
	home, ok := homeOf("run", d, stderr)
	if !ok {
		return 2
	}
	fail := failer("run", stderr)
	h, err := d.Registry.Lookup(*harnessName)
	if err != nil {
		return fail(err)
	}
	getwd := d.Cwd
	if getwd == nil {
		getwd = os.Getwd
	}
	cwd, err := getwd()
	if err == nil {
		cwd, err = realDir(cwd)
	}
	if err != nil {
		return fail(fmt.Errorf("working directory: %w", err))
	}
	// First, because the adapter may name a folder that is not there.
	dir, err := sessionFolder(h, command[1:], cwd)
	if err != nil {
		return fail(err)
	}
	c, err := loadCatalog(d, home, "")
	if err != nil {
		return fail(err)
	}
	st, err := install.ReadState(home, "")
	if err != nil {
		return fail(err)
	}
	if err := checkNoOldRole(h, home, pathsOf(foldersFrom(st, dir))); err != nil {
		return fail(err)
	}
	a := activator{h, c, home, st, d.Getenv}
	set, err := a.ready(ctx, d, st, profiles)
	if err != nil {
		return fail(err)
	}
	above := lessSpecific(st, h.Name(), dir)
	name := fmt.Sprintf("run-%d-%s", os.Getpid(), rand.Text()[:8])
	// Base is the folder the session works in.
	req, err := a.request(install.LevelSession, plan.Scope{Base: dir, Home: home}, set, packsOf(above), name, dir)
	if err != nil {
		return fail(err)
	}
	req.Args, req.ReplaceInstructions = command[1:], *replace
	if _, ok := h.(unrecordedFinder); ok {
		req.Above = usableRecords(st, h.Name()) // only these say what is a copy
	}
	p, err := h.RenderActivation(c, req)
	if err != nil {
		return fail(err)
	}
	// After the render, which refuses a set that no use could switch on.
	if h.Traits().CopiesPacks {
		if err := checkFresh(ctx, d, c, home, st, h, req, dir); err != nil {
			return fail(err)
		}
	}
	if err := reportUnrecorded(stderr, h, st, req); err != nil {
		return fail(err)
	}
	for _, r := range append(p.Reports, a.denyReports(above, set)...) {
		fmt.Fprintf(stderr, "report %s: %s\n", r.Code, r.Message)
	}

	rest, err := h.SessionArgs(p, req)
	if err != nil {
		return fail(err)
	}
	// An error can come with a path: a match in the current folder.
	file, _ := exec.LookPath(command[0])
	if unsafeBatchFile(runtime.GOOS, file, command[1:], rest) {
		return fail(fmt.Errorf("%s is a Windows batch file, and batch files do not pass the role's instructions through safely; "+
			"give the path of the real executable in its place", showText(file)))
	}
	argv := append([]string{command[0]}, rest...)
	if *dryRun {
		if _, err := install.Apply(ctx, p, install.Options{DryRun: true}); err != nil {
			return fail(err)
		}
		printDryRun(stdout, p, argv)
		return 0
	}

	// Caught before the session is written, so no signal can leave it behind.
	// One that run was started ignoring, as under nohup, stays ignored for the
	// child too. Notify with no signals would catch them all.
	signals := make(chan os.Signal, 8)
	if caught := slices.DeleteFunc(slices.Clone(waitSignals), signal.Ignored); len(caught) > 0 {
		signal.Notify(signals, caught...)
	}
	defer signal.Stop(signals)
	if _, err := install.Apply(ctx, p, install.Options{}); err != nil {
		return fail(err)
	}
	defer func() {
		if _, err := install.Remove(context.WithoutCancel(ctx), home, filepath.Join(home, ownState), p.Owner, install.Options{}); err != nil {
			fmt.Fprintf(stderr, "rig-crew run: could not clear session %s: %s\nonce that session has ended, run: %s\n", name, errText(err), clearCommand(name))
		}
	}()

	cmd := exec.Command(argv[0], argv[1:]...) // no shell and no deadline
	cmd.Stdin, cmd.Stdout, cmd.Stderr = d.Stdin, stdout, stderr
	if d.Stdin == nil {
		cmd.Stdin = os.Stdin
	}
	return runChild(cmd, signals, stderr)
}

// unsafeBatchFile reports that file is a Windows batch file and that final adds
// to user's arguments one holding a double quote. A batch file does not read Go's
// quoting back, so the text of such an argument could run as a command.
func unsafeBatchFile(goos, file string, user, final []string) bool {
	// Windows drops trailing dots and spaces from a file name.
	name := strings.ToLower(strings.TrimRight(file, ". "))
	if goos != "windows" || !strings.HasSuffix(name, ".cmd") && !strings.HasSuffix(name, ".bat") {
		return false
	}
	return slices.ContainsFunc(final, func(a string) bool {
		return strings.Contains(a, `"`) && !slices.Contains(user, a)
	})
}

// printDryRun names what run would write and start. The session name is an
// example, because each run makes its own. The command is always named whole:
// an argument that cannot be shown is escaped, so that line is not for pasting.
func printDryRun(w io.Writer, p plan.Plan, argv []string) {
	for _, f := range p.Files {
		fmt.Fprintf(w, "would write %s\n", showText(f.Path))
	}
	if p.Workflow != nil {
		fmt.Fprintf(w, "would write %s\n", showText(p.Workflow.Path))
	}
	quoted := make([]string, len(argv))
	for i, a := range argv {
		if canShow(a) {
			quoted[i] = quoteArg(a)
		} else {
			quoted[i] = strconv.Quote(a)
		}
	}
	fmt.Fprintf(w, "would run: %s\n", strings.Join(quoted, " "))
}

// runChild runs cmd to its end and gives the exit code run should have.
func runChild(cmd *exec.Cmd, signals <-chan os.Signal, stderr io.Writer) int {
	fail := failer("run", stderr)
	if err := cmd.Start(); err != nil {
		return fail(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		select {
		case s := <-signals:
			if passedOn(s) {
				_ = cmd.Process.Signal(s) // it fails only when the child has just ended
			}
		case err := <-done:
			if cmd.ProcessState == nil {
				return fail(err)
			}
			var exit *exec.ExitError
			if err != nil && !errors.As(err, &exit) {
				fail(err) // reported; the child's own code still stands
			}
			return exitCode(cmd.ProcessState)
		}
	}
}
