package scoretheory

import "testing"

// TestRhythmCodesAreCodesOfTheTable keeps the class of each finding code in
// step with the table: the three rhythm codes exist, and no other code is
// called a rhythm code.
func TestRhythmCodesAreCodesOfTheTable(t *testing.T) {
	inTable := map[string]bool{}
	for _, c := range Codes() {
		inTable[c.Code] = true
	}
	rhythm := 0
	for code := range rhythmFindingCodes {
		if !inTable[code] {
			t.Errorf("%s is called a rhythm code and is not in the table of codes", code)
		}
		rhythm++
	}
	if rhythm != 3 {
		t.Errorf("%d rhythm codes, want 3", rhythm)
	}
	for _, code := range []string{"note_outside_key", "parallel_fifths", "bass_off_chord", "clash_semitone"} {
		if IsRhythmCode(code) {
			t.Errorf("%s tests a pitch, not a rhythm", code)
		}
	}
	for _, code := range []string{"timeline_broken", "timeline_rotated", "hit_outside_cell"} {
		if !IsRhythmCode(code) {
			t.Errorf("%s tests a rhythm", code)
		}
	}
}

// TestEventReasonsAndStepTicks checks the accessors cicada prove reads: every
// pitched and drum event the reading tested has a reason, the counts agree
// with Reasons, and a pattern's step length is the one the rhythm facts give.
func TestEventReasonsAndStepTicks(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	tested, none := 0, 0
	for i, e := range r.Events {
		reason, ok := r.EventReason(i)
		if !ok {
			if got := r.UntestedReason(i); got == "" {
				t.Errorf("event %d has no reason and no reason it was not tested", i)
			}
			continue
		}
		if reason == "" {
			t.Errorf("event %d (%s %s) has an empty reason", i, e.TrackID, e.Pattern)
		}
		tested++
		if reason == ReasonNone {
			none++
		}
	}
	if tested == 0 || tested != r.Reasons.Events {
		t.Errorf("%d events have a reason, Reasons.Events is %d", tested, r.Reasons.Events)
	}
	if none != r.Reasons.None {
		t.Errorf("%d events have the reason none, Reasons.None is %d", none, r.Reasons.None)
	}
	checked := 0
	for _, rh := range r.Rhythms {
		ticks, ok := r.StepTicks(rh.Pattern)
		if !ok || ticks != rh.StepTicks {
			t.Errorf("StepTicks(%s) = %d, %v; the rhythm facts say %d", rh.Pattern, ticks, ok, rh.StepTicks)
		}
		checked++
	}
	if checked == 0 {
		t.Error("the demo has no rhythm facts to compare")
	}
	if _, ok := r.StepTicks("no-such-pattern"); ok {
		t.Error("StepTicks of an unknown pattern must report false")
	}
	for _, f := range r.Findings {
		if f.Occurrences() < 1 {
			t.Errorf("finding %s has %d occurrences", f.Code, f.Occurrences())
		}
	}
}

// TestUntestedReasonNamesWhyAnEventWasNotTested reads each reason at its own
// event: the answer for an event the reading tested is never asked, and an
// index outside the events is "not_read".
func TestUntestedReasonNamesWhyAnEventWasNotTested(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	if got := r.UntestedReason(-1); got != "not_read" {
		t.Errorf("UntestedReason(-1) = %q", got)
	}
	if got := r.UntestedReason(len(r.Events)); got != "not_read" {
		t.Errorf("UntestedReason(past the end) = %q", got)
	}
	free := mustRead(t, demoPath(), Options{Roles: map[string]string{"tune": RoleFree}})
	found := false
	for i, e := range free.Events {
		if e.Pattern == "tune" && !e.Drum {
			if got := free.UntestedReason(i); got != "free_pattern" {
				t.Fatalf("event %d of the free pattern: %q, want free_pattern", i, got)
			}
			if _, ok := free.EventReason(i); ok {
				t.Errorf("event %d of the free pattern has a reason too", i)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("the demo has no note of the pattern tune")
	}
}

// TestKeyAtReadsTheKeyInForce checks the key of the demo and that a scale's
// steps rise from the tonic.
func TestKeyAtReadsTheKeyInForce(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	name, tonic, steps, ok := r.KeyAt(0)
	if !ok || name != "a minor" || tonic != 9 {
		t.Fatalf("KeyAt(0) = %q, %d, %v, %v; want a minor, tonic 9", name, tonic, steps, ok)
	}
	want := []int{0, 2, 3, 5, 7, 8, 10}
	if len(steps) != len(want) {
		t.Fatalf("steps = %v, want %v", steps, want)
	}
	for i := range want {
		if steps[i] != want[i] {
			t.Fatalf("steps = %v, want %v", steps, want)
		}
	}
}

// A --scene-key replaces the key for the bars of that scene.
func TestKeyAtFollowsASceneKey(t *testing.T) {
	r := mustRead(t, demoPath(), Options{SceneKeys: map[string]KeySpec{"a": {Root: 7, Scale: "minor"}}})
	name, tonic, _, ok := r.KeyAt(0)
	if !ok || name != "g minor" || tonic != 7 {
		t.Errorf("KeyAt(0) with --scene-key a=g-minor = %q, %d, %v", name, tonic, ok)
	}
}
