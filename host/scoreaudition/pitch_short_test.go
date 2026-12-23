package scoreaudition

import (
	"math"
	"testing"
)

func TestPitchShortSolo(t *testing.T) {
	s := newSynthTrack(t)
	opts := defaultPitchOptions()
	notes := []synthNote{{33, 0.10, 0.31}} // A1, about ten cycles after trimming.
	for _, cents := range []float64{0, 20, -20, 35, -35, 100} {
		freq := 55 * math.Exp2(cents/1200)
		n := noteAt(t, s.measure(synth(testRate, 0.5, tone{freq, 0}, tone{freq * 2, -8}), notes, opts), 0)
		if !n.ShortWindow || n.Skip != "" || n.SoundsWritten != (math.Abs(cents) <= opts.Cents) {
			t.Errorf("%g cents, got %+v", cents, n)
		}
	}
	opts.Cents = 7
	n := noteAt(t, s.measure(synth(testRate, 0.5, tone{55 * math.Exp2(12.0/1200), 0}), notes, opts), 0)
	if !n.ShortWindow || n.SoundsWritten {
		t.Errorf("custom threshold: %+v", n)
	}
}

func TestPitchShortNeedsStableIsolatedSignal(t *testing.T) {
	s := newSynthTrack(t)
	opts := defaultPitchOptions()
	notes := []synthNote{{33, 0.10, 0.31}}
	changing := synth(testRate, 0.5)
	addTone(changing, 0, 0.20, tone{51, 0})
	addTone(changing, 0.20, 0.5, tone{59, 0})
	n := noteAt(t, s.measure(changing, notes, opts), 0)
	if n.Skip != PitchSkipUnstable || n.ShortWindow || n.SkipLoudest != n.Skip || n.SkipHarmonic != n.Skip {
		t.Errorf("unstable: %+v", n)
	}
	stable := synth(testRate, 0.5, tone{55, 0})
	n = noteAt(t, s.measure(stable, append(notes, synthNote{45, .14, .19}), opts), 0)
	if n.Skip != PitchSkipShort {
		t.Errorf("overlap: %+v", n)
	}
	n = noteAt(t, s.measure(stable, []synthNote{{33, .10, .24}}, opts), 0)
	if n.Skip != PitchSkipShort {
		t.Errorf("insufficient cycles: %+v", n)
	}
	n = noteAt(t, s.measure(synth(testRate, 0.5), notes, opts), 0)
	if !n.NoSound || n.Skip != "" || n.SoundsWritten {
		t.Errorf("silence: %+v", n)
	}
}

func TestPitchHoldIncludesTrim(t *testing.T) {
	for _, rate := range []int{8000, 22050, 44100, 48000, 88200, 96000, 192000} {
		for midi := 21; midi <= 96; midi++ {
			hz := noteHz(midi)
			ms := PitchHoldMillis(round2(hz))
			w0, w1 := pitchWindow(0, ms*rate/1000, rate, hz)
			if hz*float64(w1-w0)/float64(rate) < PitchMinCycles {
				t.Errorf("%d Hz MIDI %d: advice %d ms too short", rate, midi, ms)
			}
		}
	}
}
