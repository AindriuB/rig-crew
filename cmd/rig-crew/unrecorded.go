package main

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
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

// entriesFinder is a harness whose leftovers are entries in settings files,
// which the home folder keeps elsewhere than a project does.
type entriesFinder interface {
	UnrecordedNoun() string
	UnrecordedEntries(at harness.Folder, home bool, records []harness.Active, gone []string, rewritten map[string][]byte) (
		paths []string, entries map[string][]string, advice string, reports []plan.Report)
}

// unrecordedItem is one thing no record lists: a folder or file, or a settings
// file with the entries to remove from it.
type unrecordedItem struct {
	path    string
	entries []string
}

type looker struct {
	noun string // "" for copies
	look func(at harness.Folder, home bool, records []harness.Active, gone []string, rewritten map[string][]byte) ([]unrecordedItem, string, []plan.Report)
}

// lookerOf asks h for either way of finding what no record lists.
func lookerOf(h harness.Harness) (looker, bool) {
	switch f := h.(type) {
	case unrecordedFinder:
		return looker{look: func(at harness.Folder, _ bool, records []harness.Active, gone []string, _ map[string][]byte) ([]unrecordedItem, string, []plan.Report) {
			copies, advice, reports := f.Unrecorded(at, records, gone)
			var items []unrecordedItem
			for _, c := range copies {
				items = append(items, unrecordedItem{path: c})
			}
			return items, advice, reports
		}}, true
	case entriesFinder:
		return looker{noun: f.UnrecordedNoun(), look: func(at harness.Folder, home bool, records []harness.Active, gone []string, rewritten map[string][]byte) ([]unrecordedItem, string, []plan.Report) {
			paths, entries, advice, reports := f.UnrecordedEntries(at, home, records, gone, rewritten)
			var items []unrecordedItem
			for _, p := range paths {
				items = append(items, unrecordedItem{p, entries[p]})
			}
			return items, advice, reports
		}}, true
	}
	return looker{}, false
}

func (l looker) what() string {
	if l.noun == "" {
		return "copies"
	}
	return l.noun
}

// entryList is entries, one to a line, below the path of their file.
func entryList(entries []string) string {
	var b strings.Builder
	for _, e := range entries {
		b.WriteString("\n    " + showText(e))
	}
	return b.String()
}

// itemLines lists items, and then says what to do with them.
func itemLines(items []unrecordedItem, advice string) string {
	var b strings.Builder
	for _, i := range items {
		b.WriteString(copyList([]string{i.path}) + entryList(i.entries))
	}
	return b.String() + "\n" + advice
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

// unrecordedAt looks under base for copies, against every activation of h that
// st holds, with the files of gone taken as removed. A harness that cannot tell
// finds nothing.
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

// holdsNothing reports a folder with no file at any depth, as a killed removal
// leaves. A link, and what cannot be read, count as a file.
func holdsNothing(dir string) bool {
	return filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			return fs.ErrExist
		}
		return err
	}) == nil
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
	folders = slices.DeleteFunc(folders, holdsNothing)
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
		// Its file alone, so that nothing it names is opened.
		own := install.State{Activations: install.ReadProject(home, base).Records}.TakenOver()
		st.Activations = append(st.Activations, own.Activations...)
	}
	if unusableRecord(st, h.Name(), level, base, home) {
		return nil
	}
	return usersBlocked(st, h, level, base)
}

// byHand is the refusal of use and use --off in a project whose record of h
// names another folder or home and is no proven move, or whose file cannot be
// read as a record. It says how to clear that by hand.
func byHand(d deps, h harness.Harness, home, project string, stderr io.Writer) error {
	f := install.ReadProject(home, project)
	recordOf := func(h harness.Harness) *install.ActivationState {
		i := slices.IndexFunc(f.Records, func(a install.ActivationState) bool { return a.Owner == h.ActivationOwner(install.LevelProject) })
		if i < 0 {
			return nil
		}
		return &f.Records[i]
	}
	why := "it is not a record that rig-crew can read"
	if !f.Invalid {
		mine := recordOf(h)
		switch {
		case mine == nil || !mine.Unusable || f.NoList:
			return nil
		case mine.Unchecked != nil:
			return mine.Unchecked
		case mine.Home != "" && mine.Home != home:
			why = "it was made under another home, " + showText(mine.Home)
		default:
			why = "it was made for " + showText(mine.RecordedFor) + ", not for this folder, and that is not shown to be a move: " +
				"only a folder on your list that has no record any more counts as moved"
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "the record %s cannot be used: %s\nnothing is changed. To clear it by hand, in this order:", showText(f.Path), why)
	// Another harness's sound record would be orphaned by moving the file.
	var removed []install.ActivationState
	for _, name := range d.Registry.Names() {
		other, err := d.Registry.Lookup(name)
		if err != nil || name == h.Name() || f.Invalid {
			continue
		}
		if a := recordOf(other); a != nil && !a.Unusable && a.Level == install.LevelProject {
			removed = append(removed, *a)
			fmt.Fprintf(&b, "\nswitch %s off first, run: %s", showName(name),
				showCommand(offCommand(install.LevelProject, project, name), "project path or harness", project))
		}
	}
	fmt.Fprintf(&b, "\nmove the record file out of the project: %s", showText(f.Path))
	// What no record will then list, with what was just removed still counted.
	st := install.State{Activations: removed}.TakenOver()
	for _, name := range d.Registry.Names() {
		other, err := d.Registry.Lookup(name)
		if err != nil {
			continue
		}
		l, ok := lookerOf(other)
		if !ok {
			continue
		}
		items, advice, reports := l.look(harness.Folder{Path: project, FS: os.DirFS(project)}, false, usableRecords(st, name), nil, nil)
		printReports(stderr, reports)
		if len(items) > 0 {
			fmt.Fprintf(&b, "\nthen see to these %s, which no record will list:%s", l.what(), itemLines(items, advice))
		}
	}
	b.WriteString("\nthen run the command again")
	return ownLines(b.String())
}

// useBlocked is the refusal of use at a level where there is a user's folder in
// a recorded place, or something that no record lists.
func useBlocked(st install.State, h harness.Harness, level, base, home string) ([]plan.Report, error) {
	if unusableRecord(st, h.Name(), level, base, home) {
		return nil, nil
	}
	if err := usersBlocked(st, h, level, base); err != nil {
		return nil, err
	}
	l, ok := lookerOf(h)
	if !ok {
		return nil, nil
	}
	items, advice, reports := l.look(harness.Folder{Path: base, FS: os.DirFS(base)}, level == install.LevelGlobal, usableRecords(st, h.Name()), nil, nil)
	if len(items) == 0 {
		return reports, nil
	}
	return reports, ownLines(l.what() + " that no record read here lists are there, so nothing is changed:" + itemLines(items, advice))
}

// leftBehind lists what use --off leaves at a level that no record lists. res is
// what was, or on a dry run would be, removed for owner; st is read before that
// on a dry run, and after it otherwise.
func leftBehind(st install.State, l looker, harnessName, level, base, owner string, res install.Result, dryRun bool) ([]unrecordedItem, string, []plan.Report) {
	var gone []string
	if dryRun {
		project := base
		st.Activations = slices.DeleteFunc(slices.Clone(st.Activations), func(a install.ActivationState) bool {
			return a.Owner == owner && inManifest(a, harnessName, level, project)
		})
		for _, a := range res.Actions {
			if a.Kind == install.KindRemove {
				gone = append(gone, a.Path)
			}
		}
	}
	// res holds rewritten files on a dry run only.
	return l.look(harness.Folder{Path: base, FS: os.DirFS(base)}, level == install.LevelGlobal, usableRecords(st, harnessName), gone, res.Rewritten)
}

// reportUnrecorded prints, for run, one report for each folder of the session
// that holds something that no record lists.
func reportUnrecorded(stderr io.Writer, h harness.Harness, st install.State, req harness.ActivationRequest) error {
	l, ok := lookerOf(h)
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
		items, _, reports := l.look(at, at.Path == home, req.Above, nil, nil)
		printReports(stderr, reports)
		if len(items) == 0 {
			continue
		}
		command := offCommand(install.LevelProject, at.Path, h.Name())
		if at.Path == home {
			command = offCommand(install.LevelGlobal, "", h.Name())
		}
		holds := "skill copies that no record run reads lists, and they are switched off for this session"
		if l.noun != "" {
			holds = l.noun + " that no record run reads lists; this session switches off those of packs it does not use, and permissions there still apply"
		}
		// run reads listed records only, and cannot say that no record lists them.
		fmt.Fprintf(stderr, "report unrecorded-copies: %s holds %s; "+
			"this command removes what rig-crew recorded there and then lists what is left, or says why it cannot: %s\n",
			showText(at.Path), holds, showCommand(command, "project path", at.Path))
	}
	return nil
}

type unrecordedOut struct {
	Project string `json:"project,omitempty"`
	Harness string `json:"harness"`
	Path    string `json:"path"`
	// Entries are what to remove from the file at Path.
	Entries []string `json:"entries,omitempty"`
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
// project alone when one is given. It also gives the advice line of each harness.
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
		l, ok := lookerOf(h)
		if !ok {
			continue
		}
		for _, p := range append([]string{""}, slices.Compact(projects)...) {
			base := p
			if p == "" {
				base = home
			} else if l.noun != "" && sameDir(p, home) {
				continue // the home folder has its own settings file, looked at already
			}
			items, advice, reports := l.look(harness.Folder{Path: base, FS: os.DirFS(base)}, p == "", usableRecords(st, name), nil, nil)
			printReports(stderr, reports)
			for _, i := range items {
				out = append(out, unrecordedOut{p, name, i.path, i.entries})
			}
			line := "unrecorded " + l.what() + " are in no rig-crew record; " + advice
			if len(items) > 0 && !slices.Contains(advices, line) {
				advices = append(advices, line)
			}
		}
	}
	return out, advices
}
