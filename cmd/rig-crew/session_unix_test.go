//go:build unix

package main

import (
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// childSignals is the fake harness's part of the signal tests.
func childSignals(verb, dir string) {
	switch verb {
	case "kill":
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		time.Sleep(10 * time.Second)
	case "catch": // records the signal it gets, or none once released
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP)
		_ = os.WriteFile(filepath.Join(dir, "ready"), nil, 0o644)
		for range 2000 {
			select {
			case s := <-ch:
				_ = os.WriteFile(filepath.Join(dir, "got"), []byte(s.String()), 0o644)
				os.Exit(5)
			case <-time.After(5 * time.Millisecond):
			}
			if _, err := os.Stat(filepath.Join(dir, "release")); err == nil {
				os.Exit(0)
			}
		}
	}
}

func TestRun_ChildKilledBySignal(t *testing.T) {
	e := newEnv(t)
	e.pack(t, "one", spec{})
	fakeHarness(t, "kill")
	code, _, errs := e.runIn(e.proj, "", "run", "--profile", "one", "--", os.Args[0])
	if code != 128+int(syscall.SIGKILL) {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	e.cleared(t)
}

// signalled runs the catching child, sends sig to this process, which is
// rig-crew run, and returns where the child reports and the exit code.
func signalled(t *testing.T, e *env, sig syscall.Signal, then func(dir string)) (string, int) {
	t.Helper()
	dir := fakeHarness(t, "catch")
	done := make(chan int, 1)
	go func() {
		code, _, _ := e.runIn(e.proj, "", "run", "--profile", "one", "--", os.Args[0])
		done <- code
	}()
	waitFor(t, "the child", func() bool { return exists(filepath.Join(dir, "ready")) })
	if err := syscall.Kill(os.Getpid(), sig); err != nil {
		t.Fatal(err)
	}
	then(dir)
	select {
	case code := <-done:
		return dir, code
	case <-time.After(20 * time.Second):
		t.Fatal("run did not end")
		return "", 0
	}
}

func TestRun_InterruptWaitsForTheChild(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGQUIT} {
		e := newEnv(t)
		e.pack(t, "one", spec{})
		dir, code := signalled(t, e, sig, func(dir string) {
			time.Sleep(200 * time.Millisecond)
			if len(e.sessions(t)) != 1 {
				t.Fatalf("%v: cleared while the child ran", sig)
			}
			writeFile(t, filepath.Join(dir, "release"), "")
		})
		if code != 0 || exists(filepath.Join(dir, "got")) {
			t.Fatalf("%v: code=%d, passed on=%v", sig, code, exists(filepath.Join(dir, "got")))
		}
		e.cleared(t)
	}
}

func TestRun_TerminationIsPassedToTheChild(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		e := newEnv(t)
		e.pack(t, "one", spec{})
		dir, code := signalled(t, e, sig, func(string) {})
		if code != 5 || readFile(t, filepath.Join(dir, "got")) != sig.String() {
			t.Fatalf("%v: code=%d", sig, code)
		}
		e.cleared(t)
	}
}

func TestUse_CommandQuotesTheProject(t *testing.T) {
	for in, want := range map[string]string{"/a/b-1_2.c": "/a/b-1_2.c", "/a b": "'/a b'", "/it's;x": `'/it'\''s;x'`} {
		if got := quoteArg(in); got != want {
			t.Errorf("%q: %q want %q", in, got, want)
		}
	}
}
