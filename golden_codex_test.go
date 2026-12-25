package crew

import (
	"testing"

	"github.com/AindriuB/rig-crew/internal/catalog"
	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/harness/codex"
)

// Packs with agents are refused, so they have no golden.
func TestGolden_CodexPackInstalls(t *testing.T) {
	c, err := catalog.Load(Content(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, pack := range c.Packs() {
		if len(pack.Agents) > 0 {
			continue
		}
		p, err := codex.New().RenderPack(c, harness.PackRequest{Pack: pack, Home: goldenHome})
		if err != nil {
			t.Fatalf("%s: %v", pack.Name, err)
		}
		checkGolden(t, dump(p), "codex", pack.Name, "install-global.txt")
	}
}
