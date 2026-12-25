package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/plan"
)

// A copy that lost its record is known by the mark use wrote in its folder. What
// cannot be shown to be rig-crew's is the user's, and is left alone.

const (
	markFile  = ".rig-crew-copy"
	skillsDir = ".agents/skills"
	// maxDepth is how many folders below a skills folder Codex looks.
	maxDepth = 6
	// maxFolders bounds the walk, which follows links that may lead anywhere.
	maxFolders = 10000
)

// mark names no pack, profile or level, so packs that share a skill agree on it.
type mark struct {
	Skill string   `json:"skill"`
	Files []string `json:"files"` // the SKILL.md files use wrote, as slash paths
}

// markData is the mark of a skill folder that holds files.
func markData(skill string, files map[string][]byte) []byte {
	m := mark{Skill: skill, Files: []string{}}
	for _, f := range slices.Sorted(maps.Keys(files)) {
		if path.Base(f) == skillFile {
			m.Files = append(m.Files, f)
		}
	}
	data, _ := json.Marshal(m) // strings only, so it cannot fail
	return append(data, '\n')
}

// markedCopy is a folder whose mark names it, with the listed files that are
// there and reached by no link.
type markedCopy struct {
	dir   string
	info  os.FileInfo
	files []string
}

// Unrecorded lists the copies in at's skills folder that none of records lists,
// says how to be rid of them, and reports what it could not check.
func (*Harness) Unrecorded(at harness.Folder, records []harness.Active) ([]string, string, []plan.Report) {
	copies, reports := scan(at)
	listed := recordedFolders(records)
	var out []string
	for _, c := range copies {
		if !sameAs(listed, c.info) {
			out = append(out, c.dir)
		}
	}
	slices.Sort(out)
	advice := "move each folder out of " + skillsDir + ", or delete it if nothing of yours is in it; " +
		"to keep one as your own skill, delete the " + markFile + " in it"
	return out, advice, reports
}

func sameAs(infos []os.FileInfo, info os.FileInfo) bool {
	return slices.ContainsFunc(infos, func(i os.FileInfo) bool { return os.SameFile(i, info) })
}

// recordedPath splits a recorded file at the skills folder it is in.
func recordedPath(f string) (base, name, file string, ok bool) {
	const dir = "/" + skillsDir + "/"
	slashed := filepath.ToSlash(f)
	i := strings.LastIndex(slashed, dir)
	if i < 0 {
		return "", "", "", false
	}
	name, file, _ = strings.Cut(slashed[i+len(dir):], "/")
	return slashed[:i], name, file, true
}

// copyDir is the folder of the copy that holds a recorded file.
func copyDir(base, name string) string {
	return filepath.Join(filepath.FromSlash(base), ".agents", "skills", name)
}

// recordedFolders are the copy folders, of those there, that records list.
func recordedFolders(records []harness.Active) []os.FileInfo {
	dirs := map[string]bool{}
	for _, a := range records {
		for _, f := range a.Files {
			if base, name, _, ok := recordedPath(f); ok {
				dirs[copyDir(base, name)] = true
			}
		}
	}
	var out []os.FileInfo
	for d := range dirs {
		if info, err := os.Stat(d); err == nil {
			out = append(out, info)
		}
	}
	return out
}

// within looks up the slash path rel below dir without following a link: linked
// reports one on the way, and info is nil unless all of rel is there.
func within(dir, rel string) (info os.FileInfo, linked bool) {
	p := dir
	for _, part := range strings.Split(rel, "/") {
		p = filepath.Join(p, part)
		i, err := os.Lstat(p)
		if err != nil {
			return nil, false
		}
		// A junction is irregular, not a symlink.
		if i.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return nil, true
		}
		info = i
	}
	return info, false
}

func absent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// scan walks at's skills folder as Codex does, for folders that have a mark:
// links to folders are followed and hidden folders are not entered.
func scan(at harness.Folder) ([]markedCopy, []plan.Report) {
	if at.FS == nil {
		return nil, nil
	}
	root := filepath.Join(at.Path, filepath.FromSlash(skillsDir))
	var copies []markedCopy
	var first string // the first thing that could not be checked
	unchecked := 0
	cannot := func(full, why string) {
		if unchecked++; unchecked == 1 {
			first = fmt.Sprintf("%s for rig-crew copies: %s", shown(full), why)
		}
	}
	reports := func() []plan.Report {
		if unchecked == 0 {
			return nil
		}
		if unchecked > 1 {
			first += fmt.Sprintf(" (and %d more like it)", unchecked-1)
		}
		return []plan.Report{{Code: "unrecorded-not-checked", Message: "could not check " + first}}
	}
	// Stat comes first here and below, because opening a pipe would hang.
	if info, err := fs.Stat(at.FS, skillsDir); err != nil || !info.IsDir() {
		if err != nil && !absent(err) {
			cannot(root, "it cannot be read")
		}
		return nil, reports()
	}

	type folder struct {
		rel   string // in at.FS
		depth int
	}
	realRoot := resolved(root)
	rootInfo, _ := os.Stat(root)
	queue := []folder{{skillsDir, 0}}
	seen := map[string]bool{realRoot: true}
	full := false
	for i := 0; i < len(queue); i++ {
		f := queue[i]
		dir := filepath.Join(at.Path, filepath.FromSlash(f.rel))
		real := resolved(dir)
		// A folder inside the skills folder is named where it really is.
		rel, err := filepath.Rel(realRoot, real)
		inside := err == nil && filepath.IsLocal(rel)
		if inside {
			dir = filepath.Join(root, rel)
		}
		// A folder that cannot be listed shows Codex nothing, so its mark is not read.
		entries, err := fs.ReadDir(at.FS, f.rel)
		if err != nil {
			cannot(dir, "it cannot be read")
			continue
		}
		var m *mark
		// A mark in the skills folder itself counts for nothing.
		if f.depth > 0 {
			var why string
			if m, why = readMark(at.FS, f.rel, dir); why != "" {
				cannot(filepath.Join(dir, markFile), why)
			}
		}
		if m != nil {
			name := nameOnDisk(real)
			info, err := os.Stat(dir)
			// Another name is the user's renamed copy, so his own skill. A link
			// may lead back to a skills folder, and one copy may be reached twice.
			if err == nil && m.Skill == name && !isSkillsDir(real, name, info, rootInfo) &&
				!slices.ContainsFunc(copies, func(c markedCopy) bool { return os.SameFile(c.info, info) }) {
				if inside {
					dir = filepath.Join(filepath.Dir(dir), name)
				}
				c := markedCopy{dir: dir, info: info}
				for _, p := range m.Files {
					if !fs.ValidPath(p) || path.Base(p) != skillFile {
						continue
					}
					if i, linked := within(dir, p); !linked && i != nil && i.Mode().IsRegular() {
						c.files = append(c.files, filepath.Join(dir, filepath.FromSlash(p)))
					}
				}
				copies = append(copies, c)
			}
		}
		if f.depth == maxDepth {
			continue
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			rel := path.Join(f.rel, e.Name())
			if !e.IsDir() {
				if e.Type()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
					continue
				}
				info, err := fs.Stat(at.FS, rel)
				if err != nil && !absent(err) {
					cannot(filepath.Join(dir, e.Name()), "the link cannot be followed")
				}
				if err != nil || !info.IsDir() {
					continue
				}
			}
			key := resolved(filepath.Join(at.Path, filepath.FromSlash(rel)))
			if seen[key] || full {
				continue
			}
			if len(queue) == maxFolders {
				full = true
				cannot(root, fmt.Sprintf("it leads to more than %d folders", maxFolders))
				continue
			}
			seen[key] = true
			queue = append(queue, folder{rel, f.depth + 1})
		}
	}
	return copies, reports()
}

// nameOnDisk is the name dir has in its parent. On a disk that ignores case, a
// link may have written it another way.
func nameOnDisk(dir string) string {
	name := filepath.Base(dir)
	entries, err := os.ReadDir(filepath.Dir(dir))
	info, statErr := os.Stat(dir)
	if err != nil || statErr != nil || slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == name }) {
		return name
	}
	for _, e := range entries {
		if i, err := e.Info(); err == nil && os.SameFile(i, info) {
			return e.Name()
		}
	}
	return name
}

// isSkillsDir reports that the folder at real, with that name, is a skills folder.
func isSkillsDir(real, name string, info, root os.FileInfo) bool {
	return root != nil && os.SameFile(info, root) ||
		strings.EqualFold(name, "skills") && strings.EqualFold(filepath.Base(filepath.Dir(real)), ".agents")
}

// ownMarked reports that dir has a mark that names it.
func ownMarked(dir string) bool {
	m, _ := readMark(os.DirFS(dir), ".", dir)
	return m != nil && m.Skill == nameOnDisk(resolved(dir))
}

// readMark reads the mark of the folder rel of fsys, which is dir on disk. It
// gives nothing where there is none, or why it was not read. use writes a plain
// file, so a linked mark is not one of its own.
func readMark(fsys fs.FS, rel, dir string) (*mark, string) {
	info, err := os.Lstat(filepath.Join(dir, markFile))
	switch {
	case err != nil && absent(err):
		return nil, ""
	case err != nil:
		return nil, "it cannot be read"
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, ""
	}
	data, why := readConfig(fsys, path.Join(rel, markFile))
	if why != "" {
		return nil, why
	}
	var m mark
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, "it is not a mark that rig-crew reads"
	}
	return &m, ""
}
