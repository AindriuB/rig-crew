package codex_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"unicode"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/model"
)

const (
	userToml    = ".codex/config.toml"
	projectToml = ".codex/config.toml" // under a folder of the repository
)

var (
	userPath    = filepath.Join(home, ".codex", "config.toml")
	projectPath = filepath.Join(proj, ".codex", "config.toml")
)

// configured is a session with the skill s copied to the home folder, and empty
// file systems for the folders.
func configured(t *testing.T) harness.ActivationRequest {
	t.Helper()
	req := session(t, []model.Pack{capA}, capability("a", "s"))
	req.Above = []harness.Active{copies("global", home, "s")}
	for i := range req.Folders {
		req.Folders[i].FS = fstest.MapFS{}
	}
	return req
}

func inHome(req harness.ActivationRequest, name, text string) {
	req.HomeFS.(fstest.MapFS)[name] = &fstest.MapFile{Data: []byte(text)}
}

func inFolder(req harness.ActivationRequest, i int, text string) {
	req.Folders[i].FS.(fstest.MapFS)[projectToml] = &fstest.MapFile{Data: []byte(text)}
}

// reported lists the messages of the reports about the user's config.
func reported(t *testing.T, req harness.ActivationRequest) []string {
	t.Helper()
	var out []string
	for _, r := range activation(t, req).Reports {
		if strings.HasPrefix(r.Code, "config-") {
			out = append(out, r.Code+": "+r.Message)
		}
	}
	return out
}

// wantReports wants one report for each list of words, in order.
func wantReports(t *testing.T, got []string, words ...[]string) {
	t.Helper()
	if len(got) != len(words) {
		t.Errorf("%d reports, want %d: %q", len(got), len(words), got)
		return
	}
	for i, ws := range words {
		for _, w := range ws {
			if !strings.Contains(got[i], w) {
				t.Errorf("report %d lacks %q: %q", i, w, got[i])
			}
		}
	}
}

func filterWords(file, key string, more ...string) []string {
	return append([]string{"config-filters-rig-variables: " + file + ": " + key + " ",
		"rig could then record the Git user or use another workflow", "rig-crew does not prevent"}, more...)
}

func skillWords(file, name string) []string {
	return []string{"config-skill-off: " + file + ": skills.config", "the skill " + name + ",", "stays off", "you switched it off"}
}

func unreadWords(file string, more ...string) []string {
	return append([]string{"config-not-checked: could not check " + file + ":"}, more...)
}

func TestCodexConfig_IncludeFilters(t *testing.T) {
	const only, filters = "shell_environment_policy.include_only", "shell_environment_policy.filters"
	for name, tc := range map[string]struct{ text, key, shown string }{
		"header":          {"[shell_environment_policy]\ninclude_only = [\"PATH\", 'HOME']\n", only, "PATH, HOME"},
		"dotted":          {"shell_environment_policy.include_only = [\"PATH\",]\n", only, "PATH"},
		"quoted keys":     {"[ \"shell_environment_policy\" ] # c\n'include_only' = [\"PATH\"] # c\n", only, "PATH"},
		"escaped key":     {"\"shell_environment_policy\".\"include\\u005fonly\" = [\"PATH\"]\n", only, "PATH"},
		"crlf and bom":    {"\ufeff[shell_environment_policy]\r\ninclude_only = [\"PATH\"]\r\n", only, "PATH"},
		"actor only":      {"shell_environment_policy.include_only = [\"RIG_ACTOR\"]", only, "RIG_WORKFLOW"},
		"workflow only":   {"shell_environment_policy.include_only = [\"RIG_W*\"]", only, "RIG_ACTOR"},
		"not a prefix":    {"shell_environment_policy.include_only = [\"RIG\", \"ACTOR\", \"RIG.*\"]", only, "RIG"},
		"suffixes only":   {"shell_environment_policy.include_only = [\"ACTOR\", \"WORKFLOW\"]", only, "ACTOR"},
		"one character":   {"shell_environment_policy.include_only = [\"RIG?*\", \"RIG_ACTOR?\"]\nx=1", "", ""},
		"one too few":     {"shell_environment_policy.include_only = [\"RIG_ACTOR?\", \"RIG_WORKFLOW\"]", only, "RIG_ACTOR"},
		"filters table":   {"[shell_environment_policy.filters]\n\"PATH\" = \"include\"\nRIG_ACTOR = \"exclude\"\n", filters, "PATH"},
		"filters dotted":  {"shell_environment_policy.filters.\"PATH\" = 'include'\n", filters, "PATH"},
		"filters in head": {"[shell_environment_policy]\nfilters.PATH = \"include\"\n", filters, "PATH"},
		"after others": {"model = \"o3\"\n[history]\nx = [\n 1,\n]\n[shell_environment_policy]\ninherit = \"all\"\n" +
			"include_only = [\"PATH\"]\n[other]\ny = 2\n", only, "PATH"},
	} {
		req := configured(t)
		inHome(req, userToml, tc.text)
		t.Run(name, func(t *testing.T) {
			if tc.key == "" {
				wantReports(t, reported(t, req))
				return
			}
			wantReports(t, reported(t, req), filterWords(userPath, tc.key, tc.shown))
		})
	}

	// Each file that has a filter is named: the user's, then each folder's.
	req := configured(t)
	req.Args = []string{"-p", "n"}
	const text = "shell_environment_policy.include_only = [\"PATH\"]"
	inHome(req, userToml, text)
	inHome(req, ".codex/n.config.toml", text)
	inFolder(req, 0, text)
	inFolder(req, 1, text)
	wantReports(t, reported(t, req),
		filterWords(userPath, only), filterWords(filepath.Join(home, ".codex", "n.config.toml"), only),
		filterWords(projectPath, only), filterWords(filepath.Join(repo, ".codex", "config.toml"), only))

	// A walk that passes the home folder reads the user's file once.
	req = configured(t)
	inHome(req, userToml, text)
	req.Folders = []harness.Folder{{Path: home, FS: req.HomeFS}}
	req.Above = nil
	wantReports(t, reported(t, req), filterWords(userPath, only))
}

func TestCodexConfig_FilterThatKeepsBothIsQuiet(t *testing.T) {
	for _, text := range []string{
		"shell_environment_policy.include_only = [\"PATH\", \"RIG_ACTOR\", \"RIG_WORKFLOW\"]",
		"shell_environment_policy.include_only = [\"RIG_*\"]",
		"shell_environment_policy.include_only = [\"*\"]",
		"shell_environment_policy.include_only = [\"rig_actor\", \"*flow\"]",
		"shell_environment_policy.include_only = [\"RIG_ACTO?\", \"RIG_WORKFLOW\"]",
		"shell_environment_policy.include_only = []",
		"[shell_environment_policy.filters]\n\"RIG_*\" = \"include\"\nPATH = \"include\"",
		"[shell_environment_policy.filters]\nRIG_ACTOR = \"exclude\"\n\"*\" = \"exclude\"",
		"shell_environment_policy.filters = {}",
		"shell_environment_policy.exclude = [\"RIG_*\"]",
	} {
		req := configured(t)
		inHome(req, userToml, text)
		if got := reported(t, req); got != nil {
			t.Errorf("%q: %q", text, got)
		}
	}
}

func TestCodexConfig_DisabledSkills(t *testing.T) {
	path := skillAt(home, "s")
	entry := func(lines string) string { return "[[skills.config]]\n" + lines + "\n" }
	for name, text := range map[string]string{
		"by name":       entry("name = \"s\"\nenabled = false"),
		"name trimmed":  entry("name = \" s \"\nenabled = false # c"),
		"by path":       entry("path = '" + path + "'\nenabled = false"),
		"quoted keys":   "[[ \"skills\".'config' ]]\n\"enabled\" = false\n'name' = 's'\n",
		"home path":     entry("path = '~/.agents/skills/s/SKILL.md'\nenabled = false"),
		"relative path": entry("path = '../.agents/skills/s/SKILL.md'\nenabled = false"),
		"second entry":  entry("name = \"other\"\nenabled = false") + entry("name = \"s\"\nenabled = false"),
		"off again":     entry("name = \"s\"\nenabled = true") + entry("path = '"+path+"'\nenabled = false"),
		// Codex takes unknown keys, and these settings beside the entries.
		"unknown keys": "[skills]\nother = 1\ninclude_instructions = false\nmax_context_tokens = 1_000\n" +
			"catalog_layout = 'descriptions_and_names'\nbundled = { enabled = false }\n" + entry("name = \"s\"\nenabled = false\nother.x = 1"),
		"other settings": "skills.catalog_layout = \"legacy\"\nskills.bundled.other = 1\n[skills.bundled]\nenabled = true\n" +
			"[skills.more]\nx = 1\n" + entry("name = \"s\"\nenabled = false") + "[skills.descriptions]\n",
	} {
		req := configured(t)
		before := sessionArgs(t, req)
		inHome(req, userToml, text)
		t.Run(name, func(t *testing.T) {
			wantReports(t, reported(t, req), skillWords(userPath, "s"))
			// The session neither switches it on nor changes anything else.
			if got := sessionArgs(t, req); !slices.Equal(got, before) {
				t.Errorf("args %q, want %q", got, before)
			}
		})
	}

	for name, text := range map[string]string{
		"enabled":          entry("name = \"s\"\nenabled = true"),
		"another skill":    entry("name = \"other\"\nenabled = false"),
		"another path":     entry("path = '" + skillAt(home, "other") + "'\nenabled = false"),
		"skill folder":     entry("path = '" + filepath.Dir(path) + "'\nenabled = false"),
		"name and path":    entry("name = \"s\"\npath = '" + path + "'\nenabled = false"),
		"neither":          entry("enabled = false"),
		"empty name":       entry("name = \" \"\nenabled = false"),
		"switched back on": entry("name = \"s\"\nenabled = false") + entry("path = '"+path+"'\nenabled = true"),
		"back on by name":  entry("name = \"s\"\nenabled = false") + entry("name = \"s\"\nenabled = true"),
	} {
		req := configured(t)
		inHome(req, userToml, text)
		if got := reported(t, req); got != nil {
			t.Errorf("%s: %q", name, got)
		}
	}

	// An entry that Codex ignores does not undo an earlier one.
	req0 := configured(t)
	inHome(req0, userToml, entry("name = \"s\"\nenabled = false")+entry("name = \"s\"\npath = '"+path+"'\nenabled = true"))
	wantReports(t, reported(t, req0), skillWords(userPath, "s"))

	// A skill with no recorded copy has no path for an entry to match.
	req0.Above = nil
	inHome(req0, userToml, entry("name = \"other\"\nenabled = false"))
	wantReports(t, reported(t, req0))

	// Only the copy Codex would use counts for a path.
	req := configured(t)
	req.Above = append(req.Above, copies("project", proj, "s"))
	inHome(req, userToml, entry("path = '"+path+"'\nenabled = false"))
	wantReports(t, reported(t, req))
	inHome(req, userToml, entry("path = '"+skillAt(proj, "s")+"'\nenabled = false"))
	wantReports(t, reported(t, req), skillWords(userPath, "s"))
	// In whichever order the activations are recorded.
	slices.Reverse(req.Above)
	wantReports(t, reported(t, req), skillWords(userPath, "s"))
	inHome(req, userToml, entry("path = '"+path+"'\nenabled = false"))
	wantReports(t, reported(t, req))

	// The entry skill is not one the session shows.
	role := session(t, []model.Pack{po}, rolePack())
	inHome(role, userToml, entry("name = \"rig-crew-po\"\nenabled = false")+entry("name = \"discover\"\nenabled = false"))
	wantReports(t, reported(t, role), skillWords(userPath, "discover"))
}

func TestCodexConfig_DroppedSkillsTableHasNoRules(t *testing.T) {
	const off = "[[skills.config]]\nname = \"s\"\nenabled = false\n"
	const on = "[[skills.config]]\nname = \"s\"\nenabled = true\n"
	unread := unreadWords(userPath, " skills.config in a form")
	named := filepath.Join(home, ".codex", "n.config.toml")
	for _, bad := range []string{
		"[[skills.config]]\nname = \"other\"\n",
		"[[skills.config]]\nname = \"other\"\nenabled = 1\n",
		"[skills]\nmax_context_tokens = 0\n",
	} {
		req := configured(t)
		inHome(req, userToml, bad+off)
		wantReports(t, reported(t, req), unread)

		// The other file's table still counts.
		req.Args = []string{"-p", "n"}
		inHome(req, ".codex/n.config.toml", off)
		wantReports(t, reported(t, req), unread, skillWords(named, "s"))

		// A dropped table switches nothing back on either.
		inHome(req, userToml, off)
		inHome(req, ".codex/n.config.toml", bad+on)
		wantReports(t, reported(t, req), unreadWords(named, " skills.config in a form"), skillWords(userPath, "s"))
	}
}

// Codex makes a path absolute, `..` and all, before it follows links.
func TestCodexConfig_DisabledSkillPathBases(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	userHome := filepath.Join(root, "home")
	entry := func(path string) string { return "[[skills.config]]\npath = '" + path + "'\nenabled = false\n" }
	session := func() harness.ActivationRequest {
		req := configured(t)
		req.Scope.Home = userHome
		req.Above = []harness.Active{copies("global", userHome, "s")}
		return req
	}
	userFile := filepath.Join(userHome, ".codex", "config.toml")

	// On Windows a rooted path is on the drive of the config folder.
	req := session()
	inHome(req, userToml, entry(strings.TrimPrefix(skillAt(userHome, "s"), filepath.VolumeName(userHome))))
	wantReports(t, reported(t, req), skillWords(userFile, "s"))

	away := filepath.Join(root, "away", "deep")
	if err := os.MkdirAll(away, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(userHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(away, filepath.Join(userHome, "link")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}

	// link/.. is the home folder, not the folder above the link's target, even
	// with a skill of the same name there.
	decoy := skillAt(filepath.Join(root, "away"), "s")
	if err := os.MkdirAll(filepath.Dir(decoy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(decoy, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	req = session()
	sep := string(filepath.Separator)
	inHome(req, userToml, entry(userHome+sep+"link"+sep+".."+sep+strings.TrimPrefix(skillAt(userHome, "s"), userHome+sep)))
	wantReports(t, reported(t, req), skillWords(userFile, "s"))

	// Without CODEX_HOME, a linked .codex is the base as it is written.
	if err := os.Symlink(away, filepath.Join(userHome, ".codex")); err != nil {
		t.Fatal(err)
	}
	req = session()
	inHome(req, userToml, entry("../.agents/skills/s/SKILL.md"))
	wantReports(t, reported(t, req), skillWords(userFile, "s"))

	// A relative path starts from CODEX_HOME with its links followed.
	linked := filepath.Join(userHome, "codex")
	real := filepath.Join(userHome, "a", "b")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, linked); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(real, skillAt(userHome, "s"))
	if err != nil {
		t.Fatal(err)
	}
	req = session()
	req.Getenv = func(k string) string {
		if k == "CODEX_HOME" {
			return linked
		}
		return ""
	}
	inHome(req, "codex/config.toml", entry(rel))
	wantReports(t, reported(t, req), skillWords(filepath.Join(linked, "config.toml"), "s"))
}

func TestCodexConfig_DisabledSkillThroughALink(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link := filepath.Join(root, "real"), filepath.Join(root, "link")
	if err := os.MkdirAll(filepath.Dir(skillAt(real, "s")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillAt(real, "s"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	// Codex resolves both paths, so either spelling switches the skill off.
	for _, spelled := range [][2]string{{link, real}, {real, link}} {
		req := configured(t)
		req.Scope.Home = spelled[0]
		req.Above = []harness.Active{copies("global", spelled[0], "s")}
		inHome(req, userToml, "[[skills.config]]\npath = '"+skillAt(spelled[1], "s")+"'\nenabled = false\n")
		wantReports(t, reported(t, req), skillWords(filepath.Join(spelled[0], ".codex", "config.toml"), "s"))

		// A walk that reaches the home folder by the other spelling reads the
		// file once.
		if err := os.MkdirAll(filepath.Join(real, ".codex"), 0o755); err != nil {
			t.Fatal(err)
		}
		inHome(req, userToml, "shell_environment_policy.include_only = [\"PATH\"]")
		req.Folders = []harness.Folder{{Path: spelled[1], FS: req.HomeFS}}
		wantReports(t, reported(t, req), filterWords(filepath.Join(spelled[0], ".codex", "config.toml"), "shell_environment_policy.include_only"))
	}
}

func TestCodexConfig_ProjectSkillSwitchIgnored(t *testing.T) {
	for _, text := range []string{
		"[[skills.config]]\nname = \"s\"\nenabled = false\n",
		"skills.config = [{name = \"s\", enabled = false}]",
		"skills = {config = []}",
		"[skills.config]\nenabled = false",
	} {
		req := configured(t)
		inFolder(req, 0, text)
		inFolder(req, 1, text)
		if got := reported(t, req); got != nil {
			t.Errorf("%q: %q", text, got)
		}
	}
}

func TestCodexConfig_UnreadableForms(t *testing.T) {
	const sep, only, filters = "shell_environment_policy", "shell_environment_policy.include_only", "shell_environment_policy.filters"
	const skills = "skills.config"
	for _, tc := range []struct{ text, key string }{
		{"shell_environment_policy = { include_only = [\"PATH\"] }", sep},
		{"shell_environment_policy = { inherit = \"all\", 'filters'.PATH = \"include\" }", sep},
		{"shell_environment_policy = {\n filters = {},\n}", sep},
		{"shell_environment_policy.include_only = [\n \"PATH\",\n]", only},
		{"shell_environment_policy.include_only = \"PATH\"", only},
		{"shell_environment_policy.include_only = [1]", only},
		{"shell_environment_policy.include_only = [\"PATH\" \"HOME\"]", only},
		{"shell_environment_policy.include_only = [\"\"\"PATH\"\"\"]", only},
		{"shell_environment_policy.include_only = [\"\\q\"]", only},
		{"shell_environment_policy.include_only.x = [\"PATH\"]", only},
		{"shell_environment_policy.include_only = {\"PATH\"}", only},
		// What was read of the key is not judged, as the rest could keep both.
		{"shell_environment_policy.include_only = [\"PATH\"]\n[shell_environment_policy.include_only]", only},
		{"shell_environment_policy.filters.PATH = \"include\"\nshell_environment_policy.filters.a.b = \"include\"", filters},
		{"shell_environment_policy.filters.a.b = \"exclude\"", filters},
		{"[[skills.config]]\nname = \"s\" \"t\"\nenabled = false", skills},
		{"[[skills.config]]\nname = \"s\"\nenabled.x = true", skills},
		{"[shell_environment_policy.include_only]", only},
		{"[[shell_environment_policy.include_only]]", only},
		{"shell_environment_policy.filters = { PATH = \"include\" }", filters},
		{"shell_environment_policy.filters.PATH = \"keep\"", filters},
		{"shell_environment_policy.filters.PATH = [\"include\"]", filters},
		{"shell_environment_policy.filters.a.b = \"include\"", filters},
		{"shell_environment_policy.filters.PATH = \"\"\"\ninclude\"\"\"", filters},
		{"[shell_environment_policy.filters.PATH]", filters},
		{"skills = { config = [] }", "skills"},
		{"skills.config = [{name = \"s\", enabled = false}]", skills},
		{"[skills]\nconfig = [\n {name = \"s\", enabled = false},\n]", skills},
		{"[skills.config]\nname = \"s\"\nenabled = false", skills},
		{"skills.config.enabled = false", skills},
		{"[[skills.config.x]]", skills},
		{"[[skills.config]]\nname = \"\"\"s\"\"\"\nenabled = false", skills},
		{"[[skills.config]]\npath = [\"x\"]\nenabled = false", skills},
		{"[[skills.config]]\nname = s\nenabled = false", skills},
		{"[[skills.config]]\nname = \"s\"\nenabled = \"false\"", skills},
		{"[[skills.config]]\nname.x = \"s\"\nenabled = false", skills},
		// Codex needs enabled, and drops the file's skills table without it.
		{"[[skills.config]]\nname = \"s\"", skills},
		{"[[skills.config]]\nname = \"s\"\n[other]\nenabled = false", skills},
		{"[[skills.config]]", skills},
		// It drops it too for another setting of the wrong type.
		{"skills.include_instructions = \"yes\"", skills},
		{"skills.include_instructions.x = true", skills},
		{"[skills.include_instructions]", skills},
		{"skills.max_context_tokens = 0", skills},
		{"skills.max_context_tokens = -1", skills},
		{"skills.max_context_tokens = 1.5", skills},
		{"skills.max_context_tokens = \"1\"", skills},
		{"skills.catalog_layout = \"grouped\"", skills},
		{"skills.catalog_layout = 1", skills},
		{"skills.bundled = true", skills},
		{"skills.bundled = { enabled = \"no\" }", skills},
		{"skills.bundled.enabled = 1", skills},
		{"skills.bundled.enabled.x = true", skills},
		{"[skills.bundled.enabled]", skills},
		{"[[skills.bundled]]", skills},
		{"[[skills]]", skills},
	} {
		req := configured(t)
		inHome(req, userToml, tc.text)
		t.Run(tc.text, func(t *testing.T) {
			wantReports(t, reported(t, req), unreadWords(userPath, " "+tc.key+" in a form"))
		})
	}

	// A file that is there and cannot be read.
	req := configured(t)
	req.Folders[0].FS = denied{}
	wantReports(t, reported(t, req), unreadWords(projectPath, "cannot be read"))
	req = configured(t)
	req.Folders[0].FS = unopenable{fstest.MapFS{projectToml: {}}}
	wantReports(t, reported(t, req), unreadWords(projectPath, "cannot be read"))
	for name, tc := range map[string]struct {
		files fstest.MapFS
		why   string
	}{
		"folder": {fstest.MapFS{projectToml + "/x": {}}, "not a regular file"},
		"pipe":   {fstest.MapFS{projectToml: {Mode: fs.ModeNamedPipe}}, "not a regular file"},
		"huge":   {fstest.MapFS{projectToml: {Data: []byte(strings.Repeat("#", 1<<20+1))}}, "larger than 1 MiB"},
	} {
		req := configured(t)
		req.Folders[0].FS = tc.files
		t.Run(name, func(t *testing.T) { wantReports(t, reported(t, req), unreadWords(projectPath, tc.why)) })
	}
	// The largest file that is read, and a path that leads through a file.
	req = configured(t)
	big := "shell_environment_policy.include_only = [\"PATH\"]\n"
	inFolder(req, 0, big+strings.Repeat("#", 1<<20-len(big)))
	wantReports(t, reported(t, req), filterWords(projectPath, only))
	req.Folders[0].FS = notDir{}
	wantReports(t, reported(t, req))
}

// unopenable can be looked at and not opened.
type unopenable struct{ fstest.MapFS }

func (u unopenable) Open(name string) (fs.File, error)     { return denied{}.Open(name) }
func (u unopenable) Stat(name string) (fs.FileInfo, error) { return u.MapFS.Stat(name) }

// notDir is a folder whose .codex is a file, as a real one reports it.
type notDir struct{}

func (notDir) Open(name string) (fs.File, error) {
	return nil, &fs.PathError{Op: "stat", Path: name, Err: syscall.ENOTDIR}
}

func TestCodexConfig_CommentsAndStrings(t *testing.T) {
	const bad = "shell_environment_policy.include_only = [\"PATH\"]"
	const off = "[[skills.config]]\nname = \"s\"\nenabled = false"
	for _, text := range []string{
		"# " + bad + "\n#[[skills.config]]\nname = \"s\"\nenabled = false",
		"a = '" + bad + "'",
		"a = \"x \\\" # " + strings.ReplaceAll(bad, `"`, `\"`) + "\"",
		"a = \"\"\"\n" + bad + "\n" + off + "\n\"\"\"",
		"a = '''\n" + bad + "\n" + off + "\n'''",
		"a = \"\"\"x \\\"\"\"\n" + bad + "\n\"\"\"",
		"a = \"\"\"x\"\"\"\"\nb = '''\n" + bad + "\n'''",
		"a = [\n \"]\", # ]\n '''\n]\n" + bad + "\n''',\n]",
		"profiles.p." + bad,
		"[profiles.p]\n" + bad,
		"[\"a.b\"]\n" + bad,
		"[\"shell_environment_policy.include_only\"]",
		"[\"skills.config\"]\nname = \"s\"\nenabled = false",
		"[profiles.p.skills]\nconfig = []",
		"shell_environment_policy = { inherit = \"include_only\", set = { K = \"filters\" } }",
		"skills = { bundled = { enabled = false } }",
		"skills.config = []",
		"skills.bundled.enabled = false",
		"shell_environment_policy.set.include_only = \"x\"",
	} {
		req := configured(t)
		inHome(req, userToml, text)
		if got := reported(t, req); got != nil {
			t.Errorf("%q: %q", text, got)
		}
	}
	// What follows a string or a comment is still read.
	for _, before := range []string{"a = ]\n", "a = [\"x\\\"\", 1]\n", "a = [\"\"\"x\"\"\"\", 1]\n", "a = ['''x'''', 1]\n", "a = \"#\"\n", "a = '''x''''\n", "a = \"\"\"\\\\\"\"\"\n", "a = \"unfinished\n", "# '''\n"} {
		req := configured(t)
		inHome(req, userToml, before+bad)
		if got := reported(t, req); len(got) != 1 {
			t.Errorf("%q: %q", before, got)
		}
	}
}

func TestCodexConfig_SelectedProfile(t *testing.T) {
	const text = "[[skills.config]]\nname = \"s\"\nenabled = false\n"
	named := filepath.Join(home, ".codex", "n.config.toml")
	req := configured(t)
	inHome(req, ".codex/n.config.toml", text)
	inHome(req, ".codex/other.config.toml", text)
	wantReports(t, reported(t, req)) // no profile, no profile file
	for _, args := range [][]string{{"-p", "n"}, {"-pn"}, {"--profile=n"}, {"exec", "--profile", "n"}} {
		req.Args = args
		wantReports(t, reported(t, req), skillWords(named, "s"))
	}
	req.Args = []string{"--", "-p", "n"}
	wantReports(t, reported(t, req))

	// The profile is read after the user's file, so it has the last word.
	req.Args = []string{"-p", "n"}
	inHome(req, userToml, strings.Replace(text, "false", "true", 1))
	wantReports(t, reported(t, req), skillWords(named, "s"))
	inHome(req, userToml, text)
	inHome(req, ".codex/n.config.toml", strings.Replace(text, "false", "true", 1))
	wantReports(t, reported(t, req))

	// A name that is not a plain file name opens nothing.
	for _, name := range []string{"../n", "a/n", `a\n`, ".", ".."} {
		req := configured(t)
		req.Args = []string{"--profile", name}
		seen := &opened{FS: req.HomeFS}
		req.HomeFS = seen
		t.Run(name, func(t *testing.T) {
			wantReports(t, reported(t, req), []string{"config-not-checked: could not check the Codex profile " + name + ":", "plain file name"})
			for _, n := range seen.names {
				if strings.HasSuffix(n, ".config.toml") {
					t.Errorf("opened %q", n)
				}
			}
		})
	}
}

// opened records the names asked for.
type opened struct {
	fs.FS
	names []string
}

func (o *opened) Open(name string) (fs.File, error) {
	o.names = append(o.names, name)
	return o.FS.Open(name)
}

func TestCodexConfig_CodexHomeElsewhere(t *testing.T) {
	const text = "shell_environment_policy.include_only = [\"PATH\"]"
	const only = "shell_environment_policy.include_only"
	env := func(req *harness.ActivationRequest, value string) {
		req.Getenv = func(k string) string {
			if k == "CODEX_HOME" {
				return value
			}
			return ""
		}
	}
	// Inside the home it is read in place of .codex.
	for _, dir := range []string{filepath.Join(home, "x", "y"), home} {
		req := configured(t)
		env(&req, dir)
		inHome(req, userToml, "skills = {config = []}") // not the user's file now
		rel, err := filepath.Rel(home, dir)
		if err != nil {
			t.Fatal(err)
		}
		inHome(req, filepath.ToSlash(filepath.Join(rel, "config.toml")), text)
		wantReports(t, reported(t, req), filterWords(filepath.Join(dir, "config.toml"), only))
	}

	elsewhere := filepath.Join(filepath.Dir(home), "elsewhere")
	for _, dir := range []string{elsewhere, filepath.Dir(home), "relative"} {
		req := configured(t)
		env(&req, dir)
		inHome(req, userToml, text)
		inFolder(req, 0, text)
		t.Run(dir, func(t *testing.T) {
			file := filepath.Join(dir, "config.toml")
			if !filepath.IsAbs(file) && !strings.HasPrefix(file, string(filepath.Separator)) {
				var err error
				if file, err = filepath.Abs(file); err != nil {
					t.Fatal(err)
				}
			}
			wantReports(t, reported(t, req),
				[]string{"could not check ", file + ": CODEX_HOME is not a folder inside your home"},
				filterWords(projectPath, only))
		})
		req.Args = []string{"-p", "n"}
		if got := reported(t, req); len(got) != 3 || !strings.Contains(got[1], filepath.Join(dir, "n.config.toml")) {
			t.Errorf("%q: %q", dir, got)
		}
	}
}

func TestCodexConfig_NothingToSay(t *testing.T) {
	req := configured(t)
	before := sessionArgs(t, req)
	wantReports(t, reported(t, req))
	for _, text := range []string{
		"", "model = \"o3\"\n[shell_environment_policy]\ninherit = \"core\"\nset = { A = \"b\" }\n[skills]\n[history]\n",
		"[shell_environment_policy.filters]\n", "= = =\n[\n", "\"", "'''",
		"shell_environment_policy.include_only x [\"PATH\"]", "shell_environment_policy.include_only.= = []",
	} {
		inHome(req, userToml, text)
		inFolder(req, 0, text)
		if got := reported(t, req); got != nil {
			t.Errorf("%q: %q", text, got)
		}
		if got := sessionArgs(t, req); !slices.Equal(got, before) {
			t.Errorf("%q: args %q, want %q", text, got, before)
		}
	}
	// Folders with no view of them, and no Getenv.
	req.Folders[0].FS, req.Getenv = nil, nil
	wantReports(t, reported(t, req))
}

// printable reports that nothing in s can break or reorder a line.
func printable(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

func TestCodexConfig_ReportsHoldOnlyWhatTheyName(t *testing.T) {
	const secret = "sk-secret"
	req := configured(t)
	req.Args = []string{"-p", "a\u202eb/c"}
	req.HomeFS = session(t, []model.Pack{capA}, capability("a", "s\u202et")).HomeFS
	req.Above = nil
	req.Folders[0].Path = filepath.Join(proj, "a\nb")
	inHome(req, userToml, "model = \""+secret+"\"\nshell_environment_policy.set = { K = \""+secret+"\" }\n"+
		"[[skills.config]]\nname = \"s\\u202et\"\nenabled = false\nother = \""+secret+"\"\n")
	inFolder(req, 0, "shell_environment_policy.include_only = [\"P\\nQ\\u202e\", 'C:\\x', '\xff']\n")
	got := reported(t, req)
	wantReports(t, got,
		[]string{`could not check the Codex profile "a\u202eb/c"`},
		[]string{`"s\u202et"`},
		[]string{`a\nb`, `"P\nQ\u202e", C:\x, "\xff"`})
	for _, r := range got {
		if !printable(r) || strings.Contains(r, secret) {
			t.Errorf("report %q", r)
		}
	}

	// The paths of the other reports are quoted too.
	req = configured(t)
	odd := filepath.Join(home, "c\nx")
	req.Getenv = func(string) string { return odd }
	inHome(req, "c\nx/config.toml", "[[skills.config]]\nname = \"s\"\nenabled = false\n")
	req.Folders[0].Path = filepath.Join(proj, "a\nb")
	req.Folders[0].FS = denied{}
	got = reported(t, req)
	wantReports(t, got, []string{"config-skill-off", `c\nx`}, []string{"cannot be read", `a\nb`})
	for _, r := range got {
		if !printable(r) {
			t.Errorf("report %q", r)
		}
	}
}
