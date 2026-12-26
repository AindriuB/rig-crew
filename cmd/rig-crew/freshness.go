package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/plan"
)

// staleCopier is a harness that can tell which files of the copies it will use
// differ from the installed packs.
type staleCopier interface {
	StaleCopies(harness.ActivationRequest) ([]plan.File, error)
}

// checkFresh refuses a session in dir where the recorded files of an activation
// cannot be placed, a pack of req is not active, or a copy the harness will use
// is out of date or edited. It is for a harness whose activations copy the packs.
func checkFresh(ctx context.Context, d deps, c *catalog.Catalog, home string, st install.State,
	h harness.Harness, req harness.ActivationRequest, dir string) error {
	// The activations searched from dir, nearest first and the global one last.
	type level struct {
		install.ActivationState
		base string
		rank int
	}
	var levels []level
	for _, a := range activations(st) {
		l := level{a, home, len(req.Folders)}
		switch {
		case a.Harness != h.Name():
			continue
		case a.Level == install.LevelProject:
			l.base = a.Project
			if l.rank = slices.IndexFunc(req.Folders, func(f harness.Folder) bool { return sameDir(f.Path, a.Project) }); l.rank < 0 {
				continue
			}
		case a.Level != install.LevelGlobal:
			continue
		}
		levels = append(levels, l)
	}
	slices.SortStableFunc(levels, func(a, b level) int { return cmp.Compare(a.rank, b.rank) })

	// Before the rest: the skills of files that cannot be placed stay on.
	for _, l := range levels {
		if l.Unplaced {
			return unplaced(l.ActivationState, home)
		}
	}

	var missing []string
	for _, p := range req.Packs {
		if !slices.ContainsFunc(levels, func(l level) bool { return slices.Contains(l.Packs, p.Name) }) {
			missing = append(missing, p.Name)
		}
	}
	if len(missing) > 0 {
		where := " --global"
		if !sameDir(dir, home) {
			where = " --project " + quoteArg(dir)
		}
		command := "rig-crew use " + strings.Join(req.Profiles, ",") + where + harnessFlag(h.Name())
		text := fmt.Sprintf("packs not active in the session's folder or globally: %s\nto activate them, run: %s",
			strings.Join(missing, ", "), showCommand(command, "project path", dir))
		level, base := install.LevelProject, dir
		if sameDir(dir, home) {
			level, base = install.LevelGlobal, home
		}
		if !unusableRecord(st, h.Name(), level, base, home) {
			// use reads the record at the level, which run may not have, so it
			// alone can say whether these are in the way.
			if copies, _, _ := unrecordedAt(st, h, base, nil); len(copies) > 0 {
				text += "\nrun reads no record that lists these copies there; if that command is refused, do what it says:" + copyList(copies)
			}
		}
		return ownLines(text)
	}

	copier, ok := h.(staleCopier)
	if !ok {
		return fmt.Errorf("cannot check whether the active copies of harness %q are up to date", h.Name())
	}
	stale, err := copier.StaleCopies(req)
	if err != nil || len(stale) == 0 {
		return err
	}
	for _, l := range levels {
		under := h.Root(plan.Scope{Base: l.base, Home: home}) + string(filepath.Separator)
		var here []plan.File
		for _, f := range stale {
			if strings.HasPrefix(f.Path, under) {
				here = append(here, f)
			}
		}
		if len(here) == 0 {
			continue
		}
		// use there with the recorded profiles, then with the session's.
		var blocker error
		for _, profiles := range [][]string{l.Profiles, req.Profiles} {
			p, err := dryUse(ctx, d, c, home, st, h, l.ActivationState, profiles)
			if err != nil {
				blocker = err
				continue
			}
			if writes(p, here) {
				return outOfDate(h.Name(), l.ActivationState, profiles, here[0].Path)
			}
		}
		file := here[0].Path
		var conflict *install.ConflictError
		if errors.As(blocker, &conflict) {
			// Name an edited file of the copies before one that is only old.
			i := slices.IndexFunc(here, func(f plan.File) bool {
				return slices.ContainsFunc(conflict.Conflicts, func(c install.Conflict) bool { return c.Path == f.Path })
			})
			if i >= 0 {
				file = here[i].Path
			}
		}
		why := "no use command would write it"
		if blocker != nil {
			why = errText(blocker)
		}
		return ownLines(fmt.Sprintf("the active copy %s differs from the installed pack, and use cannot refresh it:\n%s", showText(file), why))
	}
	// No level holds it, so nothing is known to refresh it.
	return fmt.Errorf("the active copy %s differs from the installed pack", stale[0].Path)
}

// unplaced is the refusal for a, some of whose recorded files cannot be placed.
func unplaced(a install.ActivationState, home string) error {
	which, folder := "made globally", home
	if a.Level == install.LevelProject {
		which, folder = "in "+showText(a.Project), a.Project
	} else if a.Home != "" && a.Home != home {
		return ownLines(fmt.Sprintf("the files of the activation made globally were recorded under a different home path, so rig-crew cannot switch its skills off\nthat home is %s\nrun with the home folder that use ran with", showText(a.Home)))
	}
	text := fmt.Sprintf("some files rig-crew recorded for the activation %s lie outside %s, so it cannot switch off its skills", which, showText(folder))
	if a.Moved {
		text += "\nthe folder was moved from " + showText(a.RecordedFor)
		off := showCommand(offCommand(install.LevelProject, a.Project, a.Harness), "project path", a.Project)
		// The profiles are the record's, and quoteArg does not make any text safe
		// to paste on Windows.
		if slices.ContainsFunc(a.Profiles, func(p string) bool { return !plainName.MatchString(p) }) {
			text += "\nto switch it off, run: " + off + "\nTo take its record over instead, run use there with the profile you want."
		} else {
			use := "rig-crew use " + strings.Join(a.Profiles, ",") + " --project " + quoteArg(a.Project) + harnessFlag(a.Harness)
			text += fmt.Sprintf("\nto take its record over, run: %s\nor to switch it off, run: %s",
				showCommand(use, "project path", a.Project), off)
		}
	}
	return ownLines(text)
}

// dryUse is the plan of use at the level of a with profiles, if use would accept it.
func dryUse(ctx context.Context, d deps, c *catalog.Catalog, home string, st install.State,
	h harness.Harness, a install.ActivationState, profiles []string) (plan.Plan, error) {
	v := activator{h, c, home, st, d.Getenv}
	set, err := v.ready(ctx, d, st, profiles)
	if err != nil {
		return plan.Plan{}, err
	}
	scope, project := homeScope(home), ""
	if a.Level == install.LevelProject {
		scope, project = plan.Scope{Base: a.Project, Home: home}, a.Project
	}
	req, err := v.request(a.Level, scope, set, nil, "", project)
	if err != nil {
		return plan.Plan{}, err
	}
	p, err := h.RenderActivation(c, req)
	if err != nil {
		return plan.Plan{}, err
	}
	base := project
	if project == "" {
		base = home
	}
	if _, err := useBlocked(st, h, a.Level, base, home); err != nil {
		return p, err
	}
	_, err = install.Apply(ctx, p, install.Options{DryRun: true})
	return p, err
}

// writes reports that p leaves each of the files as it should be.
func writes(p plan.Plan, files []plan.File) bool {
	return !slices.ContainsFunc(files, func(want plan.File) bool {
		i := slices.IndexFunc(p.Files, func(f plan.File) bool { return f.Path == want.Path })
		if want.Data == nil {
			return i >= 0
		}
		return i < 0 || !bytes.Equal(p.Files[i].Data, want.Data)
	})
}

// outOfDate is the refusal that names the use command which refreshes file.
func outOfDate(harnessName string, a install.ActivationState, profiles []string, file string) error {
	where := " --global"
	if a.Level == install.LevelProject {
		where = " --project " + quoteArg(a.Project)
	}
	command := "rig-crew use " + strings.Join(profiles, ",") + where + harnessFlag(harnessName)
	replaced := slices.DeleteFunc(slices.Clone(a.Profiles), func(n string) bool { return slices.Contains(profiles, n) })
	note := ""
	if len(replaced) > 0 {
		note = "\nthe command replaces profiles " + showNames(replaced) + " active there"
	}
	return ownLines(fmt.Sprintf("the active copy %s is out of date%s\nto refresh it, run: %s",
		showText(file), note, showCommand(command, "project path", a.Project)))
}
