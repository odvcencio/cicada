package patternmachine

import (
	"reflect"
	"testing"
)

func TestSongAwareRhythmAndFill(t *testing.T) {
	r := Recipe{Version: 2, Seed: 42, Bars: 2, Root: 6, Scale: "minor", Density: 90, Motion: 60,
		Variation: &Variation{Beats: 7, Unit: 8, Groups: []int{2, 2, 3}, Mode: "rhythm", Source: []int{100, 0, 80, 0, 70, 0, 0}}}
	a, err := Generate(r, "notes", nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Steps() != 28 || len(a.Notes) != 28 {
		t.Fatalf("wrong 7/8 length: %d", len(a.Notes))
	}
	b, err := Generate(r, "notes", nil)
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Fatal("same recipe changed")
	}
	for i, n := range a.Notes {
		if n.Velocity != r.Variation.Source[i%7] {
			t.Fatalf("rhythm changed at %d: %+v", i, n)
		}
	}
	r.Variation.Mode = "fill"
	f, err := Generate(r, "notes", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(f.Notes)-2; i++ {
		if f.Notes[i] != a.Notes[i] {
			t.Fatalf("fill changed step %d before final beat", i)
		}
	}
	if f.Notes[len(f.Notes)-1].Velocity == 0 && f.Notes[len(f.Notes)-2].Velocity == 0 {
		t.Fatal("fill should contain an onset")
	}
}

func TestSongAwareDrumsAndValidation(t *testing.T) {
	r := Recipe{Version: 2, Seed: 9, Bars: 1, Root: 0, Scale: "major", Density: 90, Motion: 60,
		Variation: &Variation{Beats: 3, Unit: 4, Mode: "rhythm", Lanes: map[string][]int{"bd": {9, 0, 0}, "sd": {0, 5, 0}}}}
	a, err := Generate(r, "drums", []string{"bd", "sd"})
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range a.Lanes["bd"] {
		if n != []int{9, 0, 0}[i%3] {
			t.Fatalf("drum rhythm changed at %d", i)
		}
	}
	r.Variation.Beats, r.Variation.Unit, r.Bars = 16, 4, 4
	if _, err := Generate(r, "drums", []string{"bd"}); err == nil {
		t.Fatal("accepted more than 64 steps")
	}
	r.Variation.Beats, r.Variation.Unit, r.Bars = 7, 8, 1
	r.Variation.Groups = []int{2, 2}
	if _, err := Generate(r, "drums", []string{"bd"}); err == nil {
		t.Fatal("accepted invalid groups")
	}
}
