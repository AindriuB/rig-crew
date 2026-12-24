package harness_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/codex"
	"github.com/AindriuB/rig-crew/internal/harness/fake"
	"github.com/AindriuB/rig-crew/internal/plan"
)

func TestRegistry_UnknownHarness(t *testing.T) {
	r := harness.NewRegistry(&fake.Harness{HarnessName: "b"}, &fake.Harness{HarnessName: "a"})
	if _, err := r.Lookup("zzz"); !errors.Is(err, harness.ErrUnknownHarness) {
		t.Fatalf("err = %v", err)
	}
	if h, err := r.Lookup("a"); err != nil || h.Name() != "a" {
		t.Fatalf("lookup a: %v %v", h, err)
	}
	if got := r.Names(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("names = %v", got)
	}
}

func TestCodex_PacksNotSupported(t *testing.T) {
	h := codex.New()
	if _, ok := h.Registration("dev", plan.Scope{}); ok {
		t.Error("codex registers something")
	}
	if _, err := h.RenderPack(nil, harness.PackRequest{}); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("RenderPack: %v", err)
	}
	if _, err := h.RenderActivation(nil, harness.ActivationRequest{}); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("RenderActivation: %v", err)
	}
}
