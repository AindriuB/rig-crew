package install

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/plan"
)

// owned is a v2 plan whose named folders only its owner may have made.
func (e env) owned(files map[string]string, dirs ...string) plan.Plan {
	p := e.v2("pack-a", files)
	for _, d := range dirs {
		p.OwnDirs = append(p.OwnDirs, e.p(d))
	}
	return p
}

func (e env) mkdir(rel string) {
	e.t.Helper()
	if err := os.MkdirAll(e.p(rel), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

func (e env) link(target, rel string) {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Dir(e.p(rel)), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.Symlink(target, e.p(rel)); err != nil {
		e.t.Skipf("cannot create symlink: %v", err)
	}
}

// ownRefused applies p, dry and for real, and asserts both name exactly the
// folders in want as not made by rig-crew and leave the disk alone.
func (e env) ownRefused(p plan.Plan, want ...string) {
	e.t.Helper()
	before := e.treeAll()
	for _, dry := range []bool{true, false} {
		_, err := Apply(context.Background(), p, Options{DryRun: dry})
		var ce *ConflictError
		if !errors.As(err, &ce) {
			e.t.Fatalf("dry=%v: want ConflictError, got %v", dry, err)
		}
		var got []string
		for _, c := range ce.Conflicts {
			got = append(got, c.Path)
			if !strings.Contains(c.Reason, "rig-crew did not make it") {
				e.t.Fatalf("dry=%v: reason %q", dry, c.Reason)
			}
		}
		var paths []string
		for _, w := range want {
			paths = append(paths, e.p(w))
		}
		if !reflect.DeepEqual(got, paths) {
			e.t.Fatalf("dry=%v: conflicts %v, want %v", dry, got, paths)
		}
		if !reflect.DeepEqual(before, e.treeAll()) {
			e.t.Fatalf("dry=%v: the disk changed", dry)
		}
	}
}

func TestApply_OwnDirsTable(t *testing.T) {
	files := map[string]string{"skills/a/SKILL.md": "A"}

	t.Run("absent is written", func(t *testing.T) {
		e := newEnv(t)
		e.applyTwice(e.owned(files, "skills/a"))
		if e.read(e.p("skills/a/SKILL.md")) != "A" {
			t.Fatal("not written")
		}
	})
	t.Run("present and empty is refused, all named", func(t *testing.T) {
		e := newEnv(t)
		e.mkdir("skills/a")
		e.mkdir("skills/b")
		e.ownRefused(e.owned(files, "skills/a", "skills/b"), "skills/a", "skills/b")
	})
	t.Run("a file is refused beside a folder", func(t *testing.T) {
		e := newEnv(t)
		e.write(e.p("skills/a"), "mine")
		e.mkdir("skills/b")
		e.ownRefused(e.owned(files, "skills/a", "skills/b"), "skills/a", "skills/b")
	})
	t.Run("a folder inside a file is not looked at", func(t *testing.T) {
		e := newEnv(t)
		e.write(e.p("skills"), "mine")
		e.ownRefused(e.owned(files, "skills/a", "skills"), "skills")
	})
	t.Run("a link is refused", func(t *testing.T) {
		e := newEnv(t)
		e.link(t.TempDir(), "skills/a")
		e.ownRefused(e.owned(files, "skills/a"), "skills/a")
	})
	t.Run("a link with a record is refused", func(t *testing.T) {
		e := newEnv(t)
		e.applyTwice(e.owned(files, "skills/a"))
		if err := os.RemoveAll(e.p("skills/a")); err != nil {
			t.Fatal(err)
		}
		e.link(t.TempDir(), "skills/a")
		e.ownRefused(e.owned(files, "skills/a"), "skills/a")
	})
	t.Run("a link above the folder is still a link error", func(t *testing.T) {
		e := newEnv(t)
		e.link(t.TempDir(), "skills")
		_, err := Apply(context.Background(), e.owned(nil, "skills/a"), Options{})
		var se *SymlinkError
		if !errors.As(err, &se) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("an unreadable folder stops the apply", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows reports a path under a file as not there")
		}
		e := newEnv(t)
		e.write(e.p("f"), "x")
		_, err := Apply(context.Background(), e.owned(map[string]string{"a.md": "A"}, "f/a"), Options{})
		if err == nil || errors.Is(err, fs.ErrNotExist) || exists(e.p("a.md")) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("recorded folder updates", func(t *testing.T) {
		e := newEnv(t)
		e.applyTwice(e.owned(files, "skills/a"))
		r := e.applyTwice(e.owned(map[string]string{"skills/a/SKILL.md": "A2"}, "skills/a"))
		if kinds(r)[e.p("skills/a/SKILL.md")] != KindUpdate {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("recorded folder with an edited file conflicts on the file", func(t *testing.T) {
		e := newEnv(t)
		e.applyTwice(e.owned(files, "skills/a"))
		e.write(e.p("skills/a/SKILL.md"), "edited")
		_, err := Apply(context.Background(), e.owned(files, "skills/a"), Options{})
		if got := conflictPaths(t, err); !reflect.DeepEqual(got, []string{e.p("skills/a/SKILL.md")}) {
			t.Fatalf("%v", got)
		}
	})
}

func TestApply_OwnDirIdenticalFolderRefused(t *testing.T) {
	e := newEnv(t)
	e.write(e.p("skills/a/SKILL.md"), "A")
	e.ownRefused(e.owned(map[string]string{"skills/a/SKILL.md": "A"}, "skills/a"), "skills/a")
}

func TestApply_OwnDirAppearsBeforeTheLock(t *testing.T) {
	// stops runs p with change made under the lock, and asserts the folder is
	// named and the run left nothing of its own.
	stops := func(e env, p plan.Plan, change func()) {
		e.t.Helper()
		var want map[string]string
		_, err := Apply(context.Background(), p, Options{beforeRecheck: func() {
			change()
			want = e.treeAll()
			delete(want, lockPath(e.home)) // held only while the run is going
		}})
		var ce *ConflictError
		if !errors.As(err, &ce) {
			e.t.Fatalf("want ConflictError, got %v", err)
		}
		if got := conflictPaths(e.t, err); !reflect.DeepEqual(got, []string{e.p("skills/a")}) {
			e.t.Fatalf("conflicts %v", got)
		}
		if got := e.treeAll(); !reflect.DeepEqual(want, got) {
			e.t.Fatalf("left behind:\n%v\n%v", want, got)
		}
	}
	files := map[string]string{"skills/a/SKILL.md": "A"}

	t.Run("an empty folder appears", func(t *testing.T) {
		e := newEnv(t)
		// The state dir is there already, so only the run's own writes could differ.
		e.applyTwice(e.v2("pack-b", map[string]string{"b.md": "B"}))
		stops(e, e.owned(files, "skills/a"), func() { e.mkdir("skills/a") })
	})
	t.Run("our folder becomes a link", func(t *testing.T) {
		e := newEnv(t)
		e.applyTwice(e.owned(files, "skills/a"))
		if err := os.Remove(e.p("skills/a/SKILL.md")); err != nil {
			t.Fatal(err)
		}
		other := t.TempDir()
		stops(e, e.owned(files, "skills/a"), func() {
			if err := os.Remove(e.p("skills/a")); err != nil {
				t.Fatal(err)
			}
			e.link(other, "skills/a")
		})
		if exists(filepath.Join(other, "SKILL.md")) {
			t.Fatal("wrote through the link")
		}
	})
}

func TestApply_OwnDirOutsideRootRefused(t *testing.T) {
	for name, c := range map[string]struct {
		dir  func(e env) string
		want error
	}{
		"relative":  {func(env) string { return "skills/a" }, ErrOutsideRoot},
		"unclean":   {func(e env) string { return e.root + string(filepath.Separator) + "x/../skills" }, ErrUncleanPath},
		"the root":  {func(e env) string { return e.root }, ErrOutsideRoot},
		"outside":   {func(e env) string { return filepath.Join(e.home, "other") }, ErrOutsideRoot},
		"state dir": {func(e env) string { return e.p(".rig-crew") }, ErrOutsideRoot},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			// Reading this manifest would fail first with a ConflictError.
			e.write(e.gman(), "not json")
			p := e.owned(map[string]string{"a.md": "A"})
			p.OwnDirs = []string{c.dir(e)}
			if _, err := Apply(context.Background(), p, Options{}); !errors.Is(err, c.want) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestRemove_OwnDirKeepsTheUsersFile(t *testing.T) {
	e := newEnv(t)
	p := e.owned(map[string]string{"skills/a/SKILL.md": "A", "skills/b/x/y.md": "Y"}, "skills/a", "skills/b")
	e.applyTwice(p)
	e.write(e.p("skills/a/mine.md"), "mine")
	if _, err := Remove(context.Background(), e.home, p.StateDir, "pack-a", Options{}); err != nil {
		t.Fatal(err)
	}
	if exists(e.p("skills/a/SKILL.md")) || exists(e.p("skills/b")) {
		t.Fatal("recorded files or emptied folders left")
	}
	if e.read(e.p("skills/a/mine.md")) != "mine" {
		t.Fatal("lost the user's file")
	}
}

func TestApply_OwnDirAddedByAnUpdate(t *testing.T) {
	e := newEnv(t)
	// "skills/ab" shares a prefix with the new folder "skills/a".
	old := e.owned(map[string]string{"skills/ab/SKILL.md": "AB"}, "skills/ab")
	e.applyTwice(old)
	e.write(e.p("skills/a/SKILL.md"), "A")
	up := e.owned(map[string]string{"skills/ab/SKILL.md": "AB2", "skills/a/SKILL.md": "A"}, "skills/ab", "skills/a")
	e.ownRefused(up, "skills/a")
	if e.read(e.p("skills/ab/SKILL.md")) != "AB" {
		t.Fatal("the owner's file changed")
	}
}
