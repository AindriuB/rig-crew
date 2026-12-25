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

// PackRequest asks for one pack to be installed, inactive, in the home folder.
type PackRequest struct {
	Pack   model.Pack
	Home   string
	HomeFS fs.FS // read-only view rooted at Home, or nil
}

// Traits is what the command layer needs to know about a harness.
type Traits struct {
	EnforcesDenies bool // denies are enforced
	// CopiesPacks: an activation holds copies of the installed pack, so it can
	// go out of date at any level and a session needs one.
	CopiesPacks        bool
	RoleInstallClashes bool // an old install --role writes the same folders as an activation
}

// Folder is a read-only view rooted at Path.
type Folder struct {
	Path string
	FS   fs.FS
}

// Active is a recorded global or project activation.
type Active struct {
	Level, Project  string
	Profiles, Packs []string
	Files           []string // absolute paths
}

// ActivationRequest is a composed activation of installed packs at one level.
type ActivationRequest struct {
	Level       string // "global", "project" or "session"
	Scope       plan.Scope
	Profiles    []string
	Packs       []model.Pack
	Off         []string // names of packs to turn off; the caller works these out
	Workflow    model.Workflow
	Actor       string
	Allow       []string
	Deny        []string
	ShellAllow  []string
	SessionName string

	HomeFS fs.FS // read-only view rooted at Scope.Home
	// Folders goes from the session's folder, or the project, up to the
	// repository root; it is empty for a global activation.
	Folders             []Folder
	Above               []Active // every other global and project activation of the harness
	Args                []string // the user's own arguments to a session
	ReplaceInstructions bool
	Getenv              func(string) string
}

// Harness turns a request into a plan.
type Harness interface {
	Name() string
	Traits() Traits
	// ActivationOwner is the manifest record of an activation at the global or
	// project level.
	ActivationOwner(level string) string
	// SessionDir is the folder the session will work in, read from the user's
	// own arguments, else cwd.
	SessionDir(args []string, cwd string) (string, error)
	Root(s plan.Scope) string
	Render(c *catalog.Catalog, req Request) (plan.Plan, error)
	// RenderPack installs one pack without switching it on.
	RenderPack(c *catalog.Catalog, req PackRequest) (plan.Plan, error)
	// Registration makes an installed pack known to the harness. It needs no
	// catalog; false means the harness registers nothing.
	Registration(pack, home string) (plan.Plan, bool)
	// RenderActivation switches installed packs on at one level.
	RenderActivation(c *catalog.Catalog, req ActivationRequest) (plan.Plan, error)
	// SessionArgs is the whole argument list after the command name, so an
	// adapter can replace one of the user's arguments (req.Args). It refuses
	// those that would undo the plan.
	SessionArgs(p plan.Plan, req ActivationRequest) ([]string, error)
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
