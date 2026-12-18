package mastercheck

import (
	"bytes"
	"context"
	"math"
	"testing"
)

func TestCompareAttenuatesBothForHeadroom(t *testing.T) {
	a := Report{IntegratedLUFS: ptr(-8.0), TruePeakDBTP: ptr(0.4), CeilingDBTP: -1}
	b := Report{IntegratedLUFS: ptr(-16.0), TruePeakDBTP: ptr(1.0), CeilingDBTP: -1}
	c := Compare(a, b)
	if c.MatchedLUFS == nil || *c.MatchedLUFS != -18 || c.TrimADB != -10 || c.TrimBDB != -2 || *c.IntegratedLU != 8 {
		t.Fatalf("%+v", c)
	}
	c = Compare(b, Report{Silent: true})
	if c.MatchedLUFS != nil || c.TrimADB != -2 || c.TrimBDB != 0 || c.IntegratedLU != nil {
		t.Fatalf("cannot loudness-match silence: %+v", c)
	}
	b.TruePeakDBTP = ptr(-4.0)
	c = Compare(b, a)
	if c.TrimADB != 0 || c.TrimBDB != -8 {
		t.Fatal(c)
	}
}

func TestBandsFindBassCancellationAndKeepMidrange(t *testing.T) {
	for _, rate := range []int{44100, 48000, 96000} {
		samples := make([]float32, 2*rate)
		for i := 0; i < rate; i++ {
			x := 2 * math.Pi * float64(i) / float64(rate)
			bass := .2 * math.Sin(50*x)
			mid := .4 * math.Sin(1000*x)
			samples[2*i], samples[2*i+1] = float32(mid+bass), float32(mid-bass)
		}
		data := wav(rate, 32, 2, true, samples)
		r, err := Analyze(context.Background(), bytes.NewReader(data), -14, -1)
		if err != nil || len(r.Bands) != 6 {
			t.Fatalf("bands at %d: %v %+v", rate, err, r.Bands)
		}
		checkNear(t, "sub share", r.Bands[0].SharePercent, 20, .3)
		checkNear(t, "mid share", r.Bands[3].SharePercent, 80, .3)
		checkNear(t, "mid mono loss", r.Bands[3].MonoLossDB, 0, .01)
		if r.Bands[0].MonoLossDB == nil || *r.Bands[0].MonoLossDB < 30 || !hasWarning(r, "band_mono_loss") || hasWarning(r, "mono_cancellation") {
			t.Fatalf("bass-only cancellation at %d: %+v", rate, r)
		}
		total := 0.0
		for _, b := range r.Bands {
			total += *b.SharePercent
		}
		if math.Abs(total-100) > 1e-8 {
			t.Fatalf("sum %g", total)
		}
		fast, err := Levels(context.Background(), bytes.NewReader(data), -14, -1)
		if err != nil || len(fast.Bands) != 0 || *r.IntegratedLUFS != *fast.IntegratedLUFS || *r.TruePeakDBTP != *fast.TruePeakDBTP {
			t.Fatalf("meter drift: %v", err)
		}
	}
}

func TestSpectrumEdgeTransientsAndSilence(t *testing.T) {
	for _, idx := range []int{-1, 0, 1141, 4095, 10236} {
		samples := make([]float32, 10237*2)
		if idx >= 0 {
			samples[2*idx] = .8
		}
		data := wav(48000, 32, 2, true, samples)
		r, err := Analyze(context.Background(), bytes.NewReader(data), -14, -1)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range r.Bands {
			if idx < 0 {
				if b.SharePercent != nil || b.MonoLossDB != nil {
					t.Fatalf("silent band: %+v", b)
				}
				continue
			}
			checkNear(t, "one channel", b.MonoLossDB, 3.0103, .001)
			if b.SharePercent == nil || *b.SharePercent <= 0 {
				t.Fatalf("missed impulse %d", idx)
			}
		}
	}
}
