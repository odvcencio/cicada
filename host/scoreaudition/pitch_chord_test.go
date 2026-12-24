package scoreaudition

import (
	"math"
	"testing"
)

func TestPitchChordTracksIndependentFundamentals(t *testing.T) {
	s := newSynthTrack(t)
	notes := []synthNote{{55, .1, .18}, {60, .1, .18}, {64, .1, .18}}
	for _, cents := range []float64{-50, 0, 50} {
		sig := synth(testRate, .4, tone{noteHz(55) * math.Exp2(cents/1200), -8}, tone{noteHz(60), -3}, tone{noteHz(64), 0})
		n := noteAt(t, s.measure(sig, notes, defaultPitchOptions()), 0)
		if n.Skip != "" || !n.ShortWindow || n.Chord == nil || n.SoundsWritten != (cents == 0) || math.Abs(n.OffsetCents-cents) > 4 {
			t.Errorf("%g cents: %+v", cents, n)
		}
	}
}

func TestPitchChordRejectsAmbiguousWindows(t *testing.T) {
	s := newSynthTrack(t)
	opts := defaultPitchOptions()
	root, third := noteHz(55), noteHz(59)
	notes := []synthNote{{55, .1, .18}, {59, .1, .18}}
	sig := synth(testRate, .4, tone{root, 0}, tone{third, -2})
	release := synth(testRate, .4, tone{third, 0})
	addTone(release, .181, .4, tone{root, 0})
	moving := synth(testRate, .4, tone{third, 0})
	addTone(moving, .1, .14, tone{root, 0})
	addTone(moving, .14, .18, tone{root * 1.08, 0})
	for _, tc := range []struct {
		name    string
		samples []float32
		notes   []synthNote
		index   int
	}{
		{"missing", synth(testRate, .4, tone{third, 0}), notes, 0},
		{"release", release, notes, 0},
		{"unstable", moving, notes, 0},
		{"unison", sig, []synthNote{{55, .1, .18}, {55, .1, .18}}, 0},
		{"octave", synth(testRate, .4, tone{root, 0}, tone{2 * root, 0}), []synthNote{{55, .1, .18}, {67, .1, .18}}, 0},
		{"close", sig, []synthNote{{55, .1, .18}, {56, .1, .18}}, 0},
		{"different gates", sig, []synthNote{{55, .1, .18}, {59, .1, .16}}, 0},
		{"ringing octave", sig, []synthNote{{67, .01, .07}, {55, .1, .18}, {59, .1, .18}}, 1},
	} {
		n := noteAt(t, s.measure(tc.samples, tc.notes, opts), tc.index)
		if n.Skip == "" || n.Chord != nil {
			t.Errorf("%s: %+v", tc.name, n)
		}
	}
	in := s.input(sig, sig, notes, opts)
	in.notes.notes[1].slide = true
	report, err := measurePitch(in)
	if err != nil || report.Notes[0].Skip == "" {
		t.Fatalf("slide: %v, %v", report, err)
	}
}
