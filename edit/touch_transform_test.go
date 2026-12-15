package edit

import (
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/seq"
)

func shapeTouchNote(tick, end int64, pitch, velocity uint8) seq.PerformedNote {
	return seq.PerformedNote{Tick: tick, EndTick: end, Note: pitch, Velocity: velocity}
}

func shapeTouchByPitch(t *testing.T, p *seq.Performance, pitch uint8) seq.PerformedNote {
	t.Helper()
	for _, note := range p.Notes {
		if note.Note == pitch {
			return note
		}
	}
	t.Fatalf("no note with pitch %d", pitch)
	return seq.PerformedNote{}
}

func TestShapeTouchVelocityRampAndAccent(t *testing.T) {
	// The notes are deliberately out of tick order: the ramp must run from
	// the earliest to the latest actual onset, not from the slice ends.
	build := func() *seq.Performance {
		return &seq.Performance{LengthTicks: 1920, Notes: []seq.PerformedNote{
			shapeTouchNote(960, 1200, 72, 80),
			shapeTouchNote(1440, 1680, 67, 120),
			shapeTouchNote(0, 240, 60, 100),
			shapeTouchNote(480, 720, 64, 60),
		}}
	}
	for _, check := range []struct {
		name               string
		start, end, accent int
		want               map[uint8]uint8
	}{
		{"pure ramp up", 40, 100, 0, map[uint8]uint8{60: 40, 64: 60, 72: 80, 67: 100}},
		{"pure ramp down", 100, 40, 0, map[uint8]uint8{60: 100, 64: 80, 72: 60, 67: 40}},
		{"half accent keeps half the original", 40, 100, 50, map[uint8]uint8{60: 70, 64: 60, 72: 80, 67: 110}},
		{"full accent is unchanged", 40, 100, 100, map[uint8]uint8{60: 100, 64: 60, 72: 80, 67: 120}},
		{"velocity extremes", 1, 127, 0, map[uint8]uint8{60: 1, 64: 43, 72: 85, 67: 127}},
	} {
		t.Run(check.name, func(t *testing.T) {
			p := build()
			if err := shapeTouch(p, check.start, check.end, 0, check.accent, 7); err != nil {
				t.Fatal(err)
			}
			if err := p.Validate(); err != nil {
				t.Fatal(err)
			}
			for pitch, velocity := range check.want {
				note := shapeTouchByPitch(t, p, pitch)
				if note.Velocity != velocity {
					t.Fatalf("pitch %d velocity = %d, want %d", pitch, note.Velocity, velocity)
				}
			}
			// Looseness 0 leaves every onset and duration alone.
			for _, note := range p.Notes {
				before := shapeTouchByPitch(t, build(), note.Note)
				if note.Tick != before.Tick || note.EndTick != before.EndTick {
					t.Fatalf("pitch %d moved to %d-%d at looseness 0", note.Note, note.Tick, note.EndTick)
				}
			}
		})
	}
}

func TestShapeTouchChordSharesVelocityAndTimingOffset(t *testing.T) {
	build := func() *seq.Performance {
		return &seq.Performance{LengthTicks: 1920, Notes: []seq.PerformedNote{
			shapeTouchNote(0, 240, 48, 50),
			shapeTouchNote(480, 720, 60, 70),
			shapeTouchNote(480, 720, 64, 90),
			shapeTouchNote(480, 960, 67, 110),
			shapeTouchNote(960, 1200, 72, 50),
		}}
	}
	// The chord at tick 480 sits halfway along the 40-to-100 ramp, so its
	// target is 70 against a mean velocity of 90: a -20 offset for every
	// member, preserving the chord's balance exactly.
	p := build()
	if err := shapeTouch(p, 40, 100, 0, 0, 42); err != nil {
		t.Fatal(err)
	}
	for pitch, velocity := range map[uint8]uint8{48: 40, 60: 50, 64: 70, 67: 90, 72: 100} {
		if got := shapeTouchByPitch(t, p, pitch).Velocity; got != velocity {
			t.Fatalf("pitch %d velocity = %d, want %d", pitch, got, velocity)
		}
	}

	// Half accent blends the chord mean halfway to the target: offset -10.
	p = build()
	if err := shapeTouch(p, 40, 100, 0, 50, 42); err != nil {
		t.Fatal(err)
	}
	for pitch, velocity := range map[uint8]uint8{60: 60, 64: 80, 67: 100} {
		if got := shapeTouchByPitch(t, p, pitch).Velocity; got != velocity {
			t.Fatalf("half-accent pitch %d velocity = %d, want %d", pitch, got, velocity)
		}
	}

	// Timing: the chord moves as one onset, durations and balance intact.
	p = build()
	if err := shapeTouch(p, 40, 100, 60, 0, 121); err != nil {
		t.Fatal(err)
	}
	chord := []uint8{60, 64, 67}
	for _, pitch := range chord {
		note := shapeTouchByPitch(t, p, pitch)
		if note.Tick != shapeTouchByPitch(t, p, chord[0]).Tick {
			t.Fatalf("chord member %d starts at %d, not with the chord", pitch, note.Tick)
		}
		if offset := note.Tick - 480; offset < -60 || offset > 60 {
			t.Fatalf("chord member %d moved by %d ticks at looseness 60", pitch, offset)
		}
	}
	for pitch, duration := range map[uint8]int64{60: 240, 64: 240, 67: 480} {
		note := shapeTouchByPitch(t, p, pitch)
		if note.EndTick-note.Tick != duration {
			t.Fatalf("pitch %d lasts %d ticks, want %d", pitch, note.EndTick-note.Tick, duration)
		}
	}
	if got := shapeTouchByPitch(t, p, 64).Velocity - shapeTouchByPitch(t, p, 60).Velocity; got != 20 {
		t.Fatalf("chord balance changed: upper member gained %d extra velocity", got)
	}
}

func TestShapeTouchVelocitySaturatesInsteadOfWrapping(t *testing.T) {
	// A loud chord member pushed past 127 saturates there; 182 must not wrap
	// around to a quiet velocity.
	p := &seq.Performance{LengthTicks: 1920, Notes: []seq.PerformedNote{
		shapeTouchNote(0, 240, 60, 120),
		shapeTouchNote(0, 240, 64, 10),
		shapeTouchNote(960, 1200, 72, 90),
	}}
	if err := shapeTouch(p, 127, 90, 0, 0, 1); err != nil {
		t.Fatal(err)
	}
	if got := shapeTouchByPitch(t, p, 60).Velocity; got != 127 {
		t.Fatalf("loud chord member velocity = %d, want saturated 127", got)
	}
	if got := shapeTouchByPitch(t, p, 64).Velocity; got != 72 {
		t.Fatalf("quiet chord member velocity = %d, want 72 (the shared +62 offset)", got)
	}

	// The same at the floor: a quiet member pushed below 1 saturates at 1.
	p = &seq.Performance{LengthTicks: 1920, Notes: []seq.PerformedNote{
		shapeTouchNote(0, 240, 48, 90),
		shapeTouchNote(960, 1200, 60, 120),
		shapeTouchNote(960, 1200, 64, 10),
	}}
	if err := shapeTouch(p, 50, 1, 0, 0, 1); err != nil {
		t.Fatal(err)
	}
	if got := shapeTouchByPitch(t, p, 64).Velocity; got != 1 {
		t.Fatalf("quiet chord member velocity = %d, want saturated 1", got)
	}
	if got := shapeTouchByPitch(t, p, 60).Velocity; got != 56 {
		t.Fatalf("loud chord member velocity = %d, want 56 (the shared -64 offset)", got)
	}
}

func TestShapeTouchTimingIsDeterministicAndPreservesLayers(t *testing.T) {
	build := func() *seq.Performance {
		return &seq.Performance{
			LengthTicks: 3840,
			Groups: []seq.ControlGroup{{Name: "touch", Points: []seq.GroupPoint{
				{Tick: 0, Value: expression.Controls{Pressure: .2, Timbre: .5}},
				{Tick: 960, Value: expression.Controls{PitchCents: 100, Pressure: .8, Timbre: .9}},
				{Tick: 3839, Value: expression.Controls{PitchCents: -50, Pressure: .3, Timbre: .4}},
			}}},
			Notes: []seq.PerformedNote{
				{Tick: 120, EndTick: 600, Note: 60, Velocity: 90, Group: 1, Articulation: expression.Legato,
					Expressions: []seq.PerformedExpression{
						{Tick: 0, Params: seq.Expression{Set: true, PitchCents: 25, Pressure: .2, Timbre: .7}},
						{Tick: 240, Params: seq.Expression{Set: true, PitchCents: 50, Pressure: .4, Timbre: .9, VibratoRateHz: 7, VibratoDepthCents: 12}},
					}},
				{Tick: 120, EndTick: 360, Note: 64, Velocity: 80, Group: 1, Articulation: expression.Staccato},
				{Tick: 960, EndTick: 1440, Note: 67, Velocity: 100,
					Expressions: []seq.PerformedExpression{
						{Tick: 0, Params: seq.Expression{Set: true, Pressure: .5, Timbre: .5}},
						{Tick: 479, Params: seq.Expression{Set: true, PitchCents: -25, Pressure: .9, Timbre: .1}},
					}},
				{Tick: 1920, EndTick: 2400, Note: 65, Velocity: 85, Group: 1},
			},
		}
	}
	original := build()
	base := clonePerformance(original)
	if err := shapeTouch(base, 70, 110, 120, 25, 1234); err != nil {
		t.Fatal(err)
	}
	again := clonePerformance(original)
	if err := shapeTouch(again, 70, 110, 120, 25, 1234); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(base, again) {
		t.Fatal("the same seed did not reproduce the same shaping")
	}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	if base.LengthTicks != original.LengthTicks || !reflect.DeepEqual(base.Groups, original.Groups) {
		t.Fatal("touch shaping changed the loop length or shared gesture lanes")
	}
	for i, note := range base.Notes {
		before := original.Notes[i]
		if note.Note != before.Note || note.Group != before.Group || note.Articulation != before.Articulation ||
			!reflect.DeepEqual(note.Expressions, before.Expressions) {
			t.Fatalf("note %d lost its pitch, group, articulation or expressions", i)
		}
		if note.EndTick-note.Tick != before.EndTick-before.Tick {
			t.Fatalf("note %d changed duration from %d to %d ticks", i, before.EndTick-before.Tick, note.EndTick-note.Tick)
		}
		if offset := note.Tick - before.Tick; offset < -120 || offset > 120 {
			t.Fatalf("note %d moved by %d ticks at looseness 120", i, offset)
		}
		if note.Velocity < 1 || note.Velocity > 127 {
			t.Fatalf("note %d velocity %d left the MIDI range", i, note.Velocity)
		}
	}
	if shapeTouchByPitch(t, base, 60).Tick != shapeTouchByPitch(t, base, 64).Tick {
		t.Fatal("simultaneous chord members received different timing offsets")
	}

	// Another seed changes the timing somewhere; slice order never does.
	changed := false
	for seed := 0; seed < 50 && !changed; seed++ {
		alt := clonePerformance(original)
		if err := shapeTouch(alt, 70, 110, 120, 25, seed); err != nil {
			t.Fatal(err)
		}
		for i := range alt.Notes {
			if alt.Notes[i].Tick != base.Notes[i].Tick {
				changed = true
			}
		}
	}
	if !changed {
		t.Fatal("no seed among 0-49 changed the timing from seed 1234")
	}
	shuffled := clonePerformance(original)
	for i, j := 0, len(shuffled.Notes)-1; i < j; i, j = i+1, j-1 {
		shuffled.Notes[i], shuffled.Notes[j] = shuffled.Notes[j], shuffled.Notes[i]
	}
	if err := shapeTouch(shuffled, 70, 110, 120, 25, 1234); err != nil {
		t.Fatal(err)
	}
	for _, pitch := range []uint8{60, 64, 65, 67} {
		if !reflect.DeepEqual(shapeTouchByPitch(t, shuffled, pitch), shapeTouchByPitch(t, base, pitch)) {
			t.Fatalf("pitch %d shaped differently when the slice order changed", pitch)
		}
	}
}

func TestShapeTouchSingleOnsetAndLoopBoundaries(t *testing.T) {
	// One note spans no ramp, so it takes the start velocity.
	p := &seq.Performance{LengthTicks: 960, Notes: []seq.PerformedNote{shapeTouchNote(240, 480, 60, 100)}}
	if err := shapeTouch(p, 30, 120, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if note := p.Notes[0]; note.Velocity != 30 || note.Tick != 240 || note.EndTick != 480 {
		t.Fatalf("single note shaped to %+v, want velocity 30 at 240-480", note)
	}

	// A lone chord is one onset group with the same rule, around its mean.
	p = &seq.Performance{LengthTicks: 960, Notes: []seq.PerformedNote{
		shapeTouchNote(240, 480, 60, 60),
		shapeTouchNote(240, 480, 64, 90),
	}}
	if err := shapeTouch(p, 30, 120, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if got := shapeTouchByPitch(t, p, 60).Velocity; got != 15 {
		t.Fatalf("single-chord lower member velocity = %d, want 15", got)
	}
	if got := shapeTouchByPitch(t, p, 64).Velocity; got != 45 {
		t.Fatalf("single-chord upper member velocity = %d, want 45", got)
	}

	// Notes starting at tick 0 and ending exactly at the loop end are valid
	// boundaries and stay put at looseness 0, at the extreme velocities.
	p = &seq.Performance{LengthTicks: 960, Notes: []seq.PerformedNote{
		shapeTouchNote(0, 240, 60, 10),
		shapeTouchNote(720, 960, 64, 20),
	}}
	if err := shapeTouch(p, 1, 127, 0, 0, 65535); err != nil {
		t.Fatal(err)
	}
	if note := shapeTouchByPitch(t, p, 60); note.Tick != 0 || note.Velocity != 1 {
		t.Fatalf("first-boundary note = %+v, want tick 0 velocity 1", note)
	}
	if note := shapeTouchByPitch(t, p, 64); note.EndTick != 960 || note.Velocity != 127 {
		t.Fatalf("last-boundary note = %+v, want end 960 velocity 127", note)
	}
}

func TestShapeTouchRefusesInvalidInput(t *testing.T) {
	build := func() *seq.Performance {
		return &seq.Performance{LengthTicks: 1920, Notes: []seq.PerformedNote{
			shapeTouchNote(240, 480, 60, 90),
			shapeTouchNote(720, 960, 64, 80),
		}}
	}
	for _, check := range []struct {
		name                                string
		start, end, looseness, accent, seed int
		want                                string
	}{
		{"start velocity 0", 0, 100, 0, 0, 0, "start velocity"},
		{"start velocity 128", 128, 100, 0, 0, 0, "start velocity"},
		{"end velocity 0", 50, 0, 0, 0, 0, "end velocity"},
		{"end velocity 128", 50, 128, 0, 0, 0, "end velocity"},
		{"looseness -1", 50, 100, -1, 0, 0, "looseness"},
		{"looseness 121", 50, 100, 121, 0, 0, "looseness"},
		{"accent -1", 50, 100, 0, -1, 0, "accent"},
		{"accent 101", 50, 100, 0, 101, 0, "accent"},
		{"seed -1", 50, 100, 0, 0, -1, "seed"},
		{"seed 65536", 50, 100, 0, 0, 65536, "seed"},
	} {
		t.Run(check.name, func(t *testing.T) {
			p := build()
			before := clonePerformance(p)
			err := shapeTouch(p, check.start, check.end, check.looseness, check.accent, check.seed)
			if err == nil || !strings.Contains(err.Error(), check.want) {
				t.Fatalf("refusal = %v, want an error naming %q", err, check.want)
			}
			if !reflect.DeepEqual(p, before) {
				t.Fatal("a refused shaping changed the performance")
			}
		})
	}

	// The boundary values themselves are accepted.
	for _, check := range []struct{ start, end, looseness, accent, seed int }{
		{1, 127, 0, 0, 0},
		{127, 1, 0, 100, 65535},
		{50, 60, 120, 50, 65535},
	} {
		p := &seq.Performance{LengthTicks: 1920, Notes: []seq.PerformedNote{
			shapeTouchNote(480, 720, 60, 90),
			shapeTouchNote(1440, 1680, 64, 80),
		}}
		if err := shapeTouch(p, check.start, check.end, check.looseness, check.accent, check.seed); err != nil {
			t.Fatalf("boundary values %+v refused: %v", check, err)
		}
		if err := p.Validate(); err != nil {
			t.Fatal(err)
		}
	}

	// An invalid incoming performance is refused before anything else, and
	// a nil one does not panic.
	broken := build()
	broken.Notes[0].Velocity = 0
	before := clonePerformance(broken)
	if err := shapeTouch(broken, 50, 60, 0, 0, 0); err == nil || !strings.Contains(err.Error(), "valid performance") {
		t.Fatalf("invalid performance refusal = %v", err)
	}
	if !reflect.DeepEqual(broken, before) {
		t.Fatal("refusing an invalid performance changed it")
	}
	if err := shapeTouch(nil, 50, 60, 0, 0, 0); err == nil {
		t.Fatal("a nil performance was shaped")
	}
	empty := &seq.Performance{LengthTicks: 960}
	if err := shapeTouch(empty, 50, 60, 0, 0, 0); err == nil {
		t.Fatal("an empty performance was shaped")
	}
}

func TestShapeTouchRefusesLoopOverflowAndOverlap(t *testing.T) {
	// Searching over seeds keeps these cases about the refusal itself: some
	// seeds move a boundary note outward, and those attempts must fail
	// cleanly, leaving the performance untouched. In the boundary fixtures
	// only the named note can leave the loop.
	t.Run("before the loop start", func(t *testing.T) {
		build := func() *seq.Performance {
			return &seq.Performance{LengthTicks: 960, Notes: []seq.PerformedNote{
				shapeTouchNote(0, 240, 60, 90),
				shapeTouchNote(480, 720, 64, 80),
			}}
		}
		found := false
		for seed := 0; seed < 500 && !found; seed++ {
			p := build()
			before := clonePerformance(p)
			err := shapeTouch(p, 50, 60, 120, 0, seed)
			if err == nil {
				continue
			}
			if !strings.Contains(err.Error(), "outside") {
				t.Fatalf("seed %d refusal = %v, want a loop-boundary refusal", seed, err)
			}
			if !reflect.DeepEqual(p, before) {
				t.Fatalf("seed %d refused shaping changed the performance", seed)
			}
			found = true
		}
		if !found {
			t.Fatal("no seed in 0-499 moved the first note before the loop")
		}
	})

	t.Run("past the loop end", func(t *testing.T) {
		build := func() *seq.Performance {
			return &seq.Performance{LengthTicks: 960, Notes: []seq.PerformedNote{
				shapeTouchNote(240, 480, 60, 90),
				shapeTouchNote(720, 960, 64, 80),
			}}
		}
		found := false
		for seed := 0; seed < 500 && !found; seed++ {
			p := build()
			before := clonePerformance(p)
			err := shapeTouch(p, 50, 60, 120, 0, seed)
			if err == nil {
				continue
			}
			if !strings.Contains(err.Error(), "outside") {
				t.Fatalf("seed %d refusal = %v, want a loop-boundary refusal", seed, err)
			}
			if !reflect.DeepEqual(p, before) {
				t.Fatalf("seed %d refused shaping changed the performance", seed)
			}
			found = true
		}
		if !found {
			t.Fatal("no seed in 0-499 moved the last note past the loop end")
		}
	})

	t.Run("overlapping repeated pitch", func(t *testing.T) {
		build := func() *seq.Performance {
			return &seq.Performance{LengthTicks: 960, Notes: []seq.PerformedNote{
				shapeTouchNote(0, 240, 60, 90),
				shapeTouchNote(260, 500, 60, 80),
			}}
		}
		found := false
		for seed := 0; seed < 1000 && !found; seed++ {
			p := build()
			before := clonePerformance(p)
			err := shapeTouch(p, 50, 60, 60, 0, seed)
			if err == nil {
				continue
			}
			if strings.Contains(err.Error(), "outside") {
				continue // a boundary refusal for this seed, not an overlap
			}
			if !strings.Contains(err.Error(), "overlap") {
				t.Fatalf("seed %d refusal = %v, want an overlap refusal", seed, err)
			}
			if !reflect.DeepEqual(p, before) {
				t.Fatalf("seed %d refused shaping changed the performance", seed)
			}
			found = true
		}
		if !found {
			t.Fatal("no seed in 0-999 made the repeated pitches overlap")
		}
	})
}
