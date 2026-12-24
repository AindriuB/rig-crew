//go:build unix

package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"testing"
)

// childSignals is the fake harness's part of the signal tests.
func childSignals(verb, _ string) {
	switch verb {
	case "kill":
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {} // until the signal lands
	case "catch": // says each signal it gets, until the test closes stdin
		ch := make(chan os.Signal, 4)
		signal.Notify(ch, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP)
		released := make(chan struct{})
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			close(released)
		}()
		fmt.Println("ready")
		code := 0
		for {
			select {
			case s := <-ch:
				fmt.Println(s)
				code = 5
			case <-released:
				os.Exit(code)
			}
		}
	case "ignored":
		fmt.Println(signal.Ignored(syscall.SIGHUP), signal.Ignored(syscall.SIGINT))
		os.Exit(0)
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

// catching starts rig-crew run, which is this process, with the catching child.
func catching(t *testing.T, e *env) *piped {
	t.Helper()
	fakeHarness(t, "catch")
	p := e.runPiped(t, "run", "--profile", "one", "--", os.Args[0])
	p.expect(t, "ready")
	return p
}

func signalSelf(t *testing.T, sig syscall.Signal) {
	t.Helper()
	if err := syscall.Kill(os.Getpid(), sig); err != nil {
		t.Fatal(err)
	}
}

func TestRun_InterruptWaitsForTheChild(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGQUIT} {
		e := newEnv(t)
		e.pack(t, "one", spec{})
		p := catching(t, e)
		signalSelf(t, sig)
		// SIGTERM is passed on and handled after sig, so it shows run is past sig.
		signalSelf(t, syscall.SIGTERM)
		p.expect(t, syscall.SIGTERM.String())
		if len(e.sessions(t)) != 1 {
			t.Fatalf("%v: cleared while the child ran", sig)
		}
		p.release()
		if code := <-p.done; code != 5 {
			t.Fatalf("%v: code=%d", sig, code)
		}
		e.cleared(t)
	}
}

func TestRun_TerminationIsPassedToTheChild(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		if signal.Ignored(sig) {
			continue // under nohup run leaves it ignored
		}
		e := newEnv(t)
		e.pack(t, "one", spec{})
		p := catching(t, e)
		signalSelf(t, sig)
		p.expect(t, sig.String())
		p.release()
		if code := <-p.done; code != 5 {
			t.Fatalf("%v: code=%d", sig, code)
		}
		e.cleared(t)
	}
}

func TestRun_IgnoredSignalsStayIgnoredInTheChild(t *testing.T) {
	if signal.Ignored(syscall.SIGHUP) || signal.Ignored(syscall.SIGINT) {
		t.Skip("the tests already run with these ignored")
	}
	e := newEnv(t)
	e.pack(t, "one", spec{})
	signal.Ignore(syscall.SIGHUP, syscall.SIGINT) // as nohup does
	t.Cleanup(func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGHUP, syscall.SIGINT)
		signal.Stop(ch) // Stop restores what Reset leaves ignored
	})
	fakeHarness(t, "ignored")
	code, out, errs := e.runIn(e.proj, "", "run", "--profile", "one", "--", os.Args[0])
	if code != 0 || out != "true true\n" {
		t.Fatalf("code=%d out=%q err=%q", code, out, errs)
	}
}

func TestUse_CommandQuotesTheProject(t *testing.T) {
	for in, want := range map[string]string{"/a/b-1_2.c": "/a/b-1_2.c", "/a b": "'/a b'", "/it's;x": `'/it'\''s;x'`} {
		if got := quoteArg(in); got != want {
			t.Errorf("%q: %q want %q", in, got, want)
		}
	}
}
