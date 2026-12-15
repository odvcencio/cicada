package recording

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/kernel/voice/sample"
)

// The other players share the lead player's WAVs, but each has a separate
// voice pool, tuning, entrance and take selection. All three can read one
// pattern, so editing the melody never requires editing copies of the notes.
func (p *Pack) addSection(players, root int) error {
	if players != 2 && players != 3 {
		return fmt.Errorf("recorded section needs two or three players")
	}
	// A containing song can have an explicit source list. Give both starters
	// their own project root so they resolve the sibling manifests.
	p.Files["cicada.mod"] = []byte("project " + p.Manifest.ID + "\ncicada 2\n")
	var declarations, tracks, scene strings.Builder
	for i := 0; i < players; i++ {
		file, pin, id := "manifest.json", p.Pin, p.Manifest.ID
		if i > 0 {
			m := companion(p.Manifest, i)
			data, err := json.MarshalIndent(m, "", "  ")
			if err != nil {
				return err
			}
			data = append(data, '\n')
			if _, err := instrumentpack.DecodeManifest(data); err != nil {
				return err
			}
			file, pin, id = fmt.Sprintf("player%d.json", i+1), Digest(data), m.ID
			p.Files[file] = data
		}
		fmt.Fprintf(&declarations, "sampler %s { pack = %q sha256 = %q root = %s voices = 12 }\n", id, file, pin, NoteName(root))
		pan := []float64{0, -.42, .42}[i]
		if players == 2 {
			pan = []float64{-.3, .3}[i]
		}
		fmt.Fprintf(&tracks, "track chair%d %s { level = -6dB pan = %g }\n", i+1, id, pan)
		fmt.Fprintf(&scene, "  chair%d = call\n", i+1)
	}
	note := NoteName(root)
	p.Files["section.cicada"] = []byte(fmt.Sprintf(`cicada 2
%s
%s
pattern call notes {
  step = 1/8
  gate = 84%%
  %[3]s - . %[3]s %[3]s . %[3]s -
  velocity: 108 . . 76 96 . 115 .
}
scene main {
%[4]s}
song { main*2 }
`, declarations.String(), tracks.String(), note, scene.String()))
	return nil
}

func companion(lead Manifest, index int) Manifest {
	m := lead
	m.Zones = slices.Clone(lead.Zones)
	m.ID = fmt.Sprintf("%s_player%d", lead.ID, index+1)
	// The seed follows the instrument rather than the order of its tracks.
	seed := uint64(6547 + index*971)
	for _, c := range lead.ID {
		seed += uint64(c)
	}
	m.Config.Humanize = sample.Humanize{Seed: seed, DelayMS: 21, Velocity: 5, Cents: 3.5}
	if index == 1 {
		m.Config.TuneCents = -6
		if lead.ID == "marching_battery" {
			m.Config.TuneCents = 195
			m.Config.Humanize.DelayMS = 11
			m.Config.Humanize.Cents = 20
		}
		for i, z := range lead.Zones {
			m.Zones[i].Position = z.Count - 1 - z.Position
		}
		return m
	}

	// Use the next softer performance at the written velocity. Keep its own
	// tuning, trim and loop points, and the lead map's velocity boundaries.
	m.Config.TuneCents = 7.5
	for i, z := range lead.Zones {
		for j := i - 1; j >= 0 && lead.Zones[j].Group == z.Group; j-- {
			soft := lead.Zones[j]
			if soft.Position != z.Position || soft.Layer >= z.Layer {
				continue
			}
			soft.Layer, soft.VelocityLow, soft.VelocityHigh = z.Layer, z.VelocityLow, z.VelocityHigh
			soft.Gain = min(16, soft.Gain*1.28)
			m.Zones[i] = soft
			break
		}
	}
	return m
}
