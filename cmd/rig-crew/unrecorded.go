package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/plan"
)

// unrecordedFinder is a harness that can tell its own copies under a folder that
// none of the records lists, and how to be rid of them.
type unrecordedFinder interface {
	Unrecorded(at harness.Folder, records []harness.Active) (copies []string, advice string, reports []plan.Report)
}

// unrecordedAt looks under base against every activation of h that st holds. A
// harness that cannot tell finds nothing.
func unrecordedAt(st install.State, h harness.Harness, base string) ([]string, string, []plan.Report) {
	finder, ok := h.(unrecordedFinder)
	if !ok {
		return nil, "", nil
	}
	// No record is at session level, so none is left out.
	records := activeBeside(st, h.Name(), install.LevelSession, "")
	return finder.Unrecorded(harness.Folder{Path: base, FS: os.DirFS(base)}, records)
}

func printReports(stderr io.Writer, reports []plan.Report) {
	for _, r := range reports {
		fmt.Fprintf(stderr, "report %s: %s\n", r.Code, r.Message)
	}
}

// copyList is copies, one to a line.
func copyList(copies []string) string {
	var b strings.Builder
	for _, c := range copies {
		b.WriteString("\n  " + showText(c))
	}
	return b.String()
}

// copyLines lists copies, and then says what to do with them.
func copyLines(copies []string, advice string) string {
	return copyList(copies) + "\n" + advice
}

// unusableRecord reports a record at the level that names another folder or
// home. use says what it makes of that itself.
func unusableRecord(st install.State, harnessName, level, project, home string) bool {
	return slices.ContainsFunc(activations(st), func(a install.ActivationState) bool {
		return a.Harness == harnessName && a.Level == level && (level == install.LevelGlobal || sameDir(a.Project, project)) &&
			(a.Unplaced || a.Home != "" && a.Home != home)
	})
}

// useBlocked is the refusal of use at a level where there are copies that no
// record lists. base is the home folder or the project.
func useBlocked(st install.State, h harness.Harness, level, base, home string) ([]plan.Report, error) {
	if unusableRecord(st, h.Name(), level, base, home) {
		return nil, nil
	}
	copies, advice, reports := unrecordedAt(st, h, base)
	if len(copies) == 0 {
		return reports, nil
	}
	return reports, ownLines("copies that no record read here lists are there, so nothing is changed:" + copyLines(copies, advice))
}

// reportUnrecorded prints, for run, one report for each folder of the session
// that holds copies that no record lists.
func reportUnrecorded(stderr io.Writer, h harness.Harness, st install.State, req harness.ActivationRequest) error {
	finder, ok := h.(unrecordedFinder)
	if !ok {
		if h.Traits().CopiesPacks {
			return fmt.Errorf("cannot check for copies that no record lists, for harness %q", h.Name())
		}
		return nil
	}
	home := req.Scope.Home
	bases := slices.DeleteFunc(slices.Clone(req.Folders), func(f harness.Folder) bool { return sameDir(f.Path, home) })
	bases = append(bases, harness.Folder{Path: home, FS: os.DirFS(home)})
	for _, at := range bases {
		copies, _, reports := finder.Unrecorded(at, req.Above)
		printReports(stderr, reports)
		if len(copies) == 0 {
			continue
		}
		command := offCommand(install.LevelProject, at.Path, h.Name())
		if at.Path == home {
			command = offCommand(install.LevelGlobal, "", h.Name())
		}
		// run reads listed records only, and cannot say that no record lists them.
		fmt.Fprintf(stderr, "report unrecorded-copies: %s holds skill copies that no record run reads lists, and they are switched off for this session; "+
			"this command removes what rig-crew recorded there and then lists what is left, or says why it cannot: %s\n",
			showText(at.Path), showCommand(command, "project path", at.Path))
	}
	return nil
}

type unrecordedOut struct {
	Project string `json:"project,omitempty"`
	Harness string `json:"harness"`
	Path    string `json:"path"`
}

// listedProjects are the projects on the global list, which may hold no
// activation at all.
func listedProjects(home string) []string {
	var m struct {
		Projects []string `json:"projects"`
	}
	data, err := os.ReadFile(filepath.Join(home, ownState, "manifest.json"))
	if err != nil || json.Unmarshal(data, &m) != nil {
		return nil // ReadState has read it already, and reports what is wrong
	}
	return m.Projects
}

// statusUnrecorded looks in the home folder and in each listed project, or in
// project alone when one is given. It also gives the advice of each harness.
func statusUnrecorded(d deps, home, project string, st install.State, stderr io.Writer) ([]unrecordedOut, []string) {
	projects := listedProjects(home)
	if project != "" {
		projects = []string{project}
	}
	slices.Sort(projects)
	var out []unrecordedOut
	var advices []string
	for _, name := range d.Registry.Names() {
		h, err := d.Registry.Lookup(name)
		if err != nil {
			continue
		}
		for _, p := range append([]string{""}, slices.Compact(projects)...) {
			base := p
			if p == "" {
				base = home
			}
			copies, advice, reports := unrecordedAt(st, h, base)
			printReports(stderr, reports)
			for _, c := range copies {
				out = append(out, unrecordedOut{p, name, c})
			}
			if len(copies) > 0 && !slices.Contains(advices, advice) {
				advices = append(advices, advice)
			}
		}
	}
	return out, advices
}
