package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// writeRecord writes a v2 manifest with one activation record in dir's state dir.
func writeRecord(t *testing.T, dir, level, project, root string, files []string, projects []string) {
	t.Helper()
	rec := &roleRec{Root: root, Project: project, Files: map[string]string{}, Activation: &actRec{Harness: "h", Level: level}}
	for _, f := range files {
		rec.Files[f] = "x"
	}
	b, err := json.Marshal(manifestV2{Version: manifestVersion2, Owners: map[string]*roleRec{"activation:" + level: rec}, Projects: projects})
	if err != nil {
		t.Fatal(err)
	}
	mp := filepath.Join(dir, stateDir, "manifest.json")
	if err := os.MkdirAll(filepath.Dir(mp), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mp, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// stateFiles is Files of each activation, in ReadState's order.
func stateFiles(t *testing.T, home string) [][]string {
	t.Helper()
	st, err := ReadState(home, "")
	if err != nil {
		t.Fatal(err)
	}
	var out [][]string
	for _, a := range st.Activations {
		out = append(out, a.Files)
	}
	return out
}

func TestReadState_ListsActivationFiles(t *testing.T) {
	home, proj := t.TempDir(), t.TempDir()
	hroot, proot := filepath.Join(home, ".h"), filepath.Join(proj, ".h")
	writeRecord(t, home, LevelGlobal, "", hroot, []string{"b/c.md", "a.md"}, []string{proj})
	writeRecord(t, proj, LevelProject, proj, proot, []string{"skills/s/SKILL.md"}, nil)
	want := [][]string{
		{filepath.Join(hroot, "a.md"), filepath.Join(hroot, "b", "c.md")},
		{filepath.Join(proot, "skills", "s", "SKILL.md")},
	}
	if got := stateFiles(t, home); !reflect.DeepEqual(got, want) {
		t.Fatalf("files %q, want %q", got, want)
	}
}

func TestReadState_LeavesOutPlantedPaths(t *testing.T) {
	home, proj := t.TempDir(), t.TempDir()
	root := filepath.Join(proj, ".h")
	writeRecord(t, home, LevelGlobal, "", "", []string{"a.md"}, []string{proj})
	writeRecord(t, proj, LevelProject, proj, root, []string{"ok.md", "../out.md", "../../out.md", "a/../b.md", ".", "", stateDir + "/x"}, nil)
	want := [][]string{nil, {filepath.Join(root, "ok.md")}}
	if got := stateFiles(t, home); !reflect.DeepEqual(got, want) {
		t.Fatalf("files %q, want %q", got, want)
	}
	for _, bad := range []string{"", ".h", proj, filepath.Dir(proj), home, filepath.Join(proj, stateDir), root + string(filepath.Separator) + ".."} {
		writeRecord(t, proj, LevelProject, proj, bad, []string{"ok.md"}, nil)
		if got := stateFiles(t, home); got[1] != nil {
			t.Errorf("root %q: files %q", bad, got[1])
		}
	}
}

func TestReadState_ReportsUnplacedFiles(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".h")
	for _, tc := range []struct {
		name, root string
		files      []string
		want       bool
	}{
		{"all placed", root, []string{"a.md"}, false},
		{"no files", "", nil, false},
		{"root elsewhere", filepath.Join(t.TempDir(), ".h"), []string{"a.md"}, true},
		{"one bad path among good ones", root, []string{"../out.md", "a.md"}, true},
	} {
		writeRecord(t, home, LevelGlobal, "", tc.root, tc.files, nil)
		st, err := ReadState(home, "")
		if err != nil {
			t.Fatal(err)
		}
		if got := st.Activations[0].Unplaced; got != tc.want {
			t.Errorf("%s: unplaced %v", tc.name, got)
		}
	}
}
