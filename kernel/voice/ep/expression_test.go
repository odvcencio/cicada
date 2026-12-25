package ep

import (
	"math"
	"testing"
)

// measuredStrike summarizes a fixed 70 ms strike. UpperPartial is the
// inharmonic high partial relative to the fundamental, the main velocity
// brightness cue in the recorded reference measurements.
type measuredStrike struct {
	energy       float64
	upperPartial float64
}

func measureStrike(t *testing.T, p Params, velocity uint8) measuredStrike {
	t.Helper()
	i, err := New(48000, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := i.NoteOn(62, velocity); err != nil {
		t.Fatal(err)
	}
	const frames = 12000
	pcm := make([]float64, frames)
	var energy float64
	for frame := range pcm {
		l, r := i.NextStereo()
		if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
			t.Fatalf("nonfinite output at frame %d", frame)
		}
		mono := float64(float32(float32(l+r) * .5))
		pcm[frame] = mono
		energy += mono * mono
	}
	f0 := 440 * math.Exp2(float64(62-69)/12)
	fundamental := epPartial(pcm, f0, .01, .07)
	upper := epPartial(pcm, 6.267*f0, .01, .07)
	if fundamental == 0 || math.IsNaN(upper) || math.IsInf(upper, 0) {
		t.Fatal("invalid partial measurement")
	}
	return measuredStrike{energy: energy, upperPartial: upper / fundamental}
}

func TestMeasuredVelocityResponseSoftHard(t *testing.T) {
	for _, model := range []struct {
		name  string
		patch string
	}{
		{name: "tine", patch: "tine_ep_expressive"},
		{name: "reed", patch: "reed_ep_expressive"},
	} {
		t.Run(model.name, func(t *testing.T) {
			p, err := Patch(model.patch)
			if err != nil {
				t.Fatal(err)
			}
			if p.VelocityResponse != VelocityResponseMeasured {
				t.Fatalf("patch response = %d", p.VelocityResponse)
			}
			soft := measureStrike(t, p, 25)
			hard := measureStrike(t, p, 120)
			if hard.energy <= soft.energy {
				t.Fatalf("hard strike energy %g <= soft %g", hard.energy, soft.energy)
			}
			if hard.upperPartial <= soft.upperPartial*1.1 {
				t.Fatalf("hard upper partial %g did not brighten over soft %g", hard.upperPartial, soft.upperPartial)
			}
			// Same model and events produce identical measured values.
			if again := measureStrike(t, p, 120); again != hard {
				t.Fatalf("hard strike is not deterministic: got %+v, want %+v", again, hard)
			}
		})
	}
}

func TestMeasuredVelocityResponseIsOptIn(t *testing.T) {
	for _, name := range []string{"tine_ep", "reed_ep"} {
		p, err := Patch(name)
		if err != nil {
			t.Fatal(err)
		}
		if p.VelocityResponse != VelocityResponseDefault {
			t.Fatalf("%s changed its default response", name)
		}
	}
	for _, name := range []string{"tine_ep_expressive", "reed_ep_expressive"} {
		p, err := Patch(name)
		if err != nil {
			t.Fatal(err)
		}
		p.VelocityResponse = VelocityResponseDefault
		legacy, err := New(48000, p)
		if err != nil {
			t.Fatal(err)
		}
		baseline := DefaultParams()
		if name == "reed_ep_expressive" {
			baseline, _ = Patch("reed_ep")
		}
		want, err := New(48000, baseline)
		if err != nil {
			t.Fatal(err)
		}
		if err := legacy.NoteOn(62, 88); err != nil {
			t.Fatal(err)
		}
		if err := want.NoteOn(62, 88); err != nil {
			t.Fatal(err)
		}
		for frame := 0; frame < 1024; frame++ {
			ll, lr := legacy.NextStereo()
			wl, wr := want.NextStereo()
			if math.Float32bits(ll) != math.Float32bits(wl) || math.Float32bits(lr) != math.Float32bits(wr) {
				t.Fatalf("%s default response changed output at frame %d", name, frame)
			}
		}
	}
}
