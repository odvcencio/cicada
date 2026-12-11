package scoretheory

import "m31labs.dev/cicada/internal/musicmath"

// The rootless voicing rule, in whole numbers (pitch classes mod 12).
//
// The chord instruments often leave the root out and let the bass play it:
// pads on [Bb D F A] under a bass on G sound as Gm9. Let b be the pitch class
// of a bass note and U the pitch classes of the chord that the written chords
// state (the upper structure). The bass note is the root of a rootless voicing
// when U holds at least two of its third, its fifth and its seventh:
//
//   - the third: b+3 or b+4;
//   - the fifth: b+7;
//   - a seventh: b+10 or b+11.
//
// So Dm over a bass on G (fifth D, seventh F) is a G9 without its third, the
// suspended dominant. The rule is a convention: the chord instruments omit the
// root and the bass plays it.

// rootlessRoot reports whether pitch class b is the root of a rootless
// voicing whose upper structure is upper. A pitch class that is already in
// upper is a chord tone and is not read by this rule.
func rootlessRoot(upper musicmath.PCSet, b int) bool {
	if upper.Contains(musicmath.PCSetOf(b)) {
		return false
	}
	has := func(offset int) bool { return upper.Contains(musicmath.PCSetOf(b + offset)) }
	n := 0
	for _, present := range []bool{has(3) || has(4), has(7), has(10) || has(11)} {
		if present {
			n++
		}
	}
	return n >= 2
}

// withBassReading names the chord that the upper structure and the bass note
// form together, when the rule holds and the chord table names the set with
// root b. It returns nil otherwise.
func withBassReading(upper musicmath.PCSet, b int, tonic int, flats bool) *ChordReading {
	if b < 0 || !rootlessRoot(upper, b) {
		return nil
	}
	b = ((b % 12) + 12) % 12
	root, quality, ok := readPCSet(upper|musicmath.PCSetOf(b), b, b)
	if !ok || root != b {
		return nil
	}
	return &ChordReading{Root: root, RootName: chordNameOf(root, flats), Quality: quality, Name: chordNameOf(root, flats) + quality, Numeral: numeralOf(root, quality, tonic)}
}

// withBassName is the name of withBassReading, or "".
func withBassName(upper musicmath.PCSet, b int, tonic int, flats bool) string {
	if r := withBassReading(upper, b, tonic, flats); r != nil {
		return r.Name
	}
	return ""
}
