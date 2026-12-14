//go:build !tinygo || band

package seq

import (
	"math"
	"testing"
)

func TestMarchingFlamSpacingTempoIndependent(t *testing.T) {
	const rate = 48000
	for _, spacing := range []float64{18, 22, 26, 31, 35} {
		at96 := FlamDelaySamples(96000, rate, spacing)
		at152 := FlamDelaySamples(152000, rate, spacing)
		if at96 != at152 {
			t.Errorf("spacing %v ms: 96 BPM %d samples != 152 BPM %d", spacing, at96, at152)
		}
		ms96 := FlamSpacingMS(rate, at96)
		ms152 := FlamSpacingMS(rate, at152)
		if math.Abs(ms96-ms152) > 2.0 {
			t.Errorf("spacing %v ms: realised %v vs %v ms (>2 ms apart)", spacing, ms96, ms152)
		}
		if ms96 < MinFlamMS || ms96 > MaxFlamMS {
			t.Errorf("spacing %v ms realised %v outside 18..35", spacing, ms96)
		}
		// Planned flams carry the same grace gap at both tempos.
		p96 := NewHandAlternator(HandLeft, 2).Plan(StrokeFlam, 96000, rate, spacing)
		p152 := NewHandAlternator(HandLeft, 2).Plan(StrokeFlam, 152000, rate, spacing)
		if p96.GraceOffsetSamples != p152.GraceOffsetSamples || p96.GraceOffsetSamples != at96 {
			t.Errorf("planned flam grace %d/%d want %d", p96.GraceOffsetSamples, p152.GraceOffsetSamples, at96)
		}
		if p96.GraceVelocity != GraceVelocity() {
			t.Errorf("grace velocity %d want ghost %d", p96.GraceVelocity, GraceVelocity())
		}
	}
	if ClampFlamMS(1) != MinFlamMS || ClampFlamMS(999) != MaxFlamMS || ClampFlamMS(math.NaN()) != DefaultFlamMS {
		t.Error("flam clamp bounds/default wrong")
	}
}

func TestMarchingAlternationAndDoubles(t *testing.T) {
	a := NewHandAlternator(HandLeft, 2)
	var seqHands []Hand
	for i := 0; i < 6; i++ {
		seqHands = append(seqHands, a.Next(StrokeTap))
	}
	want := []Hand{HandLeft, HandRight, HandLeft, HandRight, HandLeft, HandRight}
	for i, w := range want {
		if seqHands[i] != w {
			t.Fatalf("alternation stroke %d = %v want %v (all %v)", i, seqHands[i], w, seqHands)
		}
	}
	// Double stroke starting left plays LL, then alternation resumes R.
	a = NewHandAlternator(HandLeft, 2)
	if got := []Hand{a.Next(StrokeDouble), a.Next(StrokeDouble), a.Next(StrokeTap)}; got[0] != HandLeft || got[1] != HandLeft || got[2] != HandRight {
		t.Fatalf("LL double = %v want [left left right]", got)
	}
	// Double stroke starting right plays RR, then alternation resumes L.
	a = NewHandAlternator(HandRight, 2)
	if got := []Hand{a.Next(StrokeDouble), a.Next(StrokeDouble), a.Next(StrokeTap)}; got[0] != HandRight || got[1] != HandRight || got[2] != HandLeft {
		t.Fatalf("RR double = %v want [right right left]", got)
	}
}

func TestMarchingRoundRobinTakesPerHand(t *testing.T) {
	a := NewHandAlternator(HandLeft, 1) // clamped to at least 2
	if a.TakesPerHand() < 2 {
		t.Fatalf("takes per hand %d want >=2", a.TakesPerHand())
	}
	seenL, seenR := map[int]bool{}, map[int]bool{}
	for i := 0; i < 6; i++ {
		seenL[a.Take(HandLeft)] = true
		seenR[a.Take(HandRight)] = true
	}
	if len(seenL) < 2 || len(seenR) < 2 {
		t.Fatalf("distinct takes L=%v R=%v want >=2 each", seenL, seenR)
	}
	// Planned strokes also cycle distinct takes within each hand.
	b := NewHandAlternator(HandLeft, 3)
	planned := map[Hand]map[int]bool{HandLeft: {}, HandRight: {}}
	for i := 0; i < 8; i++ {
		p := b.Plan(StrokeTap, 120000, 48000, DefaultFlamMS)
		planned[p.Hand][p.Take] = true
	}
	if len(planned[HandLeft]) < 2 || len(planned[HandRight]) < 2 {
		t.Fatalf("planned takes per hand: %v", planned)
	}
	// Hands keep independent counters: left takes do not consume right.
	c := NewHandAlternator(HandLeft, 2)
	_ = c.Take(HandLeft)
	_ = c.Take(HandLeft)
	if got := c.Take(HandRight); got != 0 {
		t.Errorf("right take counter disturbed by left: got %d", got)
	}
}

func TestMarchingGhostAccentContrast(t *testing.T) {
	if !(GhostVelocity < TapVelocity && TapVelocity < AccentVelocity) {
		t.Fatalf("velocity ladder ghost=%d tap=%d accent=%d", GhostVelocity, TapVelocity, AccentVelocity)
	}
	if int(AccentVelocity)-int(GhostVelocity) < 40 {
		t.Errorf("ghost/accent contrast only %d", int(AccentVelocity)-int(GhostVelocity))
	}
	if got := VelocityForStroke(StrokeTap, true, false); got != GhostVelocity {
		t.Errorf("ghost tap velocity %d want %d", got, GhostVelocity)
	}
	if got := VelocityForStroke(StrokeAccent, false, false); got != AccentVelocity {
		t.Errorf("accent velocity %d want %d", got, AccentVelocity)
	}
	if got := VelocityForStroke(StrokeFlam, false, false); got <= GhostVelocity {
		t.Errorf("flam main velocity %d not above ghost", got)
	}
	if GraceVelocity() >= TapVelocity {
		t.Errorf("define-flam grace %d not a ghost", GraceVelocity())
	}
	if SecondStrokeVelocity() >= TapVelocity {
		t.Errorf("second stroke %d not softer than tap %d", SecondStrokeVelocity(), TapVelocity)
	}
}

func TestMarchingBuzzEnvelopeEndsAtExactZero(t *testing.T) {
	for _, frames := range []int{1, 2, 17, 4800, 48000} {
		env := BuzzRollEnvelope(48000, frames, 0.75)
		if len(env) != frames {
			t.Fatalf("frames %d: envelope len %d", frames, len(env))
		}
		if env[frames-1] != 0 {
			t.Fatalf("frames %d: last sample %v want exact 0", frames, env[frames-1])
		}
		for i, v := range env {
			if v < 0 || v > 1 {
				t.Fatalf("frames %d sample %d out of [0,1]: %v", frames, i, v)
			}
			if v != v {
				t.Fatalf("frames %d sample %d NaN", frames, i)
			}
		}
	}
	env := BuzzRollEnvelope(48000, 48000, 0.5)
	max := float32(0)
	for _, v := range env {
		if v > max {
			max = v
		}
	}
	if max < 0.9 {
		t.Fatalf("buzz sustain max %v want near 1", max)
	}
	if len(BuzzRollEnvelope(48000, 0, 0.5)) != 0 {
		t.Error("zero-length buzz must be empty")
	}
}

func TestHandAlternatorNextDoesNotAllocate(t *testing.T) {
	a := NewHandAlternator(HandLeft, 4)
	if count := testing.AllocsPerRun(1000, func() { a.Next(StrokeTap) }); count != 0 {
		t.Fatalf("HandAlternator.Next allocated %g times per run", count)
	}
	b := NewHandAlternator(HandRight, 4)
	if got := []Hand{b.Next(StrokeDouble), b.Next(StrokeDouble), b.Next(StrokeTap)}; got[0] != HandRight || got[1] != HandRight || got[2] != HandLeft {
		t.Fatalf("double pairing after pending fix: %v", got)
	}
	if b.Peek() != HandRight {
		t.Fatalf("peek after alternation = %v want right", b.Peek())
	}
}

func TestContactQueueOrderingAndBlockLimit(t *testing.T) {
	var q ContactQueue
	push := func(c PlannedContact) {
		t.Helper()
		if err := q.Push(c); err != nil {
			t.Fatalf("push %+v: %v", c, err)
		}
	}
	push(PlannedContact{Frame: 300, Lane: 1, StrokeID: 9, Hand: HandRight})
	push(PlannedContact{Frame: 300, Lane: 0, StrokeID: 5, Hand: HandRight})
	push(PlannedContact{Frame: 300, Lane: 0, StrokeID: 5, Hand: HandLeft})
	push(PlannedContact{Frame: 100, Lane: 9, StrokeID: 99, Hand: HandRight})
	wantFrame := []int64{100, 300, 300, 300}
	for i, want := range wantFrame {
		c, ok := q.At(i)
		if !ok || c.Frame != want {
			t.Fatalf("At(%d) = %+v ok=%v want frame %d", i, c, ok, want)
		}
	}
	if c, _ := q.Peek(); c.Frame != 100 {
		t.Fatalf("peek frame %d want 100", c.Frame)
	}
	if c, ok := q.Pop(); !ok || c.StrokeID != 99 {
		t.Fatalf("pop = %+v ok=%v", c, ok)
	}
	if q.Len() != 3 {
		t.Fatalf("len %d want 3", q.Len())
	}
	q.Reset()
	if q.Len() != 0 {
		t.Fatalf("len after reset %d want 0", q.Len())
	}
	// At most 16 contacts per 128-frame block.
	for i := 0; i < ContactsPerBlockLimit; i++ {
		push(PlannedContact{Frame: int64(i), StrokeID: uint64(i + 1)})
	}
	if err := q.Push(PlannedContact{Frame: 0, StrokeID: 999}); err != ErrContactBlockLimit {
		t.Fatalf("17th contact in block err = %v want block limit", err)
	}
	if q.Len() != ContactsPerBlockLimit {
		t.Fatalf("len %d want %d after refusal", q.Len(), ContactsPerBlockLimit)
	}
	// The next block still accepts contacts.
	push(PlannedContact{Frame: 128, StrokeID: 1000})
}

func TestPlanStrokeIntoKinds(t *testing.T) {
	const rate = 48000
	// Flam: grace (opposite hand) before main, tempo-independent gap.
	alt := NewHandAlternator(HandLeft, 4)
	var q ContactQueue
	n, err := PlanStrokeInto(alt, 7, 48000, 2, 12345, StrokeFlam, 0, 0.8, 152, rate, &q)
	if err != nil || n != 2 || q.Len() != 2 {
		t.Fatalf("flam n=%d err=%v len=%d", n, err, q.Len())
	}
	grace, _ := q.At(0)
	main, _ := q.At(1)
	if grace.Hand != HandRight || main.Hand != HandLeft {
		t.Fatalf("flam hands grace=%v main=%v want R/L", grace.Hand, main.Hand)
	}
	if gap := main.Frame - grace.Frame; gap != int64(FlamOffsetSamples(rate, DefaultFlamMS)) {
		t.Fatalf("flam gap %d want %d", gap, FlamOffsetSamples(rate, DefaultFlamMS))
	}
	if grace.Force >= main.Force {
		t.Fatalf("grace force %v not below main %v", grace.Force, main.Force)
	}
	// Double: paired same-hand second hit scaled 0.65..0.85, then alternation.
	alt = NewHandAlternator(HandLeft, 4)
	q.Reset()
	n, err = PlanStrokeInto(alt, 7, 48000, 3, 777, StrokeDouble, 100, 0.6, 120, rate, &q)
	if err != nil || n != 2 {
		t.Fatalf("double n=%d err=%v", n, err)
	}
	first, _ := q.At(0)
	second, _ := q.At(1)
	if first.Hand != HandLeft || second.Hand != HandLeft {
		t.Fatalf("double hands %v/%v want L/L", first.Hand, second.Hand)
	}
	if ratio := float64(second.Force) / float64(first.Force); ratio < 0.64 || ratio > 0.86 {
		t.Fatalf("double second ratio %v want 0.65..0.85", ratio)
	}
	if got := alt.Next(StrokeTap); got != HandRight {
		t.Fatalf("alternation after double = %v want right", got)
	}
	// Tap: single contact.
	q.Reset()
	alt = NewHandAlternator(HandRight, 4)
	n, err = PlanStrokeInto(alt, 7, 1000, 1, 42, StrokeTap, 90, 0.5, 120, rate, &q)
	if err != nil || n != 1 {
		t.Fatalf("tap n=%d err=%v", n, err)
	}
	c, _ := q.At(0)
	if c.Hand != HandRight || c.Lane != 1 || c.StrokeID != 42 || c.Frame != 1000 {
		t.Fatalf("tap contact %+v", c)
	}
}

func TestPlanStrokeIntoDoesNotAllocate(t *testing.T) {
	alt := NewHandAlternator(HandLeft, 4)
	var q ContactQueue
	count := testing.AllocsPerRun(200, func() {
		q.Reset()
		_, _ = PlanStrokeInto(alt, 99, 48000, 0, 1234, StrokeTap, 100, 0.7, 120, 48000, &q)
	})
	if count != 0 {
		t.Fatalf("PlanStrokeInto allocated %g times per run", count)
	}
	count = testing.AllocsPerRun(200, func() {
		q.Reset()
		_, _ = PlanStrokeInto(alt, 99, 48000, 0, 4321, StrokeBuzz, 100, 0.7, 120, 48000, &q)
	})
	if count != 0 {
		t.Fatalf("PlanStrokeInto(buzz) allocated %g times per run", count)
	}
}

func TestCompileRollContactsRebounds(t *testing.T) {
	const rate = 48000
	alt := NewHandAlternator(HandLeft, 4)
	var q ContactQueue
	const rollID = 77
	const duration = 24000 // 0.5 s at 48 kHz, 80 ms primaries
	n, err := CompileRollContacts(alt, 42, 1000, duration, 1, rollID, 80, rate, 0.85, 92, &q)
	if err != nil {
		t.Fatalf("compile roll: %v", err)
	}
	if n != q.Len() || n == 0 {
		t.Fatalf("roll count %d len %d", n, q.Len())
	}
	base := uint64(42) ^ rollID
	primaries := 0
	var prevFrame int64
	var prevPrimaryFrame int64
	var prevPrimaryForce float32
	var prevHand Hand
	reboundsForPrimary := 0
	var prevReboundFrame int64
	var prevReboundForce float64
	var prevGap float64
	for i := 0; i < q.Len(); i++ {
		c, _ := q.At(i)
		if c.ParentRollID != rollID {
			t.Fatalf("contact %d parent %d want %d", i, c.ParentRollID, rollID)
		}
		if c.Frame < 0 || c.Frame < prevFrame {
			t.Fatalf("contact %d frame %d out of order (prev %d)", i, c.Frame, prevFrame)
		}
		prevFrame = c.Frame
		isPrimary := (c.StrokeID-base)%16 == 0
		if isPrimary {
			if primaries > 0 {
				if reboundsForPrimary < 3 || reboundsForPrimary > 4 {
					t.Fatalf("primary %d rebounds %d want 3..4 (pressure >= 0.70)", primaries, reboundsForPrimary)
				}
				spacingMS := float64(c.Frame-prevPrimaryFrame) * 1000 / rate
				if spacingMS < 72 || spacingMS > 88 {
					t.Fatalf("primary spacing %.2f ms want ~80", spacingMS)
				}
				if c.Hand == prevHand {
					t.Fatalf("primary %d hand %v did not alternate", primaries, c.Hand)
				}
			}
			primaries++
			reboundsForPrimary = 0
			prevPrimaryFrame = c.Frame
			prevPrimaryForce = c.Force
			prevHand = c.Hand
			prevReboundForce = math.Inf(1)
			prevGap = 0
			continue
		}
		// Rebound of the current primary.
		reboundsForPrimary++
		gapMS := float64(c.Frame-prevReboundFrame) * 1000 / rate
		if reboundsForPrimary == 1 {
			gapMS = float64(c.Frame-prevPrimaryFrame) * 1000 / rate
			if gapMS < 11.9 || gapMS > 19.6 {
				t.Fatalf("first rebound gap %.2f ms want 12..19.5 (pressure >= 0.70)", gapMS)
			}
		} else {
			if ratio := gapMS / prevGap; ratio < 0.67 || ratio > 0.89 {
				t.Fatalf("rebound gap ratio %.3f want 0.68..0.88 (pressure >= 0.70)", ratio)
			}
		}
		prevGap = gapMS
		if float64(c.Force) >= prevReboundForce {
			t.Fatalf("rebound forces not diminishing: %v after %v", c.Force, prevReboundForce)
		}
		if float64(c.Force) > float64(prevPrimaryForce)*0.96 {
			t.Fatalf("rebound force %v too close to primary %v", c.Force, prevPrimaryForce)
		}
		if c.Hand != prevHand {
			t.Fatalf("rebound hand %v want primary hand %v", c.Hand, prevHand)
		}
		prevReboundFrame = c.Frame
		prevReboundForce = float64(c.Force)
	}
	if primaries < 6 {
		t.Fatalf("primaries %d want >=6 in 0.5 s at 80 ms", primaries)
	}
	if reboundsForPrimary < 3 || reboundsForPrimary > 4 {
		t.Fatalf("last primary rebounds %d want 3..4 (pressure >= 0.70)", reboundsForPrimary)
	}
}

func TestBuzzRollStateMatchesEnvelopeAndNoAlloc(t *testing.T) {
	var s BuzzRollState
	s.Start(48000, 4800, 0.75)
	env := BuzzRollEnvelope(48000, 4800, 0.75)
	for i, want := range env {
		if got := s.Next(); got != want {
			t.Fatalf("frame %d state %v want envelope %v", i, got, want)
		}
	}
	if got := s.Next(); got != 0 {
		t.Fatalf("exhausted state %v want 0", got)
	}
	s.Trigger()
	if got := s.Next(); got != env[0] {
		t.Fatalf("after trigger first frame %v want %v", got, env[0])
	}
	s.Reset()
	if got := s.Next(); got != 0 {
		t.Fatalf("after reset %v want 0", got)
	}
	var one BuzzRollState
	one.Start(48000, 1, 0.5)
	if got := one.Next(); got != 0 {
		t.Fatalf("1-frame roll %v want exact 0", got)
	}
	var zero BuzzRollState
	zero.Start(48000, 0, 0.5)
	if got := zero.Next(); got != 0 {
		t.Fatalf("0-frame roll %v want 0", got)
	}
	s.Start(48000, 4800, 0.75)
	if count := testing.AllocsPerRun(1000, func() { s.Next() }); count != 0 {
		t.Fatalf("BuzzRollState.Next allocated %g times per run", count)
	}
}
