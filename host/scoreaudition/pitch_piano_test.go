package scoreaudition

import (
	"slices"
	"testing"

	"m31labs.dev/cicada/kernel/voice/piano"
)

func TestPitchPianoNeedsAnObservedMatch(t *testing.T) {
	keys, err := piano.New(testRate)
	if err != nil {
		t.Fatal(err)
	}
	var group []pitchSpan
	for i, n := range []int{55, 60, 64, 71} {
		group = append(group, pitchSpan{pitch: n, hz: noteHz(n), velocity: uint8(80 + 3*i)})
	}
	const start = testRate * 2 / 1000
	// Reference recording has one soundboard shared across the chord.
	record := func(played []pitchSpan) []float32 {
		keys.Reset()
		for _, g := range played {
			if err := keys.NoteOn(uint8(g.pitch), g.velocity); err != nil {
				t.Fatal(err)
			}
		}
		for range start {
			keys.NextStereo()
		}
		x := make([]float32, testRate/8)
		for i := range x {
			l, r := keys.NextStereo()
			x[i] = .3 * (l + r)
		}
		return x
	}
	observed := record(group)
	parts, db := separatePiano(keys, start, observed, group)
	if len(parts) != 4 || db > -30 {
		t.Fatalf("rejected real piano chord, %d keys %.1f dB", len(parts), db)
	}
	damaged := slices.Clone(observed)
	for i := len(damaged) * 3 / 4; i < len(damaged); i++ {
		damaged[i] *= .9
	}
	for name, x := range map[string][]float32{
		"silent":      make([]float32, len(observed)),
		"missing":     record(group[1:]),
		"late change": damaged,
		"phase":       append([]float32{0}, observed[:len(observed)-1]...),
	} {
		if result, _ := separatePiano(keys, start, x, group); result != nil {
			t.Errorf("accepted %s", name)
		}
	}
	// A high-quality fit can only resolve shared statements. Preserve
	// hard failures and the independent judgment of the written pitch.
	notes := make([]PitchNote, len(group))
	for i, g := range group {
		notes[i] = PitchNote{Name: noteLabel(g.pitch), SoundsWritten: true, SkipHarmonic: PitchSkipShared, SkipLoudest: PitchSkipShared}
	}
	notes[0].SoundsWritten = false
	notes[1].SkipHarmonic = ""
	notes[2].SkipLoudest = ""
	resolvePiano(&spectrumPlans{}, &pitchScratch{}, keys, testRate, start, observed, group, notes, defaultPitchOptions())
	if notes[0].PianoResidualDB != nil || notes[1].HarmonicPartials || notes[2].LoudestIsWritten || notes[3].PianoResidualDB == nil {
		t.Fatalf("changed a definitive verdict or no evidence: %+v", notes)
	}
}
