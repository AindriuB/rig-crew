package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/frontmatter"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/model"
	"github.com/AindriuB/rig-crew/internal/plan"
)

const (
	stateDir = ".rig-crew"
	// Claude Code cuts longer SessionStart output to a path and a preview.
	hookOutputLimit = 10_000
	hooksJSON       = `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"cat \"${CLAUDE_PLUGIN_ROOT}/steering.md\""}]}]}}` + "\n"
)

// marketplace names one install of a pack. A project's name carries a hash of
// its path, because every registration shares the user settings.
func marketplace(pack string, s plan.Scope) string {
	if s.Global {
		return "rig-crew-" + pack
	}
	sum := sha256.Sum256([]byte(filepath.ToSlash(s.Base)))
	return "rig-crew-" + pack + "-" + hex.EncodeToString(sum[:4])
}

func marketplaceRoot(s plan.Scope) string { return filepath.Join(s.Base, stateDir, "claude") }

type marketplaceSource struct {
	Source struct {
		Source string `json:"source"`
		Path   string `json:"path"`
	} `json:"source"`
}

// knownMarketplace is the extraKnownMarketplaces value for one install.
func knownMarketplace(pack string, s plan.Scope) marketplaceSource {
	var m marketplaceSource
	m.Source.Source = "directory"
	m.Source.Path = filepath.Join(marketplaceRoot(s), pack)
	return m
}

// encodeJSON is compact JSON with a final newline and no HTML escaping.
func encodeJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// RenderPack writes one pack as a plugin in its own local marketplace. It
// writes no settings, so the plugin stays disabled.
func (h *Harness) RenderPack(c *catalog.Catalog, req harness.PackRequest) (plan.Plan, error) {
	pack := req.Pack
	root := marketplaceRoot(req.Scope)
	p := plan.Plan{
		Harness: h.Name(), Role: pack.Name, Owner: "pack:" + pack.Name + ":claude",
		StateDir: filepath.Join(req.Scope.Base, stateDir), Scope: req.Scope, Root: root,
	}
	hfs, err := c.HarnessFS("claude")
	if err != nil {
		return plan.Plan{}, err
	}
	models, err := readModels(hfs)
	if err != nil {
		return plan.Plan{}, err
	}
	pins, err := readPins(req.ScopeFS)
	if err != nil {
		return plan.Plan{}, err
	}

	mkt := filepath.Join(root, pack.Name)
	plugin := filepath.Join(mkt, "plugins", pack.Name)
	add := func(dir, rel string, data []byte) {
		p.Files = append(p.Files, plan.File{Path: filepath.Join(dir, filepath.FromSlash(rel)), Data: data})
	}

	type entry struct {
		Name        string `json:"name"`
		Source      string `json:"source"`
		Description string `json:"description"`
	}
	type owner struct {
		Name string `json:"name"`
	}
	data, err := encodeJSON(struct {
		Name    string  `json:"name"`
		Owner   owner   `json:"owner"`
		Plugins []entry `json:"plugins"`
	}{marketplace(pack.Name, req.Scope), owner{"rig-crew"}, []entry{{pack.Name, "./plugins/" + pack.Name, pack.Description}}})
	if err != nil {
		return plan.Plan{}, err
	}
	add(mkt, ".claude-plugin/marketplace.json", data)
	data, err = encodeJSON(struct {
		Name        string `json:"name"`
		Version     string `json:"version"`
		Description string `json:"description"`
	}{pack.Name, "0.0.1", pack.Description})
	if err != nil {
		return plan.Plan{}, err
	}
	add(plugin, ".claude-plugin/plugin.json", data)

	for _, agent := range pack.Agents {
		data, err := renderAgent(c, hfs, models, pins, agent)
		if err != nil {
			return plan.Plan{}, err
		}
		add(plugin, "agents/"+agent+".md", data)
	}
	p.Reports = unknownPinReports(c, pins)

	skills := append(slices.Clone(pack.Skills), c.LocalSkills(pack.Name)...)
	slices.Sort(skills)
	for _, name := range slices.Compact(skills) {
		sk, err := c.Skill(name)
		if err != nil {
			return plan.Plan{}, err
		}
		for _, f := range sk.Files {
			add(plugin, "skills/"+name+"/"+f.Path, f.Data)
		}
	}
	for _, st := range pack.Steering {
		if st.Load != "always" {
			name := strings.TrimSuffix(st.File, path.Ext(st.File))
			add(plugin, "skills/"+name+"/SKILL.md", steeringSkill(name, st))
		}
	}
	if always := pack.AlwaysSteering(); always != "" {
		add(plugin, "steering.md", []byte(always))
		add(plugin, "hooks/hooks.json", []byte(hooksJSON))
		if utf8.RuneCountInString(always) > hookOutputLimit {
			p.Reports = append(p.Reports, plan.Report{
				Code:    "always-steering-truncated",
				Message: fmt.Sprintf("pack %q: always steering is over 10,000 characters, so Claude Code passes on only a file path and a preview", pack.Name),
			})
		}
	}
	sortFiles(p.Files)
	return p, nil
}

func steeringSkill(name string, st model.Steering) []byte {
	return frontmatter.Format([]frontmatter.Field{
		{Key: "name", Value: name},
		{Key: "description", Value: st.Description, Quoted: true},
	}, st.Body)
}

func sortFiles(files []plan.File) {
	sort.SliceStable(files, func(i, j int) bool { return filepath.ToSlash(files[i].Path) < filepath.ToSlash(files[j].Path) })
}

func unknownPinReports(c *catalog.Catalog, pins map[string]*string) []plan.Report {
	known := map[string]bool{}
	for _, r := range c.Packs() {
		for _, a := range r.Agents {
			known[a] = true
		}
	}
	var unknown []string
	for a := range pins {
		if !known[a] {
			unknown = append(unknown, a)
		}
	}
	sort.Strings(unknown)
	var out []plan.Report
	for _, a := range unknown {
		out = append(out, plan.Report{
			Code:    "model-pin-unknown-agent",
			Message: fmt.Sprintf("%s pins a model for %q, which no role has as an agent", pinsFile, a),
		})
	}
	return out
}

// Registration adds the pack's marketplace to the user settings and enables
// nothing.
func (h *Harness) Registration(pack string, s plan.Scope) (plan.Plan, bool) {
	name := marketplace(pack, s)
	root := filepath.Join(s.Home, ".claude")
	// Marshalling two strings cannot fail.
	raw, _ := json.Marshal(knownMarketplace(pack, s))
	return plan.Plan{
		Harness: h.Name(), Role: pack, Owner: "registration:" + name + ":claude",
		StateDir: filepath.Join(s.Home, stateDir),
		Scope:    plan.Scope{Global: true, Base: s.Home, Home: s.Home},
		Root:     root,
		Merges: []plan.JSONMerge{{
			Path: filepath.Join(root, "settings.json"),
			Set:  []plan.Entry{{Key: []string{"extraKnownMarketplaces", name}, Raw: raw}},
		}},
	}, true
}
