package install

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AindriuB/rig-crew/internal/plan"
)

// v2 plans: global state in <home>/.rig-crew, project state in <proj>/.rig-crew.

func (e env) v2(owner string, files map[string]string) plan.Plan {
	p := e.plan("", files)
	p.Owner = owner
	p.StateDir = filepath.Join(e.home, ".rig-crew")
	return p
}

func (e env) proj() string { return filepath.Join(e.home, "proj") }

func (e env) v2Project(owner string, files map[string]string, level string) plan.Plan {
	proj := e.proj()
	p := plan.Plan{Harness: "claude", Owner: owner, Root: filepath.Join(proj, ".claude"),
		StateDir: filepath.Join(proj, ".rig-crew"),
		Scope:    plan.Scope{Base: proj, Home: e.home}}
	for rel, d := range files {
		p.Files = append(p.Files, plan.File{Path: filepath.Join(p.Root, rel), Data: []byte(d)})
	}
	if level != "" {
		p.Activation = &plan.Activation{Harness: "claude", Level: level, Packs: []string{owner}}
	}
	return p
}

func (e env) gman() string { return filepath.Join(e.home, ".rig-crew", "manifest.json") }

func readV2(t *testing.T, e env, path string) manifestV2 {
	t.Helper()
	var m manifestV2
	if err := json.Unmarshal([]byte(e.read(path)), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func (e env) raw(key string, raw string) plan.JSONMerge {
	return plan.JSONMerge{Path: e.p("settings.json"), Set: []plan.Entry{{Key: strings.Split(key, "."), Raw: []byte(raw)}}}
}

func (e env) settings() map[string]any {
	var v map[string]any
	if err := json.Unmarshal([]byte(e.read(e.p("settings.json"))), &v); err != nil {
		e.t.Fatal(err)
	}
	return v
}

func TestApplyV2_RecordsOwnerUnderStateDir(t *testing.T) {
	e := newEnv(t)
	p := e.v2("pack-a", map[string]string{"a.md": "A"})
	p.Activation = &plan.Activation{Harness: "claude", Level: "global", Packs: []string{"pack-a"}}
	e.applyTwice(p)
	m := readV2(t, e, e.gman())
	rec := m.Owners["pack-a"]
	if m.Version != 2 || rec == nil || rec.Files["a.md"] != hashHex([]byte("A")) || rec.Root != e.root {
		t.Fatalf("manifest %+v", m)
	}
	if rec.Activation == nil || rec.Activation.Level != "global" {
		t.Fatalf("activation %+v", rec.Activation)
	}
	if exists(filepath.Join(e.home, ".rig-crew", "lock")) || exists(manifestPath(e.root)) {
		t.Fatal("lock left behind, or a v1 manifest written")
	}
}

func TestApplyV2_DryRunWritesNothing(t *testing.T) {
	e := newEnv(t)
	before := e.treeAll()
	p := e.v2Project("pack-a", map[string]string{"a.md": "A"}, "project")
	r, err := Apply(context.Background(), p, Options{DryRun: true})
	if err != nil || !r.Changed {
		t.Fatalf("%v %+v", err, r)
	}
	if !reflect.DeepEqual(before, e.treeAll()) {
		t.Fatal("dry run wrote")
	}
}

func TestApplyV2_BadFieldsRefused(t *testing.T) {
	e := newEnv(t)
	bad := []plan.Plan{e.v2("", nil), e.v2("user", nil), e.v2Project("x", nil, "weekly")}
	rel := e.v2("x", nil)
	rel.StateDir = "rel"
	bad = append(bad, rel)
	for i, p := range bad {
		if _, err := Apply(context.Background(), p, Options{}); err == nil {
			t.Fatalf("plan %d accepted", i)
		}
	}
	if exists(filepath.Join(e.home, ".rig-crew")) {
		t.Fatal("state written")
	}
}

func TestApplyV2_OwnersSharingARootStayApart(t *testing.T) {
	e := newEnv(t)
	e.applyTwice(e.v2("pack-a", map[string]string{"a.md": "A"}))
	e.applyTwice(e.v2("pack-b", map[string]string{"b.md": "B"}))
	m := readV2(t, e, e.gman())
	if len(m.Owners) != 2 || m.Owners["pack-a"].Files["b.md"] != "" {
		t.Fatalf("%+v", m.Owners)
	}
}

func TestRawEntry_WritesObjectBoolAndString(t *testing.T) {
	e := newEnv(t)
	p := e.v2("pack-a", nil)
	p.Merges = []plan.JSONMerge{{Path: e.p("settings.json"), Set: []plan.Entry{
		{Key: []string{"enabledPlugins", "x@y"}, Raw: []byte(`true`)},
		{Key: []string{"extraKnownMarketplaces", "m"}, Raw: []byte(`{"source":{"source":"github","repo":"o/r"}}`)},
		{Key: []string{"model"}, Raw: []byte(`"opus"`)},
	}}}
	e.applyTwice(p)
	s := e.settings()
	if s["enabledPlugins"].(map[string]any)["x@y"] != true || s["model"] != "opus" {
		t.Fatalf("%v", s)
	}
	src := s["extraKnownMarketplaces"].(map[string]any)["m"].(map[string]any)["source"].(map[string]any)
	if src["repo"] != "o/r" {
		t.Fatalf("%v", s)
	}
}

func TestRawEntry_BadJSONRefused(t *testing.T) {
	e := newEnv(t)
	for _, raw := range []string{`{`, `12`, `{"a":1,"a":2}`, `true false`, `"\ud800"`, string([]byte{'"', 0xff, '"'})} {
		p := e.v2("pack-a", nil)
		p.Merges = []plan.JSONMerge{e.raw("k", raw)}
		var ce *ConflictError
		if _, err := Apply(context.Background(), p, Options{}); !errors.As(err, &ce) {
			t.Fatalf("%s: %v", raw, err)
		}
	}
}

func TestRawEntry_EqualValueAdoptedByJSONValue(t *testing.T) {
	e := newEnv(t)
	e.write(e.p("settings.json"), "{\n \"m\": {\"b\": 1,   \"a\": [true]}\n}\n")
	p := e.v2("pack-a", nil)
	p.Merges = []plan.JSONMerge{e.raw("m", `{"a":[true],"b":1}`)}
	before := e.read(e.p("settings.json"))
	e.applyTwice(p)
	if e.read(e.p("settings.json")) != before {
		t.Fatal("an equal value was rewritten")
	}
	// Adopted, not written: removal leaves the user's value.
	if _, err := Remove(context.Background(), e.home, p.StateDir, "pack-a", Options{}); err != nil {
		t.Fatal(err)
	}
	if e.read(e.p("settings.json")) != before {
		t.Fatal("removal touched a value rig-crew did not write")
	}
}

func TestRawEntry_DifferentUserValueConflicts(t *testing.T) {
	e := newEnv(t)
	e.write(e.p("settings.json"), `{"enabledPlugins":{"x@y":false}}`)
	p := e.v2("pack-a", nil)
	p.Merges = []plan.JSONMerge{e.raw("enabledPlugins.x@y", `true`)}
	var ce *ConflictError
	if _, err := Apply(context.Background(), p, Options{}); !errors.As(err, &ce) {
		t.Fatalf("%v", err)
	}
	if exists(e.gman()) || e.read(e.p("settings.json")) != `{"enabledPlugins":{"x@y":false}}` {
		t.Fatal("wrote despite conflict")
	}
}

func TestRawEntry_ReapplyUpdatesOwnValue(t *testing.T) {
	e := newEnv(t)
	p := e.v2("pack-a", nil)
	p.Merges = []plan.JSONMerge{e.raw("m", `{"v":1}`)}
	e.applyTwice(p)
	p.Merges = []plan.JSONMerge{e.raw("m", `{"v":2}`)}
	e.applyTwice(p)
	if e.settings()["m"].(map[string]any)["v"].(float64) != 2 {
		t.Fatalf("%v", e.settings())
	}
	rec := readV2(t, e, e.gman()).Owners["pack-a"]
	if len(rec.Merges) != 1 || len(rec.Merges[0].Entries) != 1 {
		t.Fatalf("stale entries: %+v", rec.Merges)
	}
}

func TestRawEntry_RemoveOnlyWhileValueIsWhatWasWritten(t *testing.T) {
	e := newEnv(t)
	p := e.v2("pack-a", nil)
	p.Merges = []plan.JSONMerge{e.raw("a", `"one"`)}
	p.Merges[0].Set = append(p.Merges[0].Set, plan.Entry{Key: []string{"b"}, Raw: []byte(`"two"`)})
	e.applyTwice(p)
	e.write(e.p("settings.json"), `{"a":"one","b":"edited","keep":1}`)
	if _, err := Remove(context.Background(), e.home, p.StateDir, "pack-a", Options{}); err != nil {
		t.Fatal(err)
	}
	s := e.settings()
	if _, ok := s["a"]; ok || s["b"] != "edited" || s["keep"] == nil {
		t.Fatalf("%v", s)
	}
}

func TestRawEntry_NestedKeyTouchesOnlyOwnSubKey(t *testing.T) {
	e := newEnv(t)
	e.write(e.p("settings.json"), `{"extraKnownMarketplaces":{"theirs":{"source":{"repo":"u/r"}}}}`)
	p := e.v2("pack-a", nil)
	p.Merges = []plan.JSONMerge{e.raw("extraKnownMarketplaces.mine", `{"source":{"repo":"o/r"}}`)}
	e.applyTwice(p)
	km := e.settings()["extraKnownMarketplaces"].(map[string]any)
	if len(km) != 2 || km["theirs"] == nil || km["mine"] == nil {
		t.Fatalf("%v", km)
	}
	if _, err := Remove(context.Background(), e.home, p.StateDir, "pack-a", Options{}); err != nil {
		t.Fatal(err)
	}
	km = e.settings()["extraKnownMarketplaces"].(map[string]any)
	if len(km) != 1 || km["theirs"] == nil {
		t.Fatalf("%v", km)
	}
}

func TestProjectActivation_ListedInGlobalManifestAndDropped(t *testing.T) {
	e := newEnv(t)
	p := e.v2Project("pack-a", map[string]string{"a.md": "A"}, "project")
	e.applyTwice(p)
	if g := readV2(t, e, e.gman()); !reflect.DeepEqual(g.Projects, []string{e.proj()}) {
		t.Fatalf("projects %v", g.Projects)
	}
	if exists(filepath.Join(e.home, ".rig-crew", "lock")) || exists(filepath.Join(e.proj(), ".rig-crew", "lock")) {
		t.Fatal("lock left")
	}
	// A second owner in the same project keeps the listing when the first goes.
	e.applyTwice(e.v2Project("pack-b", map[string]string{"b.md": "B"}, "project"))
	if _, err := Remove(context.Background(), e.home, p.StateDir, "pack-a", Options{}); err != nil {
		t.Fatal(err)
	}
	if g := readV2(t, e, e.gman()); len(g.Projects) != 1 {
		t.Fatalf("projects %v", g.Projects)
	}
	if _, err := Remove(context.Background(), e.home, p.StateDir, "pack-b", Options{}); err != nil {
		t.Fatal(err)
	}
	if exists(e.gman()) || exists(filepath.Join(e.home, ".rig-crew")) || exists(filepath.Join(e.proj(), ".rig-crew")) {
		t.Fatal("state left after the last removal")
	}
}

func TestProjectActivation_DroppedWhenReappliedWithoutIt(t *testing.T) {
	e := newEnv(t)
	e.applyTwice(e.v2Project("pack-a", map[string]string{"a.md": "A"}, "project"))
	e.applyTwice(e.v2Project("pack-a", map[string]string{"a.md": "A"}, ""))
	if exists(e.gman()) {
		t.Fatal("project still listed")
	}
}

func TestProjectActivation_SessionIsNotListed(t *testing.T) {
	e := newEnv(t)
	e.applyTwice(e.v2Project("pack-a", map[string]string{"a.md": "A"}, "session"))
	if exists(e.gman()) {
		t.Fatal("session activation listed")
	}
}

func TestProjectActivation_HeldGlobalLockStops(t *testing.T) {
	e := newEnv(t)
	// Both locks are held: the error names the one taken first, which must be the global lock.
	gl := filepath.Join(e.home, ".rig-crew", "lock")
	e.write(gl, "")
	e.write(filepath.Join(e.proj(), ".rig-crew", "lock"), "")
	var le *LockedError
	_, err := Apply(context.Background(), e.v2Project("pack-a", map[string]string{"a.md": "A"}, "project"), Options{})
	if !errors.As(err, &le) || le.Path != gl {
		t.Fatalf("%v", err)
	}
	if exists(filepath.Join(e.proj(), ".claude", "a.md")) {
		t.Fatal("wrote after a refused lock")
	}
}

func TestReadState_ListsPacksActivationsAndStaleProjects(t *testing.T) {
	e := newEnv(t)
	g := e.v2("pack-g", map[string]string{"g.md": "G"})
	g.Activation = &plan.Activation{Harness: "claude", Level: "global", Profiles: []string{"dev"}}
	e.applyTwice(g)
	e.applyTwice(e.v2Project("pack-p", map[string]string{"p.md": "P"}, "project"))
	// A project listed, then deleted.
	gone := filepath.Join(e.home, "gone")
	m := readV2(t, e, e.gman())
	m.Projects = append(m.Projects, gone)
	e.write(e.gman(), string(encodeJSON(m)))

	st, err := ReadState(e.home, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Packs) != 2 || st.Packs[0].Owner != "pack-g" || st.Packs[0].Scope != "global" ||
		st.Packs[1].Owner != "pack-p" || st.Packs[1].Scope != "project" || st.Packs[1].Project != e.proj() {
		t.Fatalf("packs %+v", st.Packs)
	}
	if len(st.Activations) != 2 || st.Activations[0].Level != "global" || st.Activations[0].Profiles[0] != "dev" ||
		st.Activations[1].Level != "project" {
		t.Fatalf("activations %+v", st.Activations)
	}
	if !reflect.DeepEqual(st.Stale, []string{gone}) {
		t.Fatalf("stale %v", st.Stale)
	}
	// An unlisted project named by the caller is read, and is not stale when empty.
	other := filepath.Join(e.home, "other")
	if st, err = ReadState(e.home, other); err != nil || len(st.Stale) != 1 {
		t.Fatalf("%v %+v", err, st)
	}
}

func TestReadState_NothingInstalledIsEmpty(t *testing.T) {
	st, err := ReadState(t.TempDir(), "")
	if err != nil || len(st.Packs) != 0 || len(st.Activations) != 0 || len(st.Stale) != 0 {
		t.Fatalf("%v %+v", err, st)
	}
}

func TestRemove_DeletesExactlyOneOwner(t *testing.T) {
	e := newEnv(t)
	a := e.v2("pack-a", map[string]string{"a.md": "A"})
	e.applyTwice(a)
	e.applyTwice(e.v2("pack-b", map[string]string{"b.md": "B"}))
	r, err := Remove(context.Background(), e.home, a.StateDir, "pack-a", Options{})
	if err != nil || !r.Changed {
		t.Fatalf("%v %+v", err, r)
	}
	if exists(e.p("a.md")) || !exists(e.p("b.md")) {
		t.Fatal("wrong files removed")
	}
	if m := readV2(t, e, e.gman()); len(m.Owners) != 1 || m.Owners["pack-b"] == nil {
		t.Fatalf("%+v", m.Owners)
	}
	if _, err := Remove(context.Background(), e.home, a.StateDir, "pack-a", Options{}); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("second run: %v", err)
	}
}

func TestRemove_DryRunWritesNothing(t *testing.T) {
	e := newEnv(t)
	p := e.v2Project("pack-a", map[string]string{"a.md": "A"}, "project")
	e.applyTwice(p)
	before := e.treeAll()
	if _, err := Remove(context.Background(), e.home, p.StateDir, "pack-a", Options{DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, e.treeAll()) {
		t.Fatal("dry run wrote")
	}
}

func TestRemove_ModifiedFileStops(t *testing.T) {
	e := newEnv(t)
	p := e.v2("pack-a", map[string]string{"a.md": "A"})
	e.applyTwice(p)
	e.write(e.p("a.md"), "edited")
	var ce *ConflictError
	if _, err := Remove(context.Background(), e.home, p.StateDir, "pack-a", Options{}); !errors.As(err, &ce) {
		t.Fatalf("%v", err)
	}
	if !exists(e.gman()) {
		t.Fatal("manifest dropped on conflict")
	}
}

func TestCreateFile_WritesOnlyWhenAbsent(t *testing.T) {
	e := newEnv(t)
	sd := filepath.Join(e.home, ".rig-crew")
	path := filepath.Join(e.home, "profiles", "dev.yaml")
	do := func(data string, o Options) (Result, error) {
		return CreateFile(context.Background(), sd, path, []byte(data), o)
	}
	if r, err := do("one", Options{}); err != nil || !r.Changed || e.read(path) != "one" {
		t.Fatalf("%v %+v", err, r)
	}
	m := readV2(t, e, e.gman())
	if !reflect.DeepEqual(m.Owners[userOwner].UserFiles, []string{path}) || len(m.Owners[userOwner].Files) != 0 {
		t.Fatalf("%+v", m.Owners[userOwner])
	}
	// Second run: recorded, so no change and never rewritten, even with other data.
	e.write(path, "user edit")
	before := e.treeAll()
	if r, err := do("two", Options{}); err != nil || r.Changed || e.read(path) != "user edit" {
		t.Fatalf("%v %+v", err, r)
	}
	if !reflect.DeepEqual(before, e.treeAll()) {
		t.Fatal("second run changed the tree")
	}
	// The user record is not removable, so the file stays (AC15).
	if _, err := Remove(context.Background(), e.home, sd, userOwner, Options{}); !errors.Is(err, ErrBadOwner) || e.read(path) != "user edit" {
		t.Fatalf("%v", err)
	}
}

func TestCreateFile_ExistingUnrecordedPathConflicts(t *testing.T) {
	e := newEnv(t)
	sd := filepath.Join(e.home, ".rig-crew")
	path := filepath.Join(e.home, "mine.yaml")
	e.write(path, "mine")
	var ce *ConflictError
	if _, err := CreateFile(context.Background(), sd, path, []byte("x"), Options{}); !errors.As(err, &ce) {
		t.Fatalf("%v", err)
	}
	if e.read(path) != "mine" || exists(e.gman()) {
		t.Fatal("wrote despite conflict")
	}
}

func TestCreateFile_DryRunWritesNothing(t *testing.T) {
	e := newEnv(t)
	before := e.treeAll()
	r, err := CreateFile(context.Background(), filepath.Join(e.home, ".rig-crew"), filepath.Join(e.home, "n.yaml"), []byte("x"), Options{DryRun: true})
	if err != nil || !r.Changed || !reflect.DeepEqual(before, e.treeAll()) {
		t.Fatalf("%v %+v", err, r)
	}
}

func TestReadV1_ListsRolesWithWorkflowName(t *testing.T) {
	e := newEnv(t)
	wf := filepath.Join(e.home, ".rig", "workflows", "solo.json")
	p := e.plan("dev", map[string]string{"a.md": "A"})
	p.Workflow = &plan.WorkflowFile{Name: "solo", Path: wf, Data: []byte("{}")}
	e.applyTwice(p)
	e.applyTwice(e.plan("qa", map[string]string{"q.md": "Q"}))
	got, err := ReadV1(e.root)
	want := []V1Role{{Role: "dev", Workflow: "solo"}, {Role: "qa"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v %+v", err, got)
	}
}

func TestReadV1_NoManifestGivesEmptyList(t *testing.T) {
	got, err := ReadV1(t.TempDir())
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("%v %#v", err, got)
	}
}

func TestCreateFile_ProfilesUnderStateDirAllowed(t *testing.T) {
	e := newEnv(t)
	sd := filepath.Join(e.home, ".rig-crew")
	path := filepath.Join(sd, "profiles", "dev.json")
	for i := 0; i < 2; i++ {
		r, err := CreateFile(context.Background(), sd, path, []byte("{}"), Options{})
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		if i == 1 && r.Changed {
			t.Fatalf("second run changed: %+v", r)
		}
	}
	for _, bad := range []string{sd, filepath.Join(sd, "manifest.json"), filepath.Join(sd, "lock")} {
		if _, err := CreateFile(context.Background(), sd, bad, []byte("x"), Options{}); !errors.Is(err, ErrOutsideRoot) {
			t.Fatalf("%s: %v", bad, err)
		}
	}
}

func TestApplyV2_RootBelowStateDirAllowed(t *testing.T) {
	e := newEnv(t)
	sd := filepath.Join(e.home, ".rig-crew")
	p := plan.Plan{Harness: "claude", Owner: "pack:dev:claude", StateDir: sd, Root: filepath.Join(sd, "claude"),
		Scope: plan.Scope{Global: true, Home: e.home}}
	p.Files = []plan.File{{Path: filepath.Join(sd, "claude", "dev", "a.md"), Data: []byte("A")}}
	e.applyTwice(p)
	if !exists(p.Files[0].Path) {
		t.Fatal("file not written")
	}
}

func TestApplyV2_ActivationRecordHasLowerCamelKeys(t *testing.T) {
	e := newEnv(t)
	p := e.v2("pack-a", map[string]string{"a.md": "A"})
	p.Activation = &plan.Activation{Harness: "claude", Level: LevelGlobal, Packs: []string{"pack-a"}}
	e.applyTwice(p)
	got := e.read(e.gman())
	if !strings.Contains(got, `"activation": {`) && !strings.Contains(got, `"activation":{`) || !strings.Contains(got, `"level"`) || strings.Contains(got, `"Level"`) {
		t.Fatal(got)
	}
}

func TestRawEntry_NumbersCompareByValue(t *testing.T) {
	e := newEnv(t)
	before := `{"m":{"v":1.0}}`
	e.write(e.p("settings.json"), before)
	p := e.v2("pack-a", nil)
	p.Merges = []plan.JSONMerge{e.raw("m", `{"v":1}`)}
	e.applyTwice(p)
	if e.read(e.p("settings.json")) != before {
		t.Fatal("an equal value was rewritten")
	}
	for _, mr := range readV2(t, e, e.gman()).Owners["pack-a"].Merges {
		if len(mr.Entries) != 0 {
			t.Fatalf("an adopted value was recorded: %+v", mr.Entries)
		}
	}
	if err := e.remove(p.StateDir, "pack-a")(); err != nil {
		t.Fatal(err)
	}
	if e.read(e.p("settings.json")) != before {
		t.Fatal("removal touched a value rig-crew did not write")
	}
	q := e.v2("pack-b", nil)
	q.Merges = []plan.JSONMerge{e.raw("n", `{"v":1}`)}
	e.applyTwice(q)
	e.write(e.p("settings.json"), `{"n":{"v":1e0}}`)
	if _, err := Remove(context.Background(), e.home, q.StateDir, "pack-b", Options{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.settings()["n"]; ok {
		t.Fatal("a value equal by number was left behind")
	}
}

func TestRemove_RefusesRootOutsideStateDirParent(t *testing.T) {
	e := newEnv(t)
	g := e.v2("pack-a", map[string]string{"agents/developer.md": "D"})
	e.applyTwice(g)
	psd := filepath.Join(e.proj(), ".rig-crew")
	e.write(filepath.Join(psd, "manifest.json"), e.read(e.gman()))
	e.refused(ErrOutsideRoot, e.remove(psd, "pack-a"))
	if !exists(e.p("agents/developer.md")) {
		t.Fatal("file deleted")
	}
}

func TestRawEntry_HugeExponentIsFast(t *testing.T) {
	start := time.Now()
	if !valEq(json.Number("1e99999999"), json.Number("1e99999999")) {
		t.Fatal("equal huge numbers differ")
	}
	if !valEq(json.Number("1e2"), json.Number("100")) {
		t.Fatal("1e2 != 100")
	}
	if valEq(json.Number("1e99999999"), json.Number("1")) {
		t.Fatal("huge equals 1")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestApplyV2_WorkflowReferenceAddedAndDroppedWithOwner(t *testing.T) {
	e := newEnv(t)
	wf := filepath.Join(e.home, ".rig", "workflows", "solo.json")
	p := e.v2("pack-a", map[string]string{"a.md": "A"})
	p.Workflow = &plan.WorkflowFile{Name: "solo", Path: wf, Data: []byte("{}")}
	e.applyTwice(p)
	if e.read(wf) != "{}" {
		t.Fatal("workflow file not written")
	}
	m := readV2(t, e, e.gman())
	if m.Owners["pack-a"].Workflow != wf {
		t.Fatalf("owner record %+v", m.Owners["pack-a"])
	}
	wman := manifestPath(filepath.Dir(wf))
	var wm wfManifest
	if err := json.Unmarshal([]byte(e.read(wman)), &wm); err != nil || len(wm.Refs) != 1 || wm.Refs[0].Role != "pack-a" {
		t.Fatalf("%v %+v", err, wm)
	}
	if _, err := Remove(context.Background(), e.home, p.StateDir, "pack-a", Options{}); err != nil {
		t.Fatal(err)
	}
	if exists(wf) || exists(wman) {
		t.Fatal("workflow file or reference left after Remove")
	}
}

func TestReadState_GivenProjectNotListed(t *testing.T) {
	e := newEnv(t)
	e.applyTwice(e.v2Project("pack-s", map[string]string{"s.md": "S"}, "session"))
	st, err := ReadState(e.home, e.proj())
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Packs) != 1 || st.Packs[0].Owner != "pack-s" || st.Packs[0].Scope != "project" || st.Packs[0].Project != e.proj() ||
		len(st.Activations) != 1 || st.Activations[0].Level != "session" || len(st.Stale) != 0 {
		t.Fatalf("%+v", st)
	}
}

func TestRawNumericOwnershipIdentity(t *testing.T) {
	id := func(n string) string {
		raw := []byte(`{"n":[` + n + `]}`)
		canon := canonRaw(raw)
		if !json.Valid([]byte(canon)) || len(canon) > len(raw)+10 {
			t.Fatalf("invalid canonical form %q", canon)
		}
		return (mentry{Kind: "raw", Key: []string{"k"}, Raw: raw}).id()
	}
	if id("10e999999999999999999999") != id("1e1000000000000000000000") || id("-0.00") != id("0") {
		t.Fatal("equivalent spellings differ")
	}
	prefix := strings.Repeat("9", 400)
	if id(prefix+"1") == id(prefix+"2") {
		t.Fatal("distinct numbers share ownership")
	}
}

func TestRawAndSetShareOwnership(t *testing.T) {
	for _, rawFirst := range []bool{true, false} {
		e := newEnv(t)
		a, b := e.v2("pack-a", nil), e.v2("pack-b", nil)
		raw := e.raw("model", `"\u0061"`)
		plain := plan.JSONMerge{Path: e.p("settings.json"), Set: []plan.Entry{{Key: []string{"model"}, Value: "a"}}}
		a.Merges = []plan.JSONMerge{plain}
		b.Merges = []plan.JSONMerge{raw}
		if rawFirst {
			a.Merges, b.Merges = b.Merges, a.Merges
		}
		e.applyTwice(a)
		if rawFirst {
			// Earlier versions persisted a raw entry even for JSON strings.
			m := readV2(t, e, e.gman())
			m.Owners[a.Owner].Merges[0].Entries[0] = mentry{Kind: "raw", Key: []string{"model"}, Raw: []byte(`"a"`)}
			data, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			e.write(e.gman(), string(data))
		}
		e.applyTwice(b)
		if err := e.remove(a.StateDir, a.Owner)(); err != nil {
			t.Fatal(err)
		}
		if e.settings()["model"] != "a" {
			t.Fatal("shared setting lost")
		}
		if err := e.remove(b.StateDir, b.Owner)(); err != nil {
			t.Fatal(err)
		}
		if exists(e.p("settings.json")) && e.settings()["model"] != nil {
			t.Fatal("last owner left setting")
		}
	}
}

func TestRejectOverlappingSettingsAtomically(t *testing.T) {
	for _, samePlan := range []bool{true, false} {
		for _, parentFirst := range []bool{true, false} {
			e := newEnv(t)
			a, b := e.v2("pack-a", nil), e.v2("pack-b", map[string]string{"extra.md": "new"})
			parent := e.raw("group", `{"child":"x"}`).Set[0]
			child := plan.Entry{Key: []string{"group", "child"}, Value: "x"}
			first, second := parent, child
			if !parentFirst {
				first, second = second, first
			}
			path := e.p("settings.json")
			e.write(path, `{"unrelated":true}`)
			b.Merges = []plan.JSONMerge{{Path: path, Set: []plan.Entry{second}}}
			if samePlan {
				b.Merges[0].Set = []plan.Entry{first, second}
			} else {
				a.Merges = []plan.JSONMerge{{Path: path, Set: []plan.Entry{first}}}
			}
			e.apply(a)
			settings, state := e.read(path), e.read(e.gman())
			err := e.applyErr(b)()
			if err == nil || !strings.Contains(err.Error(), "overlapping settings keys") {
				t.Fatalf("expected overlap conflict: %v", err)
			}
			if e.read(path) != settings || e.read(e.gman()) != state || exists(e.p("extra.md")) {
				t.Fatal("rejected install mutated disk")
			}
		}
	}
}

// linked makes link a symlink to a new directory under the home, and returns it.
func (e env) linked(link string) string {
	e.t.Helper()
	other := filepath.Join(e.home, "elsewhere")
	for _, d := range []string{other, filepath.Dir(link)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := os.Symlink(other, link); err != nil {
		e.t.Skipf("cannot create symlink: %v", err)
	}
	return other
}

func (e env) refusedLink(link, path string) {
	e.t.Helper()
	other := e.linked(link)
	e.refusedBy("a SymlinkError for "+link, func(err error) bool {
		var se *SymlinkError
		return errors.As(err, &se) && se.Path == link
	}, func() error {
		_, err := CreateFile(context.Background(), filepath.Join(e.home, ".rig-crew"), path, []byte("{}"), Options{})
		return err
	})
	if exists(filepath.Join(other, filepath.Base(path))) || exists(e.gman()) {
		e.t.Fatal("wrote through a symlink")
	}
}

func TestCreateFile_SymlinkedDirUnderStateDirRefused(t *testing.T) {
	e := newEnv(t)
	link := filepath.Join(e.home, ".rig-crew", "profiles")
	e.refusedLink(link, filepath.Join(link, "dev.json"))
}

func TestCreateFile_SymlinkedDirBesideStateDirRefused(t *testing.T) {
	e := newEnv(t)
	link := filepath.Join(e.home, "profiles")
	e.refusedLink(link, filepath.Join(link, "a.yaml"))
}

func TestCreateFile_PathOutsideStateParentRefused(t *testing.T) {
	e := newEnv(t)
	path := filepath.Join(t.TempDir(), "a.yaml")
	e.refused(ErrOutsideRoot, func() error {
		_, err := CreateFile(context.Background(), filepath.Join(e.home, ".rig-crew"), path, []byte("x"), Options{})
		return err
	})
	if exists(path) {
		t.Fatal("file written")
	}
}

func TestApplyV2_WorkflowInHomeRefused(t *testing.T) {
	e := newEnv(t)
	p := e.v2Project("pack-p", map[string]string{"a.md": "A"}, "")
	p.Workflow = &plan.WorkflowFile{Name: "wf", Path: filepath.Join(e.home, "wf.json"), Data: []byte("{}")}
	// No global manifest yet, so only the home check can refuse this.
	e.refused(ErrOutsideRoot, e.applyErr(p))
	g := e.v2("pack-g", map[string]string{"g.md": "G"})
	e.applyTwice(g)
	gm := e.read(e.gman())
	e.refused(ErrOutsideRoot, e.applyErr(p))
	if e.read(e.gman()) != gm {
		t.Fatal("global manifest changed")
	}
	if err := e.remove(g.StateDir, g.Owner)(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyV2_WorkflowBesideStateDirRefused(t *testing.T) {
	e := newEnv(t)
	p := e.v2Project("pack-p", map[string]string{"a.md": "A"}, "")
	p.Workflow = &plan.WorkflowFile{Name: "wf", Path: filepath.Join(e.proj(), "wf.json"), Data: []byte("{}")}
	e.refused(ErrOutsideRoot, e.applyErr(p))
}

func TestApplyV2_RawInAppendRefused(t *testing.T) {
	e := newEnv(t)
	e.applyTwice(e.v2("pack-g", map[string]string{"g.md": "G"}))
	e.write(e.p("settings.json"), `{"keep":1}`)
	p := e.v2("pack-a", nil)
	p.Merges = []plan.JSONMerge{{Path: e.p("settings.json"), Append: []plan.Entry{{Key: []string{"permissions", "allow"}, Raw: []byte(`"Bash(x)"`)}}}}
	gm := e.read(e.gman())
	e.refusedBy("a conflict naming permissions.allow", func(err error) bool {
		var ce *ConflictError
		return errors.As(err, &ce) && strings.Contains(err.Error(), "permissions.allow")
	}, e.applyErr(p))
	if e.read(e.p("settings.json")) != `{"keep":1}` || e.read(e.gman()) != gm {
		t.Fatal("wrote despite conflict")
	}
}

func TestRawEntry_HugeMantissaRefused(t *testing.T) {
	e := newEnv(t)
	path := filepath.Join(e.proj(), ".claude", "settings.json")
	before := `{"m":{"v":1` + strings.Repeat("0", 4_000_000) + `}}`
	e.write(path, before)
	p := e.v2Project("pack-a", nil, "")
	p.Merges = []plan.JSONMerge{{Path: path, Set: []plan.Entry{{Key: []string{"m"}, Raw: []byte(`{"v":1}`)}}}}
	start := time.Now()
	e.refusedBy("a ConflictError", func(err error) bool {
		var ce *ConflictError
		return errors.As(err, &ce)
	}, e.applyErr(p))
	if e.read(path) != before || exists(e.projSD()) {
		t.Fatal("wrote despite conflict")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestRawEntry_ExtremeExponentsCompareExactly(t *testing.T) {
	eq := func(a, b string) bool { return valEq(json.Number(a), json.Number(b)) }
	for _, c := range [][2]string{{"1e999999999", "2e999999999"}, {"1e-999999999", "0"}, {"1e99999999999999999999", "1e99999999999999999998"}} {
		if eq(c[0], c[1]) {
			t.Errorf("%s equals %s", c[0], c[1])
		}
	}
	for _, c := range [][2]string{
		{"1e99999999999999999999", "10e99999999999999999998"},
		{"100e99999999999999999999", "1E+100000000000000000001"},
		{"1e-1000000000000000000000", "0.1e-999999999999999999999"},
		{"-10e-1000000000000000000000", "-1e-999999999999999999999"},
		{"1", "1.0"}, {"1", "1e0"}, {"1", "10e-1"}, {"1", "0.1e1"}, {"1", "1e-00"},
	} {
		if !eq(c[0], c[1]) {
			t.Errorf("%s differs from %s", c[0], c[1])
		}
	}
}

func TestRawEntry_HugeExponentTextIsFast(t *testing.T) {
	n := json.Number("10e" + strings.Repeat("9", 4_000_000))
	start := time.Now()
	if !valEq(n, json.Number("1e1"+strings.Repeat("0", 4_000_000))) {
		t.Fatal("equal numbers differ")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

// nested applies an owner at first, then expects the one at second to be refused.
func (e env) nested(first, second string) {
	e.t.Helper()
	owner := func(name, root string) plan.Plan {
		p := e.v2(name, nil)
		p.Root = root
		p.Files = []plan.File{{Path: filepath.Join(root, name+".md"), Data: []byte(name)}}
		return p
	}
	e.applyTwice(owner("pack-a", first))
	p := owner("pack-b", second)
	e.refused(ErrOutsideRoot, e.applyErr(p))
	if err := e.applyErr(p)(); !strings.Contains(err.Error(), first+" ") || !strings.Contains(err.Error(), second+" ") {
		e.t.Fatalf("error does not name both roots: %v", err)
	}
}

func TestApplyV2_NestedRootRefused(t *testing.T) {
	e := newEnv(t)
	e.nested(filepath.Join(e.home, "claude"), filepath.Join(e.home, "claude", "dev"))
}

func TestApplyV2_ContainingRootRefused(t *testing.T) {
	e := newEnv(t)
	e.nested(filepath.Join(e.home, "claude", "dev"), filepath.Join(e.home, "claude"))
}

func TestApplyV2_NestedRootRecordedUnderLockRefused(t *testing.T) {
	e := newEnv(t)
	outer := filepath.Join(e.home, "claude")
	owner := func(name, root string) plan.Plan {
		p := e.v2(name, nil)
		p.Root = root
		p.Files = []plan.File{{Path: filepath.Join(root, name+".md"), Data: []byte(name)}}
		return p
	}
	b := owner("pack-b", filepath.Join(outer, "dev"))
	var after string
	_, err := Apply(context.Background(), b, Options{afterManifestRead: func() {
		e.apply(owner("pack-a", outer))
		after = e.read(e.gman())
	}})
	if !errors.Is(err, ErrOutsideRoot) {
		t.Fatalf("got %v", err)
	}
	if e.read(e.gman()) != after || exists(b.Files[0].Path) {
		t.Fatal("wrote despite refusal")
	}
}

// besideRefused expects a workflow in wfDir to be refused because of the
// install manifest there, leaving that manifest as it was.
func (e env) besideRefused(wfDir, manifest string) {
	e.t.Helper()
	before := e.read(manifest)
	p := e.v2Project("pack-p", map[string]string{"a.md": "A"}, "")
	p.Workflow = &plan.WorkflowFile{Name: "wf", Path: filepath.Join(wfDir, "wf.json"), Data: []byte("{}")}
	e.refused(ErrOutsideRoot, e.applyErr(p))
	if err := e.applyErr(p)(); !strings.Contains(err.Error(), manifest) {
		e.t.Fatalf("error does not name %s: %v", manifest, err)
	}
	if e.read(manifest) != before {
		e.t.Fatal("install manifest changed")
	}
}

// packQ is a pack whose state dir is <home>/q/.rig-crew.
func (e env) packQ() plan.Plan {
	q := filepath.Join(e.home, "q")
	p := e.v2("pack-q", nil)
	p.StateDir = filepath.Join(q, ".rig-crew")
	p.Root = filepath.Join(q, ".claude")
	p.Files = []plan.File{{Path: filepath.Join(p.Root, "q.md"), Data: []byte("Q")}}
	return p
}

func TestApplyV2_WorkflowBesideOtherV2ManifestRefused(t *testing.T) {
	e := newEnv(t)
	q := e.packQ()
	e.applyTwice(q)
	e.besideRefused(filepath.Dir(q.StateDir), v2ManifestPath(q.StateDir))
	if err := e.remove(q.StateDir, q.Owner)(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyV2_WorkflowBesideV1ManifestRefused(t *testing.T) {
	e := newEnv(t)
	e.applyTwice(e.plan("dev", map[string]string{"d.md": "D"}))
	e.besideRefused(e.root, manifestPath(e.root))
	if _, err := Uninstall(context.Background(), e.root, "dev", Options{}); err != nil {
		t.Fatal(err)
	}
}

func TestApplyV2_WorkflowBesideOtherVersionOrMistypedRolesRefused(t *testing.T) {
	for _, content := range []string{
		`{"version":2,"owners":{},"roles":[]}`,
		`{"version":2,"owners":{},"roles":"x"}`,
		`{"version":1,"roles":[]}`,
		`{"version":1,"roles":"x"}`,
		`{"version":1,"roles":false}`,
		`{"version":3,"owners":{"x":{}}}`,
		`{"owners":{"x":{}}}`,
	} {
		t.Run(content, func(t *testing.T) {
			e := newEnv(t)
			q := e.packQ()
			e.write(v2ManifestPath(q.StateDir), content)
			e.besideRefused(filepath.Dir(q.StateDir), v2ManifestPath(q.StateDir))
		})
	}
}

func TestApplyV2_WorkflowBesideManifestCreatedUnderLockRefused(t *testing.T) {
	e := newEnv(t)
	q := e.packQ()
	p := e.v2Project("pack-p", map[string]string{"a.md": "A"}, "")
	p.Workflow = &plan.WorkflowFile{Name: "wf", Path: filepath.Join(e.home, "q", "wf.json"), Data: []byte("{}")}
	mp := v2ManifestPath(q.StateDir)
	var after string
	_, err := Apply(context.Background(), p, Options{afterManifestRead: func() {
		e.apply(q)
		after = e.read(mp)
	}})
	if !errors.Is(err, ErrOutsideRoot) {
		t.Fatalf("got %v", err)
	}
	if e.read(mp) != after || exists(p.Workflow.Path) || exists(p.Files[0].Path) {
		t.Fatal("wrote despite refusal")
	}
}
