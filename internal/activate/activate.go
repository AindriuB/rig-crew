// Package activate checks an activation and composes it into one pack set.
package activate

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/model"
)

// SteeringFile is one steering file of the set, with its pack and body size.
type SteeringFile struct {
	Pack  string
	Bytes int
	model.Steering
}

// Set is the composed result of the active profiles. Every list is sorted and
// without duplicates; steering is ordered by pack, then as the pack lists it.
type Set struct {
	Profiles    []string
	Packs       []model.Pack
	Workflow    string
	Actor       string
	Allow       []string
	Deny        []string
	ShellAllow  []string
	MinRig      string
	Always      []SteeringFile
	Paths       []SteeringFile
	OnDemand    []SteeringFile
	AlwaysBytes int
}

// lookup is the part of the catalog Compose reads.
type lookup interface {
	Profile(name string) (model.Profile, error)
	Pack(name string) (model.Pack, error)
}

// Compose builds the set for the named profiles: their packs and every pack
// those require. It writes nothing.
func Compose(c *catalog.Catalog, profiles []string) (Set, error) {
	return compose(c, profiles)
}

func compose(c lookup, profiles []string) (Set, error) {
	s := Set{Profiles: sortedUnique(profiles)}
	var queue, named []string
	for _, name := range s.Profiles {
		pr, err := c.Profile(name)
		if err != nil {
			return Set{}, err
		}
		if pr.Workflow != "" {
			named = append(named, pr.Workflow)
		}
		for _, pack := range pr.Packs {
			if _, err := c.Pack(pack); err != nil {
				return Set{}, fmt.Errorf("profile %q: %w", name, err)
			}
		}
		queue = append(queue, pr.Packs...)
	}
	packs := map[string]model.Pack{}
	for i := 0; i < len(queue); i++ {
		if _, ok := packs[queue[i]]; ok {
			continue
		}
		p, err := c.Pack(queue[i])
		if err != nil {
			return Set{}, err
		}
		packs[p.Name] = p
		queue = append(queue, p.Requires...)
	}
	var roles []model.Pack
	for _, name := range sortedUnique(queue) {
		p := packs[name]
		s.add(p)
		if p.IsRole() {
			roles = append(roles, p)
		}
	}
	s.Allow, s.Deny, s.ShellAllow = sortedUnique(s.Allow), sortedUnique(s.Deny), sortedUnique(s.ShellAllow)
	if len(roles) == 1 {
		s.Actor = roles[0].Actor
	}
	if err := checkOverlap(s.Packs); err != nil {
		return Set{}, err
	}
	workflow, err := pickWorkflow(sortedUnique(named), roles)
	if err != nil {
		return Set{}, err
	}
	s.Workflow = workflow
	return s, nil
}

// checkOverlap refuses a deny of one pack that equals or is a whole-word prefix
// of another pack's rig allow or `rig` shell entry, or the reverse.
func checkOverlap(packs []model.Pack) error {
	if o := Overlaps(packs, packs); len(o) > 0 {
		return &o[0]
	}
	return nil
}

// Overlaps lists, by the rule Compose applies, every deny of a pack in denying
// that overlaps an allow of a differently named pack in allowing.
func Overlaps(denying, allowing []model.Pack) []OverlapError {
	var out []OverlapError
	for _, d := range denying {
		for _, a := range allowing {
			if d.Name == a.Name {
				continue
			}
			for _, deny := range d.Rig.Deny {
				for _, allow := range a.Rig.Allow {
					if wordPrefix(deny, allow) || wordPrefix(allow, deny) {
						out = append(out, OverlapError{DenyPack: d.Name, Deny: deny, AllowPack: a.Name, Allow: allow})
					}
				}
				for _, entry := range a.Shell.Allow {
					words := strings.Fields(entry)
					if len(words) == 0 || words[0] != "rig" {
						continue
					}
					// A bare `rig` allows every command, so it overlaps any deny.
					cmd := strings.Join(words[1:], " ")
					if cmd == "" || wordPrefix(deny, cmd) || wordPrefix(cmd, deny) {
						out = append(out, OverlapError{DenyPack: d.Name, Deny: deny, AllowPack: a.Name, Allow: entry})
					}
				}
			}
		}
	}
	return out
}

// wordPrefix reports whether a equals b or is a whole-word prefix of it.
func wordPrefix(a, b string) bool { return a == b || strings.HasPrefix(b, a+" ") }

// pickWorkflow returns the one workflow of the activation: the named one, else
// the only one every role pack lists. Without a role pack, an unnamed one is empty.
func pickWorkflow(named []string, roles []model.Pack) (string, error) {
	if len(named) > 1 {
		return "", &WorkflowError{Workflows: named}
	}
	if len(named) == 1 {
		for _, p := range roles {
			if !slices.Contains(p.Workflows, named[0]) {
				return "", &WorkflowError{Workflows: named, Packs: []string{p.Name}, Lists: [][]string{p.Workflows}}
			}
		}
		return named[0], nil
	}
	if len(roles) == 0 {
		return "", nil
	}
	shared := sortedUnique(roles[0].Workflows)
	for _, p := range roles[1:] {
		shared = slices.DeleteFunc(shared, func(w string) bool { return !slices.Contains(p.Workflows, w) })
	}
	if len(shared) == 1 {
		return shared[0], nil
	}
	e := &WorkflowError{}
	for _, p := range roles {
		e.Packs = append(e.Packs, p.Name)
		e.Lists = append(e.Lists, p.Workflows)
	}
	return "", e
}

// add appends one pack and what it brings.
func (s *Set) add(p model.Pack) {
	s.Packs = append(s.Packs, p)
	s.Allow = append(s.Allow, p.Rig.Allow...)
	s.Deny = append(s.Deny, p.Rig.Deny...)
	s.ShellAllow = append(s.ShellAllow, p.Shell.Allow...)
	if newer(p.MinRig, s.MinRig) {
		s.MinRig = p.MinRig
	}
	for _, st := range p.Steering {
		f := SteeringFile{Pack: p.Name, Bytes: len(st.Body), Steering: st}
		switch st.Load {
		case "always":
			s.Always = append(s.Always, f)
			s.AlwaysBytes += f.Bytes
		case "paths":
			s.Paths = append(s.Paths, f)
		case "on-demand":
			s.OnDemand = append(s.OnDemand, f)
		}
	}
}

// newer reports whether version a is higher than b. Both are x.y.z or empty.
func newer(a, b string) bool {
	return slices.Compare(version(a), version(b)) > 0
}

func version(v string) []int {
	var out []int
	for _, part := range strings.Split(v, ".") {
		n, _ := strconv.Atoi(part) // the catalog has checked the format
		out = append(out, n)
	}
	return out
}

func sortedUnique(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

// OverlapError reports a deny of one pack overlapping an allow of another.
type OverlapError struct{ DenyPack, Deny, AllowPack, Allow string }

func (e *OverlapError) Error() string {
	return fmt.Sprintf("rig deny %q of pack %q overlaps rig allow %q of pack %q", e.Deny, e.DenyPack, e.Allow, e.AllowPack)
}

// WorkflowError reports that no single workflow fits the activation. Workflows
// holds the names the profiles gave; Packs and Lists hold the role packs at
// fault and their workflow lists, index for index.
type WorkflowError struct {
	Workflows []string
	Packs     []string
	Lists     [][]string
}

func (e *WorkflowError) Error() string {
	if len(e.Workflows) > 1 {
		return "the profiles name different workflows: " + strings.Join(e.Workflows, ", ")
	}
	packs := make([]string, len(e.Packs))
	for i, p := range e.Packs {
		packs[i] = fmt.Sprintf("pack %q lists %s", p, strings.Join(e.Lists[i], ", "))
	}
	if len(e.Workflows) == 1 {
		return fmt.Sprintf("workflow %q is not allowed: %s", e.Workflows[0], strings.Join(packs, "; "))
	}
	return "the role packs do not share exactly one workflow, name one in a profile: " + strings.Join(packs, "; ")
}
