package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/install"
	"github.com/AindriuB/rig-crew/internal/plan"
)

// install --role of an earlier rig-crew wrote a role's files into the harness
// folder, under a record the pack commands do not see.

// checkNoOldRole refuses use and run where an old role is recorded in one of
// folders or in the home folder, if the harness writes the same folders.
func checkNoOldRole(h harness.Harness, home string, folders []string) error {
	if !h.Traits().RoleInstallClashes {
		return nil
	}
	found, err := oldRoles(h, home, folders, false)
	if err != nil || found == "" {
		return err
	}
	return ownLines("an older install --role is recorded, and it writes the same skill folders:" + found)
}

// checkNoOldInstall refuses install --role where an old role of any harness is
// recorded in the home folder or in one of folders.
func checkNoOldInstall(reg *harness.Registry, own, home string, folders []string) error {
	var all strings.Builder
	for _, name := range reg.Names() {
		h, err := reg.Lookup(name)
		if err != nil {
			return err
		}
		// Nothing is written for another harness, so its linked folder is no bar.
		found, err := oldRoles(h, home, folders, name != own)
		if err != nil {
			return err
		}
		all.WriteString(found)
	}
	if all.Len() == 0 {
		return nil
	}
	return ownLines("an older install --role is recorded; remove it first:" + all.String())
}

// oldRoles has a line with the removal command for each old role of h recorded in
// the home folder or in one of folders. A manifest that cannot be read is an
// error; so is a linked harness folder, unless skipLinked.
func oldRoles(h harness.Harness, home string, folders []string, skipLinked bool) (string, error) {
	var found strings.Builder
	look := func(scope plan.Scope, level, where string) error {
		root := h.Root(scope)
		roles, err := install.ReadV1(root)
		if link := (*install.SymlinkError)(nil); errors.As(err, &link) && link.Path == root {
			if skipLinked {
				return nil
			}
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
		return "", err
	}
	for _, dir := range folders {
		if sameDir(dir, home) {
			continue // looked at already
		}
		scope := plan.Scope{Base: dir, Home: home}
		if err := look(scope, " --project "+quoteArg(dir), "in project "+showText(dir)); err != nil {
			return "", err
		}
	}
	return found.String(), nil
}

func pathsOf(folders []harness.Folder) []string {
	out := make([]string, len(folders))
	for i, f := range folders {
		out[i] = f.Path
	}
	return out
}
