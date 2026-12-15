package edit

import (
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/seq"
)

func motifTestPerformance() *seq.Performance {
	return &seq.Performance{
		LengthTicks: 3840,
		Notes: []seq.PerformedNote{
			{
				Tick: 0, EndTick: 480, Note: 60, Velocity: 100, Articulation: expression.Legato,
				Expressions: []seq.PerformedExpression{
					{Tick: 0, Params: seq.Expression{Set: true, PitchCents: 25, Pressure: .2, Timbre: .7, VibratoDepthCents: 10, VibratoRateHz: 5}},
					{Tick: 240, Params: seq.Expression{Set: true, PitchCents: -50, Pressure: .4, Timbre: .9}},
				},
			},
			{
				Tick: 480, EndTick: 960, Note: 64, Velocity: 90, Articulation: expression.Staccato,
				Expressions: []seq.PerformedExpression{
					{Tick: 120, Params: seq.Expression{Set: true, PitchCents: 10, Pressure: .6, Timbre: .5}},
				},
			},
			{Tick: 960, EndTick: 1920, Note: 67, Velocity: 50, Articulation: expression.Sustain},
		},
	}
}

func motifTestGroupedPerformance() *seq.Performance {
	p := motifTestPerformance()
	p.Groups = []seq.ControlGroup{{
		Name: "swell",
		Points: []seq.GroupPoint{
			{Tick: 0, Value: expression.Controls{PitchCents: 5, Pressure: .1, Timbre: .5}},
			{Tick: 480, Value: expression.Controls{PitchCents: -5, Pressure: .3, Timbre: .8}},
		},
	}}
	for i := range p.Notes {
		p.Notes[i].Group = 1
	}
	return p
}

func motifTestClone(p *seq.Performance) *seq.Performance {
	if p == nil {
		return nil
	}
	clone := &seq.Performance{LengthTicks: p.LengthTicks}
	if p.Groups != nil {
		clone.Groups = make([]seq.ControlGroup, len(p.Groups))
		for i, group := range p.Groups {
			clone.Groups[i].Name = group.Name
			if group.Points != nil {
				clone.Groups[i].Points = make([]seq.GroupPoint, len(group.Points))
				copy(clone.Groups[i].Points, group.Points)
			}
		}
	}
	if p.Notes != nil {
		clone.Notes = make([]seq.PerformedNote, len(p.Notes))
		for i, note := range p.Notes {
			clone.Notes[i] = note
			if note.Expressions != nil {
				clone.Notes[i].Expressions = make([]seq.PerformedExpression, len(note.Expressions))
				copy(clone.Notes[i].Expressions, note.Expressions)
			}
		}
	}
	return clone
}

func TestDevelopMotifRetrogradeReversesGatesAndKeepsRelativeExpressions(t *testing.T) {
	p := motifTestPerformance()
	// Present the first two notes out of start order; the result must still
	// be sorted stably by start.
	p.Notes[0], p.Notes[1] = p.Notes[1], p.Notes[0]
	fresh := motifTestPerformance()

	if err := developMotif(p, 0, "retrograde", 0, 0); err != nil {
		t.Fatal(err)
	}
	if p.LengthTicks != 3840 {
		t.Fatal("retrograde changed the loop length", p.LengthTicks)
	}
	want := []seq.PerformedNote{
		{Tick: 1920, EndTick: 2880, Note: 67, Velocity: 50, Articulation: expression.Sustain},
		{Tick: 2880, EndTick: 3360, Note: 64, Velocity: 90, Articulation: expression.Staccato, Expressions: fresh.Notes[1].Expressions},
		{Tick: 3360, EndTick: 3840, Note: 60, Velocity: 100, Articulation: expression.Legato, Expressions: fresh.Notes[0].Expressions},
	}
	if !reflect.DeepEqual(p.Notes, want) {
		t.Fatalf("retrograde gates or note-relative expressions changed\ngot  %#v\nwant %#v", p.Notes, want)
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestDevelopMotifAnswerAppendsDelayedTransposedCopy(t *testing.T) {
	for _, check := range []struct {
		name       string
		semitones  int
		delay      int64
		wantLength int64
		wantPitches [3]uint8
		wantTicks   [3]int64
	}{
		{"extends loop only to last copied end", 7, 3840, 5760, [3]uint8{67, 71, 74}, [3]int64{3840, 4320, 4800}},
		{"inside loop keeps length", 12, 1920, 3840, [3]uint8{72, 76, 79}, [3]int64{1920, 2400, 2880}},
	} {
		t.Run(check.name, func(t *testing.T) {
			p := motifTestPerformance()
			before := motifTestClone(p)
			if err := developMotif(p, 0, "answer", check.semitones, check.delay); err != nil {
				t.Fatal(err)
			}
			if len(p.Notes) != 6 || p.LengthTicks != check.wantLength {
				t.Fatalf("answer notes/length = %d/%d, want 6/%d", len(p.Notes), p.LengthTicks, check.wantLength)
			}
			if !reflect.DeepEqual(p.Notes[:3], before.Notes) {
				t.Fatalf("answer changed its source notes\ngot  %#v\nwant %#v", p.Notes[:3], before.Notes)
			}
			wantVelocities := [3]uint8{80, 72, 40}
			for i, source := range before.Notes {
				copied := p.Notes[3+i]
				if copied.Tick != check.wantTicks[i] || copied.EndTick != source.EndTick+check.delay ||
					copied.Note != check.wantPitches[i] || copied.Velocity != wantVelocities[i] ||
					copied.Articulation != source.Articulation || copied.Group != source.Group ||
					!reflect.DeepEqual(copied.Expressions, source.Expressions) {
					t.Fatalf("answer copy %d = %#v, want tick %d pitch %d velocity %d from %#v", i, copied, check.wantTicks[i], check.wantPitches[i], wantVelocities[i], source)
				}
			}
			for i := 1; i < len(p.Notes); i++ {
				if p.Notes[i].Tick < p.Notes[i-1].Tick {
					t.Fatal("answer notes are not sorted by start", p.Notes)
				}
			}
			// Copied expressions are clones: editing one must not reach the
			// source note it was copied from.
			p.Notes[3].Expressions[0].Params.Pressure = .99
			if p.Notes[0].Expressions[0].Params.Pressure == .99 {
				t.Fatal("answer copy aliases the source note expressions")
			}
			if err := p.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDevelopMotifContraryInvertsAroundEarliestPitch(t *testing.T) {
	p := motifTestPerformance()
	// The earliest note by tick is pitch 60, even though it is not first in
	// the slice; inversion is around that pitch.
	p.Notes = []seq.PerformedNote{p.Notes[1], p.Notes[2], p.Notes[0]}

	if err := developMotif(p, 0, "contrary", 5, 1920); err != nil {
		t.Fatal(err)
	}
	if len(p.Notes) != 6 || p.LengthTicks != 3840 {
		t.Fatalf("contrary notes/length = %d/%d, want 6/3840", len(p.Notes), p.LengthTicks)
	}
	wantPitches := []uint8{60, 64, 67, 65, 61, 58}
	wantTicks := []int64{0, 480, 960, 1920, 2400, 2880}
	wantVelocities := []uint8{100, 90, 50, 80, 72, 40}
	wantArticulations := []expression.Articulation{
		expression.Legato, expression.Staccato, expression.Sustain,
		expression.Legato, expression.Staccato, expression.Sustain,
	}
	for i, note := range p.Notes {
		if note.Note != wantPitches[i] || note.Tick != wantTicks[i] ||
			note.Velocity != wantVelocities[i] || note.Articulation != wantArticulations[i] {
			t.Fatalf("contrary note %d = %#v, want tick %d pitch %d velocity %d articulation %d",
				i, note, wantTicks[i], wantPitches[i], wantVelocities[i], wantArticulations[i])
		}
	}
	if !reflect.DeepEqual(p.Notes[3].Expressions, motifTestPerformance().Notes[0].Expressions) {
		t.Fatal("contrary copy lost or changed the source expressions", p.Notes[3].Expressions)
	}
}

func TestDevelopMotifAnswerPreservesGroupBindingAndLane(t *testing.T) {
	p := motifTestGroupedPerformance()
	before := motifTestClone(p)

	if err := developMotif(p, 0, "answer", 7, 1920); err != nil {
		t.Fatal(err)
	}
	// Documented group behaviour: copies keep the source Group ordinal and
	// the shared lane itself is left unchanged.
	if !reflect.DeepEqual(p.Groups, before.Groups) {
		t.Fatalf("answer changed the shared lane\ngot  %#v\nwant %#v", p.Groups, before.Groups)
	}
	if !reflect.DeepEqual(p.Notes[:3], before.Notes) {
		t.Fatalf("answer changed its grouped source notes\ngot  %#v\nwant %#v", p.Notes[:3], before.Notes)
	}
	wantPitches := [3]uint8{67, 71, 74}
	for i := range wantPitches {
		copied := p.Notes[3+i]
		if copied.Group != 1 || copied.Note != wantPitches[i] {
			t.Fatalf("answer copy %d = %#v, want group 1 pitch %d", i, copied, wantPitches[i])
		}
		if !reflect.DeepEqual(copied.Expressions, before.Notes[i].Expressions) {
			t.Fatalf("answer copy %d lost expressions: %#v", i, copied.Expressions)
		}
	}
}

func TestDevelopMotifRefusesSharedLanesForRetrograde(t *testing.T) {
	p := motifTestGroupedPerformance()
	before := motifTestClone(p)

	err := developMotif(p, 0, "retrograde", 0, 0)
	if err == nil || !strings.Contains(err.Error(), "shared") {
		t.Fatalf("retrograde with a shared lane = %v, want a shared-lane refusal", err)
	}
	if !reflect.DeepEqual(p, before) {
		t.Fatal("refused retrograde changed the performance")
	}
}

func TestDevelopMotifRefusesInvalidRequestsWithoutChangingPerformance(t *testing.T) {
	for _, check := range []struct {
		name      string
		setup     func(*seq.Performance)
		transpose int
		operation string
		semitones int
		delay     int64
		want      string
	}{
		{"unknown operation", nil, 0, "reverse", 0, 0, "choose retrograde, answer or contrary"},
		{"retrograde with shift", nil, 0, "retrograde", 1, 0, "set semitones and delay to 0"},
		{"retrograde with delay", nil, 0, "retrograde", 0, 1, "set semitones and delay to 0"},
		{"answer shift too large", nil, 0, "answer", 49, 0, "-48 to +48"},
		{"contrary shift too small", nil, 0, "contrary", -49, 0, "-48 to +48"},
		{"negative delay", nil, 0, "answer", 0, -1, "delay from 0 to the loop length"},
		{"delay past loop", nil, 0, "answer", 0, 3841, "delay from 0 to the loop length"},
		{"stored pitch above range", func(p *seq.Performance) {
			p.Notes = []seq.PerformedNote{{Tick: 0, EndTick: 480, Note: 120, Velocity: 90}}
		}, 0, "answer", 12, 0, "outside MIDI"},
		{"sounding pitch above range", func(p *seq.Performance) {
			p.Notes = []seq.PerformedNote{{Tick: 0, EndTick: 480, Note: 115, Velocity: 90}}
		}, 12, "answer", 5, 0, "outside MIDI"},
		{"sounding pitch below range", func(p *seq.Performance) {
			p.Notes = []seq.PerformedNote{{Tick: 0, EndTick: 480, Note: 5, Velocity: 90}}
		}, -12, "answer", -5, 0, "outside MIDI"},
		{"contrary inversion below range", func(p *seq.Performance) {
			p.Notes = []seq.PerformedNote{
				{Tick: 0, EndTick: 480, Note: 10, Velocity: 90},
				{Tick: 480, EndTick: 960, Note: 120, Velocity: 90},
			}
		}, 0, "contrary", 0, 1920, "outside MIDI"},
		{"unshifted undelayed answer overlaps", nil, 0, "answer", 0, 0, "overlapping gates"},
	} {
		t.Run(check.name, func(t *testing.T) {
			p := motifTestPerformance()
			if check.setup != nil {
				check.setup(p)
			}
			before := motifTestClone(p)
			err := developMotif(p, check.transpose, check.operation, check.semitones, check.delay)
			if err == nil || !strings.Contains(err.Error(), check.want) {
				t.Fatalf("developMotif = %v, want an error containing %q", err, check.want)
			}
			if !reflect.DeepEqual(p, before) {
				t.Fatal("refused motif development changed the performance")
			}
		})
	}
}

func TestDevelopMotifPreflightsLimitsWithoutExpanding(t *testing.T) {
	t.Run("note limit", func(t *testing.T) {
		p := &seq.Performance{LengthTicks: 6000, Notes: make([]seq.PerformedNote, seq.MaxPerformanceNotes)}
		for i := range p.Notes {
			p.Notes[i] = seq.PerformedNote{Tick: int64(i * 10), EndTick: int64(i*10 + 5), Note: uint8(60 + i%24), Velocity: 90}
		}
		before := motifTestClone(p)
		err := developMotif(p, 0, "answer", 12, 0)
		if err == nil || !strings.Contains(err.Error(), "512-note limit") {
			t.Fatalf("answer at the note limit = %v, want a 512-note refusal", err)
		}
		if !reflect.DeepEqual(p, before) {
			t.Fatal("note-limit refusal expanded or changed the performance")
		}
	})

	t.Run("expression limit", func(t *testing.T) {
		expressions := make([]seq.PerformedExpression, 40000)
		for i := range expressions {
			expressions[i] = seq.PerformedExpression{Tick: int64(i), Params: seq.Expression{Set: true, Timbre: .5}}
		}
		p := &seq.Performance{LengthTicks: 40000, Notes: []seq.PerformedNote{
			{Tick: 0, EndTick: 40000, Note: 60, Velocity: 90, Expressions: expressions},
		}}
		before := motifTestClone(p)
		err := developMotif(p, 0, "answer", 12, 0)
		if err == nil || !strings.Contains(err.Error(), "65536") {
			t.Fatalf("answer at the expression limit = %v, want a 65536-point refusal", err)
		}
		if !reflect.DeepEqual(p, before) {
			t.Fatal("expression-limit refusal expanded or changed the performance")
		}
	})

	t.Run("loop length limit", func(t *testing.T) {
		p := &seq.Performance{LengthTicks: 1 << 40, Notes: []seq.PerformedNote{
			{Tick: 0, EndTick: 1 << 40, Note: 60, Velocity: 90},
		}}
		before := motifTestClone(p)
		err := developMotif(p, 0, "answer", 0, 1<<40)
		if err == nil || !strings.Contains(err.Error(), "would extend the loop") {
			t.Fatalf("answer past the loop limit = %v, want an extension refusal", err)
		}
		if !reflect.DeepEqual(p, before) {
			t.Fatal("loop-limit refusal expanded or changed the performance")
		}
	})
}

func TestDevelopMotifAnswerRoundsVelocityAndSortsStably(t *testing.T) {
	t.Run("velocity rounding never reaches zero", func(t *testing.T) {
		p := &seq.Performance{LengthTicks: 3840, Notes: []seq.PerformedNote{
			{Tick: 0, EndTick: 480, Note: 60, Velocity: 1},
			{Tick: 480, EndTick: 960, Note: 62, Velocity: 2},
			{Tick: 960, EndTick: 1440, Note: 64, Velocity: 127},
		}}
		if err := developMotif(p, 0, "answer", 0, 1920); err != nil {
			t.Fatal(err)
		}
		// Source velocities are 1, 2, 127; copies round 80 percent to
		// 1, 2 and 102 respectively.
		wantVelocities := []uint8{1, 2, 127, 1, 2, 102}
		for i, note := range p.Notes {
			if note.Velocity != wantVelocities[i] {
				t.Fatalf("note %d velocity = %d, want %d", i, note.Velocity, wantVelocities[i])
			}
		}
	})

	t.Run("stable order for equal starts", func(t *testing.T) {
		p := &seq.Performance{LengthTicks: 3840, Notes: []seq.PerformedNote{
			{Tick: 0, EndTick: 480, Note: 60, Velocity: 90},
			{Tick: 0, EndTick: 480, Note: 64, Velocity: 80},
		}}
		if err := developMotif(p, 0, "answer", 12, 0); err != nil {
			t.Fatal(err)
		}
		wantPitches := []uint8{60, 64, 72, 76}
		for i, note := range p.Notes {
			if note.Note != wantPitches[i] {
				t.Fatalf("stable order note %d pitch = %d, want %d (%v)", i, note.Note, wantPitches[i], p.Notes)
			}
		}
	})
}

func TestDevelopMotifRejectsNilAndInvalidPerformances(t *testing.T) {
	if err := developMotif(nil, 0, "retrograde", 0, 0); err == nil {
		t.Fatal("nil performance was accepted")
	}
	p := &seq.Performance{LengthTicks: 3840}
	if err := developMotif(p, 0, "answer", 7, 0); err == nil {
		t.Fatal("performance with no notes was accepted")
	}
	if p.LengthTicks != 3840 || len(p.Notes) != 0 {
		t.Fatal("invalid performance changed", p)
	}
}
