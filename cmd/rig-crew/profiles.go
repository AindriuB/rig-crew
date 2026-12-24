package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/model"
	"github.com/AindriuB/rig-crew/internal/plan"
)

type profileOut struct {
	Name     string   `json:"name"`
	Packs    []string `json:"packs"`
	Workflow string   `json:"workflow"`
	Source   string   `json:"source"`
}

type profileListOut struct {
	Profiles []profileOut `json:"profiles"`
}

func profileOf(p model.Profile) profileOut {
	return profileOut{Name: p.Name, Packs: p.Packs, Workflow: p.Workflow, Source: p.Source}
}

func printProfile(stdout io.Writer, p profileOut) {
	wf := p.Workflow
	if wf == "" {
		wf = "-"
	}
	fmt.Fprintf(stdout, "%s  packs: %s  workflow: %s  source: %s\n", p.Name, strings.Join(p.Packs, ", "), wf, p.Source)
}

func runProfile(ctx context.Context, args []string, stdout, stderr io.Writer, d deps) int {
	if len(args) > 0 {
		switch args[0] {
		case "new":
			return runProfileNew(ctx, args[1:], stdout, stderr, d)
		case "list", "show":
			return runProfileRead(args[0], args[1:], stdout, stderr, d)
		}
	}
	fmt.Fprintln(stderr, "usage: rig-crew profile new <name> --packs a,b [--workflow w] | profile list | profile show <name>")
	return 2
}

func runProfileRead(sub string, args []string, stdout, stderr io.Writer, d deps) int {
	name := "profile " + sub
	f := newFlags(name, stderr, false, false, false, false)
	names, ok := parseMixed(f.fs, args)
	if !ok {
		return 2
	}
	if (sub == "show") != (len(names) == 1) || len(names) > 1 {
		fmt.Fprintln(stderr, "usage: rig-crew profile list | profile show <name> [--json]")
		return 2
	}
	home, ok := homeOf(name, d, stderr)
	if !ok {
		return 2
	}
	fail := failer(name, stderr)
	c, err := loadCatalog(d, home, "")
	if err != nil {
		return fail(err)
	}
	if sub == "show" {
		p, err := c.Profile(names[0])
		if err != nil {
			return fail(err)
		}
		if *f.json {
			return printJSON(stdout, profileOf(p))
		}
		printProfile(stdout, profileOf(p))
		return 0
	}
	out := profileListOut{Profiles: []profileOut{}}
	for _, p := range c.Profiles() {
		out.Profiles = append(out.Profiles, profileOf(p))
	}
	if *f.json {
		return printJSON(stdout, out)
	}
	for _, p := range out.Profiles {
		printProfile(stdout, p)
	}
	return 0
}

func runProfileNew(ctx context.Context, args []string, stdout, stderr io.Writer, d deps) int {
	f := newFlags("profile new", stderr, false, false, true, true)
	list := f.fs.String("packs", "", "comma-separated pack names")
	names, ok := parseMixed(f.fs, args)
	if !ok {
		return 2
	}
	if len(names) != 1 || *list == "" {
		fmt.Fprintln(stderr, "usage: rig-crew profile new <name> --packs a,b [--workflow w] [--dry-run] [--json]")
		return 2
	}
	home, ok := homeOf("profile new", d, stderr)
	if !ok {
		return 2
	}
	fail := failer("profile new", stderr)
	name := names[0]
	// The name becomes a file name, and the catalog loads only kebab-case.
	if !regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`).MatchString(name) {
		return fail(fmt.Errorf("profile name %q is not kebab-case", name))
	}
	c, err := loadCatalog(d, home, "")
	if err != nil {
		return fail(err)
	}
	var packs []string
	for _, p := range strings.Split(*list, ",") {
		if _, err := c.Pack(p); err != nil {
			return fail(err)
		}
		if !slices.Contains(packs, p) {
			packs = append(packs, p)
		}
	}
	if *f.wf != "" {
		if _, err := c.Workflow(*f.wf); err != nil {
			return fail(err)
		}
	}
	state := filepath.Join(home, ownState)
	path := filepath.Join(state, "profiles", name+".json")
	if _, err := os.Lstat(path); err == nil {
		return fail(fmt.Errorf("%s already exists; nothing written", path))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fail(err)
	}
	data, err := json.MarshalIndent(struct {
		Name     string   `json:"name"`
		Packs    []string `json:"packs"`
		Workflow string   `json:"workflow,omitempty"`
	}{name, packs, *f.wf}, "", "  ")
	if err != nil {
		return fail(err)
	}
	res, err := install.CreateFile(ctx, state, path, append(data, '\n'), install.Options{DryRun: *f.dryRun})
	if err != nil {
		return fail(err)
	}
	return printResult(stdout, stderr, *f.json, res, plan.Plan{})
}
