package phrase

import (
	"reflect"
	"sort"
	"testing"

	"m31labs.dev/cicada/notation"
)

func TestMusicalPassesKeepPitchesAndArticulationsInRange(t *testing.T) {
	for scale := Minor; scale <= MajorPent; scale++ {
		for seed := uint64(0); seed < 200; seed++ {
			params := DefaultParams()
			params.Seed, params.Key, params.Scale = seed, 9, scale
			p, err := normalize(params)
			if err != nil {
				t.Fatal(err)
			}
			s := newStream(seed)
			onsets := generateRhythm(&s, int(p.Steps), p.density, false)
			notes, err := generateDegrees(&s, onsets, p)
			if err != nil {
				t.Fatal(err)
			}
			jumpOctaves(&s, notes, p.octaveJump)
			addAccents(notes, p.accentDensity)
			addSlides(&s, notes, p.slideDensity)
			if !notes[0].active || notes[0].class != classRoot {
				t.Fatalf("missing root downbeat: scale=%d seed=%d", scale, seed)
			}
			for index, note := range notes {
				if note.active && (note.note < 0 || note.note > 127) {
					t.Fatalf("invalid pitch at %d: %+v", index, note)
				}
				if note.slide && !notes[(index+1)%len(notes)].active {
					t.Fatalf("slide into rest: scale=%d seed=%d step=%d", scale, seed, index)
				}
				if note.tie && !note.active {
					t.Fatalf("tie on rest: scale=%d seed=%d step=%d", scale, seed, index)
				}
			}
			for _, draw := range s.trace {
				switch draw.Pass {
				case "rhythm", "degree", "octave", "slide":
				default:
					t.Fatalf("unexpected pass %q", draw.Pass)
				}
			}
		}
	}
}

func TestDegreeRowsAndScaleOffsets(t *testing.T) {
	for row, weights := range degreeWeights {
		sum := 0
		for _, weight := range weights {
			sum += int(weight)
		}
		if sum != 100 {
			t.Fatalf("degree row %d totals %d, want 100", row, sum)
		}
	}
	for scale := Minor; scale <= MajorPent; scale++ {
		if classOffsets[scale][classRoot] != 0 || classOffsets[scale][classOctave] != 12 {
			t.Fatalf("invalid endpoints for scale %d", scale)
		}
	}
}

func TestScalesMatchNotation(t *testing.T) {
	got := append([]string(nil), scaleNames[:]...)
	sort.Strings(got)
	if want := notation.ScaleNames(); !reflect.DeepEqual(got, want) {
		t.Fatalf("scaleNames = %v, want %v", got, want)
	}
	// The first eight names keep their index: generated scores and traces name scales by it.
	first := []string{"minor", "phrygian", "dorian", "harmonic", "pent", "major", "mixo", "blues"}
	for i, name := range first {
		if scaleNames[i] != name {
			t.Fatalf("scaleNames[%d] = %s, want %s", i, scaleNames[i], name)
		}
	}
	if len(classOffsets) != len(scaleNames) {
		t.Fatalf("classOffsets has %d rows, scaleNames %d", len(classOffsets), len(scaleNames))
	}
}

func TestNewScalesGenerateValidScores(t *testing.T) {
	for _, scale := range []Scale{Lydian, Locrian, MelodicMinor, MajorPent} {
		for seed := uint64(1); seed <= 12; seed++ {
			p := DefaultParams()
			p.Seed, p.Scale = seed, scale
			result, err := Generate(p)
			if err != nil {
				t.Fatalf("scale %s seed %d: %v", scaleNames[scale], seed, err)
			}
			score, diagnostics := notation.Parse([]byte(result.Notation))
			for _, d := range diagnostics {
				if d.Severity == "error" {
					t.Fatalf("scale %s seed %d: %+v\n%s", scaleNames[scale], seed, d, result.Notation)
				}
			}
			if score.Scale != scaleNames[scale] {
				t.Fatalf("score scale = %s", score.Scale)
			}
		}
	}
}
