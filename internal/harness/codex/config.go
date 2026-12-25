package codex

import (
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
	"unicode/utf8"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/plan"
)

// This looks through the user's Codex config for what would undo part of a
// session. It is a search for a few keys, not a TOML parser, and it only warns.

const (
	configName     = "config.toml"
	maxConfig      = 1 << 20
	policyTable    = "shell_environment_policy"
	includeOnlyKey = policyTable + ".include_only"
	filtersKey     = policyTable + ".filters"
	skillsKey      = "skills.config"
)

// skillRule is a skills.config entry of one of the user's files.
type skillRule struct {
	name, path       string
	hasName, hasPath bool
	enabled          string // "true", "false" or "" if the entry has none
	file             string // the config file it is in
	base             string // what Codex starts a relative path from
}

// searched is what one config file holds of the keys looked for.
type searched struct {
	includes map[string][]string // key to its include patterns
	unread   map[string]bool     // keys set in a form that is not read
	rules    []*skillRule
}

type configCheck struct {
	reports []plan.Report
	rules   []*skillRule // in the order Codex applies them
	seen    map[string]bool
}

// configReports warns of include filters that drop the actor variables, of
// skills of the session that the user switched off, and of what it cannot read.
func configReports(req harness.ActivationRequest) []plan.Report {
	c := &configCheck{seen: map[string]bool{}}
	c.userFiles(req)
	c.skills(req)
	for _, f := range req.Folders {
		if f.FS != nil {
			c.file(f.FS, ".codex/"+configName, filepath.Join(f.Path, ".codex", configName), false)
		}
	}
	return c.reports
}

func (c *configCheck) add(code, format string, args ...any) {
	c.reports = append(c.reports, plan.Report{Code: code, Message: fmt.Sprintf(format, args...)})
}

// notChecked takes what was not checked as it is to be shown.
func (c *configCheck) notChecked(what, why string) {
	c.add("config-not-checked", "could not check %s: %s", what, why)
}

// userFiles reads config.toml and the selected profile's file in CODEX_HOME.
// Only these can switch a skill off.
func (c *configCheck) userFiles(req harness.ActivationRequest) {
	names := []string{configName}
	// Arguments that cannot be read are refused elsewhere.
	if _, profile, _, _, err := readArgs(req.Args, req.Scope.Base); err == nil && profile != "" {
		if profile == "." || profile == ".." || strings.ContainsAny(profile, `/\`) {
			c.notChecked("the Codex profile "+shown(profile), "it is not a plain file name")
		} else {
			names = append(names, profile+"."+configName)
		}
	}
	home := req.Scope.Home
	dir := filepath.Join(home, ".codex")
	if req.Getenv != nil {
		if env := req.Getenv("CODEX_HOME"); env != "" {
			dir = env
		}
	}
	rel, err := filepath.Rel(home, dir)
	if err != nil || !filepath.IsLocal(rel) {
		if !filepath.IsAbs(dir) {
			if abs, err := filepath.Abs(dir); err == nil {
				dir = abs
			}
		}
		for _, n := range names {
			c.notChecked(shown(filepath.Join(dir, n)), "CODEX_HOME is not a folder inside your home")
		}
		return
	}
	for _, n := range names {
		c.file(req.HomeFS, path.Join(filepath.ToSlash(rel), n), filepath.Join(dir, n), true)
	}
	// Codex follows the links of a CODEX_HOME that is set, and not of ~/.codex.
	if req.Getenv != nil && req.Getenv("CODEX_HOME") != "" {
		base := resolved(dir)
		for _, r := range c.rules {
			r.base = base
		}
	}
}

// file searches one file, named full in the reports, and only once.
func (c *configCheck) file(fsys fs.FS, name, full string, user bool) {
	// The home folder can be reached by two spellings.
	key := filepath.Join(resolved(filepath.Dir(full)), filepath.Base(full))
	if c.seen[key] {
		return
	}
	c.seen[key] = true
	data, why := readConfig(fsys, name)
	if why != "" {
		c.notChecked(shown(full), why)
		return
	}
	found := searchConfig(string(data), user)
	for _, key := range slices.Sorted(maps.Keys(found.unread)) {
		c.notChecked(shown(full), "it sets "+key+" in a form rig-crew cannot read")
	}
	for _, key := range []string{includeOnlyKey, filtersKey} {
		patterns := found.includes[key]
		if len(patterns) == 0 || found.unread[key] {
			continue
		}
		var dropped []string
		for _, v := range []string{"RIG_ACTOR", "RIG_WORKFLOW"} {
			if !slices.ContainsFunc(patterns, func(p string) bool { return matches(p, v) }) {
				dropped = append(dropped, v)
			}
		}
		if len(dropped) == 0 {
			continue
		}
		list := make([]string, len(patterns))
		for i, p := range patterns {
			list[i] = shown(p)
		}
		c.add("config-filters-rig-variables", "%s: %s keeps only %s, which leaves out %s, "+
			"so rig could then record the Git user or use another workflow; rig-crew does not prevent this",
			shown(full), key, strings.Join(list, ", "), strings.Join(dropped, " and "))
	}
	// Codex may drop the whole table of a file for one entry, so none counts.
	if found.unread[skillsKey] {
		return
	}
	for _, r := range found.rules {
		r.file, r.base = full, filepath.Dir(full)
		c.rules = append(c.rules, r)
	}
}

// readConfig gives the content of a config file, nothing for a missing one, or
// why it was not read. Stat comes first, because opening a pipe would hang.
func readConfig(fsys fs.FS, name string) ([]byte, string) {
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
	data, err := io.ReadAll(io.LimitReader(f, maxConfig+1))
	if err != nil {
		return nil, unreadable
	}
	if len(data) > maxConfig {
		return nil, "it is larger than 1 MiB"
	}
	return data, ""
}

// skills reports the skills of the session that the user's rules leave off. As
// in Codex, the last rule that matches a skill decides.
func (c *configCheck) skills(req harness.ActivationRequest) {
	skills, entries := map[string]bool{}, map[string]bool{}
	for _, pk := range req.Packs {
		// The render has read these already.
		in, err := readInstalled(req.HomeFS, pk.Name)
		if err != nil {
			continue
		}
		entries[in.Entry] = true
		for _, s := range in.Skills {
			skills[s.Name] = true
		}
	}
	copies, nearest := recordedCopies(req)
	used := map[string]string{} // the file of the copy Codex would use
	for _, cp := range copies {
		if cp.rank == nearest[cp.name] {
			used[cp.name] = resolved(cp.path)
		}
	}
	paths := make([]string, len(c.rules))
	for i, r := range c.rules {
		if r.hasPath {
			paths[i] = resolved(configPath(r.path, req.Scope.Home, r.base))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(skills)) {
		if entries[name] {
			continue
		}
		var last *skillRule
		for i, r := range c.rules {
			// Codex ignores an entry with both selectors.
			if r.hasName && r.hasPath {
				continue
			}
			if strings.TrimSpace(r.name) == name || r.hasPath && paths[i] == used[name] {
				last = r
			}
		}
		if last != nil && last.enabled == "false" {
			c.add("config-skill-off", "%s: %s switches off the skill %s, so it stays off in this session: you switched it off",
				shown(last.file), skillsKey, shown(name))
		}
	}
}

// configPath is a path written in a config file, with dir as its base, as Codex
// makes it absolute: `..` is taken out before any link is followed.
func configPath(p, home, dir string) string {
	if rest, ok := strings.CutPrefix(filepath.ToSlash(p), "~/"); ok {
		return filepath.Join(home, rest)
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	// Rooted and not absolute is Windows only: the drive is that of dir.
	if p != "" && os.IsPathSeparator(p[0]) {
		return filepath.Join(filepath.VolumeName(dir), p)
	}
	return filepath.Join(dir, p)
}

// resolved follows links, as Codex does before it compares skill paths.
func resolved(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// matches is Codex's pattern match: no case, * for any run and ? for one.
func matches(pattern, name string) bool {
	expr := strings.NewReplacer(`\*`, ".*", `\?`, ".").Replace(regexp.QuoteMeta(pattern))
	ok, err := regexp.MatchString("(?is)^"+expr+"$", name)
	return err == nil && ok
}

// shown quotes text that could break or reorder a report's line. Other text is
// left as it is, so that Windows paths stay readable.
func shown(s string) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return !strconv.IsPrint(r) }) {
		return s
	}
	return strconv.Quote(s)
}

// token is a string ('s'), a bare word ('w') or a punctuation mark.
type token struct {
	kind byte
	text string
	bad  bool // a string that is not read: over several quotes or lines, or broken
}

// statement is a table header or a key and its value, without comments.
type statement struct {
	toks  []token
	lines bool // it runs over more than one line
}

// statements splits a file at the line ends outside strings and brackets.
func statements(data string) []statement {
	var out []statement
	var cur statement
	depth := 0
	flush := func() {
		if len(cur.toks) > 0 {
			out = append(out, cur)
		}
		cur = statement{}
	}
	const marks = "[]{}=.,"
	for i := 0; i < len(data); {
		switch c := data[i]; {
		case c == '\n':
			if depth == 0 {
				flush()
			} else {
				cur.lines = true
			}
			i++
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case c == '#':
			if n := strings.IndexByte(data[i:], '\n'); n >= 0 {
				i += n
			} else {
				i = len(data)
			}
		case c == '"' || c == '\'':
			t, n := readString(data[i:])
			cur.toks = append(cur.toks, t)
			i += n
		case strings.IndexByte(marks, c) >= 0:
			switch {
			case c == '[' || c == '{':
				depth++
			case (c == ']' || c == '}') && depth > 0:
				depth--
			}
			cur.toks = append(cur.toks, token{kind: c})
			i++
		default:
			n := strings.IndexAny(data[i:], " \t\r\n#\"'"+marks)
			if n < 0 {
				n = len(data) - i
			}
			cur.toks = append(cur.toks, token{kind: 'w', text: data[i : i+n]})
			i += n
		}
	}
	flush()
	return out
}

// readString reads the string at the start of s and gives its length in s.
func readString(s string) (token, int) {
	q := s[0]
	broken := token{kind: 's', bad: true}
	if end := strings.Repeat(string(q), 3); strings.HasPrefix(s, end) {
		for i := 3; i < len(s); i++ {
			if q == '"' && s[i] == '\\' {
				i++
			} else if strings.HasPrefix(s[i:], end) {
				// Up to two more quotes belong to the string.
				for i += 3; i < len(s) && s[i] == q; i++ {
				}
				return broken, i
			}
		}
		return broken, len(s)
	}
	for i := 1; i < len(s) && s[i] != '\n'; i++ {
		if q == '"' && s[i] == '\\' && i+1 < len(s) && s[i+1] != '\n' {
			i++
		} else if s[i] == q {
			if q == '\'' {
				return token{kind: 's', text: s[1:i]}, i + 1
			}
			text, err := strconv.Unquote(s[:i+1])
			return token{kind: 's', text: text, bad: err != nil}, i + 1
		}
	}
	if n := strings.IndexByte(s, '\n'); n >= 0 {
		return broken, n
	}
	return broken, len(s)
}

// readKey reads a dotted key and gives what follows it.
func readKey(toks []token) (key []string, rest []token, ok bool) {
	for {
		if len(toks) == 0 || toks[0].kind != 's' && toks[0].kind != 'w' {
			return nil, nil, false
		}
		key = append(key, toks[0].text)
		if len(toks) == 1 || toks[1].kind != '.' {
			return key, toks[1:], true
		}
		toks = toks[2:]
	}
}

// one is the single token of a value, if it is a readable one of this kind.
func one(value []token, kind byte) (string, bool) {
	if len(value) != 1 || value[0].kind != kind || value[0].bad {
		return "", false
	}
	return value[0].text, true
}

// stringList reads a list of strings, with or without a comma at the end.
func stringList(value []token) ([]string, bool) {
	n := len(value)
	if n < 2 || value[0].kind != '[' || value[n-1].kind != ']' {
		return nil, false
	}
	var out []string
	for i := 1; i < n-1; i += 2 {
		s, ok := one(value[i:i+1], 's')
		if !ok || i+1 < n-1 && value[i+1].kind != ',' {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// empty reports a value that is nothing but the two brackets.
func empty(value []token, open, closed byte) bool {
	return len(value) == 2 && value[0].kind == open && value[1].kind == closed
}

// mentions reports that one of the names is a key somewhere in the value.
func mentions(value []token, names ...string) bool {
	for i := 0; i+1 < len(value); i++ {
		t, next := value[i], value[i+1].kind
		if (t.kind == 's' || t.kind == 'w') && (next == '=' || next == '.') && slices.Contains(names, t.text) {
			return true
		}
	}
	return false
}

// under reports that the table is the key a.b or one inside it.
func under(table []string, a, b string) bool {
	return len(table) > 1 && table[0] == a && table[1] == b
}

// searchConfig picks the include filters and, when skills is set, the skill
// switches out of a config file.
func searchConfig(data string, skills bool) searched {
	found := searched{includes: map[string][]string{}, unread: map[string]bool{}}
	var table []string
	var entry *skillRule // the [[skills.config]] table being read
	for _, st := range statements(strings.TrimPrefix(data, "\ufeff")) {
		if st.toks[0].kind == '[' {
			array := len(st.toks) > 1 && st.toks[1].kind == '['
			from := 1
			if array {
				from = 2
			}
			entry = nil
			table, _, _ = readKey(st.toks[from:])
			// The config tables are judged below.
			if skills && len(table) > 0 && table[0] == "skills" && !under(table, "skills", "config") &&
				!skillsSetting(table, header(array)) {
				found.unread[skillsKey] = true
			}
			switch {
			case under(table, policyTable, "include_only"):
				found.unread[includeOnlyKey] = true
			case under(table, policyTable, "filters") && len(table) > 2:
				found.unread[filtersKey] = true
			case !skills || !under(table, "skills", "config"):
			case len(table) == 2 && array:
				entry = &skillRule{}
				found.rules = append(found.rules, entry)
			default:
				found.unread[skillsKey] = true
			}
			continue
		}
		key, rest, ok := readKey(st.toks)
		if !ok || len(rest) == 0 || rest[0].kind != '=' {
			continue
		}
		value := rest[1:]
		if entry != nil {
			if !entry.set(key, value) {
				found.unread[skillsKey] = true
			}
			continue
		}
		full := append(slices.Clone(table), key...)
		switch {
		case full[0] == policyTable:
			found.policy(full, value, st.lines)
		case full[0] == "skills" && skills:
			if len(full) == 1 {
				if mentions(value, "config") {
					found.unread["skills"] = true
				}
			} else if !skillsSetting(full, value) {
				found.unread[skillsKey] = true
			}
		}
	}
	// Codex has no default for enabled.
	for _, r := range found.rules {
		if r.enabled == "" {
			found.unread[skillsKey] = true
		}
	}
	return found
}

// header is the value that a table header gives its key.
func header(array bool) []token {
	if array {
		return []token{{kind: '['}, {kind: '{'}, {kind: '}'}, {kind: ']'}}
	}
	return []token{{kind: '{'}, {kind: '}'}}
}

// skillsSetting reports that Codex can read this value of a key under skills. A
// setting of the wrong type drops the entries with it. Unknown keys are taken.
func skillsSetting(key []string, value []token) bool {
	table := len(value) > 1 && value[0].kind == '{' && value[len(value)-1].kind == '}'
	if len(key) < 2 {
		return table
	}
	word, _ := one(value, 'w')
	isBool := word == "true" || word == "false"
	switch key[1] {
	case "config":
		return len(key) == 2 && empty(value, '[', ']')
	case "include_instructions":
		return len(key) == 2 && isBool
	case "max_context_tokens":
		n, err := strconv.ParseInt(word, 0, 64)
		return len(key) == 2 && err == nil && n > 0
	case "catalog_layout":
		s, _ := one(value, 's')
		return len(key) == 2 && slices.Contains([]string{"legacy", "descriptions", "descriptions_and_names"}, s)
	case "bundled":
		switch {
		case len(key) == 2:
			for i := 0; i+2 < len(value); i++ {
				if value[i].text == "enabled" && value[i+1].kind == '=' &&
					value[i+2].text != "true" && value[i+2].text != "false" {
					return false
				}
			}
			return table
		case key[2] == "enabled":
			return len(key) == 3 && isBool
		}
	}
	return true
}

// policy reads a key of shell_environment_policy.
func (s *searched) policy(full []string, value []token, lines bool) {
	if len(full) == 1 {
		if mentions(value, "include_only", "filters") {
			s.unread[policyTable] = true
		}
		return
	}
	switch full[1] {
	case "include_only":
		patterns, ok := stringList(value)
		if len(full) != 2 || lines || !ok {
			s.unread[includeOnlyKey] = true
			return
		}
		s.includes[includeOnlyKey] = patterns
	case "filters":
		action, _ := one(value, 's')
		switch {
		case len(full) == 2 && empty(value, '{', '}'):
		case len(full) == 3 && action == "include":
			s.includes[filtersKey] = append(s.includes[filtersKey], full[2])
		case len(full) != 3 || action != "exclude":
			s.unread[filtersKey] = true
		}
	}
}

// set takes one key of a [[skills.config]] table, and is false for a selector or
// switch it cannot read.
func (r *skillRule) set(key []string, value []token) bool {
	switch key[0] {
	case "name", "path":
		s, ok := one(value, 's')
		if len(key) != 1 || !ok {
			return false
		}
		if key[0] == "name" {
			r.name, r.hasName = s, true
		} else {
			r.path, r.hasPath = s, true
		}
	case "enabled":
		s, _ := one(value, 'w')
		if len(key) != 1 || s != "true" && s != "false" {
			return false
		}
		r.enabled = s
	}
	return true
}
