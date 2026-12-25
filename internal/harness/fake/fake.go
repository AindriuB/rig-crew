// Package fake is an adapter that returns a configured plan or error, for tests.
package fake

import (
	"path/filepath"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/plan"
)

// Harness returns Plan and Err from each render, and records the last requests.
type Harness struct {
	HarnessName string
	Plan        plan.Plan
	Err         error
	Last        harness.Request

	LastPack       harness.PackRequest
	LastActivation harness.ActivationRequest
	Registered     plan.Plan // returned by Registration
	Registers      bool      // Registration's second result
	Args           []string  // returned by SessionArgs
}

// Name returns HarnessName, or "fake" when it is empty.
func (h *Harness) Name() string {
	if h.HarnessName == "" {
		return "fake"
	}
	return h.HarnessName
}

// Root is <Base>/.fake.
func (h *Harness) Root(s plan.Scope) string { return filepath.Join(s.Base, ".fake") }

// Render returns the configured plan and error.
func (h *Harness) Render(_ *catalog.Catalog, req harness.Request) (plan.Plan, error) {
	h.Last = req
	return h.Plan, h.Err
}

// RenderPack returns the configured plan and error.
func (h *Harness) RenderPack(_ *catalog.Catalog, req harness.PackRequest) (plan.Plan, error) {
	h.LastPack = req
	return h.Plan, h.Err
}

// Registration returns the configured registration.
func (h *Harness) Registration(string, string) (plan.Plan, bool) {
	return h.Registered, h.Registers
}

// RenderActivation returns the configured plan and error.
func (h *Harness) RenderActivation(_ *catalog.Catalog, req harness.ActivationRequest) (plan.Plan, error) {
	h.LastActivation = req
	return h.Plan, h.Err
}

// SessionArgs returns Args.
func (h *Harness) SessionArgs(plan.Plan, []string) ([]string, error) { return h.Args, nil }
