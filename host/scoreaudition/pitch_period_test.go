package scoreaudition

import (
	"math"
	"testing"
)

func periodBass(f float64) []float32 {
	return synth(testRate, .4, tone{f, 0}, tone{2 * f, -10}, tone{3 * f, -13}, tone{4 * f, -17})
}

func TestPitchPeriodIndependentOfScore(t *testing.T) {
	track := newSynthTrack(t)
	notes := []synthNote{{40, .1, .19}} // Fewer than six cycles after trimming.
	for _, cents := range []float64{-100, -40, -15, 0, 15, 40, 100} {
		f := noteHz(40) * math.Exp2(cents/1200)
		sig := periodBass(f)
		n := noteAt(t, track.measure(sig, notes, defaultPitchOptions()), 0)
		if n.Skip != "" || n.Period == nil || n.SoundsWritten != (math.Abs(cents) <= 25) || math.Abs(centsBetween(n.Period.Hz, f)) > 1 || n.Period.Correlation < .995 || n.Period.Harmonics < 2 {
			t.Errorf("offset %g cents: %+v, period %+v", cents, n, n.Period)
		}
	}
	opts := defaultPitchOptions()
	opts.Cents = 7
	n := noteAt(t, track.measure(periodBass(noteHz(40)*math.Exp2(15.0/1200)), notes, opts), 0)
	if n.Skip != "" || n.SoundsWritten {
		t.Fatalf("ignored custom threshold: %+v", n)
	}
}

func TestPitchPeriodRejectsWeakEvidence(t *testing.T) {
	track := newSynthTrack(t)
	notes := []synthNote{{40, .1, .19}}
	opts := defaultPitchOptions()
	f := noteHz(40)
	noise := make([]float32, len(periodBass(f)))
	seed := uint32(7)
	for i := range noise {
		seed = 1664525*seed + 1013904223
		noise[i] = float32(int32(seed)) * 1e-10
	}
	changing := periodBass(f)
	copy(changing[testRate*14/100:], periodBass(f * 1.07)[testRate*14/100:])
	for name, sig := range map[string][]float32{
		"noise": noise, "pure": synth(testRate, .4, tone{f, 0}), "one overtone": synth(testRate, .4, tone{f, 0}, tone{f * 2, -12}), "pitch change": changing,
	} {
		n := noteAt(t, track.measure(sig, notes, opts), 0)
		if n.Skip == "" || n.Period != nil || n.SoundsWritten || n.SkipHarmonic != n.Skip || n.SkipLoudest != n.Skip {
			t.Errorf("%s: %+v", name, n)
		}
	}
	for _, spans := range [][]synthNote{
		{{40, .1, .15}}, {{40, .1, .19}, {47, .11, .14}},
	} {
		n := noteAt(t, track.measure(periodBass(f), spans, opts), 0)
		if n.Skip != PitchSkipShort {
			t.Errorf("spans %+v: %+v", spans, n)
		}
	}
	in := track.input(periodBass(f), periodBass(f), notes, opts)
	in.notes.notes[0].slide = true
	r, err := measurePitch(in)
	if err != nil || r.Notes[0].Skip != PitchSkipSlide {
		t.Fatalf("slide: %v, %v", r, err)
	}
}

func TestPitchPeriodNeverBorrowsRelease(t *testing.T) {
	track := newSynthTrack(t)
	sig := periodBass(noteHz(36))
	// A C2 lasting 128 ticks. Its ordinary 60 ms window crosses note-off.
	end := testRate/10 + testRate/15
	notes := []synthNote{{36, .1, float64(end) / testRate}}
	n := noteAt(t, track.measure(sig, notes, defaultPitchOptions()), 0)
	if n.Period == nil || !n.SoundsWritten {
		t.Fatalf("missing periodic pitch: %+v", n)
	}
	copy(sig[end:], periodBass(300)[end:])
	changed := noteAt(t, track.measure(sig, notes, defaultPitchOptions()), 0)
	if changed.Period == nil || *changed.Period != *n.Period || changed.OffsetCents != n.OffsetCents {
		t.Fatalf("borrowed sound: %+v", changed)
	}
	clear(sig[:end])
	silent := noteAt(t, track.measure(sig, notes, defaultPitchOptions()), 0)
	if !silent.NoSound || silent.SoundsWritten || silent.Skip != "" {
		t.Fatalf("next attack hid silence: %+v", silent)
	}
}
