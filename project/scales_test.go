package project

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

func TestAllV1ScaleDegreesRenderAndRoundTrip(t *testing.T) {
	cases := []struct {
		scale   string
		degrees string
		want    []uint8
	}{
		{"minor", "1 2 3 4 5 6 7", []uint8{45, 47, 48, 50, 52, 53, 55}},
		{"major", "1 2 3 4 5 6 7", []uint8{45, 47, 49, 50, 52, 54, 56}},
		{"dorian", "1 2 3 4 5 6 7", []uint8{45, 47, 48, 50, 52, 54, 55}},
		{"phrygian", "1 2 3 4 5 6 7", []uint8{45, 46, 48, 50, 52, 53, 55}},
		{"harmonic", "1 2 3 4 5 6 7", []uint8{45, 47, 48, 50, 52, 53, 56}},
		{"mixo", "1 2 3 4 5 6 7", []uint8{45, 47, 49, 50, 52, 54, 55}},
		{"pent", "1 3 4 5 7", []uint8{45, 48, 50, 52, 55}},
		{"blues", "1 3 4 4# 5 7", []uint8{45, 48, 50, 51, 52, 55}},
		{"lydian", "1 2 3 4 5 6 7", []uint8{45, 47, 49, 51, 52, 54, 56}},
		{"locrian", "1 2 3 4 5 6 7", []uint8{45, 46, 48, 50, 51, 53, 55}},
		{"melodic", "1 2 3 4 5 6 7", []uint8{45, 47, 48, 50, 52, 54, 56}},
		{"majpent", "1 2 3 5 6", []uint8{45, 47, 49, 52, 54}},
	}
	for _, tc := range cases {
		t.Run(tc.scale, func(t *testing.T) {
			source := fmt.Sprintf("cicada 1\nkey a %s\ntrack bass acid {}\npattern p acid steps=%d { %s }\nscene s { bass=p }\nsong { s }\n", tc.scale, len(tc.want), tc.degrees)
			score, diagnostics := notation.Parse([]byte(source))
			if len(diagnostics) != 0 {
				t.Fatalf("parse: %+v", diagnostics)
			}
			p, diagnostics := FromScore(score)
			if p == nil || len(diagnostics) != 0 {
				t.Fatalf("project: %+v", diagnostics)
			}
			cfg, err := CompileEngine(p, 48_000, 128)
			if err != nil {
				t.Fatal(err)
			}
			for i, want := range tc.want {
				step, err := seq.UnpackStep(cfg.Patterns[0].Slots[0].Steps[i])
				if err != nil || step.Note != want {
					t.Fatalf("degree %d = %d, %v; want %d", i, step.Note, err, want)
				}
			}
			normalized, err := ToSource(p)
			if err != nil {
				t.Fatal(err)
			}
			converted, diagnostics := notation.Parse(normalized)
			if len(diagnostics) != 0 {
				t.Fatalf("normalized source: %+v", diagnostics)
			}
			again, diagnostics := FromScore(converted)
			if again == nil || len(diagnostics) != 0 || !reflect.DeepEqual(p, again) {
				t.Fatalf("semantic round-trip changed %s: %+v", tc.scale, diagnostics)
			}
		})
	}
}

func TestPentAndBluesRejectMissingDegrees(t *testing.T) {
	for _, scale := range []string{"pent", "blues"} {
		for _, degree := range []string{"2", "6"} {
			t.Run(scale+"/"+degree, func(t *testing.T) {
				src := fmt.Sprintf("cicada 1\nkey a %s\ntrack bass acid {}\npattern p acid steps=1 { %s }\nscene s { bass=p }\nsong { s }\n", scale, degree)
				_, diagnostics := notation.Parse([]byte(src))
				for _, d := range diagnostics {
					if d.Code == "CICADA-SCALE-DEGREE" && d.Position.Line == 4 {
						return
					}
				}
				t.Fatalf("degree %s was accepted in %s: %+v", degree, scale, diagnostics)
			})
		}
	}
}

func TestSixteenTrackProjectCompiles(t *testing.T) {
	var source strings.Builder
	source.WriteString("cicada 1\n")
	for track := 0; track < 16; track++ {
		fmt.Fprintf(&source, "track t%d acid {}\n", track)
	}
	source.WriteString("pattern p acid steps=1 { 1 }\nscene s {")
	for track := 0; track < 16; track++ {
		fmt.Fprintf(&source, " t%d=p", track)
	}
	source.WriteString(" }\nsong { s }\n")
	score, diagnostics := notation.Parse([]byte(source.String()))
	if len(diagnostics) != 0 {
		t.Fatalf("parse: %+v", diagnostics)
	}
	p, diagnostics := FromScore(score)
	if p == nil || len(diagnostics) != 0 {
		t.Fatalf("project: %+v", diagnostics)
	}
	if len(p.Tracks) != 16 {
		t.Fatalf("tracks = %d, want 16", len(p.Tracks))
	}
	if _, err := CompileEngine(p, 48_000, 128); err != nil {
		t.Fatal(err)
	}
}

func TestTrackAndPatternLengthBoundaries(t *testing.T) {
	for _, steps := range []int{64, 65} {
		source := fmt.Sprintf("cicada 1\ntrack bass acid {}\npattern p acid steps=%d { %s }\nscene s { bass=p }\nsong { s }\n", steps, strings.TrimSpace(strings.Repeat("1 ", steps)))
		score, diagnostics := notation.Parse([]byte(source))
		if steps == 65 {
			found := false
			for _, d := range diagnostics {
				if d.Code == "CICADA-PARAM" || d.Code == "CICADA-EXPANSION" {
					found = true
				}
			}
			if !found {
				t.Fatalf("65-step pattern accepted: %+v", diagnostics)
			}
			continue
		}
		if len(diagnostics) != 0 {
			t.Fatalf("64-step parse: %+v", diagnostics)
		}
		p, diagnostics := FromScore(score)
		if p == nil || len(diagnostics) != 0 {
			t.Fatalf("64-step project: %+v", diagnostics)
		}
		cfg, err := CompileEngine(p, 48_000, 128)
		if err != nil || cfg.Patterns[0].Slots[0].Len != 64 {
			t.Fatalf("64-step engine: len=%d err=%v", cfg.Patterns[0].Slots[0].Len, err)
		}
	}

	var source strings.Builder
	source.WriteString("cicada 1\n")
	for track := 0; track < 65; track++ {
		fmt.Fprintf(&source, "track t%d acid {}\n", track)
	}
	source.WriteString("pattern p acid steps=1 { 1 }\nscene s { t0=p }\nsong { s }\n")
	_, diagnostics := notation.Parse([]byte(source.String()))
	for _, d := range diagnostics {
		if d.Code == "CICADA-LIMIT" {
			return
		}
	}
	t.Fatalf("65-track score accepted: %+v", diagnostics)
}

func TestNewScaleIntervals(t *testing.T) {
	tables := map[string][]int{
		"lydian":  {0, 2, 4, 6, 7, 9, 11},
		"locrian": {0, 1, 3, 5, 6, 8, 10},
		"melodic": {0, 2, 3, 5, 7, 9, 11},
	}
	for name, want := range tables {
		score := &notation.Score{KeyRoot: "c", Scale: name}
		first := -1
		for degree := 1; degree <= 7; degree++ {
			note, _, err := parsePitch(score, fmt.Sprint(degree), 4)
			if err != nil {
				t.Fatalf("c %s degree %d: %v", name, degree, err)
			}
			if first < 0 {
				first = note
			}
			if note != first+want[degree-1] {
				t.Fatalf("c %s degree %d = MIDI %d, want %d", name, degree, note, first+want[degree-1])
			}
		}
		if first%12 != 0 {
			t.Fatalf("c %s root = MIDI %d, want a C", name, first)
		}
	}
}

func TestMajpentRefusesDegrees4And7(t *testing.T) {
	for _, degree := range []string{"4", "7"} {
		src := fmt.Sprintf("cicada 1\nkey a majpent\ntrack bass acid {}\npattern p acid steps=1 { %s }\nscene s { bass=p }\nsong { s }\n", degree)
		_, diagnostics := notation.Parse([]byte(src))
		found := false
		for _, d := range diagnostics {
			if d.Code == "CICADA-SCALE-DEGREE" && d.Position.Line == 4 && d.Message == "scale majpent has no degree "+degree {
				found = true
			}
		}
		if !found {
			t.Fatalf("degree %s was accepted in majpent: %+v", degree, diagnostics)
		}
		if _, _, err := parsePitch(&notation.Score{KeyRoot: "a", Scale: "majpent"}, degree, 4); err == nil {
			t.Fatalf("parsePitch accepted degree %s in majpent", degree)
		}
	}
	for _, degree := range []string{"1", "2", "3", "5", "6"} {
		if _, _, err := parsePitch(&notation.Score{KeyRoot: "a", Scale: "majpent"}, degree, 4); err != nil {
			t.Fatalf("majpent degree %s: %v", degree, err)
		}
	}
}

// The eight scale tables that existed before lydian, locrian, melodic and
// majpent do not change.
func TestBluesIntervalsUnchanged(t *testing.T) {
	if got := scaleIntervals["blues"]; got != [7]int{0, 0, 3, 5, 7, 0, 10} {
		t.Fatalf("blues = %v", got)
	}
}

func TestOldScaleIntervalsUnchanged(t *testing.T) {
	want := map[string][7]int{
		"major":    {0, 2, 4, 5, 7, 9, 11},
		"minor":    {0, 2, 3, 5, 7, 8, 10},
		"dorian":   {0, 2, 3, 5, 7, 9, 10},
		"phrygian": {0, 1, 3, 5, 7, 8, 10},
		"harmonic": {0, 2, 3, 5, 7, 8, 11},
		"mixo":     {0, 2, 4, 5, 7, 9, 10},
		"pent":     {0, 0, 3, 5, 7, 0, 10},
		"blues":    {0, 0, 3, 5, 7, 0, 10},
	}
	for name, table := range want {
		if scaleIntervals[name] != table {
			t.Fatalf("%s = %v, want %v", name, scaleIntervals[name], table)
		}
	}
}

func TestScalesMatchNotation(t *testing.T) {
	names := notation.ScaleNames()
	if len(scaleIntervals) != len(names) || len(acceptedScales) != len(names) {
		t.Fatalf("scaleIntervals has %d, acceptedScales %d, notation %d", len(scaleIntervals), len(acceptedScales), len(names))
	}
	for _, name := range names {
		if _, ok := scaleIntervals[name]; !ok {
			t.Errorf("scaleIntervals lacks %s", name)
		}
		if !acceptedScales[name] {
			t.Errorf("acceptedScales lacks %s", name)
		}
		// The real scale_lock lookup locks to the scale's own notes for every key scale name.
		var events []fxEvent
		for pitch := uint8(60); pitch < 72; pitch++ {
			events = append(events, fxEvent{Notes: []uint8{pitch}})
		}
		applyScaleLockEvents(events, "c", name)
		got := map[int]bool{}
		for _, e := range events {
			got[int(e.Notes[0])%12] = true
		}
		want := map[int]bool{}
		for _, iv := range expectedLockPitchClasses[name] {
			want[iv] = true
		}
		if len(want) == 0 || !reflect.DeepEqual(got, want) {
			t.Errorf("scale_lock via key scale %s locks to %v, want %v", name, got, want)
		}
	}
}

func TestMIDIFXScaleTablesForNewScales(t *testing.T) {
	want := map[string][]int{
		"locrian": {0, 1, 3, 5, 6, 8, 10},
		"melodic": {0, 2, 3, 5, 7, 9, 11},
		"majpent": {0, 2, 4, 7, 9},
	}
	for name, table := range want {
		if !reflect.DeepEqual(midiFXScales[name], table) {
			t.Fatalf("midiFXScales[%s] = %v, want %v", name, midiFXScales[name], table)
		}
	}
}

func TestKeyScaleLocksToItsOwnNotes(t *testing.T) {
	for name, table := range map[string][]int{
		"lydian":  {0, 2, 4, 6, 7, 9, 11},
		"locrian": {0, 1, 3, 5, 6, 8, 10},
		"melodic": {0, 2, 3, 5, 7, 9, 11},
		"majpent": {0, 2, 4, 7, 9},
	} {
		var events []fxEvent
		for pitch := uint8(60); pitch < 72; pitch++ {
			events = append(events, fxEvent{Notes: []uint8{pitch}})
		}
		applyScaleLockEvents(events, "c", name)
		allowed := map[int]bool{}
		for _, iv := range table {
			allowed[iv] = true
		}
		for _, e := range events {
			if !allowed[int(e.Notes[0])%12] {
				t.Fatalf("%s: locked note %d is outside the scale", name, e.Notes[0])
			}
		}
	}
}

// expectedLockPitchClasses is the scale_lock set of each key scale, root C.
var expectedLockPitchClasses = map[string][]int{
	"major": {0, 2, 4, 5, 7, 9, 11}, "minor": {0, 2, 3, 5, 7, 8, 10}, "dorian": {0, 2, 3, 5, 7, 9, 10},
	"phrygian": {0, 1, 3, 5, 7, 8, 10}, "harmonic": {0, 2, 3, 5, 7, 8, 11}, "mixo": {0, 2, 4, 5, 7, 9, 10},
	"pent": {0, 3, 5, 7, 10}, "blues": {0, 3, 5, 6, 7, 10}, "lydian": {0, 2, 4, 6, 7, 9, 11},
	"locrian": {0, 1, 3, 5, 6, 8, 10}, "melodic": {0, 2, 3, 5, 7, 9, 11}, "majpent": {0, 2, 4, 7, 9},
}
