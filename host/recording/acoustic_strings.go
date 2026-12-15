package recording

import (
	"fmt"
	"strings"
)

// Each section draws from the same pinned takes as its single-technique
// instruments. The map changes at note-on, while prior notes ring out in
// the same voice pool. No keys are reserved for switching techniques.
func buildOrchestralStrings(sound AcousticSound, read func(acousticSource) ([]byte, error)) (*Pack, error) {
	out := &Pack{Manifest: newManifest(sound.ID, sound.Name+" · "+acousticCredit), Files: make(map[string][]byte)}
	groupOffset := 0
	for _, part := range []string{"section", "pizzicato", "spiccato", "tremolo"} {
		p, err := prepareAcoustic(sound.section+"_"+part, read)
		if err != nil {
			return nil, err
		}
		if part == "section" {
			out.Manifest.Config = p.Manifest.Config
		}
		for _, asset := range p.Manifest.Assets {
			path := asset.Path
			asset.ID, asset.Path = part+"_"+asset.ID, part+"_"+path
			out.Files[asset.Path] = p.Files[path]
			out.Manifest.Assets = append(out.Manifest.Assets, asset)
		}
		last := groupOffset
		for _, z := range p.Manifest.Zones {
			if part != "section" {
				z.Articulation = part
			}
			z.Asset = part+"_"+z.Asset
			z.Group += groupOffset
			last = max(last, z.Group)
			// Blend neighbouring dynamic layers continuously through the
			// middle of the keyboard's velocity range.
			z.VelocityLow, z.VelocityHigh = 1, 127
			out.Manifest.Zones = append(out.Manifest.Zones, z)
		}
		groupOffset = last
	}
	return finishAcoustic(out, sound, sound.low+12)
}

func (p *Pack) stringStarter(root int) string {
	var s strings.Builder
	fmt.Fprintf(&s, "cicada 2\n\ntempo 96\n\n%s\ntrack strings %s { level = -6dB }\n\n", p.Source("manifest.json", root), p.Manifest.ID)
	s.WriteString("pattern strokes performance length = 7680ticks {\n")
	for i, part := range []string{"", "legato", "pizzicato", "pizzicato", "spiccato", "spiccato", "tremolo"} {
		duration := []int{970, 810, 440, 440, 390, 390, 1790}[i]
		pitch := root + []int{0, 3, 7, 7, 5, 3, 0}[i]
		fmt.Fprintf(&s, "  note %d at = %dticks length = %dticks velocity = %d", pitch, 960*i, duration, []int{78, 82, 89, 69, 78, 73, 92}[i])
		if part != "" {
			fmt.Fprintf(&s, " articulation = %s", part)
		}
		s.WriteString(";\n")
	}
	s.WriteString("}\n\narrange { place example strings strokes { at = @1.1.1 length = 2bars } }\n")
	return s.String()
}
