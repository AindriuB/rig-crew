package codex

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/plan"
)

// SessionArgs puts the session's settings before the user's arguments, and -C,
// naming req.Scope.Base, where their folder option stood. Other plans add nothing.
func (*Harness) SessionArgs(p plan.Plan, req harness.ActivationRequest) ([]string, error) {
	if p.Activation == nil || p.Activation.Level != levelSession {
		return req.Args, nil
	}
	_, _, rest, at, err := readArgs(req.Args, req.Scope.Base)
	if err != nil {
		return nil, err
	}

	var texts []string
	skills, entries := map[string]bool{}, map[string]bool{}
	for _, pk := range req.Packs {
		in, err := readInstalled(req.HomeFS, pk.Name)
		if err != nil {
			return nil, err
		}
		for _, s := range in.Skills {
			skills[s.Name] = true
		}
		entries[in.Entry] = true
		if in.Steering {
			data, err := readPackFile(req.HomeFS, pk.Name, steeringFile)
			if err != nil {
				return nil, err
			}
			texts = append(texts, string(data))
		}
	}
	wf := ""
	if req.Workflow.Name != "" {
		wf = workflowPath(req.Scope.Home, req.Workflow.Name)
	}
	for _, pk := range req.Packs {
		if pk.IsRole() {
			texts = append(texts, actorCheck(req.Actor, wf))
			break
		}
	}

	var out []string
	add := func(key, value string) { out = append(out, "-c", key+"="+value) }
	if len(texts) > 0 {
		if !req.ReplaceInstructions {
			return nil, errors.New("codex: the session sends developer_instructions, which replaces any you have set; " +
				"add --replace-instructions before -- to accept that")
		}
		add("developer_instructions", tomlString(joinBlocks(texts)))
	}
	add("shell_environment_policy.set", "{RIG_ACTOR="+tomlString(req.Actor)+",RIG_WORKFLOW="+tomlString(wf)+"}")
	if off := switchedOff(req, skills, entries); len(off) > 0 {
		for i, path := range off {
			// A path that cannot be written would leave its skill on.
			if !utf8.ValidString(path) {
				return nil, fmt.Errorf("codex: cannot switch off %s: its path is not valid UTF-8", shown(path))
			}
			off[i] = "{path=" + tomlString(path) + ",enabled=false}"
		}
		add("skills.config", "["+strings.Join(off, ",")+"]")
	}
	out = append(append(out, rest[:at]...), "-C", req.Scope.Base)
	return append(out, rest[at:]...), nil
}

// joinBlocks leaves a blank line between texts; a stored steering file need not
// end its last line.
func joinBlocks(texts []string) string {
	var b strings.Builder
	for i, t := range texts {
		if i > 0 {
			if !strings.HasSuffix(b.String(), "\n") {
				b.WriteByte('\n')
			}
			b.WriteByte('\n')
		}
		b.WriteString(t)
	}
	return b.String()
}

// actorCheck asks the model to look; nothing makes it do so.
func actorCheck(actor, workflow string) string {
	return "Before your first rig command that writes, print the environment variables RIG_ACTOR and RIG_WORKFLOW in your shell. " +
		"Expected:\nRIG_ACTOR=" + actor + "\nRIG_WORKFLOW=" + workflow +
		"\nIf either is missing or differs, stop and tell the user."
}

// switchedOff lists the skill files the session does not show: of those the
// records place where Codex looks from its folder, the skills of other packs,
// entry skills and all but the nearest copy of the rest; and those of every
// marked copy there, save the copies the session uses.
func switchedOff(req harness.ActivationRequest, skills, entries map[string]bool) []string {
	copies, nearest := recordedCopies(req)
	ranks := folderRanks(req)
	var used []os.FileInfo // the folders of the copies the session uses
	for _, c := range copies {
		if skills[c.name] && !entries[c.name] && c.rank == nearest[c.name] {
			if info, err := os.Stat(filepath.Dir(c.path)); err == nil {
				used = append(used, info)
			}
		}
	}
	inUse := func(dir string) bool {
		info, err := os.Stat(dir)
		return err == nil && sameAs(used, info)
	}
	recorded := recordedFolders(req.Above)
	// below reports that is holds for a folder that has file, under dir.
	below := func(dir, file string, is func(string) bool) bool {
		for d := filepath.Dir(file); len(d) > len(dir); d = filepath.Dir(d) {
			if is(d) {
				return true
			}
		}
		return false
	}
	// another is a folder that a mark above it has no claim on: a copy of its
	// own, or one the session uses.
	another := func(dir string) bool {
		info, err := os.Stat(dir)
		return err == nil && (sameAs(used, info) || sameAs(recorded, info) || ownMarked(dir))
	}

	off := map[string]bool{}
	for _, a := range req.Above {
		for _, f := range a.Files {
			base, name, file, ok := recordedPath(f)
			if !ok || path.Base(file) != skillFile {
				continue
			}
			rank, searched := rankOf(ranks, base)
			near, has := nearest[name]
			if !searched || skills[name] && !entries[name] && has && rank == near {
				continue
			}
			dir := copyDir(base, name)
			// use writes real folders. One that is a link now leads to what may be
			// the user's, so only the mark there can claim it.
			if _, linked := within(filepath.FromSlash(base), path.Join(skillsDir, name)); linked {
				continue
			}
			// A link below it leads out of the copy.
			full := filepath.Join(dir, filepath.FromSlash(file))
			if _, linked := within(dir, file); !linked && !inUse(dir) && !below(dir, full, inUse) {
				off[f] = true
			}
		}
	}

	folders := append(slices.Clone(req.Folders), harness.Folder{Path: req.Scope.Home, FS: req.HomeFS})
	for _, at := range folders {
		marked, _ := scan(at) // run reports what could not be checked
		for _, c := range marked {
			if sameAs(used, c.info) {
				continue
			}
			for _, f := range c.files {
				if !below(c.dir, f, another) {
					off[f] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(off))
}

// folderRanks is how far each folder Codex searches is from the session's; the
// global one, rank len(req.Folders), is the farthest.
func folderRanks(req harness.ActivationRequest) map[string]int {
	ranks := map[string]int{}
	for i, f := range req.Folders {
		ranks[filepath.Clean(f.Path)] = i
	}
	ranks[filepath.Clean(req.Scope.Home)] = len(req.Folders)
	return ranks
}

// rankOf is the rank of the folder base, by any spelling of it, as the home
// folder may have been given another way when it was recorded.
func rankOf(ranks map[string]int, base string) (int, bool) {
	base = filepath.Clean(filepath.FromSlash(base))
	if r, ok := ranks[base]; ok {
		return r, true
	}
	info, err := os.Stat(base)
	if err != nil {
		return 0, false
	}
	rank, found := 0, false
	for dir, r := range ranks {
		if i, err := os.Stat(dir); err == nil && os.SameFile(i, info) && (!found || r < rank) {
			rank, found = r, true
		}
	}
	return rank, found
}

// skillCopy is a recorded skill file in a folder Codex searches.
type skillCopy struct {
	path, name string
	rank       int
}

// recordedCopies lists those copies, and the rank of the nearest of each skill.
func recordedCopies(req harness.ActivationRequest) ([]skillCopy, map[string]int) {
	ranks := folderRanks(req)
	var copies []skillCopy
	nearest := map[string]int{}
	for _, a := range req.Above {
		for _, f := range a.Files {
			base, name, file, ok := recordedPath(f)
			if !ok {
				continue
			}
			rank, searched := rankOf(ranks, base)
			if file != skillFile || !searched {
				continue
			}
			copies = append(copies, skillCopy{f, name, rank})
			if n, ok := nearest[name]; !ok || rank < n {
				nearest[name] = rank
			}
		}
	}
	return copies, nearest
}

// StaleCopies lists the files in which the copies Codex will use of the
// session's skills, entry skills aside, differ from what use would write now.
// Each has the content it should have; nil Data means it should be gone.
func (*Harness) StaleCopies(req harness.ActivationRequest) ([]plan.File, error) {
	skills := map[string]map[string][]byte{}
	brings := map[string][]string{} // the session's packs that have each skill
	entries := map[string]bool{}
	for _, pk := range req.Packs {
		in, err := readInstalled(req.HomeFS, pk.Name)
		if err != nil {
			return nil, err
		}
		entries[in.Entry] = true
		for _, s := range in.Skills {
			if skills[s.Name], err = readSkill(req.HomeFS, pk.Name, s); err != nil {
				return nil, err
			}
			brings[s.Name] = append(brings[s.Name], pk.Name)
		}
	}

	copies, nearest := recordedCopies(req)
	var out []plan.File
	for _, name := range slices.Sorted(maps.Keys(skills)) {
		if entries[name] {
			continue
		}
		var dir string
		rank, ok := nearest[name]
		if ok {
			i := slices.IndexFunc(copies, func(c skillCopy) bool { return c.name == name && c.rank == rank })
			dir = filepath.Dir(copies[i].path)
		} else {
			var base string
			if base, rank, ok = nearestHolding(req, brings[name]); !ok {
				continue // no pack that has it is active, which the caller refuses
			}
			dir = filepath.Join(base, ".agents", "skills", name)
		}
		fsys, want := req.HomeFS, skills[name]
		if rank < len(req.Folders) {
			fsys, want[".gitignore"] = req.Folders[rank].FS, []byte(projectIgnore)
		}
		// differs reports that the file of this copy is not data; a missing one
		// differs from any data, and matches nil.
		differs := func(file string, data []byte) (bool, error) {
			at := path.Join(".agents", "skills", name, file)
			// Stat first: a pipe or an endless file is not read.
			info, err := fs.Stat(fsys, at)
			if errors.Is(err, fs.ErrNotExist) {
				return data != nil, nil
			}
			if err != nil || data == nil || !info.Mode().IsRegular() || info.Size() != int64(len(data)) {
				return true, err
			}
			got, err := fs.ReadFile(fsys, at)
			return !bytes.Equal(got, data), err
		}
		files := maps.Clone(want)
		for _, a := range req.Above {
			for _, f := range a.Files {
				if rel, ok := strings.CutPrefix(f, dir+string(filepath.Separator)); ok {
					rel = filepath.ToSlash(rel)
					if _, wanted := want[rel]; !wanted {
						files[rel] = nil
					}
				}
			}
		}
		for _, file := range slices.Sorted(maps.Keys(files)) {
			stale, err := differs(file, files[file])
			if err != nil {
				return nil, fmt.Errorf("codex: skill %q: %w", name, err)
			}
			if stale {
				out = append(out, plan.File{Path: filepath.Join(dir, filepath.FromSlash(file)), Data: files[file]})
			}
		}
	}
	return out, nil
}

// nearestHolding is the folder and rank of the nearest activation searched that
// has one of the packs.
func nearestHolding(req harness.ActivationRequest, packs []string) (string, int, bool) {
	ranks := folderRanks(req)
	base, rank, found := "", 0, false
	for _, a := range req.Above {
		dir := a.Project
		if a.Level == levelGlobal {
			dir = req.Scope.Home
		}
		r, searched := rankOf(ranks, dir)
		holds := slices.ContainsFunc(a.Packs, func(p string) bool { return slices.Contains(packs, p) })
		if searched && holds && (!found || r < rank) {
			base, rank, found = dir, r, true
		}
	}
	return base, rank, found
}

// tomlString writes s as a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
