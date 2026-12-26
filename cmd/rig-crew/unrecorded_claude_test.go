package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// claudeEnv has the packs lead, with permissions and a paths rule, owner and
// other, and a project that is a repository with a folder in it.
func claudeEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.home = realPath(t, e.home)
	e.proj = repository(t)
	if err := os.Mkdir(filepath.Join(e.proj, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.claudePacks(t)
	return e
}

func (e *env) claudePacks(t *testing.T) {
	t.Helper()
	e.pack(t, "lead", spec{allow: []string{"task show"}, deny: []string{"task drop"}, paths: "rule"})
	e.pack(t, "owner", spec{})
	e.pack(t, "other", spec{})
}

// at is the arguments that name a level: the home folder or a project.
func (e *env) at(base string) []string {
	if base == e.home {
		return []string{"--global"}
	}
	return []string{"--project", base}
}

func (e *env) settings(base string) string {
	if base == e.home {
		return filepath.Join(base, ".claude", "settings.json")
	}
	return filepath.Join(base, ".claude", "settings.local.json")
}

func (e *env) ruleAt(base string) string {
	if base == e.home {
		return filepath.Join(base, ".claude", "rules", "rig-crew-lead-lead-paths.md")
	}
	return filepath.Join(base, ".claude", "rules", "rig-crew")
}

func (e *env) use(t *testing.T, pack, base string) {
	t.Helper()
	e.ok(t, append([]string{"use", pack}, e.at(base)...)...)
}

// unrecord switches pack on at base and then loses that record alone.
func (e *env) unrecord(t *testing.T, pack, base string) {
	t.Helper()
	e.use(t, pack, base)
	if base != e.home {
		remove(t, filepath.Join(base, ownState))
		return
	}
	editManifest(t, e.home, func(r map[string]any) { delete(r, "activation:global") })
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(readFile(t, path)), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// editSettings changes the settings file of base, which is made if need be.
func (e *env) editSettings(t *testing.T, base string, edit func(m map[string]any)) {
	t.Helper()
	m := map[string]any{}
	if _, err := os.Stat(e.settings(base)); err == nil {
		m = readJSON(t, e.settings(base))
	}
	edit(m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, e.settings(base), string(b))
}

func object(m map[string]any, key string) map[string]any {
	o, ok := m[key].(map[string]any)
	if !ok {
		o = map[string]any{}
		m[key] = o
	}
	return o
}

// claudeSession runs one session that must start, and gives its settings file
// and what run said, which a dry run must say too.
func (e *env) claudeSession(t *testing.T, cwd, profile string) (string, string) {
	t.Helper()
	dir := fakeHarness(t, "exit:0")
	code, _, errs := e.runIn(cwd, "", "run", "--profile", profile, "--", os.Args[0])
	saw := children(t, dir)
	if code != 0 || len(saw) != 1 {
		t.Fatalf("run: code=%d err=%q", code, errs)
	}
	code, _, dry := e.runIn(cwd, "", "run", "--profile", profile, "--dry-run", "--", os.Args[0])
	// The child writes to stderr too.
	if code != 0 || errs != dry+"err" {
		t.Fatalf("dry run: code=%d err=%q want %q", code, dry, errs)
	}
	return saw[0].Settings, dry
}

// enabled is what the session file says of pack.
func enabled(t *testing.T, session, pack string) (on, said bool) {
	t.Helper()
	var f settingsFile
	if err := json.Unmarshal([]byte(session), &f); err != nil {
		t.Fatalf("%v: %q", err, session)
	}
	on, said = f.Enabled[plugin(pack)]
	return on, said
}

func wantOff(t *testing.T, session, pack string) {
	t.Helper()
	if on, said := enabled(t, session, pack); on || !said {
		t.Fatalf("%s is not switched off: %s", pack, session)
	}
}

// claudeItems reads what a text lists: each path with the entries below it.
func claudeItems(text string) map[string][]string {
	out := map[string][]string{}
	path := ""
	for _, line := range strings.Split(text, "\n") {
		if rest, ok := strings.CutPrefix(line, "    "); ok && path != "" {
			out[path] = append(out[path], rest)
			continue
		}
		path = ""
		rest, ok := strings.CutPrefix(line, "  ")
		if u, found := strings.CutPrefix(line, "unrecorded "); found {
			rest, _, ok = strings.Cut(u, "  harness claude")
		}
		if ok && filepath.IsAbs(rest) {
			path = rest
			out[path] = nil
		}
	}
	return out
}

// obey does what the message says: it removes the listed entries, keeps the
// rest of each file, and moves the listed rules away.
func obey(t *testing.T, text string) {
	t.Helper()
	items := claudeItems(text)
	if len(items) == 0 || !strings.Contains(text, "remove the entries listed under each settings file") ||
		!strings.Contains(text, "move each rules file or folder") {
		t.Fatalf("nothing to obey: %q", text)
	}
	for path, entries := range items {
		if len(entries) == 0 {
			rename(t, path, filepath.Join(t.TempDir(), "away"))
			continue
		}
		m := readJSON(t, path)
		for _, entry := range entries {
			section, item, _ := strings.Cut(entry, ": ")
			switch section {
			case "enabledPlugins", "env":
				delete(object(m, section), item)
			default:
				p := object(m, "permissions")
				kind := strings.TrimPrefix(section, "permissions.")
				list, _ := p[kind].([]any)
				p[kind] = slices.DeleteFunc(list, func(v any) bool { return v == item })
			}
		}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, string(b))
	}
}

// wantItems checks the paths that a text lists, and the entries of the file.
func (e *env) wantItems(t *testing.T, text, base string, packs ...string) {
	t.Helper()
	items := claudeItems(text)
	entries := items[e.settings(base)]
	for _, p := range packs {
		if !slices.Contains(entries, "enabledPlugins: "+plugin(p)) {
			t.Fatalf("lacks %s at %s: %q", p, base, text)
		}
	}
	want := []string{e.settings(base)}
	if slices.Contains(packs, "lead") {
		want = append(want, e.ruleAt(base))
	}
	var got []string
	for p := range items {
		got = append(got, p)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("listed %q, want %q\n%s", got, want, text)
	}
}

// printed runs the command that run's one report of base offers.
func (e *env) printed(t *testing.T, errs, base string) (int, string) {
	t.Helper()
	want := "rig-crew use --off " + strings.Join(e.at(base), " ")
	if base != e.home {
		want = "rig-crew use --off --project " + quoteArg(base)
	}
	got := reports(errs)
	if len(got) != 1 || !strings.HasPrefix(got[0], "report unrecorded-copies: "+base+" holds plugin entries that no record run reads lists;") {
		t.Fatalf("reports %q, want one of %s", got, base)
	}
	_, command, _ := strings.Cut(got[0], "or says why it cannot: ")
	if command != want {
		t.Fatalf("command %q, want %q", command, want)
	}
	args := strings.Fields(command)[1:]
	for i := range args {
		args[i] = strings.Trim(args[i], `"'`)
	}
	code, _, out := e.run(args...)
	return code, out
}

// offBoth runs use --off as a dry run and then for real, which must agree.
func (e *env) offBoth(t *testing.T, base string) (int, string) {
	t.Helper()
	args := append([]string{"use", "--off"}, e.at(base)...)
	dryCode, _, dry := e.run(append(args, "--dry-run")...)
	code, _, errs := e.run(args...)
	if code != dryCode || !reflect.DeepEqual(claudeItems(errs), claudeItems(dry)) {
		t.Fatalf("dry run: code=%d err=%q\nreal: code=%d err=%q", dryCode, dry, code, errs)
	}
	return code, errs
}

// useRefused checks that use of pack at base changes nothing and lists.
func (e *env) useRefused(t *testing.T, pack, base string) string {
	t.Helper()
	before := snapshot(t, e.home, e.proj)
	var said []string
	for _, extra := range [][]string{{"--dry-run"}, nil} {
		code, _, errs := e.run(append(append([]string{"use", pack}, e.at(base)...), extra...)...)
		if code != 1 || !strings.Contains(errs, "plugin entries that no record read here lists are there, so nothing is changed:") {
			t.Fatalf("use %s %v: code=%d err=%q", pack, extra, code, errs)
		}
		said = append(said, errs)
	}
	if said[0] != said[1] || !reflect.DeepEqual(before, snapshot(t, e.home, e.proj)) {
		t.Fatalf("use changed something or the dry run differs: %q", said)
	}
	return said[1]
}

// recovered checks that use of another profile works again, and then use --off.
func (e *env) recovered(t *testing.T, base string) {
	t.Helper()
	e.use(t, "owner", base)
	e.ok(t, append([]string{"use", "--off"}, e.at(base)...)...)
}

func TestUnrecordedClaude_Run(t *testing.T) {
	t.Run("the project record was deleted", func(t *testing.T) {
		e := claudeEnv(t)
		e.unrecord(t, "lead", e.proj)
		session, errs := e.claudeSession(t, e.proj, "owner")
		wantOff(t, session, "lead")
		code, out := e.printed(t, errs, e.proj)
		if code != 1 || !strings.Contains(out, "plugin entries that no rig-crew record lists are still there:") {
			t.Fatalf("code=%d out=%q", code, out)
		}
		e.wantItems(t, out, e.proj, "lead")
		obey(t, out)
		if _, errs = e.claudeSession(t, e.proj, "owner"); len(reports(errs)) != 0 {
			t.Fatalf("still reported: %q", errs)
		}
		e.recovered(t, e.proj)
	})
	t.Run("the session's own pack", func(t *testing.T) {
		e := claudeEnv(t)
		e.unrecord(t, "lead", e.proj)
		session, errs := e.claudeSession(t, e.proj, "lead")
		if on, _ := enabled(t, session, "lead"); !on {
			t.Fatalf("off: %s", session)
		}
		if code, _ := e.printed(t, errs, e.proj); code != 1 {
			t.Fatalf("code=%d", code)
		}
	})
	t.Run("the project was moved", func(t *testing.T) {
		e := claudeEnv(t)
		e.use(t, "lead", e.proj)
		to := e.proj + "-moved"
		rename(t, e.proj, to)
		session, errs := e.claudeSession(t, to, "owner")
		wantOff(t, session, "lead")
		// The record names the old folder, so the command may only say why not.
		code, out := e.printed(t, errs, to)
		t.Logf("moved: code=%d out=%q", code, out)
		if code != 0 && out == "" {
			t.Fatalf("code=%d with no reason", code)
		}
	})
	t.Run("~/.rig-crew was deleted and the packs installed again", func(t *testing.T) {
		e := claudeEnv(t)
		e.use(t, "lead", e.proj)
		remove(t, filepath.Join(e.home, ownState))
		e.claudePacks(t)
		session, errs := e.claudeSession(t, e.proj, "owner")
		wantOff(t, session, "lead")
		// The project's record is still there, so the command removes the lot.
		if code, out := e.printed(t, errs, e.proj); code != 0 {
			t.Fatalf("code=%d out=%q", code, out)
		}
		if _, errs = e.claudeSession(t, e.proj, "owner"); len(reports(errs)) != 0 {
			t.Fatalf("still reported: %q", errs)
		}
		e.recovered(t, e.proj)
	})
}

// quiet checks that no command says anything of this task.
func quiet(t *testing.T, text string) {
	t.Helper()
	for _, w := range []string{"unrecorded", "no record", "no rig-crew record", "could not check", "cannot check"} {
		if strings.Contains(text, w) {
			t.Fatalf("says %q: %q", w, text)
		}
	}
}

func TestUnrecordedClaude_SessionFileUnchanged(t *testing.T) {
	e := claudeEnv(t)
	e.use(t, "owner", e.home)
	e.use(t, "lead", e.proj)
	before, errs := e.claudeSession(t, e.proj, "other")
	quiet(t, errs)
	// Entries of rows 3 to 5, and rules without an entry that is on.
	for _, base := range []string{e.home, e.proj} {
		e.editSettings(t, base, func(m map[string]any) {
			p := object(m, "enabledPlugins")
			p["other@rig-crew-other"] = false
			p["x@elsewhere"], p["a@rig-crew-b"], p["c@rig-crew-c"] = true, true, "true"
		})
	}
	after, errs := e.claudeSession(t, e.proj, "other")
	if after != before {
		t.Fatalf("session file changed:\n%s\n%s", before, after)
	}
	quiet(t, errs)
	for _, args := range [][]string{{"status"}, {"status", "--json"},
		{"use", "--off", "--project", e.proj, "--dry-run"}, {"use", "--off", "--project", e.proj},
		{"use", "--off", "--global", "--dry-run"}, {"use", "--off", "--global"}} {
		out, errs := e.ok(t, args...)
		quiet(t, out+errs)
	}
}

func TestUnrecordedClaude_UseAndOff(t *testing.T) {
	for _, name := range []string{"project", "home"} {
		t.Run("a lost record, "+name, func(t *testing.T) {
			e := claudeEnv(t)
			base := e.proj
			if name == "home" {
				base = e.home
			}
			own := filepath.Join(base, ".claude", "rules", "mine.md")
			writeFile(t, own, "mine")
			e.unrecord(t, "lead", base)
			e.editSettings(t, base, func(m map[string]any) {
				p := object(m, "permissions")
				p["allow"] = append(p["allow"].([]any), "Bash(make *)")
				object(m, "env")["MINE"] = "kept"
			})
			out := e.useRefused(t, "owner", base)
			e.wantItems(t, out, base, "lead")
			want := []string{"enabledPlugins: " + plugin("lead"), "env: RIG_ACTOR", "env: RIG_WORKFLOW",
				"permissions.allow: Bash(rig task show *)", "permissions.deny: Bash(rig task drop *)"}
			env := settingsAt(t, e.settings(base)).Env
			want = slices.DeleteFunc(want, func(w string) bool {
				name, isEnv := strings.CutPrefix(w, "env: ")
				_, has := env[name]
				return isEnv && !has
			})
			if got := claudeItems(out)[e.settings(base)]; !slices.Equal(got, want) {
				t.Fatalf("entries %q, want %q", got, want)
			}
			code, out := e.offBoth(t, base)
			if code != 1 || !strings.Contains(out, "plugin entries that no rig-crew record lists are still there:") {
				t.Fatalf("code=%d out=%q", code, out)
			}
			e.wantItems(t, out, base, "lead")
			obey(t, out)
			e.recovered(t, base)
			s := settingsAt(t, e.settings(base))
			if !slices.Equal(s.Permissions.Allow, []string{"Bash(make *)"}) || s.Env["MINE"] != "kept" || readFile(t, own) != "mine" {
				t.Fatalf("own settings lost: %+v", s)
			}
		})
		t.Run("doing what use says, "+name, func(t *testing.T) {
			e := claudeEnv(t)
			base := e.proj
			if name == "home" {
				base = e.home
			}
			e.unrecord(t, "lead", base)
			obey(t, e.useRefused(t, "owner", base))
			e.recovered(t, base)
		})
		for _, way := range []string{"use", "use --off"} {
			t.Run("the record there lacks the pack, "+way+", "+name, func(t *testing.T) {
				e := claudeEnv(t)
				base := e.proj
				if name == "home" {
					base = e.home
				}
				e.use(t, "lead", base)
				e.editSettings(t, base, func(m map[string]any) { object(m, "enabledPlugins")[plugin("owner")] = true })
				extra := filepath.Join(e.ruleAt(base), "extra.md")
				left := e.ruleAt(base) // what is listed once lead's record is gone
				if base == e.home {
					extra = filepath.Join(base, ".claude", "rules", "rig-crew-owner-extra.md")
					left = extra
				}
				writeFile(t, extra, "x")
				// Nothing that lead's record accounts for is named.
				two := map[string][]string{e.settings(base): {"enabledPlugins: " + plugin("owner")}, extra: nil}
				status, _ := e.ok(t, "status", "--project", base2project(e, base))
				out := e.useRefused(t, "other", base)
				for _, text := range []string{status, out} {
					if got := claudeItems(text); !reflect.DeepEqual(got, two) {
						t.Fatalf("listed %q, want %q\n%s", got, two, text)
					}
				}
				if way == "use" {
					before := readJSON(t, e.settings(base))
					rules := snapshot(t, filepath.Join(base, ".claude", "rules"))
					delete(object(before, "enabledPlugins"), plugin("owner"))
					obey(t, out)
					delete(rules, extra)
					if got := readJSON(t, e.settings(base)); !reflect.DeepEqual(got, before) ||
						!reflect.DeepEqual(snapshot(t, filepath.Join(base, ".claude", "rules")), rules) {
						t.Fatalf("settings %v, want %v", got, before)
					}
				} else {
					var code int
					if code, out = e.offBoth(t, base); code != 1 {
						t.Fatalf("code=%d out=%q", code, out)
					}
					want := map[string][]string{e.settings(base): two[e.settings(base)], left: nil}
					if got := claudeItems(out); !reflect.DeepEqual(got, want) {
						t.Fatalf("listed %q, want %q", got, want)
					}
					obey(t, out)
				}
				e.recovered(t, base)
			})
		}
		t.Run("an entry that was taken over, "+name, func(t *testing.T) {
			e := claudeEnv(t)
			base := e.proj
			if name == "home" {
				base = e.home
			}
			e.use(t, "lead", base)
			editManifest(t, base, func(r map[string]any) {
				for owner, rec := range r {
					if !strings.HasPrefix(owner, "activation:") {
						continue
					}
					for _, m := range rec.(map[string]any)["merges"].([]any) {
						merge := m.(map[string]any)
						merge["entries"] = slices.DeleteFunc(merge["entries"].([]any), func(v any) bool {
							return v.(map[string]any)["key"].([]any)[0] == "enabledPlugins"
						})
					}
				}
			})
			code, out := e.offBoth(t, base)
			if code != 1 {
				t.Fatalf("code=%d out=%q", code, out)
			}
			// What the record did list is gone, so only the entry is named.
			if got := claudeItems(out); !reflect.DeepEqual(got, map[string][]string{e.settings(base): {"enabledPlugins: " + plugin("lead")}}) {
				t.Fatalf("listed %q", got)
			}
			obey(t, out+"\nmove each rules file or folder")
			e.recovered(t, base)
		})
		for _, change := range []string{"deleted", "false"} {
			t.Run("a recorded entry that is "+change+", "+name, func(t *testing.T) {
				e := claudeEnv(t)
				base := e.proj
				if name == "home" {
					base = e.home
				}
				e.use(t, "lead", base)
				e.editSettings(t, base, func(m map[string]any) {
					if change == "deleted" {
						delete(object(m, "enabledPlugins"), plugin("lead"))
					} else {
						object(m, "enabledPlugins")[plugin("lead")] = false
					}
				})
				if change == "deleted" {
					_, errs := e.ok(t, append([]string{"use", "lead"}, e.at(base)...)...)
					quiet(t, errs)
				}
				code, out := e.offBoth(t, base)
				quiet(t, out)
				if code != 0 {
					t.Fatalf("code=%d out=%q", code, out)
				}
			})
		}
	}
	t.Run("another listed record cannot be read", func(t *testing.T) {
		e := claudeEnv(t)
		e.use(t, "owner", e.home)
		e.use(t, "lead", e.proj)
		writeFile(t, filepath.Join(e.proj, ownState, "manifest.json"), "{")
		for _, extra := range [][]string{{"--dry-run"}, nil} {
			_, errs := e.ok(t, append([]string{"use", "--off", "--global"}, extra...)...)
			if !strings.Contains(errs, "rig-crew use: cannot check for plugin entries that no record lists: ") {
				t.Fatalf("%v: %q", extra, errs)
			}
		}
	})
}

func TestUnrecordedClaude_OwnEntriesLeftAlone(t *testing.T) {
	e := claudeEnv(t)
	names := []string{"x@elsewhere", "a@rig-crew-b", "string@rig-crew-string", "off@rig-crew-off", "Big@rig-crew-Big", "number@rig-crew-number"}
	for _, base := range []string{e.home, e.proj} {
		e.editSettings(t, base, func(m map[string]any) {
			p := object(m, "enabledPlugins")
			p[names[0]], p[names[1]], p[names[2]], p[names[3]], p[names[4]], p[names[5]] = true, true, "true", false, true, 1
			object(m, "env")["RIG_ACTOR"] = ""
			object(m, "permissions")["allow"] = []any{"Bash(rig task show *)"}
		})
	}
	var said strings.Builder
	session, errs := e.claudeSession(t, e.proj, "other")
	said.WriteString(session + errs)
	for _, args := range [][]string{
		{"status"}, {"status", "--json"},
		{"use", "other", "--project", e.proj}, {"use", "--off", "--project", e.proj},
		{"use", "other", "--global"}, {"use", "--off", "--global"},
	} {
		out, errs := e.ok(t, args...)
		said.WriteString(out + errs)
	}
	for _, n := range names {
		if strings.Contains(said.String(), n) {
			t.Fatalf("mentions %s: %s", n, said.String())
		}
	}
	for _, base := range []string{e.home, e.proj} {
		p := object(readJSON(t, e.settings(base)), "enabledPlugins")
		want := map[string]any{names[0]: true, names[1]: true, names[2]: "true", names[3]: false, names[4]: true, names[5]: 1.0}
		if !reflect.DeepEqual(p, want) {
			t.Fatalf("%s changed: %v", base, p)
		}
	}
}

func TestUnrecordedClaude_Status(t *testing.T) {
	e := claudeEnv(t)
	e.unrecord(t, "lead", e.home)
	e.use(t, "lead", e.proj)
	// The project stays listed, and its record holds no activation.
	editManifest(t, e.proj, func(r map[string]any) { delete(r, "activation:project") })
	out, _ := e.ok(t, "status")
	got := claudeItems(out)
	for _, base := range []string{e.home, e.proj} {
		if !slices.Contains(got[e.settings(base)], "enabledPlugins: "+plugin("lead")) {
			t.Fatalf("lacks %s: %q", base, out)
		}
		if entries, has := got[e.ruleAt(base)]; !has || len(entries) != 0 {
			t.Fatalf("lacks the rules of %s: %q", base, out)
		}
	}
	if strings.Count(out, "unrecorded plugin entries are in no rig-crew record; ") != 1 {
		t.Fatalf("advice: %q", out)
	}
	items := e.status(t).Unrecorded
	if len(items) != 4 {
		t.Fatalf("items %+v", items)
	}
	for _, i := range items {
		if i.Harness != "claude" || (i.Project == "") != strings.HasPrefix(i.Path, filepath.Join(e.home, ".claude")) ||
			!slices.Equal(i.Entries, got[i.Path]) {
			t.Fatalf("item %+v, text %q", i, got[i.Path])
		}
	}
	// --project shows that project and the home folder.
	if n := len(e.status(t, "--project", t.TempDir()).Unrecorded); n != 2 {
		t.Fatalf("%d items", n)
	}
	// A list that names the home folder adds no second look, as a project, and
	// the home folder's local settings are no place.
	writeFile(t, filepath.Join(e.home, ".claude", "settings.local.json"), readFile(t, e.settings(e.proj)))
	editGlobalList(t, e, e.home, e.proj)
	if n := len(e.status(t).Unrecorded); n != 4 {
		t.Fatalf("%d items", n)
	}
	obey(t, out)
	out, errs := e.ok(t, "status")
	quiet(t, out+errs)
	e.recovered(t, e.home)
	e.recovered(t, e.proj)
}

func editGlobalList(t *testing.T, e *env, projects ...string) {
	t.Helper()
	path := filepath.Join(e.home, ownState, "manifest.json")
	m := readJSON(t, path)
	m["projects"] = projects
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(b))
}

func TestUnrecordedClaude_Planted(t *testing.T) {
	t.Run("a record that is not listed is not opened", func(t *testing.T) {
		e := claudeEnv(t)
		e.unrecord(t, "lead", e.proj)
		editGlobalList(t, e)
		writeFile(t, filepath.Join(e.proj, ownState, "manifest.json"), "{")
		session, errs := e.claudeSession(t, e.proj, "owner")
		wantOff(t, session, "lead")
		if code, out := e.printed(t, errs, e.proj); code != 1 || out == "" {
			t.Fatalf("code=%d out=%q", code, out)
		}
	})
	t.Run("a record with a file that cannot be placed", func(t *testing.T) {
		e := claudeEnv(t)
		e.use(t, "lead", e.proj)
		editManifest(t, e.proj, func(r map[string]any) {
			rec := r["activation:project"].(map[string]any)
			rec["files"].(map[string]any)["../outside"] = ""
		})
		session, errs := e.claudeSession(t, e.proj, "owner")
		wantOff(t, session, "lead")
		if got := reports(errs); len(got) != 1 || !strings.HasPrefix(got[0], "report unrecorded-copies: ") {
			t.Fatalf("%q", errs)
		}
	})
	t.Run("a project's record does not speak for the home folder", func(t *testing.T) {
		for _, level := range []string{"project", "global"} {
			e := claudeEnv(t)
			e.unrecord(t, "lead", e.home)
			e.use(t, "lead", e.proj)
			editManifest(t, e.proj, func(r map[string]any) {
				r["activation:project"].(map[string]any)["activation"].(map[string]any)["level"] = level
			})
			session, errs := e.claudeSession(t, t.TempDir(), "owner")
			wantOff(t, session, "lead")
			if len(reports(errs)) != 1 {
				t.Fatalf("%s: %q", level, errs)
			}
		}
	})
	t.Run("settings add no line and print no value", func(t *testing.T) {
		e := claudeEnv(t)
		rule := "Bash(rig x\nreport forged: y)"
		e.editSettings(t, e.proj, func(m map[string]any) {
			p := object(m, "enabledPlugins")
			p[plugin("lead")] = true
			p["a\nreport forged: b@rig-crew-a\nreport forged: b"] = true
			object(m, "env")["RIG_ACTOR"] = "secret-actor"
			object(m, "env")["TOKEN"] = "secret-token"
			object(m, "permissions")["deny"] = []any{rule, "Read(secret-path)", 7}
			m["apiKeyHelper"] = "secret-helper"
		})
		session, errs := e.claudeSession(t, e.proj, "owner")
		wantOff(t, session, "lead")
		_, _, status := e.run("status", "--project", e.proj)
		out, _ := e.ok(t, "status", "--project", e.proj)
		_, _, use := e.run("use", "owner", "--project", e.proj)
		_, _, off := e.run("use", "--off", "--project", e.proj)
		all := errs + status + out + use + off
		if strings.Contains(all, "secret") || strings.Contains(all, "\nreport forged") {
			t.Fatalf("printed: %q", all)
		}
		if !strings.Contains(off, `"permissions.deny: Bash(rig x\nreport forged: y)"`) {
			t.Fatalf("rule not escaped: %q", off)
		}
	})
	t.Run("a folder name adds no line and offers no command", func(t *testing.T) {
		e := claudeEnv(t)
		e.proj = oddProject(t)
		e.unrecord(t, "lead", e.proj)
		session, errs := e.claudeSession(t, e.proj, "owner")
		wantOff(t, session, "lead")
		unforged(t, errs)
		noCommand(t, errs)
		_, _, off := e.run("use", "--off", "--project", e.proj)
		noForgery(t, off, e.settings(e.proj))
	})
	t.Run("a settings file that cannot be checked", func(t *testing.T) {
		for _, base := range []string{"project", "home"} {
			e := claudeEnv(t)
			at := e.proj
			if base == "home" {
				at = e.home
			}
			remove(t, e.settings(at))
			if err := os.MkdirAll(e.settings(at), 0o755); err != nil {
				t.Fatal(err)
			}
			want := "report unrecorded-not-checked: could not check " + e.settings(at) + ": it is not a regular file\n"
			_, errs := e.claudeSession(t, e.proj, "owner")
			if errs != want {
				t.Fatalf("run: %q", errs)
			}
			// It alone stops nothing: use then fails as it did, or works.
			_, _, use := e.run(append([]string{"use", "owner"}, e.at(at)...)...)
			_, offErrs := e.ok(t, append([]string{"use", "--off"}, e.at(at)...)...)
			_, statusErrs := e.ok(t, "status", "--project", e.proj)
			for _, got := range []string{use, offErrs, statusErrs} {
				if !strings.Contains(got, want) {
					t.Fatalf("lacks the report: %q", got)
				}
			}
		}
	})
}

func TestUnrecordedClaude_Levels(t *testing.T) {
	for _, place := range []string{"project", "parent", "home"} {
		t.Run(place, func(t *testing.T) {
			e := claudeEnv(t)
			base, cwd := e.proj, e.proj
			switch place {
			case "parent":
				cwd = filepath.Join(e.proj, "sub")
			case "home":
				base = e.home
			}
			e.use(t, "lead", base)
			// Row 1.
			session, errs := e.claudeSession(t, cwd, "owner")
			wantOff(t, session, "lead")
			quiet(t, errs)
			// Row 2.
			if base == e.home {
				editManifest(t, e.home, func(r map[string]any) { delete(r, "activation:global") })
			} else {
				remove(t, filepath.Join(base, ownState))
			}
			session, errs = e.claudeSession(t, cwd, "owner")
			wantOff(t, session, "lead")
			e.wantItems(t, e.useRefused(t, "lead", base), base, "lead")
			out, _ := e.ok(t, "status", "--project", base2project(e, base))
			e.wantItems(t, out, base, "lead")
			code, out := e.printed(t, errs, base)
			if code != 1 {
				t.Fatalf("code=%d out=%q", code, out)
			}
			obey(t, out)
			e.recovered(t, base)
		})
	}
	t.Run("the session starts in the home folder", func(t *testing.T) {
		e := claudeEnv(t)
		e.unrecord(t, "lead", e.home)
		// The home folder's local settings are no place.
		writeFile(t, filepath.Join(e.home, ".claude", "settings.local.json"), `{"enabledPlugins":{"other@rig-crew-other":true}}`)
		session, errs := e.claudeSession(t, e.home, "owner")
		wantOff(t, session, "lead")
		if _, said := enabled(t, session, "other"); said {
			t.Fatalf("local settings of the home folder read: %s", session)
		}
		if code, _ := e.printed(t, errs, e.home); code != 1 {
			t.Fatalf("code=%d", code)
		}
	})
	for _, name := range []string{"recorded globally", "recorded in the project"} {
		t.Run(name+" and not at the other level", func(t *testing.T) {
			e := claudeEnv(t)
			kept, lost := e.home, e.proj
			if name == "recorded in the project" {
				kept, lost = e.proj, e.home
			}
			e.unrecord(t, "lead", lost)
			e.use(t, "lead", kept)
			session, errs := e.claudeSession(t, e.proj, "owner")
			wantOff(t, session, "lead")
			if len(reports(errs)) != 1 {
				t.Fatalf("%q", errs)
			}
			// Where it is recorded, use and use --off work and say nothing of the other.
			for _, args := range [][]string{append([]string{"use", "lead"}, e.at(kept)...), append([]string{"use", "--off"}, e.at(kept)...)} {
				_, errs := e.ok(t, args...)
				quiet(t, errs)
			}
			e.use(t, "lead", kept)
			// The same pack there is refused all the same.
			e.wantItems(t, e.useRefused(t, "lead", lost), lost, "lead")
			code, out := e.printed(t, errs, lost)
			if code != 1 {
				t.Fatalf("code=%d out=%q", code, out)
			}
			e.wantItems(t, out, lost, "lead")
			obey(t, out)
			if _, errs = e.claudeSession(t, e.proj, "owner"); len(reports(errs)) != 0 {
				t.Fatalf("still reported: %q", errs)
			}
		})
	}
}

// base2project is what --project takes to show base: the home folder is always
// shown, so any project will do for it.
func base2project(e *env, base string) string {
	if base == e.home {
		return e.proj
	}
	return base
}
