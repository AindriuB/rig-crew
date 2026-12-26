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
	Unrecorded(at harness.Folder, records []harness.Active, gone []string) (copies []string, advice string, reports []plan.Report)
}

// usersFinder is a harness that can tell which folders that the records there
// list files in are now the user's own, and how to go on.
type usersFinder interface {
	Users(records, there []harness.Active) (folders []string, advice string)
}

// usableRecords are the activations of the harness that run reads, with every
// file placed.
func usableRecords(st install.State, harnessName string) []harness.Active {
	st.Activations = slices.DeleteFunc(slices.Clone(st.Activations), func(a install.ActivationState) bool { return a.Unplaced })
	// No record is at session level, so none is left out.
	return activeBeside(st, harnessName, install.LevelSession, "")
}

// inManifest reports a record of the harness in the manifest at the level,
// whatever level it says it is.
func inManifest(a install.ActivationState, harnessName, level, project string) bool {
	return a.Harness == harnessName && a.Scope == level && (level == install.LevelGlobal || sameDir(a.Project, project))
}

// unrecordedAt looks under base against every activation of h that st holds,
// with the files of gone taken as removed. A harness that cannot tell finds nothing.
func unrecordedAt(st install.State, h harness.Harness, base string, gone []string) ([]string, string, []plan.Report) {
	finder, ok := h.(unrecordedFinder)
	if !ok {
		return nil, "", nil
	}
	return finder.Unrecorded(harness.Folder{Path: base, FS: os.DirFS(base)}, usableRecords(st, h.Name()), gone)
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

// usersBlocked is the refusal of use and use --off at a level whose record
// lists files in a folder that is now the user's own. base is the home folder or
// the project. The caller leaves an unusable record be.
func usersBlocked(st install.State, h harness.Harness, level, base string) error {
	finder, ok := h.(usersFinder)
	if !ok {
		return nil
	}
	var there []harness.Active
	for _, a := range st.Activations {
		if inManifest(a, h.Name(), level, base) {
			there = append(there, harness.Active{Level: a.Level, Project: a.Project, Files: a.Files})
		}
	}
	folders, advice := finder.Users(usableRecords(st, h.Name()), there)
	if len(folders) == 0 {
		return nil
	}
	return ownLines("folders that rig-crew's record there lists are now your own, so nothing is changed:" + copyLines(folders, advice))
}

// usersBlockedUnread is usersBlocked where ReadState failed and gave only st,
// perhaps for the manifest of another project. The record at the level is read
// by itself, and an unusable one is left be.
func usersBlockedUnread(st install.State, h harness.Harness, level, base, home string) error {
	// st holds the global records already, if they can be read at all.
	if level == install.LevelProject {
		// Read as a home's, its records come back even if a listed one fails.
		own, _ := install.ReadState(base, "")
		for _, a := range own.Activations {
			// The others are of projects that this manifest lists.
			if a.Scope == "global" {
				a.Scope, a.Project = "project", base
				st.Activations = append(st.Activations, a)
			}
		}
	}
	if unusableRecord(st, h.Name(), level, base, home) {
		return nil
	}
	return usersBlocked(st, h, level, base)
}

// useBlocked is the refusal of use at a level where there is a user's folder in
// a recorded place, or a copy that no record lists.
func useBlocked(st install.State, h harness.Harness, level, base, home string) ([]plan.Report, error) {
	if unusableRecord(st, h.Name(), level, base, home) {
		return nil, nil
	}
	if err := usersBlocked(st, h, level, base); err != nil {
		return nil, err
	}
	copies, advice, reports := unrecordedAt(st, h, base, nil)
	if len(copies) == 0 {
		return reports, nil
	}
	return reports, ownLines("copies that no record read here lists are there, so nothing is changed:" + copyLines(copies, advice))
}

// leftBehind lists what use --off leaves at a level that no record lists. res is
// what was, or on a dry run would be, removed for owner; st is read before that
// on a dry run, and after it otherwise.
func leftBehind(st install.State, h harness.Harness, level, base, owner string, res install.Result, dryRun bool) ([]string, string, []plan.Report) {
	var gone []string
	if dryRun {
		project := base
		st.Activations = slices.DeleteFunc(slices.Clone(st.Activations), func(a install.ActivationState) bool {
			return a.Owner == owner && inManifest(a, h.Name(), level, project)
		})
		for _, a := range res.Actions {
			if a.Kind == install.KindRemove {
				gone = append(gone, a.Path)
			}
		}
	}
	return unrecordedAt(st, h, base, gone)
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
		copies, _, reports := finder.Unrecorded(at, req.Above, nil)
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
			copies, advice, reports := unrecordedAt(st, h, base, nil)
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
