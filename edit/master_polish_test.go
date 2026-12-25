package edit_test

import (
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"math"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
)

func TestMasterPolish(t *testing.T) {
	in := &edits.MasterPolish{Name: "finish"}
	for _, existing := range []string{"", "fx trim eq {}\nfx safe limiter {}\nmaster { insert = trim -> safe }\n"} {
		result, err := applyProjectIntents(t, compEditScore+existing, in)
		if err != nil {
			t.Fatal(err)
		}
		chain := "finish_bands -> finish_exciter -> finish_width"
		if existing != "" {
			chain = "trim -> " + chain + " -> safe"
		}
		for _, want := range []string{"insert = " + chain, "fx finish_bands multiband", "upward = 0", "mode = exciter", "bass_mono = 120Hz", "mono_guard = 3dB"} {
			if !strings.Contains(string(result.Source), want) {
				t.Fatalf("missing %q: %s", want, result.Source)
			}
		}
		if _, err := applyProjectIntents(t, string(result.Source), in); err == nil {
			t.Fatal("duplicate accepted")
		}
	}
	for _, name := range []string{"", strings.Repeat("a", 57), "bad name"} {
		if _, err := applyProjectIntents(t, compEditScore, &edits.MasterPolish{Name: name}); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}

func TestMasterPolishAudio(t *testing.T) {
	result, err := applyProjectIntents(t, compEditScore+"fx safe limiter {}\nmaster { insert = safe }\n", &edits.MasterPolish{Name: "finish"})
	if err != nil {
		t.Fatal(err)
	}
	score, ds := notation.Parse(result.Source)
	if score == nil {
		t.Fatal(ds)
	}
	p, ds := project.FromScore(score)
	if p == nil {
		t.Fatal(ds)
	}
	if project.MasterExportGainPoint(p) != project.GainBeforeLastLimiter {
		t.Fatal("lost pre-limiter gain point")
	}
	for _, rate := range []int{44100, 48000, 96000} {
		chain, err := project.PrepareMaster(p, rate)
		if err != nil {
			t.Fatal(err)
		}
		render := func() (frames [4096][2]float32) {
			energy := 0.0
			for i := range frames {
				x := float32(.15 * math.Sin(2*math.Pi*4000*float64(i)/float64(rate)))
				l, r := chain.Process(x, x)
				if l != r || chain.Fault() || math.Abs(float64(l)) > 1 {
					t.Fatalf("rate %d frame %d: %g %g", rate, i, l, r)
				}
				frames[i] = [2]float32{l, r}
				energy += float64(l) * float64(l)
			}
			if !(energy > 0.1) {
				t.Fatalf("silent output at %d", rate)
			}
			return
		}
		first := render()
		chain.Reset()
		if first != render() {
			t.Fatalf("master reset changed samples at %d", rate)
		}
	}
}
