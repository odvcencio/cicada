package instrument

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/graph"
)

// Check the actual audio, including the anti-alias filter. A map with a
// disconnected axis or a restarted oscillator can still look fine on screen.
func TestSoundMapCornersAndCenter(t *testing.T) {
	for _, p := range Patches() {
		names, ok := p.Corners()
		if !ok {
			continue
		}
		t.Run(p.ID, func(t *testing.T) {
			source, err := p.Source("map_voice")
			if err != nil {
				t.Fatal(err)
			}
			def, err := ParseDeclaration(source)
			if err != nil {
				t.Fatal(err)
			}
			prog, ds := Compile(def)
			if len(ds) > 0 {
				t.Fatal(ds)
			}
			var voices [5]*graph.Voice
			for i, xy := range [][2]string{{"0", "0"}, {"1", "0"}, {"0", "1"}, {"1", "1"}, {"0.5", "0.5"}} {
				g, err := Lower(prog, map[string]string{"blend_x": xy[0], "blend_y": xy[1]})
				if err != nil {
					t.Fatal(err)
				}
				voices[i], err = graph.NewVoice(g, 48000)
				if err != nil {
					t.Fatal(err)
				}
				voices[i].NoteOn(62, 110, false)
			}
			const frames = 12000
			var energy [4]float64
			var diff [4][4]float64
			for n := 0; n < frames; n++ {
				var x [4]float64
				var mean float64
				for i := range x {
					x[i] = float64(voices[i].Next())
					energy[i] += x[i] * x[i]
					mean += x[i] * 0.25
					for j := 0; j < i; j++ {
						d := x[i] - x[j]
						diff[i][j] += d * d
					}
				}
				if got := float64(voices[4].Next()); !(math.Abs(got-mean) < 1e-6) {
					t.Fatalf("frame %d center %v, want %v", n, got, mean)
				}
			}
			for i, name := range names {
				rms := math.Sqrt(energy[i] / frames)
				if name == "" || !(rms > 0.005 && rms < 0.15) {
					t.Errorf("corner %d %q RMS %g", i, name, rms)
				}
				for j := 0; j < i; j++ {
					if math.Sqrt(diff[i][j]/frames) < .001 {
						t.Errorf("%s and %s sound alike", name, names[j])
					}
				}
			}
		})
	}
}
