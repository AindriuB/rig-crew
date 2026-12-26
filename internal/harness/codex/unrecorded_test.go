package codex_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/codex"
	"github.com/AindriuB/rig-crew/internal/model"
	"github.com/AindriuB/rig-crew/internal/plan"
)

func put(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, target, at string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, at); err != nil {
		t.Skipf("no links here: %v", err)
	}
}

func realTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// inSkills is a path under base's skills folder.
func inSkills(base string, elem ...string) string {
	return filepath.Join(append([]string{base, ".agents", "skills"}, elem...)...)
}

// marked writes a copy in dir whose mark names skill, and gives its SKILL.md.
func marked(t *testing.T, dir, skill string) string {
	t.Helper()
	put(t, filepath.Join(dir, ".rig-crew-copy"), `{"skill":"`+skill+`","files":["SKILL.md"]}`)
	file := filepath.Join(dir, "SKILL.md")
	put(t, file, skill)
	return file
}

// unrecorded is what the adapter finds under base against records.
func unrecorded(base string, records ...harness.Active) ([]string, []string) {
	copies, _, reports := codex.New().Unrecorded(harness.Folder{Path: base, FS: os.DirFS(base)}, records, nil)
	var messages []string
	for _, r := range reports {
		messages = append(messages, r.Message)
	}
	return copies, messages
}

func wantCopies(t *testing.T, base string, want ...string) []string {
	t.Helper()
	got, messages := unrecorded(base)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("copies %q, want %q (%v)", got, want, messages)
	}
	return messages
}

func TestCodexUnrecorded_WalksAsCodexDoes(t *testing.T) {
	base := realTemp(t)
	if messages := wantCopies(t, base); messages != nil {
		t.Fatal(messages)
	}
	put(t, inSkills(base), "a file, not a folder")
	if messages := wantCopies(t, base); messages != nil {
		t.Fatal(messages)
	}
	if err := os.Remove(inSkills(base)); err != nil {
		t.Fatal(err)
	}
	// One and six folders down are found; seven and hidden ones are not.
	near := inSkills(base, "near")
	six := inSkills(base, "2", "3", "4", "5", "6", "six")
	marked(t, near, "near")
	marked(t, six, "six")
	marked(t, inSkills(base, "2", "3", "4", "5", "6", "six", "seven"), "seven")
	marked(t, inSkills(base, ".hidden", "h"), "h")
	marked(t, inSkills(base, ".h"), ".h")
	// A link to a folder is followed, a loop ends, and a dead link says nothing.
	outside := filepath.Join(realTemp(t), "linked")
	marked(t, outside, "linked")
	link(t, outside, inSkills(base, "linked"))
	link(t, inSkills(base), inSkills(base, "loop"))
	link(t, inSkills(base, "nowhere"), inSkills(base, "dead"))
	if messages := wantCopies(t, base, near, six, inSkills(base, "linked")); messages != nil {
		t.Fatal(messages)
	}
	// A nil folder is skipped without a report.
	if copies, _, reports := codex.New().Unrecorded(harness.Folder{Path: base}, nil, nil); copies != nil || reports != nil {
		t.Fatal(copies, reports)
	}
	// The skills folder itself may be a link.
	other := realTemp(t)
	link(t, inSkills(base), inSkills(other))
	if got, _ := unrecorded(other); len(got) != 3 {
		t.Fatalf("through a link %q", got)
	}
	// A folder that cannot be read is reported once, and the rest are found.
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		for _, name := range []string{"shut", "shut2"} {
			shut := inSkills(base, name)
			if err := os.Mkdir(shut, 0); err != nil {
				t.Fatal(err)
			}
		}
		messages := wantCopies(t, base, near, six, inSkills(base, "linked"))
		if len(messages) != 1 || !strings.Contains(messages[0], inSkills(base, "shut")) || !strings.Contains(messages[0], "1 more") {
			t.Fatal(messages)
		}
	}
	// A file where .agents would be is nothing; a link to itself, a skills folder
	// that cannot be looked at and a mark that cannot be are said.
	odd := realTemp(t)
	put(t, filepath.Join(odd, ".agents"), "a file")
	if messages := wantCopies(t, odd); messages != nil {
		t.Fatal(messages)
	}
	said := func(base, path, why string) {
		t.Helper()
		if _, messages := unrecorded(base); len(messages) != 1 || !strings.Contains(messages[0], path) || !strings.Contains(messages[0], why) {
			t.Fatalf("messages %q, want %s: %s", messages, path, why)
		}
	}
	self := realTemp(t)
	link(t, "self", inSkills(self, "self"))
	said(self, inSkills(self, "self"), "the link cannot be followed")
	large := realTemp(t)
	put(t, inSkills(large, "l", ".rig-crew-copy"), strings.Repeat(" ", 1<<20+1))
	said(large, inSkills(large, "l", ".rig-crew-copy"), "larger than 1 MiB")
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		chmod := func(path string, mode os.FileMode) {
			t.Helper()
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(path, 0o755) })
		}
		closed := realTemp(t)
		marked(t, inSkills(closed, "c"), "c")
		chmod(inSkills(closed, "c"), 0o400)
		said(closed, inSkills(closed, "c", ".rig-crew-copy"), "cannot be read")
		chmod(inSkills(closed, "c"), 0o755)
		chmod(filepath.Join(closed, ".agents"), 0)
		said(closed, inSkills(closed), "cannot be read")
	}

	// A skills folder that leads to very many folders is given up on, and said so.
	many := realTemp(t)
	for i := range 10001 {
		if err := os.MkdirAll(inSkills(many, fmt.Sprintf("%05d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, messages := unrecorded(many); len(messages) != 1 || !strings.Contains(messages[0], "10000 folders") {
		t.Fatal(messages)
	}
}

func TestCodexUnrecorded_MarkNamesItsFolder(t *testing.T) {
	// The rows of the task's first table below the first, cell by cell.
	for _, row := range []struct {
		lists []string // what a record lists in the folder
		mark  string
		real  string
		link  string
	}{
		{[]string{"x/SKILL.md", "x/.rig-crew-copy"}, "names", "recorded", "recorded"},
		{[]string{"x/SKILL.md", "x/.rig-crew-copy"}, "missing", "user's", "user's"},
		{[]string{"x/SKILL.md", "x/.rig-crew-copy"}, "unreadable", "user's", "user's"},
		{[]string{"x/SKILL.md", "x/.rig-crew-copy"}, "another", "user's", "user's"},
		{[]string{"x/SKILL.md"}, "names", "recorded", "recorded"},
		{[]string{"x/SKILL.md"}, "missing", "recorded", "user's"},
		{[]string{"x/SKILL.md"}, "unreadable", "recorded", "user's"},
		{[]string{"x/SKILL.md"}, "another", "user's", "user's"},
		{nil, "names", "unrecorded", "unrecorded"},
		{nil, "missing", "user's", "user's"},
		{nil, "unreadable", "user's", "user's"},
		{nil, "another", "user's", "user's"},
	} {
		for _, linked := range []bool{false, true} {
			want, kind := row.real, "real"
			if linked {
				want, kind = row.link, "link"
			}
			t.Run(fmt.Sprintf("%d listed, mark %s, %s", len(row.lists), row.mark, kind), func(t *testing.T) {
				req, _, repo := onDisk(t, []model.Pack{capA}, capability("a", "s"))
				skillFolder(t, repo, "x", row.mark, linked)
				if row.lists != nil {
					req.Above = []harness.Active{recorded("project", repo, row.lists...)}
				}
				if got := classAt(t, req, repo); got != want {
					t.Errorf("%s, want %s", got, want)
				}
			})
		}
	}
	// Another record that lists no mark does not take back one that does.
	t.Run("two records of one folder", func(t *testing.T) {
		req, _, repo := onDisk(t, []model.Pack{capA}, capability("a", "s"))
		skillFolder(t, repo, "x", "missing", false)
		req.Above = []harness.Active{recorded("project", repo, "x/.rig-crew-copy"), recorded("project", repo, "x/SKILL.md")}
		if got := classAt(t, req, repo); got != "user's" {
			t.Error(got)
		}
	})
	// Two paths to one folder are one copy, of the first class that fits either.
	t.Run("a link and the folder it leads to", func(t *testing.T) {
		req, _, repo := onDisk(t, []model.Pack{capA}, capability("a", "s"))
		skillFolder(t, repo, "x", "missing", false)
		other := realTemp(t)
		link(t, inSkills(repo, "x"), inSkills(other, "x"))
		req.Above = []harness.Active{recorded("project", other, "x/SKILL.md")}
		if got := classAt(t, req, repo); got != "user's" {
			t.Error("listed by the link alone: " + got)
		}
		req.Above = append(req.Above, recorded("project", repo, "x/SKILL.md"))
		if got := classAt(t, req, repo); got != "recorded" {
			t.Error("listed by both: " + got)
		}
		// Listed only by its own path elsewhere, it is recorded when reached by a link.
		req.Above = []harness.Active{recorded("project", repo, "x/SKILL.md")}
		req.Folders = []harness.Folder{{Path: other, FS: os.DirFS(other)}}
		if got := off(t, sessionArgs(t, req)); !slices.Equal(got, []string{inSkills(repo, "x", "SKILL.md")}) {
			t.Errorf("through a link: off %q", got)
		}
	})
	// A record that run does not use, as one at the wrong level, still says what
	// is not the user's: its copy from before the mark is not.
	t.Run("a record that is only asked about", func(t *testing.T) {
		for _, tc := range []struct {
			lists  []string
			mark   string
			linked bool
			yours  bool
		}{
			{[]string{"x/SKILL.md"}, "missing", false, false},
			{[]string{"x/SKILL.md"}, "missing", true, true},
			{[]string{"x/SKILL.md"}, "another", false, true},
			{[]string{"x/SKILL.md", "x/.rig-crew-copy"}, "missing", false, true},
		} {
			repo := realTemp(t)
			skillFolder(t, repo, "x", tc.mark, tc.linked)
			got, _ := codex.New().Users(nil, []harness.Active{recorded("project", repo, tc.lists...)})
			if (len(got) == 1) != tc.yours {
				t.Errorf("%v: yours %q", tc, got)
			}
		}
		// The records that run uses count beside it.
		repo := realTemp(t)
		skillFolder(t, repo, "x", "missing", false)
		got, _ := codex.New().Users([]harness.Active{recorded("project", repo, "x/.rig-crew-copy")},
			[]harness.Active{recorded("project", repo, "x/SKILL.md")})
		if len(got) != 1 {
			t.Errorf("a mark listed elsewhere: yours %q", got)
		}
	})
	t.Run("letter case", func(t *testing.T) {
		for _, lists := range [][]string{nil, {"x/SKILL.md"}, {"x/SKILL.md", "x/.rig-crew-copy"}} {
			req, _, repo := onDisk(t, []model.Pack{capA}, capability("a", "s"))
			if !ignoresCase(t, repo) {
				t.Skip("this disk tells letter case apart")
			}
			put(t, inSkills(repo, "X", "SKILL.md"), "s")
			put(t, inSkills(repo, "X", ".rig-crew-copy"), `{"skill":"x","files":["SKILL.md"]}`)
			if lists != nil {
				req.Above = []harness.Active{recorded("project", repo, lists...)}
			}
			if got := off(t, sessionArgs(t, req)); len(got) != 0 {
				t.Errorf("%v: off %q", lists, got)
			}
			if got, _ := unrecorded(repo, req.Above...); len(got) != 0 {
				t.Errorf("%v: listed %q", lists, got)
			}
			yours, _ := codex.New().Users(req.Above, []harness.Active{recorded("project", repo, "x/SKILL.md")})
			if len(yours) != 1 {
				t.Errorf("%v: yours %q", lists, yours)
			}
		}
	})
	// Through a link only the mark lists the files, and a record lists no other
	// file than a SKILL.md, nor a folder itself.
	t.Run("what a record lists", func(t *testing.T) {
		for _, linked := range []bool{false, true} {
			req, _, repo := onDisk(t, []model.Pack{capA}, capability("a", "s"))
			skillFolder(t, repo, "x", "names", linked)
			put(t, inSkills(repo, "x", "ex", "SKILL.md"), "s")
			req.Above = []harness.Active{recorded("project", repo, "x/SKILL.md", "x/ex/SKILL.md", "x/notes.md", "x/.rig-crew-copy")}
			want := []string{inSkills(repo, "x", "SKILL.md")}
			if !linked {
				want = append(want, inSkills(repo, "x", "ex", "SKILL.md"))
			}
			if got := off(t, sessionArgs(t, req)); !slices.Equal(got, want) {
				t.Errorf("linked %v: off %q, want %q", linked, got, want)
			}
		}
		repo := realTemp(t)
		skillFolder(t, repo, "x", "names", false)
		itself := harness.Active{Level: "project", Project: repo, Files: []string{inSkills(repo, "x")}}
		if got, _ := unrecorded(repo, itself); !slices.Equal(got, []string{inSkills(repo, "x")}) {
			t.Errorf("the folder itself listed: %q", got)
		}
		// A file where the folder was is no folder of anyone's.
		put(t, inSkills(repo, "z"), "mine")
		if got, _ := codex.New().Users(nil, []harness.Active{recorded("project", repo, "z/SKILL.md")}); len(got) != 0 {
			t.Errorf("a file: yours %q", got)
		}
		skillFolder(t, repo, "y", "missing", false)
		itself.Files = []string{inSkills(repo, "y")}
		if got, _ := codex.New().Users(nil, []harness.Active{itself}); len(got) != 0 {
			t.Errorf("the folder itself: yours %q", got)
		}
	})
	// What the removal would take counts as gone.
	t.Run("a mark that is going", func(t *testing.T) {
		repo := realTemp(t)
		skillFolder(t, repo, "x", "names", false)
		at := harness.Folder{Path: repo, FS: os.DirFS(repo)}
		gone := []string{inSkills(repo, "x", ".rig-crew-copy")}
		if got, _, _ := codex.New().Unrecorded(at, nil, gone); len(got) != 0 {
			t.Errorf("listed %q", got)
		}
	})

	base, elsewhere := realTemp(t), realTemp(t)
	own := inSkills(base, "own")
	marked(t, own, "own")
	marked(t, inSkills(base, "renamed"), "own")
	// The name is that of the real folder, whatever a link to it is called.
	marked(t, filepath.Join(elsewhere, "kept"), "kept")
	link(t, filepath.Join(elsewhere, "kept"), inSkills(base, "a-link"))
	marked(t, filepath.Join(elsewhere, "mine"), "discover")
	link(t, filepath.Join(elsewhere, "mine"), inSkills(base, "discover"))
	// A link to a copy inside the skills folder names the copy itself.
	link(t, own, inSkills(base, "a-first"))
	// A linked mark is not one use wrote.
	put(t, filepath.Join(elsewhere, "mark"), `{"skill":"linked-mark","files":["SKILL.md"]}`)
	link(t, filepath.Join(elsewhere, "mark"), inSkills(base, "linked-mark", ".rig-crew-copy"))
	put(t, inSkills(base, "bare", "SKILL.md"), "no mark")
	if messages := wantCopies(t, base, own, inSkills(base, "a-link")); messages != nil {
		t.Fatal(messages)
	}
	// What a record lists is not unrecorded, by any path to it.
	record := harness.Active{Files: []string{inSkills(base, "a-link", "SKILL.md"), inSkills(base, "own", "gone.md")}}
	if got, _ := unrecorded(base, record); len(got) != 0 {
		t.Fatalf("recorded %q", got)
	}
	put(t, inSkills(base, "bad", ".rig-crew-copy"), "[")
	if _, messages := unrecorded(base); len(messages) != 1 || !strings.Contains(messages[0], inSkills(base, "bad", ".rig-crew-copy")) {
		t.Fatal(messages)
	}
}

// classAt is the class of the folder x in repo's skills, as seen from what run,
// status and use make of it.
func classAt(t *testing.T, req harness.ActivationRequest, repo string) string {
	t.Helper()
	file := inSkills(repo, "x", "SKILL.md")
	isOff := slices.Contains(off(t, sessionArgs(t, req)), file)
	listed, _ := unrecorded(repo, req.Above...)
	// The records that are asked about are those given, so that where none lists
	// the folder there is nothing to ask.
	yours, _ := codex.New().Users(req.Above, req.Above)
	switch {
	case isOff && len(listed) == 0 && len(yours) == 0:
		return "recorded"
	case isOff && slices.Equal(listed, []string{inSkills(repo, "x")}) && len(yours) == 0:
		return "unrecorded"
	case !isOff && len(listed) == 0 && (req.Above == nil && yours == nil || len(yours) == 1):
		return "user's"
	}
	return fmt.Sprintf("off %v, listed %q, yours %q", isOff, listed, yours)
}

// skillFolder makes the folder x of repo's skills, or a link to one elsewhere,
// with a mark in the state given.
func skillFolder(t *testing.T, repo, name, mark string, linked bool) {
	t.Helper()
	dir := inSkills(repo, name)
	if linked {
		dir = filepath.Join(realTemp(t), name)
		// Windows links to a file where the target does not exist yet.
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		link(t, dir, inSkills(repo, name))
	}
	put(t, filepath.Join(dir, "SKILL.md"), "s")
	text := map[string]string{"names": `{"skill":"` + name + `","files":["SKILL.md"]}`, "unreadable": "[",
		"another": `{"skill":"y","files":["SKILL.md"]}`}[mark]
	if text != "" {
		put(t, filepath.Join(dir, ".rig-crew-copy"), text)
	}
}

// onDisk is a session request over real folders: the packs are installed under a
// new home, and the session is in the repository that is returned.
func onDisk(t *testing.T, packs []model.Pack, installed ...pk) (harness.ActivationRequest, string, string) {
	t.Helper()
	home, repo := realTemp(t), realTemp(t)
	for name, f := range homeFS(t, installed...) {
		put(t, filepath.Join(home, filepath.FromSlash(name)), string(f.Data))
	}
	req := session(t, packs, installed...)
	req.Scope.Home, req.Scope.Base = home, repo
	req.HomeFS = os.DirFS(home)
	req.Folders = []harness.Folder{{Path: repo, FS: os.DirFS(repo)}}
	return req, home, repo
}

// recorded is an activation whose copies under base hold the named files.
func recorded(level, base string, files ...string) harness.Active {
	a := harness.Active{Level: level}
	if level == "project" {
		a.Project = base
	}
	for _, f := range files {
		a.Files = append(a.Files, inSkills(base, filepath.FromSlash(f)))
	}
	return a
}

func TestCodexUnrecorded_LinkToUsedCopy(t *testing.T) {
	// The first row: the place of a session skill is the session's, whatever its mark.
	for _, mark := range []string{"names", "missing", "unreadable", "another"} {
		for _, linked := range []bool{false, true} {
			t.Run(fmt.Sprintf("mark %s, linked %v", mark, linked), func(t *testing.T) {
				req, _, repo := onDisk(t, []model.Pack{capA}, capability("a", "s"))
				skillFolder(t, repo, "s", mark, linked)
				req.Above = []harness.Active{recorded("project", repo, "s/SKILL.md", "s/.rig-crew-copy")}
				if got := off(t, sessionArgs(t, req)); len(got) != 0 {
					t.Errorf("off %q", got)
				}
				if got, _ := unrecorded(repo, req.Above...); len(got) != 0 {
					t.Errorf("listed %q", got)
				}
				// With no record that lists the skill, run is refused, whatever lies there.
				req.Above = nil
				want := []string{inSkills(repo, "s", "SKILL.md")}
				if mark != "names" {
					want = nil
				}
				if got := off(t, sessionArgs(t, req)); !slices.Equal(got, want) {
					t.Errorf("unlisted: off %q, want %q", got, want)
				}
				// A file that another record lists there, and that is gone, stays gone.
				req.Above = []harness.Active{recorded("project", repo, "s/gone.md")}
				req.Above[0].Packs = []string{"a"}
				stale, err := codex.New().StaleCopies(req)
				if err != nil || !slices.ContainsFunc(stale, func(f plan.File) bool { return f.Path == inSkills(repo, "s", "SKILL.md") && f.Data != nil }) {
					t.Errorf("unlisted: stale %v, err %v", stale, err)
				}
				if slices.ContainsFunc(stale, func(f plan.File) bool { return f.Data == nil }) {
					t.Errorf("a file that is gone is stale: %v", stale)
				}
			})
		}
	}

	req, home, repo := onDisk(t, []model.Pack{capA}, capability("a", "s"))
	used := marked(t, inSkills(home, "s"), "s")
	req.Above = []harness.Active{recorded("global", home, "s/SKILL.md")}
	// An unmarked link, a marked one, and a record of another project that
	// lists its own link to the same folder.
	link(t, inSkills(home, "s"), inSkills(repo, "s"))
	if got := off(t, sessionArgs(t, req)); len(got) != 0 {
		t.Fatalf("off %q", got)
	}
	req.Above = append(req.Above, recorded("project", repo, "s/SKILL.md"))
	if got := off(t, sessionArgs(t, req)); len(got) != 0 {
		t.Fatalf("the nearer link is the used copy: off %q", got)
	}
	// A record that lists the used copy under a farther path leaves it on.
	other := realTemp(t)
	link(t, inSkills(home, "s"), inSkills(other, "s"))
	req.Folders = append(req.Folders, harness.Folder{Path: other, FS: os.DirFS(other)})
	req.Above = []harness.Active{recorded("project", repo, "s/SKILL.md"), recorded("project", other, "s/SKILL.md")}
	if got := off(t, sessionArgs(t, req)); len(got) != 0 {
		t.Fatalf("a farther link to the used copy: off %q", got)
	}
	// With the pack out of the session, every copy goes.
	req.Packs = nil
	req.Above = []harness.Active{recorded("global", home, "s/SKILL.md")}
	if got := off(t, sessionArgs(t, req)); !slices.Contains(got, used) {
		t.Fatalf("off %q", got)
	}
}

func TestCodexSession_DeeperSkillFiles(t *testing.T) {
	req, home, repo := onDisk(t, []model.Pack{capA}, capability("a", "s"))
	for _, dir := range []string{inSkills(home, "s"), inSkills(repo, "s"), inSkills(home, "other")} {
		for _, f := range []string{"SKILL.md", "ex/SKILL.md", "added/SKILL.md"} {
			put(t, filepath.Join(dir, filepath.FromSlash(f)), "x")
		}
	}
	files := func(skill string) []string { return []string{skill + "/SKILL.md", skill + "/ex/SKILL.md"} }
	req.Above = []harness.Active{
		recorded("global", home, append(files("s"), files("other")...)...),
		recorded("project", repo, files("s")...),
	}
	want := []string{inSkills(home, "other", "SKILL.md"), inSkills(home, "other", "ex", "SKILL.md"),
		inSkills(home, "s", "SKILL.md"), inSkills(home, "s", "ex", "SKILL.md")}
	if got := off(t, sessionArgs(t, req)); !slices.Equal(got, want) {
		t.Fatalf("off %q, want %q", got, want)
	}

	// A record that lists a deeper file alone lists no copy the session uses.
	above := req.Above
	req.Above = []harness.Active{recorded("global", home, "s/ex/SKILL.md")}
	if got := off(t, sessionArgs(t, req)); !slices.Contains(got, inSkills(home, "s", "ex", "SKILL.md")) {
		t.Fatalf("deeper alone: off %q", got)
	}
	req.Above = append(slices.Clone(above[:1]), recorded("project", repo, "s/ex/SKILL.md"))
	if got := off(t, sessionArgs(t, req)); !slices.Contains(got, inSkills(repo, "s", "ex", "SKILL.md")) {
		t.Fatalf("nearer deeper alone: off %q", got)
	}
	// Nor does the session folder's own record, when no other lists the skill.
	req.Above = []harness.Active{recorded("project", repo, "s/ex/SKILL.md")}
	if got := off(t, sessionArgs(t, req)); !slices.Equal(got, []string{inSkills(repo, "s", "ex", "SKILL.md")}) {
		t.Fatalf("no copy listed: off %q", got)
	}
	req.Above = above

	// A recorded file that a link now takes out of its copy is not the copy's.
	theirs := filepath.Join(realTemp(t), "theirs")
	put(t, filepath.Join(theirs, "SKILL.md"), "mine")
	ex := inSkills(home, "other", "ex")
	if err := os.RemoveAll(ex); err != nil {
		t.Fatal(err)
	}
	link(t, theirs, ex)
	if err := os.Remove(inSkills(home, "other", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	link(t, filepath.Join(theirs, "SKILL.md"), inSkills(home, "other", "SKILL.md"))
	want = []string{inSkills(home, "s", "SKILL.md"), inSkills(home, "s", "ex", "SKILL.md")}
	if got := off(t, sessionArgs(t, req)); !slices.Equal(got, want) {
		t.Fatalf("linked out: off %q, want %q", got, want)
	}
}

func TestCodexActivation_WritesTheMark(t *testing.T) {
	pack := capability("a", "x")
	pack.skills["x"] = map[string]string{"SKILL.md": "s", "-a/SKILL.md": "deep", "notes.md": "n", ".rig-crew-copy": "the pack's"}
	const want = `{"skill":"x","files":["-a/SKILL.md","SKILL.md"]}` + "\n"
	for _, level := range []string{"global", "project"} {
		p := activation(t, request(t, level, []model.Pack{capA}, pack))
		if got := files(t, p)["skills/x/.rig-crew-copy"]; got != want {
			t.Errorf("%s: mark %q", level, got)
		}
		var order []string
		for _, f := range p.Files {
			order = append(order, filepath.Base(f.Path))
		}
		marks := 0
		for _, f := range order {
			if f == ".rig-crew-copy" {
				marks++
			}
		}
		if marks != 1 || order[0] != ".rig-crew-copy" {
			t.Errorf("%s: order %v", level, order)
		}
	}
	// Packs that share a skill agree on it.
	activation(t, request(t, "global", []model.Pack{capA, capB}, capability("a", "shared"), capability("b", "shared")))

	// A recorded copy without a mark, or with another, is out of date.
	req, home, _ := onDisk(t, []model.Pack{capA}, capability("a", "s"))
	req.Above = []harness.Active{recorded("global", home, "s/SKILL.md")}
	put(t, inSkills(home, "s", "SKILL.md"), "s")
	mark := inSkills(home, "s", ".rig-crew-copy")
	stale := func() []string {
		t.Helper()
		got, err := codex.New().StaleCopies(req)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, f := range got {
			out = append(out, f.Path)
		}
		return out
	}
	if got := stale(); !slices.Equal(got, []string{mark}) {
		t.Fatalf("no mark: stale %q", got)
	}
	put(t, mark, `{"skill":"s","files":["SKILL.md"]}`+"\n")
	if got := stale(); got != nil {
		t.Fatalf("stale %q", got)
	}
	put(t, mark, `{"skill":"t","files":["SKILL.md"]}`+"\n") // the same size
	if got := stale(); !slices.Equal(got, []string{mark}) {
		t.Fatalf("another mark: stale %q", got)
	}
	// A link to something endless is not read.
	if runtime.GOOS != "windows" {
		if err := os.Remove(mark); err != nil {
			t.Fatal(err)
		}
		link(t, "/dev/zero", mark)
		if got := stale(); !slices.Equal(got, []string{mark}) {
			t.Fatalf("endless: stale %q", got)
		}
	}
}

// Windows reads a backslash as a separator, so a name in installed.json with one
// is refused there; elsewhere it is one name. Either way the writes stay put.
func TestCodexActivation_BackslashInInstalledNames(t *testing.T) {
	for _, tc := range []struct{ skill, file string }{{`..\mine`, "SKILL.md"}, {"x", `..\..\mine\SKILL.md`}} {
		pack := capability("a")
		pack.skills[tc.skill] = map[string]string{tc.file: "s"}
		p, err := codex.New().RenderActivation(nil, request(t, "global", []model.Pack{capA}, pack))
		if err != nil {
			continue
		}
		dir := filepath.Join(p.Root, "skills", tc.skill)
		for _, f := range p.Files {
			if rel, err := filepath.Rel(dir, f.Path); err != nil || !filepath.IsLocal(rel) || filepath.Dir(dir) != filepath.Join(p.Root, "skills") {
				t.Errorf("skill %q: writes %s", tc.skill, f.Path)
			}
		}
	}
}

func TestCodexSession_StaleCopiesReadOnlyWhatCanMatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no pipes or file modes here")
	}
	pack := capability("a", "s")
	pack.skills["s"]["empty.md"] = ""
	req, home, _ := onDisk(t, []model.Pack{capA}, pack)
	req.Above = []harness.Active{recorded("global", home, "s/SKILL.md")}
	put(t, inSkills(home, "s", "SKILL.md"), "longer than the pack's")
	put(t, inSkills(home, "s", ".rig-crew-copy"), `{"skill":"s","files":["SKILL.md"]}`+"\n")
	// A pipe has the size of the empty file, and opening it would hang.
	empty := inSkills(home, "s", "empty.md")
	if err := exec.Command("mkfifo", empty).Run(); err != nil {
		t.Skipf("no pipes here: %v", err)
	}
	// Another size is enough, so the file is not opened.
	if err := os.Chmod(inSkills(home, "s", "SKILL.md"), 0); err != nil {
		t.Fatal(err)
	}
	got, err := codex.New().StaleCopies(req)
	if err != nil || len(got) != 2 {
		t.Fatalf("stale %v, err %v", got, err)
	}
}

// A path that cannot be written to Codex would leave its skill on.
func TestCodexSession_PathThatCannotBeWritten(t *testing.T) {
	req := session(t, []model.Pack{capA}, capability("a", "s"))
	bad := filepath.FromSlash("/work/\xff")
	req.Folders = []harness.Folder{{Path: bad}}
	req.Above = []harness.Active{recorded("project", bad, "other/SKILL.md")}
	p := activation(t, req)
	_, err := codex.New().SessionArgs(p, req)
	wantWords(t, err, "cannot switch off", "UTF-8")
}

func TestCodexUnrecorded_SkillsFolderMark(t *testing.T) {
	req, home, repo := onDisk(t, []model.Pack{capA}, capability("a", "s"))
	used := marked(t, inSkills(repo, "s"), "s")
	put(t, inSkills(repo, "mine", "SKILL.md"), "mine")
	req.Above = []harness.Active{recorded("project", repo, "s/SKILL.md")}
	// In this skills folder, and in one that a link leads to.
	put(t, inSkills(repo, ".rig-crew-copy"), `{"skill":"skills","files":["s/SKILL.md","mine/SKILL.md"]}`)
	put(t, inSkills(home, "theirs", "SKILL.md"), "mine")
	put(t, inSkills(home, ".rig-crew-copy"), `{"skill":"skills","files":["theirs/SKILL.md"]}`)
	link(t, inSkills(home), inSkills(repo, "other"))
	if got := off(t, sessionArgs(t, req)); len(got) != 0 {
		t.Fatalf("off %q, with %s used", got, used)
	}
	wantCopies(t, repo, filepath.Dir(used))

	// A skills folder that leads to a folder of another name is one still.
	linked := realTemp(t)
	kept := filepath.Join(realTemp(t), "kept")
	put(t, filepath.Join(kept, ".rig-crew-copy"), `{"skill":"kept","files":["SKILL.md"]}`)
	put(t, filepath.Join(kept, "SKILL.md"), "mine")
	link(t, kept, inSkills(linked))
	wantCopies(t, linked)
}

// A mark claims nothing in a folder that is a copy of its own, or one in use.
func TestCodexUnrecorded_CopyInsideACopy(t *testing.T) {
	req, _, repo := onDisk(t, []model.Pack{capA}, capability("a", "s"))
	group := inSkills(repo, "group")
	put(t, filepath.Join(group, ".rig-crew-copy"),
		`{"skill":"group","files":["SKILL.md","own/added/SKILL.md","s/SKILL.md","s/added/SKILL.md"]}`)
	for _, f := range []string{"SKILL.md", "own/added/SKILL.md", "s/added/SKILL.md"} {
		put(t, filepath.Join(group, filepath.FromSlash(f)), "x")
	}
	put(t, filepath.Join(group, "own", ".rig-crew-copy"), `{"skill":"own","files":[]}`)
	marked(t, filepath.Join(group, "s"), "s")
	// The session's copy of s is a link to the one inside group.
	link(t, filepath.Join(group, "s"), inSkills(repo, "s"))
	req.Above = []harness.Active{recorded("project", repo, "s/SKILL.md")}
	if got := off(t, sessionArgs(t, req)); !slices.Equal(got, []string{filepath.Join(group, "SKILL.md")}) {
		t.Fatalf("off %q", got)
	}
	// A mark inside a recorded copy does not keep the copy's file on.
	put(t, inSkills(repo, "r", "sub", "SKILL.md"), "x")
	put(t, inSkills(repo, "r", "sub", ".rig-crew-copy"), `{"skill":"sub","files":[]}`)
	req.Above = append(req.Above, recorded("project", repo, "r/sub/SKILL.md"))
	want := []string{filepath.Join(group, "SKILL.md"), inSkills(repo, "r", "sub", "SKILL.md")}
	if got := off(t, sessionArgs(t, req)); !slices.Equal(got, want) {
		t.Fatalf("off %q, want %q", got, want)
	}
	req.Above = req.Above[:1]

	// A mark planted deeper in the copy in use takes nothing that the copy's own
	// record or mark lists (f-0fqy). A whole copy moved into it still goes off.
	for _, tc := range []struct {
		name   string
		lists  []string // what the record lists in s
		mark   string   // the files of the mark of s
		linked bool     // s is a link to a folder elsewhere
	}{
		{"planted, the mark lists it", []string{"s/SKILL.md"}, `"SKILL.md","examples/SKILL.md"`, false},
		{"planted, the record lists it", []string{"s/SKILL.md", "s/examples/SKILL.md"}, `"SKILL.md"`, false},
		{"planted, a linked copy's record lists it", []string{"s/SKILL.md", "s/examples/SKILL.md"}, `"SKILL.md"`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, _, repo := onDisk(t, []model.Pack{capA}, capability("a", "s"))
			used := inSkills(repo, "s")
			if tc.linked {
				used = filepath.Join(realTemp(t), "s")
				if err := os.MkdirAll(used, 0o755); err != nil {
					t.Fatal(err)
				}
				link(t, used, inSkills(repo, "s"))
			}
			put(t, filepath.Join(used, "SKILL.md"), "s")
			put(t, filepath.Join(used, ".rig-crew-copy"), `{"skill":"s","files":[`+tc.mark+`]}`)
			put(t, filepath.Join(used, "examples", "SKILL.md"), "e")
			put(t, filepath.Join(used, "examples", ".rig-crew-copy"), `{"skill":"examples","files":["SKILL.md"]}`)
			req.Above = []harness.Active{recorded("project", repo, tc.lists...)}
			if got := off(t, sessionArgs(t, req)); len(got) != 0 {
				t.Fatalf("off %q", got)
			}
			// The moved copy's other files go off, as its own mark lists them.
			moved := filepath.Join(used, "examples", "moved")
			put(t, filepath.Join(moved, ".rig-crew-copy"), `{"skill":"moved","files":["SKILL.md","more/SKILL.md"]}`)
			put(t, filepath.Join(moved, "SKILL.md"), "m")
			put(t, filepath.Join(moved, "more", "SKILL.md"), "m")
			shown := inSkills(repo, "s", "examples", "moved")
			want := []string{filepath.Join(shown, "SKILL.md"), filepath.Join(shown, "more", "SKILL.md")}
			if got := off(t, sessionArgs(t, req)); !slices.Equal(got, want) {
				t.Fatalf("off %q, want %q", got, want)
			}
		})
	}

	// The copy in use stays on under a mark, though its own names another folder.
	t.Run("in use under another name", func(t *testing.T) {
		req, _, repo := onDisk(t, []model.Pack{capA}, capability("a", "s"))
		group := inSkills(repo, "group")
		put(t, filepath.Join(group, ".rig-crew-copy"), `{"skill":"group","files":["t/SKILL.md"]}`)
		marked(t, filepath.Join(group, "t"), "s")
		link(t, filepath.Join(group, "t"), inSkills(repo, "s"))
		req.Above = []harness.Active{recorded("project", repo, "s/SKILL.md")}
		if got := off(t, sessionArgs(t, req)); len(got) != 0 {
			t.Fatalf("off %q", got)
		}
	})

	// Nor does a record that lists a file in the copy in use.
	req.Above = append(req.Above, recorded("project", repo, "group/s/added/SKILL.md"))
	if got := off(t, sessionArgs(t, req)); !slices.Equal(got, []string{filepath.Join(group, "SKILL.md")}) {
		t.Fatalf("recorded: off %q", got)
	}
}

// ignoresCase reports that dir is on a disk that takes a name in any case.
func ignoresCase(t *testing.T, dir string) bool {
	t.Helper()
	put(t, filepath.Join(dir, "probe"), "")
	_, err := os.Stat(filepath.Join(dir, "PROBE"))
	return err == nil
}

func TestCodexUnrecorded_LinkInOtherCase(t *testing.T) {
	base, other := realTemp(t), realTemp(t)
	if !ignoresCase(t, base) {
		t.Skip("this disk tells letter case apart")
	}
	marked(t, inSkills(base, "tech-shape"), "tech-shape")
	link(t, inSkills(base, "Tech-Shape"), inSkills(other, "tech-shape"))
	if got, messages := unrecorded(other); !slices.Equal(got, []string{inSkills(other, "tech-shape")}) {
		t.Fatalf("another folder's: %q %v", got, messages)
	}
	// Beside the copy itself it is one copy, under its own name.
	link(t, inSkills(base, "TECH-SHAPE"), inSkills(base, "a-link"))
	wantCopies(t, base, inSkills(base, "tech-shape"))
	// A link to the skills folder in another case is still that folder.
	put(t, inSkills(base, ".rig-crew-copy"), `{"skill":"skills","files":[]}`)
	link(t, filepath.Join(base, ".agents", "SKILLS"), inSkills(base, "again"))
	wantCopies(t, base, inSkills(base, "tech-shape"))
}

func TestCodexUnrecorded_RecordedFolderNowALink(t *testing.T) {
	req, home, repo := onDisk(t, []model.Pack{capA}, capability("a", "s"))
	mine := filepath.Join(realTemp(t), "other")
	put(t, filepath.Join(mine, "SKILL.md"), "mine")
	link(t, mine, inSkills(repo, "other"))
	req.Above = []harness.Active{recorded("project", repo, "other/SKILL.md")}
	none := func(when string) {
		t.Helper()
		if got := off(t, sessionArgs(t, req)); len(got) != 0 {
			t.Fatalf("%s: off %q", when, got)
		}
	}
	none("no mark")
	put(t, filepath.Join(mine, ".rig-crew-copy"), `{"skill":"renamed","files":["SKILL.md"]}`)
	none("a mark that names another folder")
	marked(t, mine, "other")
	if got := off(t, sessionArgs(t, req)); !slices.Equal(got, []string{inSkills(repo, "other", "SKILL.md")}) {
		t.Fatalf("marked: off %q", got)
	}

	// The skills folder itself now leads to the user's.
	if err := os.Remove(inSkills(repo, "other")); err != nil {
		t.Fatal(err)
	}
	theirs := realTemp(t)
	put(t, filepath.Join(theirs, "other", "SKILL.md"), "mine")
	link(t, theirs, inSkills(home))
	req.Above = []harness.Active{recorded("global", home, "other/SKILL.md")}
	none("a linked skills folder")

	// Where the session's own copy should be, an unmarked link is out of date.
	link(t, mine, inSkills(repo, "s"))
	req.Above = []harness.Active{recorded("project", repo, "s/SKILL.md")}
	if err := os.Remove(filepath.Join(mine, ".rig-crew-copy")); err != nil {
		t.Fatal(err)
	}
	if got, err := codex.New().StaleCopies(req); err != nil || len(got) == 0 {
		t.Fatalf("stale %v, err %v", got, err)
	}
}

// The home folder may be given by another path than the one its record has.
func TestCodexSession_HomeByAnotherPath(t *testing.T) {
	req, home, _ := onDisk(t, []model.Pack{capA}, capability("a", "s"))
	marked(t, inSkills(home, "s"), "s")
	req.Above = []harness.Active{recorded("global", home, "s/SKILL.md")}
	other := filepath.Join(realTemp(t), "home")
	link(t, home, other)
	req.Scope.Home = other
	if got := off(t, sessionArgs(t, req)); len(got) != 0 {
		t.Fatalf("off %q", got)
	}
}
