package scoretheory

import (
	"fmt"
	"testing"

	"m31labs.dev/cicada/internal/musicmath"
)

// Pitch classes by name for the cases below.
const (
	pcC, pcD, pcE, pcF, pcG, pcA, pcB = 0, 2, 4, 5, 7, 9, 11
	pcBb                              = 10
)

func TestRootlessRootRule(t *testing.T) {
	cases := []struct {
		name     string
		upper    []int
		bass     int
		holds    bool
		withBass string
	}{
		{"Bb D F A under G", []int{pcBb, pcD, pcF, pcA}, pcG, true, "Gm9"},
		{"C D F A under Bb", []int{pcC, pcD, pcF, pcA}, pcBb, true, ""},
		{"A D F under G (fifth and seventh)", []int{pcA, pcD, pcF}, pcG, true, ""},
		{"Bb D F G under C (fifth and seventh)", []int{pcBb, pcD, pcF, pcG}, pcC, true, ""},
		{"C E G under F (fifth and seventh)", []int{pcC, pcE, pcG}, pcF, true, ""},
		{"C E G under D (seventh only)", []int{pcC, pcE, pcG}, pcD, false, ""},
		{"D A under G (fifth only)", []int{pcD, pcA}, pcG, false, ""},
		{"E under C (third only)", []int{pcE}, pcC, false, ""},
		{"C E G under B", []int{pcC, pcE, pcG}, pcB, false, ""},
		{"C E G under A", []int{pcC, pcE, pcG}, pcA, true, "Am7"},
	}
	for _, c := range cases {
		upper := musicmath.PCSetOf(c.upper...)
		for b := 0; b < 12; b++ {
			want := false
			if b == c.bass {
				want = c.holds
			} else if !upper.Contains(musicmath.PCSetOf(b)) {
				// Recompute for the other bass notes from the definition.
				has := func(o int) bool { return upper.Contains(musicmath.PCSetOf(b + o)) }
				n := 0
				for _, p := range []bool{has(3) || has(4), has(7), has(10) || has(11)} {
					if p {
						n++
					}
				}
				want = n >= 2
			}
			if got := rootlessRoot(upper, b); got != want {
				t.Errorf("%s: bass %d: rootlessRoot = %v, want %v", c.name, b, got, want)
			}
			if upper.Contains(musicmath.PCSetOf(b)) && rootlessRoot(upper, b) {
				t.Errorf("%s: chord tone %d read as a rootless root", c.name, b)
			}
		}
		if got := withBassName(upper, c.bass, 0, true); got != c.withBass && c.withBass != "" {
			t.Errorf("%s: with_bass = %q, want %q", c.name, got, c.withBass)
		}
		if !c.holds && withBassName(upper, c.bass, 0, true) != "" {
			t.Errorf("%s: with_bass named although the rule does not hold", c.name)
		}
	}
	for _, w := range []struct {
		name  string
		upper []int
		bass  int
		want  string
	}{
		{"A D F under G", []int{pcA, pcD, pcF}, pcG, ""},
		{"Bb D F G under C", []int{pcBb, pcD, pcF, pcG}, pcC, ""},
		{"C E G under F", []int{pcC, pcE, pcG}, pcF, ""},
	} {
		if got := withBassName(musicmath.PCSetOf(w.upper...), w.bass, 0, true); got != w.want {
			t.Errorf("%s: with_bass = %q, want %q", w.name, got, w.want)
		}
	}
	if got := withBassName(musicmath.PCSetOf(pcC, pcD, pcF, pcA), pcBb, 0, true); got != "Bbmaj9" {
		t.Errorf("C D F A under Bb: with_bass = %q, want Bbmaj9", got)
	}
	// C Eb G Ab is Abmaj7: the rule holds for C (Eb and G), but the table does
	// not name the set with root C, so with_bass stays empty.
	if up := musicmath.PCSetOf(3, 7, 8); !rootlessRoot(up, 0) || withBassName(up, 0, 0, true) != "" {
		t.Errorf("Eb G Ab under C: rule %v, with_bass %q; want true and empty", rootlessRoot(up, 0), withBassName(up, 0, 0, true))
	}
	// A bass note that the rule reads but whose five notes the table cannot
	// name has a reason and no with_bass: B D F A under G is not in the table
	// with root G (G B D F A is G9, which it names; use a set it does not).
	if got := withBassName(musicmath.PCSetOf(pcC, pcE, pcG, pcB, pcD, pcF), pcA, 0, true); got != "" {
		t.Errorf("six upper notes: with_bass = %q, want empty", got)
	}
}

func rootlessScore(bassDegree string) string {
	return fmt.Sprintf(`cicada 2
tempo 100
key g minor
track bass acid { octave = 2 }
track keys poly_keys { octave = 3 }
pattern low notes { step = 1/4 %s . . . }
pattern pad notes { step = 1/4 gate = 100%% [3 5 7 2'] - - - }
scene a { bass = low keys = pad }
song { a*2 }
`, bassDegree)
}

func TestRootlessRootInAScore(t *testing.T) {
	root := mustRead(t, writeScore(t, rootlessScore("1")), Options{Bass: "bass"})
	if root.Reasons.None != 0 {
		t.Errorf("bass on degree 1: reasons.none = %d, want 0", root.Reasons.None)
	}
	if n := len(findCode(root, "bass_off_chord")); n != 0 {
		t.Errorf("bass on degree 1: %d bass_off_chord findings, want 0", n)
	}
	if got := root.Reasons.ByReason[reasonRootlessRoot]; got != 2 {
		t.Errorf("bass on degree 1: %d rootless_root reasons, want 2: %v", got, root.Reasons.ByReason)
	}
	for _, rc := range allRecs(root) {
		if rc.ev.TrackID == "bass" && rc.pitch%12 == pcG && rc.reason != reasonRootlessRoot {
			t.Errorf("bass note %s has reason %s, want rootless_root", NoteName(rc.pitch), rc.reason)
		}
	}
	if len(root.Harmony) == 0 || root.Harmony[0].WithBass != "Gm9" {
		t.Errorf("harmony with_bass = %+v, want Gm9", root.Harmony)
	}
	if root.Harmony[0].Reading == nil || root.Harmony[0].Reading.Name != "Bbmaj7" {
		t.Errorf("the upper reading changed: %+v", root.Harmony[0].Reading)
	}

	off := mustRead(t, writeScore(t, rootlessScore("4")), Options{Bass: "bass"})
	if off.Reasons.None != 2 || len(findCode(off, "bass_off_chord")) == 0 {
		t.Errorf("bass on degree 4: none = %d, bass_off_chord = %d; want 2 and at least 1", off.Reasons.None, len(findCode(off, "bass_off_chord")))
	}
	if off.Reasons.ByReason[reasonRootlessRoot] != 0 {
		t.Errorf("bass on degree 4 read as rootless: %v", off.Reasons.ByReason)
	}
	if off.Harmony[0].WithBass != "" {
		t.Errorf("bass on degree 4: with_bass = %q, want empty", off.Harmony[0].WithBass)
	}
}

// A triad on degree 2 over a bass on degree 5 is a suspended dominant: D F A
// holds the fifth and the seventh of G.
func TestRootlessRootSuspendedDominant(t *testing.T) {
	source := `cicada 2
tempo 100
key c major
track bass acid { octave = 2 }
track keys poly_keys { octave = 3 }
pattern low notes { step = 1/4 5 . . . }
pattern pad notes { step = 1/4 gate = 100% [2 4 6] - - - }
scene a { bass = low keys = pad }
song { a*2 }
`
	r := mustRead(t, writeScore(t, source), Options{Bass: "bass"})
	if r.Reasons.None != 0 || len(findCode(r, "bass_off_chord")) != 0 {
		t.Errorf("none = %d, bass_off_chord = %d; want 0 and 0", r.Reasons.None, len(findCode(r, "bass_off_chord")))
	}
	if got := r.Reasons.ByReason[reasonRootlessRoot]; got != 2 {
		t.Errorf("%d rootless_root reasons, want 2: %v", got, r.Reasons.ByReason)
	}
	if r.Harmony[0].Reading == nil || r.Harmony[0].Reading.Name != "Dm" {
		t.Errorf("the upper reading changed: %+v", r.Harmony[0].Reading)
	}
}
