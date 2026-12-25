package project

import (
	"fmt"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/voice/keyboard"
)

func TestDXPresets(t *testing.T) {
	for _, tc := range []struct{ name, base string }{{"keys", "fm_ep"}, {"bells", "bell_keys"}, {"bass", "fm_bass"}} {
		t.Run(tc.name, func(t *testing.T) {
			score := func(voice string) string {
				return fmt.Sprintf(`cicada 2
import "std/dx"
track part %s {}
pattern held notes { c4 . }
scene main { part = held }
song { main }
`, voice)
			}
			p, cfg, energy := renderStdTestScore(t, score("dx."+tc.name))
			tr := cfg.Track[0]
			if !p.NeedsKeysEngine() || tr.Kind != engine.VoiceKeys || tr.Keys.Patch != keyboard.ID(tc.base) {
				t.Fatal("wrong engine or parent patch")
			}
			c := tr.Keys.Controls
			var active [6]bool
			for op := range active {
				active[op] = c[3+op*12+11] != 0
			}
			// Walk from each carrier to higher-numbered modulators in matrix order.
			index := 75
			for dst := 0; dst < 5; dst++ {
				for src := dst + 1; src < 6; src++ {
					if c[index] != 0 {
						if src >= 4 {
							t.Errorf("operator %d still connected to %d", src+1, dst+1)
						}
						if active[dst] {
							active[src] = true
						}
					}
					index++
				}
			}
			for op, used := range active {
				if used != (op < 4) || (c[3+op*12+2] != 0) != (op < 4) {
					t.Fatalf("operator %d active=%v level=%g", op+1, used, c[3+op*12+2])
				}
			}
			_, _, baseline := renderStdTestScore(t, score(tc.base))
			if energy == baseline {
				t.Fatalf("preset sounds identical to %s", tc.base)
			}
		})
	}
}
