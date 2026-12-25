package edit_test

import (
	"fmt"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"math"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
)

func TestRhythmFX(t *testing.T) {
	for _, tc := range []struct{ effect, rate, key, decl, route string }{
		{"duck", "", "kick", "fx motion comp", "sidechain = kick"},
		{"gate", "1/8T", "", "contour motion { period = 1/8T", "mod motion -> bass.level depth = 36dB add"},
		{"tremolo", "1/4", "", "@1/2 -1 smooth @1 0 smooth", "mod motion -> bass.level depth = 9dB add"},
		{"autopan", "2bars", "", "lfo motion { wave = sine rate = 2bars", "mod motion -> bass.pan depth = 0.75 add"},
	} {
		t.Run(tc.effect, func(t *testing.T) {
			in := &edits.RhythmFX{Effect: tc.effect, Name: "motion", Track: "bass", Rate: tc.rate, Sidechain: tc.key}
			result, err := applyProjectIntents(t, compEditScore, in)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{tc.decl, tc.route} {
				if !strings.Contains(string(result.Source), want) {
					t.Fatalf("missing %q: %s", want, result.Source)
				}
			}
			if _, err := applyProjectIntents(t, string(result.Source), in); err == nil {
				t.Error("duplicate accepted")
			}
		})
	}
}

func TestRhythmFXRejectsInvalidSettings(t *testing.T) {
	for _, tc := range []struct{ effect, track, rate, depth, key string }{
		{"duck", "bass", "", "", "bass"}, {"duck", "bass", "", "", "ghost"}, {"duck", "bass", "1/4", "", "kick"},
		{"gate", "bass", "5Hz", "", ""}, {"gate", "bass", "1/8", "-3dB", ""}, {"gate", "bass", "1/8", "0.3", ""},
		{"tremolo", "bass", "1/8", "1dB", "kick"}, {"tremolo", "bass", "1/8 } #", "", ""},
		{"autopan", "ghost", "1/4", "", ""}, {"autopan", "bass", "1/4", "3dB", ""}, {"autopan", "bass", "1/4", "1.1", ""},
	} {
		_, err := applyProjectIntents(t, compEditScore, &edits.RhythmFX{Effect: tc.effect, Name: "motion", Track: tc.track, Rate: tc.rate, Depth: tc.depth, Sidechain: tc.key})
		if err == nil {
			t.Errorf("accepted %+v", tc)
		}
	}
}

// Measure the edited score in the playback engine, including the open and
// closed halves of a gate and the direction of the pan on successive beats.
func TestRhythmFXFollowsTempo(t *testing.T) {
	for _, bpm := range []int{90, 150} {
		for _, effect := range []string{"gate", "tremolo", "autopan"} {
			t.Run(fmt.Sprintf("%s-%d", effect, bpm), func(t *testing.T) {
				source := fmt.Sprintf(`cicada 2
tempo %d
instrument steady { voice mono { out = sine(pitch) * 0.2 } }
track tone steady {}
pattern held notes steps=4 step=1/4 { a4 - - - }
scene main { tone = held }
song { main }
`, bpm)
				result, err := applyProjectIntents(t, source, &edits.RhythmFX{Track: "tone", Effect: effect, Name: "move", Rate: "1/4"})
				if err != nil {
					t.Fatal(err)
				}
				score, diags := notation.Parse(result.Source)
				if score == nil {
					t.Fatal(diags)
				}
				p, diags := project.FromScore(score)
				if p == nil {
					t.Fatal(diags)
				}
				cfg, err := project.CompileEngine(p, 48000, 128)
				if err != nil {
					t.Fatal(err)
				}
				eng, err := engine.New(cfg)
				if err != nil {
					t.Fatal(err)
				}
				if !eng.Push(cmd.Command{Op: cmd.OpPlay, Track: 255}) {
					t.Fatal("play rejected")
				}
				period := 48000 * 60 / bpm
				left, right := make([]float32, period*3), make([]float32, period*3)
				for i := 0; i < len(left); i += 128 {
					eng.Render(left[i:i+128], right[i:i+128])
				}
				rms := func(samples []float32, percent int) float64 {
					start := period * percent / 100
					sum := 0.0
					for _, s := range samples[start : start+period/20] {
						sum += float64(s) * float64(s)
					}
					return math.Sqrt(sum / float64(period/20))
				}
				for _, beat := range []int{100, 200} {
					switch effect {
					case "gate":
						open, closed := rms(left, beat+20), rms(left, beat+70)
						if !(open > 0.001 && closed < open*0.03) {
							t.Fatalf("gate open %g closed %g", open, closed)
						}
					case "tremolo":
						top, bottom := rms(left, beat+1), rms(left, beat+48)
						if !(top > 0.001 && bottom < top*0.46 && bottom > top*0.30) {
							t.Fatalf("tremolo peak %g trough %g", top, bottom)
						}
					case "autopan":
						a, b := rms(left, beat+23)-rms(right, beat+23), rms(left, beat+73)-rms(right, beat+73)
						if !(a*b < 0 && math.Abs(a) > 0.01 && math.Abs(b) > 0.01) {
							t.Fatalf("pan differences %g and %g", a, b)
						}
					}
				}
			})
		}
	}
}
