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

	TraitsValue harness.Traits // returned by Traits
	Owner       string         // returned by ActivationOwner, when set
	Dir         string         // returned by SessionDir, when set
	DirErr      error          // returned by SessionDir
	LastDirArgs []string

	// These replace RenderPack and RenderActivation when set.
	RenderPackFunc       func(*catalog.Catalog, harness.PackRequest) (plan.Plan, error)
	RenderActivationFunc func(*catalog.Catalog, harness.ActivationRequest) (plan.Plan, error)
}

// Traits returns TraitsValue.
func (h *Harness) Traits() harness.Traits { return h.TraitsValue }

// ActivationOwner returns Owner, or activation:<level>:<name> when it is empty.
func (h *Harness) ActivationOwner(level string) string {
	if h.Owner != "" {
		return h.Owner
	}
	return "activation:" + level + ":" + h.Name()
}

// SessionDir returns Dir, or cwd when it is empty, and DirErr.
func (h *Harness) SessionDir(args []string, cwd string) (string, error) {
	h.LastDirArgs = args
	if h.Dir != "" {
		cwd = h.Dir
	}
	return cwd, h.DirErr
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
func (h *Harness) RenderPack(c *catalog.Catalog, req harness.PackRequest) (plan.Plan, error) {
	h.LastPack = req
	if h.RenderPackFunc != nil {
		return h.RenderPackFunc(c, req)
	}
	return h.Plan, h.Err
}

// Registration returns the configured registration.
func (h *Harness) Registration(string, string) (plan.Plan, bool) {
	return h.Registered, h.Registers
}

// RenderActivation returns the configured plan and error.
func (h *Harness) RenderActivation(c *catalog.Catalog, req harness.ActivationRequest) (plan.Plan, error) {
	h.LastActivation = req
	if h.RenderActivationFunc != nil {
		return h.RenderActivationFunc(c, req)
	}
	return h.Plan, h.Err
}

// SessionArgs returns Args.
func (h *Harness) SessionArgs(plan.Plan, harness.ActivationRequest) ([]string, error) {
	return h.Args, nil
}
