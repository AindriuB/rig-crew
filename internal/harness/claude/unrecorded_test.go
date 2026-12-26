package claude

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/plan"
)

func put(t *testing.T, path, data string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func folderAt(path string) harness.Folder { return harness.Folder{Path: path, FS: os.DirFS(path)} }

// look lists one place and gives the entries of its settings file.
func look(at harness.Folder, home bool, records []harness.Active, gone []string, rewritten map[string][]byte) (paths, entries []string, reports []plan.Report) {
	paths, byPath, _, reports := New().UnrecordedEntries(at, home, records, gone, rewritten)
	if len(paths) > 0 {
		entries = byPath[paths[0]]
	}
	return paths, entries, reports
}

func TestClaudeUnrecorded_EnabledPlugins(t *testing.T) {
	proj, home := t.TempDir(), t.TempDir()
	settings := `{"enabledPlugins":{"a@rig-crew-a":true,"a-b@rig-crew-a-b":true,"off@rig-crew-off":false,
		"A@rig-crew-A":true,"c@rig-crew-C":true,"d@Rig-crew-d":true,"e@rig-crew-f":true,"g@other":true,"h":true,
		"i@rig-crew-i":"true","j@rig-crew-j":1,"k_l@rig-crew-k_l":true},
		"EnabledPlugins":{"case@rig-crew-case":true},
		"env":{"RIG_ACTOR":"secret","RIG_WORKFLOW":"","Rig_Actor":"x","OTHER":"y"},
		"permissions":{"allow":["Bash(rig a *)","Bash(make *)","Bash(rig a *)",3],"deny":["Bash(rig b *)","Bash(rigs *)"],"ask":["Bash(rig c *)"]}}`
	file := put(t, filepath.Join(proj, ".claude", "settings.local.json"), settings)
	want := []string{"enabledPlugins: a-b@rig-crew-a-b", "enabledPlugins: a@rig-crew-a", "env: RIG_ACTOR", "env: RIG_WORKFLOW",
		"permissions.allow: Bash(rig a *)", "permissions.deny: Bash(rig b *)"}

	paths, entries, reports := look(folderAt(proj), false, nil, nil, nil)
	if !slices.Equal(paths, []string{file}) || !slices.Equal(entries, want) || len(reports) != 0 {
		t.Fatalf("paths %q entries %q reports %v", paths, entries, reports)
	}
	// The other file of each kind of place is not looked at.
	if paths, _, _ := look(folderAt(proj), true, nil, nil, nil); paths != nil {
		t.Fatalf("home looked at %q", paths)
	}

	// Only a record of this place excuses, and only for its own packs.
	both := []string{"a", "a-b"}
	others := []harness.Active{{Level: "global", Packs: both}, {Level: "project", Project: home, Packs: both}}
	if _, entries, _ := look(folderAt(proj), false, others, nil, nil); !slices.Equal(entries, want) {
		t.Fatalf("another place excused: %q", entries)
	}
	one := []harness.Active{{Level: "project", Project: proj, Packs: []string{"a"}}}
	if _, entries, _ := look(folderAt(proj), false, one, nil, nil); slices.Contains(entries, "enabledPlugins: a@rig-crew-a") ||
		!slices.Contains(entries, "enabledPlugins: a-b@rig-crew-a-b") {
		t.Fatalf("entries %q", entries)
	}
	all := []harness.Active{{Level: "project", Project: proj, Packs: both}}
	if paths, _, _ := look(folderAt(proj), false, all, nil, nil); paths != nil {
		t.Fatalf("listed %q", paths)
	}

	// A project's rules folder is listed while a file is in it.
	rules := filepath.Join(proj, ".claude", "rules", "rig-crew")
	if err := os.MkdirAll(filepath.Join(rules, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if paths, _, _ := look(folderAt(proj), false, nil, nil, nil); !slices.Equal(paths, []string{file}) {
		t.Fatalf("empty folder listed: %q", paths)
	}
	rule := put(t, filepath.Join(rules, "a-x.md"), "x")
	if paths, _, _ := look(folderAt(proj), false, nil, nil, nil); !slices.Equal(paths, []string{file, rules}) {
		t.Fatalf("rules: %q", paths)
	}

	// What a usable record of the place lists is left out, and so is all that
	// its merges may account for.
	other := put(t, filepath.Join(rules, "sub", "b.md"), "x")
	mineOnly := []harness.Active{{Level: "project", Project: proj, Files: []string{rule}}}
	bare := []string{"enabledPlugins: a-b@rig-crew-a-b", "enabledPlugins: a@rig-crew-a"}
	if paths, entries, _ := look(folderAt(proj), false, mineOnly, nil, nil); !slices.Equal(paths, []string{file, other}) || !slices.Equal(entries, bare) {
		t.Fatalf("recorded: %q %q", paths, entries)
	}
	mineOnly[0].Files = []string{rule, other}
	if paths, _, _ := look(folderAt(proj), false, mineOnly, nil, nil); !slices.Equal(paths, []string{file}) {
		t.Fatalf("all recorded: %q", paths)
	}
	if err := os.RemoveAll(filepath.Dir(other)); err != nil {
		t.Fatal(err)
	}

	// A dry run judges what a removal would leave.
	if paths, _, _ := look(folderAt(proj), false, nil, []string{rule}, nil); !slices.Equal(paths, []string{file}) {
		t.Fatalf("gone rule: %q", paths)
	}
	if paths, _, _ := look(folderAt(proj), false, nil, []string{file}, nil); paths != nil {
		t.Fatalf("gone settings: %q", paths)
	}
	if paths, _, _ := look(folderAt(proj), false, nil, nil, map[string][]byte{file: []byte("{}")}); paths != nil {
		t.Fatalf("rewritten settings: %q", paths)
	}

	// Rewritten bytes have the size limit of the disk.
	large := map[string][]byte{file: []byte(settings + strings.Repeat(" ", 1<<20))}
	if paths, _, reports := look(folderAt(proj), false, nil, nil, large); paths != nil || len(reports) != 1 ||
		!strings.HasSuffix(reports[0].Message, ": it is larger than 1 MiB") {
		t.Fatalf("large rewrite: %q %v", paths, reports)
	}

	// At home, the unrecorded rules files of the listed packs.
	hs := put(t, filepath.Join(home, ".claude", "settings.json"), `{"enabledPlugins":{"a@rig-crew-a":true}}`)
	dir := filepath.Join(home, ".claude", "rules")
	mine := put(t, filepath.Join(dir, "rig-crew-a-1.md"), "x")
	kept := put(t, filepath.Join(dir, "rig-crew-a-2.md"), "x")
	gone := put(t, filepath.Join(dir, "rig-crew-a-3.md"), "x")
	put(t, filepath.Join(dir, "rig-crew-z-1.md"), "x")
	put(t, filepath.Join(dir, "a.md"), "x")
	if err := os.Mkdir(filepath.Join(dir, "rig-crew-a-folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	records := []harness.Active{{Level: "project", Project: proj, Files: []string{kept}}}
	if paths, _, _ := look(folderAt(home), true, records, []string{gone}, nil); !slices.Equal(paths, []string{hs, mine}) {
		t.Fatalf("home: %q", paths)
	}
}

// A link that outlives a removal stays, so a dry run must not take it as gone,
// and a link to a recorded file is not itself recorded.
func TestClaudeUnrecorded_LinkedRule(t *testing.T) {
	proj := t.TempDir()
	file := put(t, filepath.Join(proj, ".claude", "settings.local.json"), `{"enabledPlugins":{"a@rig-crew-a":true}}`)
	rules := filepath.Join(proj, ".claude", "rules", "rig-crew")
	rule := put(t, filepath.Join(rules, "a-x.md"), "x")
	mine := filepath.Join(rules, "mine.md")
	if err := os.Symlink(rule, mine); err != nil {
		t.Skipf("cannot make a symlink: %v", err)
	}
	if paths, _, _ := look(folderAt(proj), false, nil, []string{rule}, nil); !slices.Equal(paths, []string{file, rules}) {
		t.Fatalf("gone: %q", paths)
	}
	records := []harness.Active{{Level: "project", Project: proj, Files: []string{rule}}}
	if paths, _, _ := look(folderAt(proj), false, records, nil, nil); !slices.Equal(paths, []string{file, mine}) {
		t.Fatalf("recorded: %q", paths)
	}
}

func TestClaudeUnrecorded_OddSettings(t *testing.T) {
	const on = `{"enabledPlugins":{"a@rig-crew-a":true}}`
	link := func(t *testing.T, target, name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, name); err != nil {
			t.Skipf("cannot make a symlink: %v", err)
		}
	}
	write := func(data string) func(*testing.T, string) {
		return func(t *testing.T, name string) { put(t, name, data) }
	}
	for _, c := range []struct {
		name   string
		make   func(t *testing.T, file string)
		why    string // "" for no report
		listed bool
	}{
		{"missing", func(*testing.T, string) {}, "", false},
		{"not JSON", write("{secret"), "it is not a JSON object", false},
		{"empty", write(""), "it is not a JSON object", false},
		{"a list", write(`["secret"]`), "it is not a JSON object", false},
		{"enabledPlugins a list", write(`{"enabledPlugins":["secret"]}`), "enabledPlugins is not an object", false},
		{"enabledPlugins null", write(`{"enabledPlugins":null}`), "", false},
		{"other parts of another shape", write(`{"env":1,"permissions":"x","enabledPlugins":{"a@rig-crew-a":true,"n":1e999}}`), "", true},
		{".claude a file", func(t *testing.T, file string) { put(t, filepath.Dir(file), "") }, "", false},
		{"a folder", func(t *testing.T, file string) { put(t, filepath.Join(file, "x"), "") }, "it is not a regular file", false},
		{"large", write(on + strings.Repeat(" ", 1<<20)), "it is larger than 1 MiB", false},
		{"just small enough", write(on + strings.Repeat(" ", 1<<20-len(on))), "", true},
		{"unreadable", func(t *testing.T, file string) {
			if runtime.GOOS == "windows" || os.Geteuid() == 0 {
				t.Skip("cannot make a file unreadable")
			}
			put(t, file, on)
			if err := os.Chmod(file, 0); err != nil {
				t.Fatal(err)
			}
		}, "it cannot be read", false},
		{"a link", func(t *testing.T, file string) {
			link(t, put(t, filepath.Join(t.TempDir(), "s.json"), on), file)
		}, "", true},
		{"a link to nothing", func(t *testing.T, file string) { link(t, filepath.Join(t.TempDir(), "none"), file) }, "", false},
		{"a link to itself", func(t *testing.T, file string) { link(t, "settings.local.json", file) }, "it cannot be read", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj, home := t.TempDir(), t.TempDir()
			file := filepath.Join(proj, ".claude", "settings.local.json")
			c.make(t, file)
			paths, _, reports := look(folderAt(proj), false, nil, nil, nil)
			var want []plan.Report
			if c.why != "" {
				want = []plan.Report{{Code: "unrecorded-not-checked", Message: "could not check " + file + ": " + c.why}}
			}
			if !slices.Equal(reports, want) || (len(paths) > 0) != c.listed || c.listed && paths[0] != file {
				t.Fatalf("paths %q reports %v, want %v", paths, reports, want)
			}

			// The session starts, and switches off what could be read.
			p, err := New().RenderActivation(nil, harness.ActivationRequest{
				Level: "session", SessionName: "s", Scope: plan.Scope{Base: proj, Home: home}, HomeFS: os.DirFS(home),
				Folders: []harness.Folder{folderAt(proj), {Path: "no filesystem"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if off := strings.Contains(string(p.Files[0].Data), `"a@rig-crew-a":false`); off != c.listed || len(p.Reports) != 0 {
				t.Fatalf("session %s reports %v", p.Files[0].Data, p.Reports)
			}
		})
	}
	t.Run("a folder name adds no line", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("no newline in a Windows file name")
		}
		proj := filepath.Join(t.TempDir(), "a\noutdated ")
		put(t, filepath.Join(proj, ".claude", "settings.local.json"), "{")
		_, _, reports := look(folderAt(proj), false, nil, nil, nil)
		if len(reports) != 1 || strings.Contains(reports[0].Message, "\n") {
			t.Fatalf("reports %q", reports)
		}
	})
	// A folder name cannot forge a line of a report.
	if got := shown("a\nb"); got != `"a\nb"` {
		t.Fatalf("shown %s", got)
	}
}
