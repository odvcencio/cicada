package smf

import (
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func TestKeySignatureModes(t *testing.T) {
	cases := []struct {
		root   uint8
		scale  string
		sharps int8
		minor  uint8
	}{
		{5, "lydian", 0, 0},   // F lydian: C major
		{11, "locrian", 0, 0}, // B locrian: C major
		{9, "melodic", 0, 1},  // A melodic: A minor
		{0, "majpent", 0, 0},  // C majpent: C major
		{7, "majpent", 1, 0},  // G majpent: G major
		{9, "minor", 0, 1},
		{2, "dorian", 0, 0},
	}
	for _, c := range cases {
		sharps, minor := keySignature(project.Key{Root: c.root, Scale: c.scale})
		if sharps != c.sharps || minor != c.minor {
			t.Errorf("root %d %s = %d sharps, minor %d; want %d, %d", c.root, c.scale, sharps, minor, c.sharps, c.minor)
		}
	}
}

// One expected (sharps, minor flag) per scale for root C. A scale that falls
// through to the major default gives 0 sharps, so every scale except major and
// majpent (which are meant to map to major) fails the test if it is missing.
func TestKeySignatureForEveryScaleAtC(t *testing.T) {
	want := map[string][2]int{
		"major": {0, 0}, "minor": {-3, 1}, "dorian": {-2, 0}, "phrygian": {-4, 0},
		"harmonic": {-3, 1}, "mixo": {-1, 0}, "pent": {-3, 1}, "blues": {-3, 1},
		"lydian": {1, 0}, "locrian": {-5, 0}, "melodic": {-3, 1}, "majpent": {0, 0},
	}
	names := notation.ScaleNames()
	if len(want) != len(names) {
		t.Fatalf("table has %d scales, notation has %d", len(want), len(names))
	}
	for _, name := range names {
		w, ok := want[name]
		if !ok {
			t.Fatalf("no expectation for %s", name)
		}
		sharps, minor := keySignature(project.Key{Root: 0, Scale: name})
		if int(sharps) != w[0] || int(minor) != w[1] {
			t.Errorf("c %s = %d, %d; want %d, %d", name, sharps, minor, w[0], w[1])
		}
	}
}
