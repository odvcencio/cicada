package render

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/project"
)

// Check the mix before normalization. A patch with phase cancellation can
// be loud at both ends and almost vanish halfway through a sweep.
func TestPaletteMorphBalance(t *testing.T) {
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	pin, err := os.ReadFile("../examples/std-palette/cicada.sum")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"hairline", "bellows", "kiln", "relay", "undertow", "veil"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "cicada.sum"), pin, 0644); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "main.cicada")
			notes := "d4 - - - - . f4 . a4 - - . g4 . d4 ."
			if name == "undertow" {
				notes = strings.ReplaceAll(notes, "4", "2")
			}
			var first []float32
			lo, hi := math.Inf(1), 0.0
			for _, m := range []string{"0", "0.5", "1"} {
				source := fmt.Sprintf(`cicada 2
import "std/palette"
tempo 98
seed 314
track lead palette.%s { morph = %s colour = 0.7 motion = 0.4 release = 240ms }
pattern line notes steps = 16 { %s }
scene main { lead = line }
song { main }
`, name, m, notes)
				if err := os.WriteFile(path, []byte(source), 0644); err != nil {
					t.Fatal(err)
				}
				score, ds, err := project.LoadScore(path, nil)
				if err != nil || len(ds) != 0 {
					t.Fatalf("%v %v", err, ds)
				}
				pcm := renderFloats(t, score, .3)
				var power, difference float64
				for i, v := range pcm {
					if !(v > -1 && v < 1) {
						t.Fatalf("morph %s: invalid level %v", m, v)
					}
					power += float64(v) * float64(v)
					if first != nil {
						d := float64(v - first[i])
						difference += d * d
					}
				}
				if !(power > 1e-6) || first != nil && difference < .001*power {
					t.Fatalf("morph %s: silent or unchanged", m)
				}
				if first == nil {
					first = pcm
				}
				lo, hi = min(lo, power), max(hi, power)
			}
			span := 10 * math.Log10(hi/lo)
			t.Logf("raw RMS span %.2f dB", span)
			if span > 3 {
				t.Fatalf("morph changed the level by %.2f dB", span)
			}
		})
	}
}
