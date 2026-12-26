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

// class is what a skill folder below a skills folder is. Of two paths to one
// folder the lower class fits.
type class int

const (
	classSession    class = iota // the place of a session skill
	classRecorded                // a rig-crew copy that a record lists
	classUnrecorded              // a rig-crew copy that no record lists
	classUsers                   // the user's own, which is left alone
)

type markState int

const (
	markNone  markState = iota // missing or unreadable
	markNames                  // names the folder on disk, letter for letter
	markOther
)

// listing is what the usable records list in a folder by one kind of path to it.
type listing struct{ session, files, mark bool }

// listedFolder is a skill folder in which a usable record lists a file.
type listedFolder struct {
	dir          string
	info         os.FileInfo // nil if it is not there
	byReal       listing
	byLink       listing
	skillFiles   []packFile // listed by a real path, and not led out by a link
	linkFiles    []packFile // the same, listed through a link
	isSearchedIn bool       // listed in a folder Codex searches
}

// packFile is a SKILL.md of a copy: rel is its slash path in the skill folder dir.
type packFile struct{ full, dir, rel string }

// view is what the usable records list, and what tells a folder's mark.
type view struct {
	listed []*listedFolder
	roots  []os.FileInfo // skills folders, whose own marks count for nothing
	gone   []os.FileInfo // marks that are about to be removed
}

// newView reads the records. searched says which folders Codex searches.
func newView(records []harness.Active, searched func(base string) bool) *view {
	v := &view{}
	for _, a := range records {
		for _, f := range a.Files {
			base, name, file, ok := recordedPath(f)
			if !ok || file == "" {
				continue
			}
			dir := copyDir(base, name)
			_, linked := within(filepath.FromSlash(base), path.Join(skillsDir, name))
			info, _ := os.Stat(dir)
			l := v.find(dir, info)
			if l == nil {
				l = &listedFolder{dir: dir, info: info}
				v.listed = append(v.listed, l)
			}
			by := &l.byReal
			if linked {
				by = &l.byLink
			}
			by.files = true
			by.mark = by.mark || file == markFile
			l.isSearchedIn = l.isSearchedIn || searched != nil && searched(base)
			// Through a link only the mark lists the pack's files, and none is one
			// that a link takes out of the folder.
			if _, out := within(dir, file); !out && path.Base(file) == skillFile {
				files := &l.skillFiles
				if linked {
					files = &l.linkFiles
				}
				*files = append(*files, packFile{f, dir, file})
			}
		}
	}
	return v
}

// find is the listed folder that dir is, by any path to it.
func (v *view) find(dir string, info os.FileInfo) *listedFolder {
	for _, l := range v.listed {
		if info == nil && l.info == nil && l.dir == dir || info != nil && l.info != nil && os.SameFile(info, l.info) {
			return l
		}
	}
	return nil
}

// setSession notes that dir is the place of a session skill.
func (v *view) setSession(dir string) {
	info, _ := os.Stat(dir)
	if l := v.find(dir, info); l != nil {
		l.byReal.session = true
	}
}

// markIn reads the mark of dir, and gives it when it names the folder.
func (v *view) markIn(dir string) (markState, *mark) {
	file := filepath.Join(dir, markFile)
	if i, err := os.Lstat(file); err == nil && sameAs(v.gone, i) {
		return markNone, nil
	}
	m, _ := readMark(os.DirFS(dir), ".", dir) // scan says what cannot be read
	if m == nil {
		return markNone, nil
	}
	real := resolved(dir)
	name := nameOnDisk(real)
	// A mark in a skills folder counts for nothing.
	if info, err := os.Stat(dir); err != nil || isSkillsDir(real, name, info, v.roots) {
		return markNone, nil
	}
	if m.Skill != name {
		return markOther, nil
	}
	return markNames, m
}

// classOf says what the skill folder at dir is, by the first row of the task's
// table that fits, and gives the mark when it names the folder. Nothing else
// decides what is rig-crew's.
func (v *view) classOf(dir string) (class, *mark) {
	info, _ := os.Stat(dir)
	l := v.find(dir, info)
	state, m := v.markIn(dir)
	row := func(by listing, linked bool) class {
		switch {
		case by.session:
			return classSession
		case by.files && by.mark:
			if state == markNames {
				return classRecorded
			}
		case by.files: // recorded before there were marks
			if state == markNames || state == markNone && !linked {
				return classRecorded
			}
		case state == markNames:
			return classUnrecorded
		}
		return classUsers
	}
	if l == nil {
		return row(listing{}, false), m
	}
	out := classUsers
	if l.byReal != (listing{}) {
		out = row(l.byReal, false)
	}
	if l.byLink != (listing{}) {
		out = min(out, row(l.byLink, true))
	}
	return out, m
}

// packFiles are the SKILL.md files of the copy at dir that records list, and
// those that its mark alone lists. The user's folder has none.
func (v *view) packFiles(dir string) (c class, recorded, marked []packFile) {
	c, m := v.classOf(dir)
	if c == classUsers {
		return c, nil, nil
	}
	info, _ := os.Stat(dir)
	if l := v.find(dir, info); l != nil {
		recorded = l.skillFiles
	}
	if m != nil {
		for _, p := range m.Files {
			// Localize refuses a backslash on Windows, where it is a separator.
			if _, err := filepath.Localize(p); err != nil || path.Base(p) != skillFile {
				continue
			}
			if i, _ := within(dir, p); i != nil && i.Mode().IsRegular() {
				marked = append(marked, packFile{filepath.Join(dir, filepath.FromSlash(p)), dir, p})
			}
		}
	}
	return c, recorded, marked
}

// ownFiles are the files that a record or the mark of the copy at dir lists,
// given those that packFiles found.
func (v *view) ownFiles(dir string, recorded, marked []packFile) []os.FileInfo {
	files := slices.Concat(recorded, marked)
	info, _ := os.Stat(dir)
	if l := v.find(dir, info); l != nil {
		files = append(files, l.linkFiles...)
	}
	var out []os.FileInfo
	for _, f := range files {
		if i, err := os.Stat(f.full); err == nil {
			out = append(out, i)
		}
	}
	return out
}

// below reports that is holds for the class of a folder between f and its skill folder.
func (v *view) below(f packFile, is func(class) bool) bool {
	for d := path.Dir(f.rel); d != "."; d = path.Dir(d) {
		if c, _ := v.classOf(filepath.Join(f.dir, filepath.FromSlash(d))); is(c) {
			return true
		}
	}
	return false
}

// Unrecorded lists the copies in at's skills folder that none of records lists,
// says how to be rid of them, and reports what it could not check. gone are
// files about to be removed.
func (*Harness) Unrecorded(at harness.Folder, records []harness.Active, gone []string) ([]string, string, []plan.Report) {
	v := newView(records, nil)
	for _, f := range gone {
		if info, err := os.Lstat(f); err == nil {
			v.gone = append(v.gone, info)
		}
	}
	dirs, reports := v.scan(at)
	var out []string
	for _, dir := range dirs {
		if c, _ := v.classOf(dir); c == classUnrecorded {
			out = append(out, dir)
		}
	}
	slices.Sort(out)
	advice := "move each folder out of " + skillsDir + ", or delete it if nothing of yours is in it; " +
		"to keep one as your own skill, delete the " + markFile + " in it"
	return out, advice, reports
}

// Users lists the folders that are now the user's own in which there, the
// records at one level, list files, and says how to go on. There may hold a
// record that run does not use, which still says what is not the user's.
func (*Harness) Users(records, there []harness.Active) ([]string, string) {
	v := newView(slices.Concat(records, there), nil)
	var out []string
	for _, a := range there {
		for _, f := range a.Files {
			base, name, file, ok := recordedPath(f)
			if !ok || file == "" {
				continue
			}
			dir := copyDir(base, name)
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				continue
			}
			if c, _ := v.classOf(dir); c == classUsers {
				out = append(out, dir)
			}
		}
	}
	slices.Sort(out)
	advice := "move each folder out of " + skillsDir + " first, run the command again, and then put it back if you want it, " +
		"under another name where use has written a copy"
	return slices.Compact(out), advice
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

// scan walks at's skills folder as Codex does, for folders that have a mark or
// that a record lists: links to folders are followed and hidden folders are not
// entered. It gives each once.
func (v *view) scan(at harness.Folder) ([]string, []plan.Report) {
	if at.FS == nil {
		return nil, nil
	}
	root := filepath.Join(at.Path, filepath.FromSlash(skillsDir))
	var found []string
	var foundInfo []os.FileInfo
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
	if info, err := os.Stat(root); err == nil {
		v.roots = append(v.roots, info)
	}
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
		m, why := readMark(at.FS, f.rel, dir)
		if why != "" {
			cannot(filepath.Join(dir, markFile), why)
		}
		info, err := os.Stat(dir)
		if err == nil && (m != nil || v.find(dir, info) != nil) && !sameAs(foundInfo, info) {
			// A folder inside the skills folder is named as it is on disk.
			if inside && f.rel != skillsDir {
				dir = filepath.Join(filepath.Dir(dir), nameOnDisk(real))
			}
			found, foundInfo = append(found, dir), append(foundInfo, info)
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
	return found, reports()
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
func isSkillsDir(real, name string, info os.FileInfo, roots []os.FileInfo) bool {
	return sameAs(roots, info) ||
		strings.EqualFold(name, "skills") && strings.EqualFold(filepath.Base(filepath.Dir(real)), ".agents")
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
