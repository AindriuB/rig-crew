package main

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/install"
)

const sessionNote = "only once that session has ended"

type installedOut struct {
	Name      string   `json:"name"`
	Harnesses []string `json:"harnesses"`
}

type levelOut struct {
	Project     string   `json:"project,omitempty"`
	Harness     string   `json:"harness"`
	Profiles    []string `json:"profiles"`
	Packs       []string `json:"packs"`
	AlwaysBytes int      `json:"alwaysBytes"`
	Unknown     []string `json:"unknown,omitempty"` // packs not in the catalog, so not counted
	// RecordedFor is the folder a project's record names, when not Project.
	RecordedFor string `json:"recordedFor,omitempty"`
}

type sessionOut struct {
	Name     string   `json:"name"`
	Harness  string   `json:"harness"`
	Profiles []string `json:"profiles"`
	Command  string   `json:"command"` // to run only once the session has ended
}

type statusOut struct {
	Installed []installedOut `json:"installed"`
	Global    []levelOut     `json:"global"`
	Projects  []levelOut     `json:"projects"`
	Stale     []string       `json:"stale"`
	Outdated  []outdatedOut  `json:"outdated"`
	Sessions  []sessionOut   `json:"sessions"`
	// Unrecorded are copies, and settings entries with their files, that no record lists.
	Unrecorded []unrecordedOut `json:"unrecorded,omitempty"`
}

// levelOf describes one activation, with the always-on steering size of its packs.
func levelOf(c *catalog.Catalog, a install.ActivationState) levelOut {
	l := levelOut{Project: a.Project, Harness: a.Harness, Profiles: a.Profiles, Packs: a.Packs, RecordedFor: a.RecordedFor}
	for _, n := range a.Packs {
		p, err := c.Pack(n)
		if err != nil {
			l.Unknown = append(l.Unknown, n)
			continue
		}
		for _, st := range p.Steering {
			if st.Load == "always" {
				l.AlwaysBytes += len(st.Body)
			}
		}
	}
	return l
}

func (l levelOut) String() string {
	s := fmt.Sprintf("profiles %s  packs %s  always-on steering %d bytes", showNames(l.Profiles), showNames(l.Packs), l.AlwaysBytes)
	if len(l.Unknown) > 0 {
		s += " (not in the catalog: " + showNames(l.Unknown) + ")"
	}
	s += "  harness " + showName(l.Harness)
	if l.RecordedFor != "" {
		s += "  recorded for " + showText(l.RecordedFor)
	}
	return s
}

func runStatus(ctx context.Context, args []string, stdout, stderr io.Writer, d deps) int {
	f := newFlags("status", stderr, false, false, false, false)
	f.project = f.fs.String("project", "", "show this project only")
	if !f.parse("status", args, stderr) {
		return 2
	}
	home, ok := homeOf("status", d, stderr)
	if !ok {
		return 2
	}
	project := ""
	if *f.project != "" {
		if project, ok = projectDir("status", *f.project, home, stderr); !ok {
			return 2
		}
	}
	fail := failer("status", stderr)
	c, err := loadCatalog(d, home, "")
	if err != nil {
		return fail(err)
	}
	st, err := install.ReadState(home, project)
	if err != nil {
		return fail(err)
	}
	st = st.TakenOver()
	out := statusOut{Installed: []installedOut{}, Global: []levelOut{}, Projects: []levelOut{}, Stale: st.Stale, Sessions: []sessionOut{}}
	installed := map[string][]string{} // harnesses by pack name
	for _, p := range st.Packs {
		if n, ok := packOwner(p.Owner); ok && p.Scope == "global" {
			installed[n] = append(installed[n], p.Harness)
		}
	}
	for _, n := range slices.Sorted(maps.Keys(installed)) {
		out.Installed = append(out.Installed, installedOut{n, installed[n]})
	}
	for _, a := range activations(st) {
		switch a.Level {
		case install.LevelGlobal:
			out.Global = append(out.Global, levelOf(c, a))
		case install.LevelProject:
			if project == "" || sameDir(project, a.Project) {
				out.Projects = append(out.Projects, levelOf(c, a))
			}
		case install.LevelSession:
			name := strings.TrimPrefix(a.Owner, "session:")
			out.Sessions = append(out.Sessions, sessionOut{name, a.Harness, a.Profiles, offCommand(install.LevelSession, name, a.Harness)})
		}
	}
	out.Outdated = outdated(ctx, d, home, st, "", nil)
	var advices []string
	out.Unrecorded, advices = statusUnrecorded(d, home, project, st, stderr)
	if *f.json {
		return printJSON(stdout, out)
	}
	fmt.Fprintln(stdout, "installed:")
	for _, p := range out.Installed {
		fmt.Fprintf(stdout, "  %s  %s\n", showName(p.Name), showNames(p.Harnesses))
	}
	if len(out.Global) == 0 {
		fmt.Fprintln(stdout, "global: nothing active")
	}
	for _, l := range out.Global {
		fmt.Fprintf(stdout, "global: %s\n", l)
	}
	for _, l := range out.Projects {
		fmt.Fprintf(stdout, "project %s: %s\n", showText(l.Project), l)
	}
	if project != "" && len(out.Projects) == 0 {
		fmt.Fprintf(stdout, "project %s: nothing active\n", showText(project))
	}
	for _, s := range out.Stale {
		fmt.Fprintf(stdout, "stale %s: its record is gone; if the folder was moved, use in the new place takes it over\n", showText(s))
	}
	for _, o := range out.Outdated {
		fmt.Fprintln(stdout, o)
	}
	for _, u := range out.Unrecorded {
		fmt.Fprintf(stdout, "unrecorded %s  harness %s%s\n", showText(u.Path), showName(u.Harness), entryList(u.Entries))
	}
	for _, a := range advices {
		fmt.Fprintln(stdout, a)
	}
	for _, s := range out.Sessions {
		fmt.Fprintf(stdout, "session %s: profiles %s  harness %s; %s, run: %s\n", showName(s.Name), showNames(s.Profiles), showName(s.Harness), sessionNote, showCommand(s.Command, "session name or harness", s.Name))
	}
	return 0
}
