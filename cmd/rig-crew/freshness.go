package main

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/AindriuB/rig-crew/internal/activate"
	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/install"
)

// checkFresh refuses a session in dir where a pack of set is not active, or the
// copy the harness will use is out of date or edited. It is for a harness whose
// activations copy the packs. Copies farther away than those are not looked at.
func checkFresh(ctx context.Context, d deps, c *catalog.Catalog, home string, st install.State,
	h harness.Harness, set activate.Set, folders []harness.Folder, dir string) error {
	// The activations searched from dir, nearest first and the global one last.
	type level struct {
		install.ActivationState
		rank  int
		files map[string]bool // relative to its folder
	}
	var levels []level
	for _, a := range activations(st) {
		base, rank := home, len(folders)
		switch {
		case a.Harness != h.Name():
			continue
		case a.Level == install.LevelProject:
			base = a.Project
			if rank = slices.IndexFunc(folders, func(f harness.Folder) bool { return sameDir(f.Path, a.Project) }); rank < 0 {
				continue
			}
		case a.Level != install.LevelGlobal:
			continue
		}
		l := level{a, rank, map[string]bool{}}
		for _, f := range a.Files {
			if rel, err := filepath.Rel(base, f); err == nil {
				l.files[rel] = true
			}
		}
		levels = append(levels, l)
	}
	slices.SortStableFunc(levels, func(a, b level) int { return cmp.Compare(a.rank, b.rank) })

	used := make([]bool, len(levels))
	var missing []string
	for _, n := range packNames(set) {
		i := slices.IndexFunc(levels, func(l level) bool { return slices.Contains(l.Packs, n) })
		if i < 0 {
			missing = append(missing, n)
			continue
		}
		used[i] = true
	}
	if len(missing) > 0 {
		where := " --global"
		if !sameDir(dir, home) {
			where = " --project " + quoteArg(dir)
		}
		command := "rig-crew use " + strings.Join(set.Profiles, ",") + where + harnessFlag(h.Name())
		return ownLines(fmt.Sprintf("packs not active in the session's folder or globally: %s\nto activate them, run: %s",
			strings.Join(missing, ", "), showCommand(command, "project path", dir)))
	}
	// A nearer activation holding the same file as a used one is used instead of
	// it for that file, so it is checked too.
	for i := len(levels) - 2; i >= 0; i-- {
		for j := i + 1; j < len(levels) && !used[i]; j++ {
			for f := range levels[j].files {
				used[i] = used[i] || used[j] && levels[i].files[f]
			}
		}
	}
	for i, l := range levels {
		if !used[i] {
			continue
		}
		// A dry run of the same use: it fails on an edited file and reports a
		// change for an out of date one.
		changed, err := wouldChange(ctx, d, c, home, st, l.ActivationState, nil)
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		where := " --global"
		if l.Level == install.LevelProject {
			where = " --project " + quoteArg(l.Project)
		}
		command := "rig-crew use " + strings.Join(l.Profiles, ",") + where + harnessFlag(l.Harness)
		return ownLines(fmt.Sprintf("the active copy of profiles %s is out of date\nto refresh it, run: %s",
			showNames(l.Profiles), showCommand(command, "project path", l.Project)))
	}
	return nil
}
