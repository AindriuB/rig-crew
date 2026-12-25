package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/plan"
)

// install --role and the pack commands write the same folders under records that
// do not see each other. Where a harness's trait says so, neither may work where
// the other is recorded.

// checkNoOldRole refuses use and run where an old role is recorded in one of
// folders or in the home folder. A manifest that cannot be read refuses too.
func checkNoOldRole(h harness.Harness, home string, folders []string) error {
	if !h.Traits().RoleInstallClashes {
		return nil
	}
	var found strings.Builder
	look := func(scope plan.Scope, level, where string) error {
		root := h.Root(scope)
		roles, err := install.ReadV1(root)
		if link := (*install.SymlinkError)(nil); errors.As(err, &link) && link.Path == root {
			// run writes nothing there, so "refusing to write through it" would be wrong.
			return ownLines(showText(root) + " is a symlink or junction, so rig-crew cannot check for an older install --role behind the link; make it a real folder")
		}
		if err != nil {
			return err
		}
		for _, r := range roles {
			what, value := "role name", r.Role
			if canShow(r.Role) {
				what, value = "project path", scope.Base
			}
			command := "rig-crew uninstall --role " + quoteArg(r.Role) + " --harness " + quoteArg(h.Name()) + level
			fmt.Fprintf(&found, "\n  role %s is installed %s; to remove it, run: %s",
				showName(r.Role), where, showCommand(command, what, value))
		}
		return nil
	}
	if err := look(homeScope(home), " --global", "globally"); err != nil {
		return err
	}
	for _, dir := range folders {
		if sameDir(dir, home) {
			continue // looked at already
		}
		scope := plan.Scope{Base: dir, Home: home}
		if err := look(scope, " --project "+quoteArg(dir), "in project "+showText(dir)); err != nil {
			return err
		}
	}
	if found.Len() == 0 {
		return nil
	}
	return ownLines("an older install --role is recorded, and it writes the same skill folders:" + found.String())
}

// checkNoActivation refuses install --role where an activation of the harness is
// recorded globally or for the project of scope.
func checkNoActivation(h harness.Harness, scope plan.Scope) error {
	if !h.Traits().RoleInstallClashes {
		return nil
	}
	dir := ""
	if !scope.Global {
		dir = scope.Base
	}
	st, err := install.ReadState(scope.Home, dir)
	if err != nil {
		return err
	}
	var found strings.Builder
	for _, a := range activations(st) {
		where, project := "globally", ""
		switch {
		case a.Harness != h.Name():
			continue
		// ReadState read dir under this spelling, so a link or another case matches.
		case a.Level == install.LevelProject && a.Project == dir:
			where, project = "in project "+showText(a.Project), a.Project
		case a.Level != install.LevelGlobal:
			continue
		}
		fmt.Fprintf(&found, "\n  %s is active %s; to turn it off, run: %s", showName(a.Harness), where,
			showCommand(offCommand(a.Level, project, a.Harness), "project path or harness", project))
	}
	if found.Len() == 0 {
		return nil
	}
	return ownLines("packs are active, and install --role writes the same skill folders:" + found.String())
}

func pathsOf(folders []harness.Folder) []string {
	out := make([]string, len(folders))
	for i, f := range folders {
		out[i] = f.Path
	}
	return out
}
