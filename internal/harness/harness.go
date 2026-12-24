// Package harness declares the port every harness adapter implements and the
// registry the caller builds from adapters. Rendering is pure: an adapter
// reads only the catalog and the request, never the disk.
package harness

import (
	"errors"
	"fmt"
	"io/fs"
	"sort"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/model"
	"github.com/AindriuB/rig-crew/internal/plan"
)

// ErrUnknownHarness is matched with errors.Is when Lookup finds no adapter.
var ErrUnknownHarness = errors.New("unknown harness")

// Request is what one render is asked for.
type Request struct {
	Pack     model.Pack
	Workflow model.Workflow
	Scope    plan.Scope
	ScopeFS  fs.FS // read-only view rooted at Scope.Base, or nil
}

// PackRequest asks for one pack to be installed, inactive, in one scope.
type PackRequest struct {
	Pack    model.Pack
	Scope   plan.Scope
	ScopeFS fs.FS // read-only view rooted at Scope.Base, or nil
}

// ActivePack is a pack to switch on, with the scope it is installed at.
type ActivePack struct {
	Pack  model.Pack
	Scope plan.Scope
}

// OffPack is a pack to switch off, with the scope it is installed at.
type OffPack struct {
	Name  string
	Scope plan.Scope
}

// ActivationRequest is a composed activation of installed packs at one level.
type ActivationRequest struct {
	Level       string // "global", "project" or "session"
	Scope       plan.Scope
	Profiles    []string
	Packs       []ActivePack
	Off         []OffPack // the caller works these out
	Workflow    model.Workflow
	Actor       string
	Allow       []string
	Deny        []string
	ShellAllow  []string
	SessionName string
}

// Harness turns a request into a plan.
type Harness interface {
	Name() string
	Root(s plan.Scope) string
	Render(c *catalog.Catalog, req Request) (plan.Plan, error)
	// RenderPack installs one pack without switching it on.
	RenderPack(c *catalog.Catalog, req PackRequest) (plan.Plan, error)
	// Registration makes an installed pack known to the harness. It needs no
	// catalog; false means the harness registers nothing.
	Registration(pack string, s plan.Scope) (plan.Plan, bool)
	// RenderActivation switches installed packs on at one level.
	RenderActivation(c *catalog.Catalog, req ActivationRequest) (plan.Plan, error)
	// SessionArgs is what a session plan adds to the harness command line.
	SessionArgs(p plan.Plan) []string
}

// Registry holds the adapters its caller gave it.
type Registry struct {
	byName map[string]Harness
}

// NewRegistry builds a registry; a later adapter with the same name replaces an earlier one.
func NewRegistry(adapters ...Harness) *Registry {
	r := &Registry{byName: map[string]Harness{}}
	for _, a := range adapters {
		r.byName[a.Name()] = a
	}
	return r
}

// Lookup returns the named adapter or an error matching ErrUnknownHarness.
func (r *Registry) Lookup(name string) (Harness, error) {
	h, ok := r.byName[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownHarness, name)
	}
	return h, nil
}

// Names lists the registered adapter names, sorted.
func (r *Registry) Names() []string {
	names := make([]string, 0, len(r.byName))
	for n := range r.byName {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
