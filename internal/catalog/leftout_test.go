package catalog_test

import (
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/AindriuB/rig-crew/internal/catalog"
)

func TestLeftOut(t *testing.T) {
	dir := fstest.MapFS{
		"pack.json":   {},
		".env":        {},
		"a/_x":        {},
		"a-b/_y/deep": {},
		"a-b/_y/.z":   {},
		".git/config": {},
		"a/.git":      {},
		"a/kept.md":   {},
	}
	got, err := catalog.LeftOut(dir)
	want := []string{".env", "a-b/_y/", "a/_x"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

func TestValidatePackDir_CarriesTheOwnersExecuteBit(t *testing.T) {
	c, err := catalog.Load(withCap(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, files, err := c.ValidatePackDir(fstest.MapFS{
		"pack.json": {Data: []byte(`{"name": "mine", "description": "d"}`), Mode: 0o644},
		"owner":     {Mode: 0o744},
		"others":    {Mode: 0o655},
	}, "mine")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range files {
		got[f.Path] = f.Executable
	}
	if want := map[string]bool{"owner": true, "others": false, "pack.json": false}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
