package edit

import (
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/seq"
)

func pickedChordExpression(tick int64, cents float32) seq.PerformedExpression {
	return seq.PerformedExpression{
		Tick: tick,
		Params: seq.Expression{
			PitchCents: cents,
			Pressure:   0.5,
			Timbre:     0.5,
			Set:        true,
		},
	}
}

// pickedChordPerformance is one unsorted three-note chord at tick 1000
// (notes deliberately out of pitch order, with unequal gates) plus a
// single note at tick 2000. The chord notes share group lane 1 and a
// legato articulation.
func pickedChordPerformance() *seq.Performance {
	p := &seq.Performance{
		LengthTicks: 3840,
		Notes: []seq.PerformedNote{
			{
				Tick: 1000, EndTick: 1800, Note: 67, Velocity: 100,
				Expressions: []seq.PerformedExpression{
					pickedChordExpression(0, 30),
					pickedChordExpression(400, 40),
					pickedChordExpression(800, 50),
				},
			},
			{
				Tick: 1000, EndTick: 1400, Note: 60, Velocity: 100,
				Expressions: []seq.PerformedExpression{
					pickedChordExpression(0, -10),
					pickedChordExpression(200, 0),
					pickedChordExpression(400, 10),
				},
			},
			{
				Tick: 1000, EndTick: 1600, Note: 64, Velocity: 100,
				Expressions: []seq.PerformedExpression{
					pickedChordExpression(0, 20),
					pickedChordExpression(300, 21),
					pickedChordExpression(600, 22),
				},
			},
			{Tick: 2000, EndTick: 2400, Note: 72, Velocity: 90},
		},
		Groups: []seq.ControlGroup{
			{
				Name:   "touch",
				Points: []seq.GroupPoint{{Tick: 0, Value: expression.Controls{PitchCents: 5, Pressure: 0.25, Timbre: 0.5}}},
			},
		},
	}
	for i := 0; i < 3; i++ {
		p.Notes[i].Articulation = expression.Legato
		p.Notes[i].Group = 1
	}
	return p
}

func pickedSinglesPerformance() *seq.Performance {
	return &seq.Performance{
		LengthTicks: 3840,
		Notes: []seq.PerformedNote{
			{
				Tick: 2000, EndTick: 2400, Note: 72, Velocity: 90,
				Expressions: []seq.PerformedExpression{
					pickedChordExpression(0, 5),
					pickedChordExpression(200, 6),
					pickedChordExpression(400, 7),
				},
			},
			{
				Tick: 1000, EndTick: 1400, Note: 60, Velocity: 100,
				Expressions: []seq.PerformedExpression{
					pickedChordExpression(0, -5),
					pickedChordExpression(200, 0),
					pickedChordExpression(400, 5),
				},
			},
		},
	}
}

func pickedNoteByPitch(t *testing.T, p *seq.Performance, pitch uint8) seq.PerformedNote {
	t.Helper()
	for _, note := range p.Notes {
		if note.Note == pitch {
			return note
		}
	}
	t.Fatalf("performance has no pitch %d", pitch)
	return seq.PerformedNote{}
}

func pickedExpressionTicks(note seq.PerformedNote) []int64 {
	var ticks []int64
	for _, point := range note.Expressions {
		ticks = append(ticks, point.Tick)
	}
	return ticks
}

func pickedExpressionCents(note seq.PerformedNote) []float32 {
	var cents []float32
	for _, point := range note.Expressions {
		cents = append(cents, point.Params.PitchCents)
	}
	return cents
}

func pickedPitches(p *seq.Performance) []uint8 {
	var pitches []uint8
	for _, note := range p.Notes {
		pitches = append(pitches, note.Note)
	}
	return pitches
}

func TestPickChordsDownPicksLowToHighPreservingEndsAndExpressions(t *testing.T) {
	p := pickedChordPerformance()
	if err := pickChords(p, "down", 10, 0); err != nil {
		t.Fatal(err)
	}
	if got, want := pickedPitches(p), []uint8{60, 64, 67, 72}; !reflect.DeepEqual(got, want) {
		t.Fatal("notes not sorted by picked start", got, want)
	}
	checks := []struct {
		pitch      uint8
		tick, end  int64
		velocity   uint8
		expression []int64
		cents      []float32
	}{
		{60, 1000, 1400, 100, []int64{0, 200, 400}, []float32{-10, 0, 10}},
		{64, 1010, 1600, 98, []int64{0, 295, 590}, []float32{20, 21, 22}},
		{67, 1020, 1800, 96, []int64{0, 390, 780}, []float32{30, 40, 50}},
	}
	for _, check := range checks {
		note := pickedNoteByPitch(t, p, check.pitch)
		if note.Tick != check.tick || note.EndTick != check.end || note.Velocity != check.velocity {
			t.Fatalf("pitch %d picked timing/velocity = tick %d end %d velocity %d, want %d/%d/%d",
				check.pitch, note.Tick, note.EndTick, note.Velocity, check.tick, check.end, check.velocity)
		}
		if got := pickedExpressionTicks(note); !reflect.DeepEqual(got, check.expression) {
			t.Fatalf("pitch %d expression ticks = %v, want %v", check.pitch, got, check.expression)
		}
		if got := pickedExpressionCents(note); !reflect.DeepEqual(got, check.cents) {
			t.Fatalf("pitch %d expression values changed = %v, want %v", check.pitch, got, check.cents)
		}
		if note.Articulation != expression.Legato || note.Group != 1 {
			t.Fatalf("pitch %d lost articulation or group: %+v", check.pitch, note)
		}
	}
	single := pickedNoteByPitch(t, p, 72)
	if single.Tick != 2000 || single.EndTick != 2400 || single.Velocity != 90 || len(single.Expressions) != 0 {
		t.Fatal("single note was staggered or retimed", single)
	}
	if len(p.Groups) != 1 || p.Groups[0].Name != "touch" || len(p.Groups[0].Points) != 1 ||
		p.Groups[0].Points[0].Tick != 0 || p.Groups[0].Points[0].Value.PitchCents != 5 {
		t.Fatal("shared gesture lane changed", p.Groups)
	}
	if err := p.Validate(); err != nil {
		t.Fatal("picked performance does not validate", err)
	}
}

func TestPickChordsUpPicksHighToLow(t *testing.T) {
	p := pickedChordPerformance()
	if err := pickChords(p, "up", 10, 0); err != nil {
		t.Fatal(err)
	}
	if got, want := pickedPitches(p), []uint8{67, 64, 60, 72}; !reflect.DeepEqual(got, want) {
		t.Fatal("up stroke order", got, want)
	}
	checks := []struct {
		pitch      uint8
		tick, end  int64
		velocity   uint8
		expression []int64
	}{
		{67, 1000, 1800, 100, []int64{0, 400, 800}},
		{64, 1010, 1600, 98, []int64{0, 295, 590}},
		{60, 1020, 1400, 96, []int64{0, 190, 380}},
	}
	for _, check := range checks {
		note := pickedNoteByPitch(t, p, check.pitch)
		if note.Tick != check.tick || note.EndTick != check.end || note.Velocity != check.velocity {
			t.Fatalf("pitch %d up timing/velocity = %d/%d/%d, want %d/%d/%d",
				check.pitch, note.Tick, note.EndTick, note.Velocity, check.tick, check.end, check.velocity)
		}
		if got := pickedExpressionTicks(note); !reflect.DeepEqual(got, check.expression) {
			t.Fatalf("pitch %d expression ticks = %v, want %v", check.pitch, got, check.expression)
		}
	}
}

func TestPickChordsAlternateStrokesPerOnsetIndependentOfSingles(t *testing.T) {
	note := func(pitch uint8, tick, end int64, velocity uint8) seq.PerformedNote {
		return seq.PerformedNote{Tick: tick, EndTick: end, Note: pitch, Velocity: velocity}
	}
	// Deliberately scrambled: the single note at 1500 sits between the
	// first and second chords and must not consume an alternate turn.
	p := &seq.Performance{
		LengthTicks: 3840,
		Notes: []seq.PerformedNote{
			note(62, 3000, 3400, 100),
			note(72, 1500, 1900, 90),
			note(65, 2000, 2800, 100),
			note(57, 2000, 2800, 100),
			note(67, 1000, 1800, 100),
			note(60, 1000, 1800, 100),
			note(61, 2000, 2800, 100),
			note(66, 3000, 3400, 100),
			note(64, 1000, 1800, 100),
		},
	}
	if err := pickChords(p, "alternate", 10, 0); err != nil {
		t.Fatal(err)
	}
	// First chord down (60,64,67), single untouched, second chord up
	// (65,61,57), third chord down again (62,66).
	wantPitches := []uint8{60, 64, 67, 72, 65, 61, 57, 62, 66}
	wantTicks := []int64{1000, 1010, 1020, 1500, 2000, 2010, 2020, 3000, 3010}
	wantVelocities := []uint8{100, 98, 96, 90, 100, 98, 96, 100, 98}
	var ticks []int64
	var velocities []uint8
	for _, n := range p.Notes {
		ticks = append(ticks, n.Tick)
		velocities = append(velocities, n.Velocity)
	}
	if got := pickedPitches(p); !reflect.DeepEqual(got, wantPitches) {
		t.Fatal("alternate pitch order", got, wantPitches)
	}
	if !reflect.DeepEqual(ticks, wantTicks) {
		t.Fatal("alternate ticks", ticks, wantTicks)
	}
	if !reflect.DeepEqual(velocities, wantVelocities) {
		t.Fatal("alternate velocities (later strings roll off)", velocities, wantVelocities)
	}
}

func TestPickChordsMuteShortensRemainingGateOfUnequalNotes(t *testing.T) {
	p := pickedChordPerformance()
	if err := pickChords(p, "down", 20, 50); err != nil {
		t.Fatal(err)
	}
	// Mute is taken from the gate remaining after each stagger, and
	// each note keeps its own end as the starting point, so unequal
	// gates stay unequal: 400->200, 580 remaining->290, 760->380 ticks.
	checks := []struct {
		pitch      uint8
		tick, end  int64
		expression []int64
	}{
		{60, 1000, 1200, []int64{0, 100, 200}},
		{64, 1020, 1310, []int64{0, 145, 290}},
		{67, 1040, 1420, []int64{0, 190, 380}},
		{72, 2000, 2200, nil},
	}
	for _, check := range checks {
		note := pickedNoteByPitch(t, p, check.pitch)
		if note.Tick != check.tick || note.EndTick != check.end {
			t.Fatalf("pitch %d muted gate = %d..%d, want %d..%d",
				check.pitch, note.Tick, note.EndTick, check.tick, check.end)
		}
		if got := pickedExpressionTicks(note); !reflect.DeepEqual(got, check.expression) {
			t.Fatalf("pitch %d muted expression ticks = %v, want %v", check.pitch, got, check.expression)
		}
	}
}

func TestPickChordsSortsStablyByStart(t *testing.T) {
	p := &seq.Performance{
		LengthTicks: 3840,
		Notes: []seq.PerformedNote{
			{Tick: 1010, EndTick: 1500, Note: 72, Velocity: 90},
			{Tick: 1000, EndTick: 2000, Note: 64, Velocity: 100},
			{Tick: 1000, EndTick: 2000, Note: 60, Velocity: 100},
		},
	}
	if err := pickChords(p, "down", 10, 0); err != nil {
		t.Fatal(err)
	}
	// Pitch 64 is picked onto tick 1010, the single note's tick. The
	// sort is stable, so the single (earlier in the input) stays first.
	if got, want := pickedPitches(p), []uint8{60, 72, 64}; !reflect.DeepEqual(got, want) {
		t.Fatal("stable sort by start", got, want)
	}
}

func TestPickChordsWithoutChordsRefusesUnlessMuting(t *testing.T) {
	p := pickedSinglesPerformance()
	err := pickChords(p, "down", 10, 0)
	if err == nil || !strings.Contains(err.Error(), "no chord") {
		t.Fatal("mute-free picking without a chord must be refused", err)
	}
	if p.Notes[0].Note != 72 || p.Notes[0].Tick != 2000 || p.Notes[1].Note != 60 || p.Notes[1].Tick != 1000 {
		t.Fatal("refused picking changed the performance", p.Notes)
	}

	// With mute, the same performance is a mute-only picking: gates
	// halve, expressions rescale, velocities are untouched (no stroke
	// roll-off for single notes) and notes sort by their starts.
	p = pickedSinglesPerformance()
	if err := pickChords(p, "down", 10, 50); err != nil {
		t.Fatal(err)
	}
	if got, want := pickedPitches(p), []uint8{60, 72}; !reflect.DeepEqual(got, want) {
		t.Fatal("mute-only notes not sorted by start", got, want)
	}
	for _, pitch := range []uint8{60, 72} {
		note := pickedNoteByPitch(t, p, pitch)
		wantVelocity := uint8(100)
		if pitch == 72 {
			wantVelocity = 90
		}
		if note.Velocity != wantVelocity {
			t.Fatalf("pitch %d velocity changed without a stroke: %d", pitch, note.Velocity)
		}
		if got, want := pickedExpressionTicks(note), []int64{0, 100, 200}; !reflect.DeepEqual(got, want) {
			t.Fatalf("pitch %d mute-only expression ticks = %v, want %v", pitch, got, want)
		}
	}
	if note := pickedNoteByPitch(t, p, 60); note.EndTick != 1200 {
		t.Fatal("pitch 60 muted end", note.EndTick, 1200)
	}
	if note := pickedNoteByPitch(t, p, 72); note.EndTick != 2200 {
		t.Fatal("pitch 72 muted end", note.EndTick, 2200)
	}
}

func TestPickChordsRefusesExpressionCollisions(t *testing.T) {
	p := &seq.Performance{
		LengthTicks: 3840,
		Notes: []seq.PerformedNote{
			{
				Tick: 1000, EndTick: 1100, Note: 64, Velocity: 100,
				Expressions: []seq.PerformedExpression{
					pickedChordExpression(0, 0),
					pickedChordExpression(1, 10),
					pickedChordExpression(2, 20),
				},
			},
			{Tick: 1000, EndTick: 1100, Note: 60, Velocity: 100},
		},
	}
	// A 90% mute leaves pitch 64 a 9-tick gate; its expressions at
	// relative ticks 0 and 1 would both land on tick 0.
	err := pickChords(p, "down", 10, 90)
	if err == nil || !strings.Contains(err.Error(), "collide") || !strings.Contains(err.Error(), "reduce mute") {
		t.Fatal("colliding expressions must be refused with a fix", err)
	}
	note := p.Notes[0]
	if note.Tick != 1000 || note.EndTick != 1100 || note.Velocity != 100 ||
		!reflect.DeepEqual(pickedExpressionTicks(note), []int64{0, 1, 2}) {
		t.Fatal("refused collision changed the performance", note)
	}
}

func TestPickChordsRefusesStaggerBeyondGateAndVanishingMute(t *testing.T) {
	beyond := &seq.Performance{
		LengthTicks: 3840,
		Notes: []seq.PerformedNote{
			{Tick: 1000, EndTick: 1050, Note: 60, Velocity: 100},
			{Tick: 1000, EndTick: 1050, Note: 64, Velocity: 100},
			{Tick: 1000, EndTick: 1050, Note: 67, Velocity: 100},
		},
	}
	err := pickChords(beyond, "down", 120, 0)
	if err == nil || !strings.Contains(err.Error(), "beyond its end") || !strings.Contains(err.Error(), "reduce spacing") {
		t.Fatal("stagger past a note's end must be refused with a fix", err)
	}
	for _, note := range beyond.Notes {
		if note.Tick != 1000 || note.EndTick != 1050 {
			t.Fatal("refused stagger changed the performance", note)
		}
	}

	vanishing := &seq.Performance{
		LengthTicks: 3840,
		Notes: []seq.PerformedNote{
			{Tick: 1000, EndTick: 1003, Note: 60, Velocity: 100},
			{Tick: 1000, EndTick: 1003, Note: 64, Velocity: 100},
		},
	}
	err = pickChords(vanishing, "down", 1, 90)
	if err == nil || !strings.Contains(err.Error(), "less than one tick") {
		t.Fatal("a mute leaving no gate tick must be refused", err)
	}
	if vanishing.Notes[0].EndTick != 1003 {
		t.Fatal("refused vanishing mute changed the performance", vanishing.Notes[0])
	}
}

func TestPickChordsRefusesInvalidArgumentsAndPerformance(t *testing.T) {
	for _, check := range []struct {
		name      string
		direction string
		spacing   int
		mute      int
		want      string
	}{
		{"direction", "sideways", 10, 0, "pick direction"},
		{"spacing too small", "down", 0, 0, "pick spacing"},
		{"spacing too large", "down", 121, 0, "pick spacing"},
		{"mute negative", "down", 10, -1, "pick mute"},
		{"mute too large", "down", 10, 91, "pick mute"},
	} {
		t.Run(check.name, func(t *testing.T) {
			p := pickedChordPerformance()
			err := pickChords(p, check.direction, check.spacing, check.mute)
			if err == nil || !strings.Contains(err.Error(), check.want) {
				t.Fatal("invalid picking arguments must be refused", check, err)
			}
			if p.Notes[0].Note != 67 || p.Notes[0].Tick != 1000 || p.Notes[0].EndTick != 1800 {
				t.Fatal("refused arguments changed the performance", p.Notes[0])
			}
		})
	}

	if err := pickChords(nil, "down", 10, 0); err == nil || !strings.Contains(err.Error(), "does not validate") {
		t.Fatal("nil performance must be refused", err)
	}

	invalid := pickedChordPerformance()
	invalid.Notes[0].EndTick = invalid.Notes[0].Tick
	if err := pickChords(invalid, "down", 10, 0); err == nil || !strings.Contains(err.Error(), "does not validate") {
		t.Fatal("invalid performance must be refused before picking", err)
	}
}
