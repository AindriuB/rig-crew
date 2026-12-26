package install

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// two copies, each with the names a skill copy has, and a file that is kept.
var removalFiles = map[string]string{
	"skills/a/.gitignore": "*\n", "skills/a/.rig-crew-copy": "{}", "skills/a/SKILL.md": "a", "skills/a/refs/x.md": "x",
	"skills/b/.rig-crew-copy": "{}", "skills/b/SKILL.md": "b",
	"keep.md": "kept",
}

// killedAt runs do and kills it before its n-th write or removal: a panic, as an
// error would be rolled back. It reports whether there was such a write.
func killedAt(n int, do func(Options) error) (killed bool, err error) {
	type kill struct{}
	defer func() {
		switch r := recover(); r.(type) {
		case nil:
		case kill:
			killed = true
		default:
			panic(r)
		}
	}()
	calls := 0
	return false, do(Options{beforeWrite: func(string) error {
		if calls++; calls == n {
			panic(kill{})
		}
		return nil
	}})
}

// marked checks that each copy which holds a file still holds its mark.
func marked(t *testing.T, e env, proj string) {
	t.Helper()
	for _, name := range []string{"a", "b"} {
		dir := filepath.Join(proj, ".claude", "skills", name)
		holds := false
		_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			holds = holds || err == nil && !d.IsDir()
			return nil
		})
		if holds && !exists(filepath.Join(dir, ".rig-crew-copy")) {
			t.Errorf("copy %s has files and no mark", name)
		}
	}
}

func removeLocks(t *testing.T, e env) {
	t.Helper()
	for p := range tree(t, e.home) {
		if filepath.Base(p) == "lock" {
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestRemoval_KilledPartWay(t *testing.T) {
	removed := []string{}
	for rel := range removalFiles {
		if rel != "keep.md" {
			removed = append(removed, rel)
		}
	}
	slices.Sort(removed)
	for _, tc := range []struct {
		name string
		do   func(e env, o Options) (Result, error)
	}{
		{"remove", func(e env, o Options) (Result, error) {
			return Remove(context.Background(), e.home, filepath.Join(e.proj(), ".rig-crew"), "pack-a", o)
		}},
		{"apply", func(e env, o Options) (Result, error) {
			return Apply(context.Background(), e.v2Project("pack-a", map[string]string{"keep.md": "kept"}, "project"), o)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setUp := func() env {
				e := newEnv(t)
				e.apply(e.v2Project("pack-a", removalFiles, "project"))
				return e
			}
			// relative, because each run has its own home.
			rel := func(e env) map[string]string {
				out := map[string]string{}
				for p, data := range tree(t, e.home) {
					r := strings.TrimPrefix(p, e.home)
					out[r] = strings.ReplaceAll(data, e.home, "")
				}
				// The kill leaves the home's state folder that held a lock.
				if out["/.rig-crew"] == "<dir>" {
					delete(out, "/.rig-crew")
				}
				return out
			}
			e := setUp()
			var printed []string
			dry, err := tc.do(e, Options{DryRun: true})
			if err != nil {
				t.Fatal(err)
			}
			res, err := tc.do(e, Options{})
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range res.Actions {
				if a.Kind == KindRemove && filepath.Base(a.Path) != "keep.md" {
					r, _ := filepath.Rel(filepath.Join(e.proj(), ".claude"), a.Path)
					printed = append(printed, path.Clean(filepath.ToSlash(r)))
				}
			}
			if !slices.Equal(printed, removed) || !reflect.DeepEqual(dry.Actions, res.Actions) {
				t.Fatalf("printed %q, want %q; dry %+v", printed, removed, dry.Actions)
			}
			want := rel(e)

			kills := 0
			for n := 1; ; n++ {
				e := setUp()
				killed, err := killedAt(n, func(o Options) error { _, err := tc.do(e, o); return err })
				if err != nil {
					t.Fatal(err)
				}
				if !killed {
					break
				}
				kills++
				marked(t, e, e.proj())
				removeLocks(t, e)
				if _, err := tc.do(e, Options{}); err != nil {
					t.Fatalf("killed at %d, run again: %v", n, err)
				}
				if got := rel(e); !reflect.DeepEqual(got, want) {
					t.Errorf("killed at %d, run again: got %v, want %v", n, got, want)
				}
			}
			if kills <= len(removed) {
				t.Fatalf("only %d writes were killed", kills)
			}
		})
	}
}
