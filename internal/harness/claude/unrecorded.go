package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/plan"
)

// A plugin entry is unrecorded when a settings file has it on and no usable
// record of that file's level has the pack. rig-crew never edits the file for
// it: it reports it, and a session file switches it off.

const (
	maxSettings    = 1 << 20
	tooLarge       = "it is larger than 1 MiB"
	unrecordedHelp = "remove the entries listed under each settings file from it and keep the rest of the file, " +
		"but keep a permission that you added yourself; move each rules file or folder that is listed without entries away, " +
		"or delete it if nothing of yours is in it"
)

// packName is the catalog's pattern for a pack name.
var packName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// UnrecordedNoun is what the texts call what UnrecordedEntries lists.
func (*Harness) UnrecordedNoun() string { return "plugin entries" }

// settings is what a settings file holds, as far as this file looks.
type settings struct {
	Enabled     map[string]any
	Env         map[string]any
	Permissions map[string]any
}

// UnrecordedEntries lists what an unrecorded activation left at one place: the
// settings file with the entries to remove from it, and rules. home says that at
// is the home folder. gone and rewritten are what a removal would take away and
// write, for a dry run.
func (*Harness) UnrecordedEntries(at harness.Folder, home bool, records []harness.Active, gone []string, rewritten map[string][]byte) (
	paths []string, entries map[string][]string, advice string, reports []plan.Report) {
	if at.FS == nil {
		return nil, nil, "", nil
	}
	name := "settings.local.json"
	if home {
		name = "settings.json"
	}
	full := filepath.Join(at.Path, ".claude", name)
	if hasEntry(gone, full) {
		return nil, nil, "", nil
	}
	var data []byte
	why, rewrite := "", false
	for p, d := range rewritten {
		if same(p, full) {
			data, rewrite = d, true
		}
	}
	switch {
	case !rewrite:
		data, why = readSettings(at.FS, path.Join(".claude", name))
	case len(data) > maxSettings:
		why = tooLarge
	}
	var s *settings
	if why == "" && data != nil {
		s, why = parseSettings(data)
	}
	if why != "" {
		return nil, nil, "", []plan.Report{{Code: "unrecorded-not-checked",
			Message: fmt.Sprintf("could not check %s: %s", shown(full), why)}}
	}
	if s == nil {
		return nil, nil, "", nil
	}
	var packs, list []string
	for _, key := range slices.Sorted(maps.Keys(s.Enabled)) {
		pack, market, ok := strings.Cut(key, "@")
		if !ok || market != marketplace(pack) || !packName.MatchString(pack) || s.Enabled[key] != true ||
			recorded(records, at.Path, home, pack) {
			continue
		}
		packs = append(packs, pack)
		list = append(list, "enabledPlugins: "+key)
	}
	if len(packs) == 0 {
		return nil, nil, "", nil
	}
	// Records hold no merge keys here, so any record of the place may account
	// for env and permissions, and they are left out.
	bare := !slices.ContainsFunc(records, func(a harness.Active) bool { return ofPlace(a, at.Path, home) })
	for _, v := range []string{"RIG_ACTOR", "RIG_WORKFLOW"} {
		if _, ok := s.Env[v]; ok && bare {
			list = append(list, "env: "+v)
		}
	}
	for _, kind := range []string{"allow", "deny"} {
		values, _ := s.Permissions[kind].([]any)
		for _, v := range values {
			if rule, ok := v.(string); ok && strings.HasPrefix(rule, "Bash(rig ") && bare {
				if line := "permissions." + kind + ": " + rule; !slices.Contains(list, line) {
					list = append(list, line)
				}
			}
		}
	}
	paths = append([]string{full}, rules(at, home, packs, records, gone)...)
	return paths, map[string][]string{full: list}, unrecordedHelp, nil
}

// unrecordedPlugins are the entries of one place that are on and unrecorded.
func unrecordedPlugins(h *Harness, at harness.Folder, home bool, records []harness.Active) []string {
	paths, entries, _, _ := h.UnrecordedEntries(at, home, records, nil, nil)
	var out []string
	if len(paths) > 0 {
		for _, e := range entries[paths[0]] {
			if key, ok := strings.CutPrefix(e, "enabledPlugins: "); ok {
				out = append(out, key)
			}
		}
	}
	return out
}

// recorded reports a record of this very place that has the pack.
func recorded(records []harness.Active, base string, home bool, pack string) bool {
	return slices.ContainsFunc(records, func(a harness.Active) bool {
		return ofPlace(a, base, home) && slices.Contains(a.Packs, pack)
	})
}

// ofPlace reports a record of the home folder, or of the project at base.
func ofPlace(a harness.Active, base string, home bool) bool {
	if home {
		return a.Level == levelGlobal
	}
	return a.Level == levelProject && same(a.Project, base)
}

// rules are what rig-crew wrote beside the entries and no record lists: a
// project's rules folder, or each other file in it where a record lists one
// there, and the home's files of the listed packs.
func rules(at harness.Folder, home bool, packs []string, records []harness.Active, gone []string) []string {
	var listed []string
	for _, a := range records {
		listed = append(listed, a.Files...)
	}
	if !home {
		const dir = ".claude/rules/rig-crew"
		var others []string
		recordedHere := false
		// What cannot be read holds nothing that can be listed.
		_ = fs.WalkDir(at.FS, dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			switch full := filepath.Join(at.Path, filepath.FromSlash(p)); {
			case hasEntry(gone, full):
			case hasEntry(listed, full):
				recordedHere = true
			default:
				others = append(others, full)
			}
			return nil
		})
		if len(others) > 0 && !recordedHere {
			return []string{filepath.Join(at.Path, filepath.FromSlash(dir))}
		}
		return others
	}
	files, _ := fs.ReadDir(at.FS, ".claude/rules")
	var out []string
	for _, f := range files {
		full := filepath.Join(at.Path, ".claude", "rules", f.Name())
		ofPack := slices.ContainsFunc(packs, func(p string) bool { return strings.HasPrefix(f.Name(), "rig-crew-"+p+"-") })
		if ofPack && !f.IsDir() && !anySame(listed, full) && !hasEntry(gone, full) {
			out = append(out, full)
		}
	}
	return out
}

// same reports two names of one file, or one name of a file that is not there.
func same(a, b string) bool {
	if a == b {
		return true
	}
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
}

func anySame(list []string, p string) bool {
	return slices.ContainsFunc(list, func(o string) bool { return same(o, p) })
}

// hasEntry is anySame without following a link at the end of a path: a link to
// a file is not that file, and stays when the file goes.
func hasEntry(list []string, p string) bool {
	pi, perr := os.Lstat(p)
	return slices.ContainsFunc(list, func(o string) bool {
		if o == p {
			return true
		}
		oi, oerr := os.Lstat(o)
		return perr == nil && oerr == nil && os.SameFile(pi, oi)
	})
}

// readSettings gives the content of a settings file, nothing for a missing one,
// or why it was not read. Stat comes first, because opening a pipe would hang.
func readSettings(fsys fs.FS, name string) ([]byte, string) {
	const unreadable = "it cannot be read"
	info, err := fs.Stat(fsys, name)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return nil, ""
	case err != nil:
		return nil, unreadable
	case !info.Mode().IsRegular():
		return nil, "it is not a regular file"
	}
	f, err := fsys.Open(name)
	if err != nil {
		return nil, unreadable
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSettings+1))
	if err != nil {
		return nil, unreadable
	}
	if len(data) > maxSettings {
		return nil, tooLarge
	}
	return data, ""
}

// parseSettings decodes into maps, because Go matches struct fields without
// regard to letter case. No reason it gives holds text of the file.
func parseSettings(data []byte) (*settings, string) {
	var top map[string]json.RawMessage
	if json.Unmarshal(data, &top) != nil {
		return nil, "it is not a JSON object"
	}
	var s settings
	object := func(key string) (map[string]any, bool) {
		raw, has := top[key]
		if !has {
			return nil, true
		}
		var m map[string]any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber() // a huge number is no reason to give up
		return m, d.Decode(&m) == nil
	}
	var ok bool
	if s.Enabled, ok = object("enabledPlugins"); !ok {
		return nil, "enabledPlugins is not an object"
	}
	// Of another shape, these hold nothing to list.
	s.Env, _ = object("env")
	s.Permissions, _ = object("permissions")
	return &s, ""
}

// shown quotes text that could break or reorder a report's line.
func shown(s string) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return !unicode.IsPrint(r) && !unicode.Is(unicode.Zs, r)
	}) {
		return s
	}
	return strconv.Quote(s)
}
