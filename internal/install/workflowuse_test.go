package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/plan"
)

const (
	wfOld = `{"v":1}`
	wfNew = `{"v":2}`
)

func (e env) wfFile() string { return filepath.Join(e.home, ".rig", "workflows", "solo.json") }

// user is a plan of one kind that uses workflow "solo" with data: "global",
// "session", "project" (an activation of the project folder name) or "role"
// (an old install --role there).
func (e env) user(kind, name, data string) plan.Plan {
	dir := filepath.Join(e.home, name)
	var p plan.Plan
	switch kind {
	case "role":
		return wfPlan(env{e.t, e.home, filepath.Join(dir, ".claude")}, name, data)
	case "global":
		p = e.v2("activation:global", nil)
	case "session":
		p = e.v2("session:"+name, nil)
		p.Root = filepath.Join(p.StateDir, "claude")
	case "project":
		p = plan.Plan{Harness: "claude", Owner: "activation:project", Root: filepath.Join(dir, ".claude"),
			StateDir: filepath.Join(dir, ".rig-crew"), Scope: plan.Scope{Base: dir, Home: e.home}}
	}
	p.Activation = &plan.Activation{Harness: "claude", Level: kind}
	p.Workflow = &plan.WorkflowFile{Name: "solo", Path: e.wfFile(), Data: []byte(data)}
	return p
}

// userOf is what a refusal should say about e.user(kind, name, …).
func (e env) userOf(kind, name string) WorkflowUser {
	p := e.user(kind, name, "")
	u := WorkflowUser{Owner: p.Owner, Harness: "claude", Level: kind, Root: p.Root}
	switch kind {
	case "role":
		return WorkflowUser{Owner: name, Root: p.Root}
	case "project":
		u.Project = p.Scope.Base
	}
	return u
}

func inUse(t *testing.T, err error) *WorkflowInUseError {
	t.Helper()
	var u *WorkflowInUseError
	if !errors.As(err, &u) {
		t.Fatalf("want *WorkflowInUseError, got %v", err)
	}
	return u
}

func byOwner(us []WorkflowUser) []WorkflowUser {
	out := slices.Clone(us)
	slices.SortFunc(out, func(a, b WorkflowUser) int { return strings.Compare(a.Owner+a.Root, b.Owner+b.Root) })
	return out
}

func TestApply_WorkflowInUseTable(t *testing.T) {
	type who struct{ kind, name string }
	others := map[string][]who{
		"nobody":              nil,
		"global":              {{"global", ""}},
		"session":             {{"session", "s1"}},
		"project":             {{"project", "p1"}},
		"role":                {{"role", "dev"}},
		"role and activation": {{"role", "dev"}, {"session", "s1"}},
	}
	for _, mine := range []string{"project", "session", "role"} {
		for row, us := range others {
			t.Run(mine+" against "+row, func(t *testing.T) {
				e := newEnv(t)
				e.apply(e.user(mine, "mine", wfOld))
				var want []WorkflowUser
				for _, o := range us {
					e.apply(e.user(o.kind, o.name, wfOld))
					want = append(want, e.userOf(o.kind, o.name))
				}
				// Same content is never refused.
				e.apply(e.user(mine, "mine", wfOld))

				refused := len(us) > 0 && !(mine == "role" && row == "role")
				for _, dry := range []bool{true, false} {
					_, err := Apply(context.Background(), e.user(mine, "mine", wfNew), Options{DryRun: dry})
					if !refused {
						if err != nil {
							t.Fatalf("dry=%v: %v", dry, err)
						}
						continue
					}
					if got := inUse(t, err); got.Path != e.wfFile() || !reflect.DeepEqual(byOwner(got.Users), byOwner(want)) {
						t.Fatalf("dry=%v: %+v, want %+v", dry, got, want)
					}
				}
				wantData := wfNew
				if refused {
					wantData = wfOld
				}
				if got := e.read(e.wfFile()); got != wantData {
					t.Fatalf("workflow %s, want %s", got, wantData)
				}
			})
		}
	}
}

func TestApply_WorkflowInUseWritesNothing(t *testing.T) {
	e := newEnv(t)
	e.apply(e.user("global", "", wfOld))
	e.apply(e.user("role", "dev", wfOld))
	// The plan also brings files of its own, which must not be written either.
	p := e.user("project", "p1", wfNew)
	p.Files = []plan.File{{Path: filepath.Join(p.Root, "a.md"), Data: []byte("A")}}
	before := e.treeAll()
	for _, dry := range []bool{true, false} {
		_, err := Apply(context.Background(), p, Options{DryRun: dry})
		msg := inUse(t, err).Error()
		for _, w := range []string{`"solo"`, "activation:global", `"dev"`} {
			if !strings.Contains(msg, w) || strings.Contains(msg, "\n") {
				t.Fatalf("message %q lacks %s or is not one line", msg, w)
			}
		}
		if !reflect.DeepEqual(before, e.treeAll()) {
			t.Fatal("a refusal wrote")
		}
	}
}

func TestApply_WorkflowOnlyUserUpdates(t *testing.T) {
	for _, kind := range []string{"global", "project", "session", "role"} {
		e := newEnv(t)
		e.apply(e.user(kind, "mine", wfOld))
		r := e.apply(e.user(kind, "mine", wfNew))
		if kinds(r)[e.wfFile()] != KindUpdate || e.read(e.wfFile()) != wfNew {
			t.Fatalf("%s: %+v", kind, r)
		}
	}
}

func TestApply_WorkflowDeadReferenceIgnored(t *testing.T) {
	e := newEnv(t)
	e.apply(e.user("project", "p1", wfOld))
	e.apply(e.user("role", "dev", wfOld))
	e.apply(e.user("global", "", wfOld))
	for _, name := range []string{"p1", "dev"} {
		if err := os.RemoveAll(filepath.Join(e.home, name)); err != nil {
			t.Fatal(err)
		}
	}
	e.apply(e.user("global", "", wfNew))
	if got := e.read(e.wfFile()); got != wfNew {
		t.Fatalf("workflow %s", got)
	}
}

func TestApply_WorkflowUnreadableRecordCounts(t *testing.T) {
	e := newEnv(t)
	e.apply(e.user("project", "p1", wfOld))
	e.apply(e.user("global", "", wfOld))
	e.write(filepath.Join(e.home, "p1", ".rig-crew", "manifest.json"), "{not json")
	_, err := Apply(context.Background(), e.user("global", "", wfNew), Options{})
	want := e.userOf("project", "p1")
	want.Harness = "" // the record that names it cannot be read
	if got := inUse(t, err).Users; !reflect.DeepEqual(got, []WorkflowUser{want}) {
		t.Fatalf("%+v", got)
	}
}
