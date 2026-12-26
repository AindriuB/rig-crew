package install

import (
	"context"
	"errors"
	"os"
	"runtime"
	"testing"

	"github.com/AindriuB/rig-crew/internal/plan"
)

// execPlan is a v1 plan of one file that asks, or not, for the execute bit.
func (e env) execPlan(role, data string, executable bool) plan.Plan {
	p := e.plan(role, map[string]string{"s/run.sh": data})
	p.Files[0].Executable = executable
	return p
}

func (e env) chmod(rel string, mode os.FileMode) {
	e.t.Helper()
	if err := os.Chmod(e.p(rel), mode); err != nil {
		e.t.Fatal(err)
	}
}

// mode checks the permissions, where the system has them.
func (e env) mode(rel string, want os.FileMode) {
	e.t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	fi, err := os.Stat(e.p(rel))
	if err != nil {
		e.t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != want {
		e.t.Errorf("%s: mode %o, want %o", rel, got, want)
	}
}

// runKind applies p, checks the kind of its first action and that a second run
// has nothing to change.
func (e env) runKind(p plan.Plan, kind string) {
	e.t.Helper()
	e.runKindWith(Options{}, p, kind)
}

func (e env) runKindWith(opts Options, p plan.Plan, kind string) {
	e.t.Helper()
	apply := func() Result {
		r, err := Apply(context.Background(), p, opts)
		if err != nil {
			e.t.Fatal(err)
		}
		return r
	}
	if r := apply(); r.Actions[0].Kind != kind {
		e.t.Errorf("kind %q, want %q", r.Actions[0].Kind, kind)
	}
	if r := apply(); r.Changed || r.Actions[0].Kind != KindUnchanged {
		e.t.Errorf("second run: %+v", r)
	}
}

func TestApply_ExecutableBit(t *testing.T) {
	const f = "s/run.sh"
	// Windows has no bit, so a file that lacks only it has nothing to change.
	onUnix := func(unix, windows string) string {
		if runtime.GOOS == "windows" {
			return windows
		}
		return unix
	}
	t.Run("new file", func(t *testing.T) {
		e := newEnv(t)
		e.runKind(e.execPlan("a", "one", true), KindCreate)
		e.mode(f, 0o755)
		e = newEnv(t)
		e.runKind(e.execPlan("a", "one", false), KindCreate)
		e.mode(f, 0o644)
	})
	t.Run("same content without the bit", func(t *testing.T) {
		for _, m := range []struct{ before, after os.FileMode }{{0o644, 0o755}, {0o640, 0o750}, {0o600, 0o700}, {0o466, 0o577}} {
			e := newEnv(t)
			e.apply(e.execPlan("a", "one", false))
			e.chmod(f, m.before)
			if m.before&0o200 == 0 && runtime.GOOS == "windows" {
				continue // a read-only file cannot be replaced there
			}
			e.runKind(e.execPlan("a", "one", true), onUnix(KindUpdate, KindUnchanged))
			e.mode(f, m.after)
		}
	})
	t.Run("adopted", func(t *testing.T) {
		e := newEnv(t)
		e.write(e.p(f), "one")
		e.chmod(f, 0o644)
		e.runKind(e.execPlan("a", "one", true), KindAdopt)
		e.mode(f, 0o755)
	})
	t.Run("same content with the bit", func(t *testing.T) {
		for _, asks := range []bool{true, false} {
			e := newEnv(t)
			e.apply(e.execPlan("a", "one", true))
			e.chmod(f, 0o700)
			e.runKind(e.execPlan("a", "one", asks), KindUnchanged)
			e.mode(f, 0o700) // never taken away, and nothing else changes
		}
	})
	t.Run("older content", func(t *testing.T) {
		for _, m := range []struct {
			asks          bool
			before, after os.FileMode
		}{{true, 0o640, 0o750}, {true, 0o740, 0o740}, {false, 0o640, 0o640}, {false, 0o700, 0o700}} {
			e := newEnv(t)
			e.apply(e.execPlan("a", "one", false))
			e.chmod(f, m.before)
			e.runKind(e.execPlan("a", "two", m.asks), KindUpdate)
			e.mode(f, m.after)
		}
	})
	t.Run("edited", func(t *testing.T) {
		e := newEnv(t)
		e.apply(e.execPlan("a", "one", false))
		e.write(e.p(f), "mine")
		e.chmod(f, 0o644)
		_, err := Apply(context.Background(), e.execPlan("a", "one", true), Options{})
		var ce *ConflictError
		if !errors.As(err, &ce) {
			t.Fatalf("err %v", err)
		}
		e.mode(f, 0o644)
	})
	t.Run("a chmod does not stop uninstall", func(t *testing.T) {
		for _, m := range []struct {
			asks  bool
			after os.FileMode
		}{{true, 0o600}, {false, 0o755}} {
			e := newEnv(t)
			e.apply(e.execPlan("a", "one", m.asks))
			e.chmod(f, m.after)
			if _, err := Uninstall(context.Background(), e.root, "a", Options{}); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("a failed run restores the mode", func(t *testing.T) {
		for _, data := range []string{"one", "two"} {
			e := newEnv(t)
			e.apply(e.execPlan("a", "one", false))
			e.chmod(f, 0o640)
			p := e.execPlan("a", data, true)
			p.Files = append(p.Files, plan.File{Path: e.p("z"), Data: []byte("z")})
			boom := errors.New("boom")
			_, err := Apply(context.Background(), p, Options{beforeWrite: func(path string) error {
				if path == e.p("z") {
					return boom
				}
				return nil
			}})
			if !errors.Is(err, boom) {
				t.Fatalf("err %v", err)
			}
			e.mode(f, 0o640)
		}
	})
	t.Run("a system with no bit ignores the plan", func(t *testing.T) {
		none := Options{noExecBit: true}
		e := newEnv(t)
		e.runKindWith(none, e.execPlan("a", "one", true), KindCreate)
		e.mode(f, 0o644)
		e.runKindWith(none, e.execPlan("a", "two", true), KindUpdate)
		e.mode(f, 0o644)
	})
}
