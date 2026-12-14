package scoreaudition

import (
	"math"
	"testing"
)

func diffBaseInputs() (ComparisonInput, ComparisonInput) {
	bands := [numBands]float64{-30, -24, -18, -15, -14, -16, -28}
	ref := ComparisonInput{
		SampleRate: 48000, IntegratedLUFS: -14, HasLoudness: true,
		TruePeakDBTP: -3, HasTruePeak: true, BandsDB: bands, HasBands: true,
		Onsets: []Onset{
			{NoteID: 1, Frame: 0, Track: "lead"},
			{NoteID: 2, Frame: 4800, Track: "lead"},
			{NoteID: 3, Frame: 9600, Track: "bass"},
		},
	}
	cand := ref
	cand.Onsets = append([]Onset(nil), ref.Onsets...)
	return ref, cand
}

func TestCompareAudioSetsIdenticalPasses(t *testing.T) {
	ref, cand := diffBaseInputs()
	rep := CompareAudioSets(ref, cand, DiffGates{})
	if !rep.Pass {
		t.Fatalf("identical sets failed: %+v flags=%v", rep.Findings, rep.Flags)
	}
	if len(rep.MissingOnsets) != 0 || len(rep.ExtraOnsets) != 0 || len(rep.WrongIDs) != 0 {
		t.Fatalf("identical sets diff: missing=%v extra=%v wrong=%v", rep.MissingOnsets, rep.ExtraOnsets, rep.WrongIDs)
	}
	if rep.MaxOnsetDelta != 0 || rep.LoudnessDeltaLU != 0 || rep.SpectralShiftDB != 0 {
		t.Fatalf("identical deltas: onset=%d loud=%v spectral=%v", rep.MaxOnsetDelta, rep.LoudnessDeltaLU, rep.SpectralShiftDB)
	}
}

func TestCompareAudioSetsFlagsMissingOnsets(t *testing.T) {
	ref, cand := diffBaseInputs()
	cand.Onsets = cand.Onsets[:2] // drop NoteID 3
	rep := CompareAudioSets(ref, cand, DiffGates{})
	if rep.Pass || len(rep.MissingOnsets) != 1 || rep.MissingOnsets[0].NoteID != 3 {
		t.Fatalf("missing not flagged: pass=%t missing=%v findings=%+v", rep.Pass, rep.MissingOnsets, rep.Findings)
	}
	found := false
	for _, f := range rep.Findings {
		if f.Code == "missing_onsets" && f.Failed {
			found = true
		}
	}
	if !found {
		t.Errorf("no failed missing_onsets finding in %+v", rep.Findings)
	}
}

func TestCompareAudioSetsFlagsWrongNoteIDs(t *testing.T) {
	// Same time, wrong ID.
	ref, cand := diffBaseInputs()
	cand.Onsets[1].NoteID = 99
	rep := CompareAudioSets(ref, cand, DiffGates{})
	if rep.Pass || len(rep.WrongIDs) == 0 {
		t.Fatalf("wrong ID at same frame not flagged: pass=%t wrong=%v", rep.Pass, rep.WrongIDs)
	}
	// Right ID, far too late (past the 2 ms tolerance at 48 kHz = 96 frames).
	ref, cand = diffBaseInputs()
	cand.Onsets[0].Frame += 4800
	rep = CompareAudioSets(ref, cand, DiffGates{})
	if rep.Pass || len(rep.WrongIDs) == 0 {
		t.Fatalf("mistimed onset not flagged: pass=%t wrong=%v deltas=%v", rep.Pass, rep.WrongIDs, rep.OnsetDeltas)
	}
	// Within tolerance (48 frames = 1 ms) passes the onset gates.
	ref, cand = diffBaseInputs()
	cand.Onsets[0].Frame += 48
	rep = CompareAudioSets(ref, cand, DiffGates{})
	if !rep.Pass {
		t.Fatalf("1 ms shift failed: %+v wrong=%v", rep.Findings, rep.WrongIDs)
	}
}

func TestCompareAudioSetsLoudnessGate(t *testing.T) {
	ref, cand := diffBaseInputs()
	cand.IntegratedLUFS = ref.IntegratedLUFS + 1.5 // |delta| > 1 LU default gate
	rep := CompareAudioSets(ref, cand, DiffGates{})
	if rep.Pass || !rep.LoudnessFail || math.Abs(rep.LoudnessDeltaLU-1.5) > 1e-9 {
		t.Fatalf("loudness gate: pass=%t fail=%t delta=%v findings=%+v", rep.Pass, rep.LoudnessFail, rep.LoudnessDeltaLU, rep.Findings)
	}
	// Exactly at the gate passes; a wider explicit gate passes 1.5.
	cand.IntegratedLUFS = ref.IntegratedLUFS + 1.0
	if rep := CompareAudioSets(ref, cand, DiffGates{}); !rep.Pass {
		t.Errorf("delta == 1 LU failed default gate: %+v", rep.Findings)
	}
	cand.IntegratedLUFS = ref.IntegratedLUFS - 1.5
	if rep := CompareAudioSets(ref, cand, DiffGates{MaxLoudnessDeltaLU: 2}); !rep.Pass {
		t.Errorf("delta 1.5 within explicit 2 LU gate failed: %+v", rep.Findings)
	}
}

func TestCompareAudioSetsTruePeakGate(t *testing.T) {
	ref, cand := diffBaseInputs()
	cand.TruePeakDBTP = -0.5 // above the -1 dBTP ceiling
	rep := CompareAudioSets(ref, cand, DiffGates{})
	if rep.Pass || !rep.TruePeakFail || rep.TruePeakDBTP != -0.5 || rep.TruePeakDBTPRef != -3 {
		t.Fatalf("true peak gate: pass=%t fail=%t cand=%v ref=%v", rep.Pass, rep.TruePeakFail, rep.TruePeakDBTP, rep.TruePeakDBTPRef)
	}
	cand.TruePeakDBTP = -1.0
	if rep := CompareAudioSets(ref, cand, DiffGates{}); !rep.Pass {
		t.Errorf("true peak == -1 dBTP failed: %+v", rep.Findings)
	}
}

func TestCompareAudioSetsSpectralShift(t *testing.T) {
	ref, cand := diffBaseInputs()
	// Pure gain change across all bands is loudness, not spectral shift.
	shifted := cand.BandsDB
	for i := range shifted {
		shifted[i] += 2
	}
	cand.BandsDB = shifted
	cand.IntegratedLUFS = ref.IntegratedLUFS + 2 // keep loudness gate honest separately below
	rep := CompareAudioSets(ref, cand, DiffGates{MaxLoudnessDeltaLU: 3})
	if rep.SpectralFail || rep.SpectralShiftDB != 0 {
		t.Fatalf("pure gain flagged as spectral: shift=%v fail=%t bands=%+v", rep.SpectralShiftDB, rep.SpectralFail, rep.Bands)
	}
	// +6 dB in one band only is a tilt shift beyond the 3 dB gate.
	cand.BandsDB = ref.BandsDB
	cand.BandsDB[5] += 6
	cand.IntegratedLUFS = ref.IntegratedLUFS
	rep = CompareAudioSets(ref, cand, DiffGates{})
	if rep.Pass || !rep.SpectralFail || rep.SpectralShiftDB <= 3 {
		t.Fatalf("spectral shift not flagged: pass=%t fail=%t shift=%v findings=%+v", rep.Pass, rep.SpectralFail, rep.SpectralShiftDB, rep.Findings)
	}
	if len(rep.Bands) != numBands || rep.Bands[5].Band != bandNames[5] {
		t.Fatalf("band report malformed: %+v", rep.Bands)
	}
}

func TestCompareAudioSetsDetectsOnsetsFromAudio(t *testing.T) {
	// Silent-prefix impulses: detection finds onsets when no trace is
	// supplied, and a candidate missing the second impulse is flagged.
	makeSig := func(hits ...int) []float32 {
		sig := make([]float32, 48000)
		for _, at := range hits {
			for i := at; i < at+2400 && i < len(sig); i++ {
				v := float32(2400-(i-at)) / 2400 * 0.5
				sig[i] = v
			}
		}
		return sig
	}
	ref := ComparisonInput{SampleRate: 48000, Left: makeSig(1000, 20000), Right: makeSig(1000, 20000)}
	cand := ComparisonInput{SampleRate: 48000, Left: makeSig(1000), Right: makeSig(1000)}
	rep := CompareAudioSets(ref, cand, DiffGates{})
	if rep.Pass || len(rep.MissingOnsets) == 0 {
		t.Fatalf("audio-detected missing onset not flagged: pass=%t missing=%v deltas=%v findings=%+v", rep.Pass, rep.MissingOnsets, rep.OnsetDeltas, rep.Findings)
	}
	same := ComparisonInput{SampleRate: 48000, Left: makeSig(1000, 20000), Right: makeSig(1000, 20000)}
	if rep := CompareAudioSets(ref, same, DiffGates{}); !rep.Pass {
		t.Fatalf("identical audio failed: %+v missing=%v extra=%v wrong=%v", rep.Findings, rep.MissingOnsets, rep.ExtraOnsets, rep.WrongIDs)
	}
}
