package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/install"
)

// sessionFolder is the real path of the folder h says the session will work in.
func sessionFolder(h harness.Harness, args []string, cwd string) (string, error) {
	dir, err := h.SessionDir(args, cwd)
	if err != nil {
		return "", fmt.Errorf("session folder: %w", err)
	}
	if isRelative(dir) {
		dir = cwd + string(filepath.Separator) + dir // not cleaned: see realDir
	}
	real, err := realDir(dir)
	if err == nil {
		var fi os.FileInfo
		if fi, err = os.Stat(real); err == nil && !fi.IsDir() {
			err = errors.New("not a directory")
		}
	}
	if err != nil {
		return "", fmt.Errorf("session folder %s: %w", dir, err)
	}
	return real, nil
}

// foldersFrom lists dir and its parents up to the nearest that holds .git, or
// dir alone when none does, each as a project there was recorded.
func foldersFrom(st install.State, dir string) []harness.Folder {
	// A recorded spelling may now be a link, so walk up from the real path.
	if real, err := realDir(dir); err == nil {
		dir = real
	}
	paths := []string{dir}
	for d := dir; ; {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			break
		}
		up := filepath.Dir(d)
		if up == d {
			paths = paths[:1]
			break
		}
		d = up
		paths = append(paths, d)
	}
	out := make([]harness.Folder, len(paths))
	for i, p := range paths {
		p = spelledIn(st, p)
		out[i] = harness.Folder{Path: p, FS: os.DirFS(p)}
	}
	return out
}

// activeBeside lists the global and project activations of the harness, less
// the one being made at level and project.
func activeBeside(st install.State, harnessName, level, project string) []harness.Active {
	var out []harness.Active
	for _, a := range activations(st) {
		if a.Harness != harnessName || a.Level != install.LevelGlobal && a.Level != install.LevelProject {
			continue
		}
		if a.Level == level && (level == install.LevelGlobal || sameDir(a.Project, project)) {
			continue
		}
		out = append(out, harness.Active{Level: a.Level, Project: a.Project, Profiles: a.Profiles, Packs: a.Packs, Files: a.Files})
	}
	return out
}
