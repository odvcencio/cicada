package edit

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/seq"
)

func singTestNote(tick, end int64, pitch, velocity uint8) seq.PerformedNote {
	return seq.PerformedNote{Tick: tick, EndTick: end, Note: pitch, Velocity: velocity}
}

func singTestByPitch(t *testing.T, p *seq.Performance, pitch uint8) seq.PerformedNote {
	t.Helper()
	for _, note := range p.Notes {
		if note.Note == pitch {
			return note
		}
	}
	t.Fatalf("performance has no pitch %d", pitch)
	return seq.PerformedNote{}
}

func singTestTicks(note seq.PerformedNote) []int64 {
	ticks := make([]int64, len(note.Expressions))
	for i, point := range note.Expressions {
		ticks[i] = point.Tick
	}
	return ticks
}

func singTestTimbres(note seq.PerformedNote) []float32 {
	timbres := make([]float32, len(note.Expressions))
	for i, point := range note.Expressions {
		timbres[i] = point.Params.Timbre
	}
	return timbres
}

func singTestCents(note seq.PerformedNote) []float32 {
	cents := make([]float32, len(note.Expressions))
	for i, point := range note.Expressions {
		cents[i] = point.Params.PitchCents
	}
	return cents
}

func singTestPressures(note seq.PerformedNote) []float32 {
	pressures := make([]float32, len(note.Expressions))
	for i, point := range note.Expressions {
		pressures[i] = point.Params.Pressure
	}
	return pressures
}

// singTestSustain returns the note's fullest-pressure point: the sustain,
// which carries the resolved pitch and the vowel timbre.
func singTestSustain(note seq.PerformedNote) seq.PerformedExpression {
	best := note.Expressions[0]
	for _, point := range note.Expressions[1:] {
		if point.Params.Pressure > best.Params.Pressure {
			best = point
		}
	}
	return best
}

func singTestNear(t *testing.T, what string, got, want float32) {
	t.Helper()
	if math.Abs(float64(got-want)) > 1e-6 {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func singTestNearAll(t *testing.T, what string, got, want []float32) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
	for i := range got {
		singTestNear(t, what, got[i], want[i])
	}
}

// singTestSinglePerformance is one velocity-127 note of the given duration
// starting at tick 480 of a 1920-tick loop, in an otherwise empty gate.
func singTestSinglePerformance(duration int64, pitch, velocity uint8) *seq.Performance {
	return &seq.Performance{
		LengthTicks: 1920,
		Notes:       []seq.PerformedNote{singTestNote(480, 480+duration, pitch, velocity)},
	}
}

func TestSingSyllablesVowelAnchors(t *testing.T) {
	for _, check := range []struct {
		token string
		want  float32
	}{
		{"oo", 0}, {"u", 0},
		{"oh", .25}, {"o", .25},
		{"ah", .5}, {"a", .5},
		{"eh", .75}, {"e", .75},
		{"ee", 1}, {"i", 1},
		{"AH", .5}, {"Oo", 0},
	} {
		t.Run(check.token, func(t *testing.T) {
			p := singTestSinglePerformance(960, 60, 127)
			if err := singSyllables(p, check.token, 0); err != nil {
				t.Fatal(err)
			}
			if err := p.Validate(); err != nil {
				t.Fatal(err)
			}
			note := p.Notes[0]
			if note.Tick != 480 || note.EndTick != 1440 || note.Note != 60 || note.Velocity != 127 {
				t.Fatalf("singing changed the note itself: %+v", note)
			}
			if got, want := singTestTicks(note), []int64{0, 240, 959}; !reflect.DeepEqual(got, want) {
				t.Fatalf("gesture ticks = %v, want onset/sustain/release %v", got, want)
			}
			singTestNearAll(t, "timbres", singTestTimbres(note), []float32{check.want, check.want, check.want})
			singTestNearAll(t, "pitch cents", singTestCents(note), []float32{0, 0, 0})
			// Velocity 127 sustains at full pressure; the consonant onset
			// sits at 65% and the release at 80% of it.
			singTestNearAll(t, "pressures", singTestPressures(note), []float32{.65, 1, .8})
			if got := singTestSustain(note).Params.Timbre; got != check.want {
				t.Fatalf("sustain timbre = %v, want vowel anchor %v", got, check.want)
			}
		})
	}
}

func TestSingSyllablesWordsAndDiphthongs(t *testing.T) {
	for _, check := range []struct {
		token       string
		start, end  float32
		diphthong   bool
	}{
		{"moon", 0, 0, false},
		{"love", .25, .25, false},
		{"light", 1, 1, false},
		{"time", 1, 1, false},
		{"sing", 1, 1, false},
		{"out", .25, 0, true},
		{"oil", .25, 1, true},
		{"ai", .5, 1, true},
		{"au", .5, 0, true},
		{"ou", .25, 0, true},
	} {
		t.Run(check.token, func(t *testing.T) {
			p := singTestSinglePerformance(960, 60, 127)
			if err := singSyllables(p, check.token, 10); err != nil {
				t.Fatal(err)
			}
			note := p.Notes[0]
			if check.diphthong {
				if got, want := singTestTicks(note), []int64{0, 240, 480, 959}; !reflect.DeepEqual(got, want) {
					t.Fatalf("diphthong gesture ticks = %v, want %v", got, want)
				}
				singTestNearAll(t, "timbres", singTestTimbres(note),
					[]float32{check.start, check.start, check.end, check.end})
				singTestNearAll(t, "pressures", singTestPressures(note), []float32{.65, 1, 1, .8})
			} else {
				if got, want := singTestTicks(note), []int64{0, 240, 959}; !reflect.DeepEqual(got, want) {
					t.Fatalf("word gesture ticks = %v, want %v", got, want)
				}
				singTestNearAll(t, "timbres", singTestTimbres(note),
					[]float32{check.start, check.start, check.start})
			}
			singTestNear(t, "onset scoop", note.Expressions[0].Params.PitchCents, -10)
			for _, point := range note.Expressions[1:] {
				if point.Params.PitchCents != 0 {
					t.Fatalf("pitch after the scoop = %v, want resolved 0", point.Params.PitchCents)
				}
			}
		})
	}
}

func TestSingSyllablesSeparatorsAndHold(t *testing.T) {
	build := func() *seq.Performance {
		return &seq.Performance{LengthTicks: 1920, Notes: []seq.PerformedNote{
			singTestNote(0, 240, 60, 127),
			singTestNote(480, 720, 62, 127),
			singTestNote(960, 1200, 64, 127),
			singTestNote(1440, 1680, 65, 127),
		}}
	}
	// Spaces, hyphens, tabs and newlines are all just syllable separators.
	var reference *seq.Performance
	for _, lyrics := range []string{"oo ah-ee _", "oo-ah ee   _", " oo\nah\t-\tee _ "} {
		p := build()
		if err := singSyllables(p, lyrics, 20); err != nil {
			t.Fatalf("lyrics %q refused: %v", lyrics, err)
		}
		if reference == nil {
			reference = p
			continue
		}
		if !reflect.DeepEqual(p, reference) {
			t.Fatalf("lyrics %q sang differently from the space-separated form", lyrics)
		}
	}
	for pitch, want := range map[uint8]float32{60: 0, 62: .5, 64: 1, 65: 1} {
		note := singTestByPitch(t, reference, pitch)
		if got := singTestSustain(note).Params.Timbre; got != want {
			t.Fatalf("pitch %d sustain timbre = %v, want %v ('_' holds the ee)", pitch, got, want)
		}
		if len(note.Expressions) != 3 {
			t.Fatalf("pitch %d gestures = %+v, want onset/sustain/release", pitch, note.Expressions)
		}
	}

	// '_' is its own token even written against its neighbours.
	p := &seq.Performance{LengthTicks: 1440, Notes: []seq.PerformedNote{
		singTestNote(0, 240, 60, 127),
		singTestNote(480, 720, 62, 127),
		singTestNote(960, 1200, 64, 127),
	}}
	if err := singSyllables(p, "oo_ah", 0); err != nil {
		t.Fatal(err)
	}
	for pitch, want := range map[uint8]float32{60: 0, 62: 0, 64: .5} {
		if got := singTestSustain(singTestByPitch(t, p, pitch)).Params.Timbre; got != want {
			t.Fatalf("pitch %d sustain timbre = %v, want held/preceding vowel %v", pitch, got, want)
		}
	}

	// Holding after a diphthong carries its final vowel, with no new glide.
	p = &seq.Performance{LengthTicks: 960, Notes: []seq.PerformedNote{
		singTestNote(0, 240, 60, 127),
		singTestNote(480, 720, 62, 127),
	}}
	if err := singSyllables(p, "ai _", 0); err != nil {
		t.Fatal(err)
	}
	singTestNearAll(t, "diphthong timbres", singTestTimbres(p.Notes[0]), []float32{.5, .5, 1, 1})
	singTestNearAll(t, "held timbres", singTestTimbres(p.Notes[1]), []float32{1, 1, 1})
	if len(p.Notes[1].Expressions) != 3 {
		t.Fatalf("held syllable grew a diphthong point: %+v", p.Notes[1].Expressions)
	}
}

func TestSingSyllablesChordSharesOneSyllable(t *testing.T) {
	build := func() *seq.Performance {
		chord := singTestNote(480, 960, 64, 80)
		chord.Articulation = expression.Legato
		lo := singTestNote(480, 720, 60, 100)
		hi := singTestNote(480, 1200, 67, 90)
		hi.Articulation = expression.Legato
		first := singTestNote(0, 240, 72, 70)
		first.Articulation = expression.Staccato
		last := singTestNote(1440, 1680, 65, 90)
		// Deliberately unsorted: assignment must follow onset ticks.
		return &seq.Performance{LengthTicks: 1920, Notes: []seq.PerformedNote{chord, first, lo, last, hi}}
	}
	p := build()
	before := clonePerformance(p)
	if err := singSyllables(p, "ee ah oh", 30); err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	// Order, timing, pitch, velocity, articulation and group all survive.
	for i, note := range p.Notes {
		orig := before.Notes[i]
		if note.Tick != orig.Tick || note.EndTick != orig.EndTick || note.Note != orig.Note ||
			note.Velocity != orig.Velocity || note.Articulation != orig.Articulation || note.Group != orig.Group {
			t.Fatalf("note %d changed beyond its gestures: %+v, was %+v", i, note, orig)
		}
		if len(note.Expressions) == 0 {
			t.Fatalf("note %d (pitch %d) got no gesture", i, note.Note)
		}
	}
	// One syllable per distinct onset: the singles take ee and oh, every
	// chord voice takes ah, each scaled to its own gate.
	if got := singTestSustain(singTestByPitch(t, p, 72)).Params.Timbre; got != 1 {
		t.Fatalf("first onset timbre = %v, want ee anchor 1", got)
	}
	if got := singTestSustain(singTestByPitch(t, p, 65)).Params.Timbre; got != .25 {
		t.Fatalf("last onset timbre = %v, want oh anchor .25", got)
	}
	for pitch, duration := range map[uint8]int64{60: 240, 64: 480, 67: 720} {
		note := singTestByPitch(t, p, pitch)
		if got := singTestSustain(note).Params.Timbre; got != .5 {
			t.Fatalf("chord pitch %d timbre = %v, want shared ah anchor .5", pitch, got)
		}
		if got, want := singTestTicks(note), []int64{0, duration / 4, duration - 1}; !reflect.DeepEqual(got, want) {
			t.Fatalf("chord pitch %d ticks = %v, want %v scaled to its own gate", pitch, got, want)
		}
		singTestNear(t, "chord onset scoop", note.Expressions[0].Params.PitchCents, -30)
		// Shared syllable, own dynamics: sustain pressure is velocity/127.
		sustain := float32(note.Velocity) / 127
		singTestNear(t, "chord sustain pressure", singTestSustain(note).Params.Pressure, sustain)
		singTestNear(t, "chord onset pressure", note.Expressions[0].Params.Pressure, sustain*.65)
		singTestNear(t, "chord release pressure", note.Expressions[len(note.Expressions)-1].Params.Pressure, sustain*.8)
	}

	// Three syllables for three notes would be one too many: the chord is
	// a single onset.
	p = build()
	before = clonePerformance(p)
	err := singSyllables(p, "ee ah oh ee", 30)
	if err == nil || !strings.Contains(err.Error(), "distinct onset") {
		t.Fatalf("per-note lyrics for a chord refused wrongly: %v", err)
	}
	if !reflect.DeepEqual(p, before) {
		t.Fatal("refused chord count changed the performance")
	}
}

func TestSingSyllablesGlide(t *testing.T) {
	var unguided *seq.Performance
	for _, glide := range []int{0, 1, 25, 100} {
		p := singTestSinglePerformance(960, 60, 64)
		if err := singSyllables(p, "ah", glide); err != nil {
			t.Fatalf("glide %d refused: %v", glide, err)
		}
		note := p.Notes[0]
		singTestNear(t, "onset scoop", note.Expressions[0].Params.PitchCents, -float32(glide))
		for _, point := range note.Expressions[1:] {
			if point.Params.PitchCents != 0 {
				t.Fatalf("glide %d leaves pitch %v after the scoop", glide, point.Params.PitchCents)
			}
		}
		// The scoop resolves at the sustain point, a quarter into the gate.
		sustain := singTestSustain(note)
		if sustain.Tick != 240 || sustain.Params.PitchCents != 0 {
			t.Fatalf("glide %d sustain = tick %d pitch %v, want resolved at tick 240", glide, sustain.Tick, sustain.Params.PitchCents)
		}
		singTestNear(t, "sustain pressure keeps velocity", sustain.Params.Pressure, float32(64)/127)
		if glide == 0 {
			unguided = p
		} else {
			// Glide moves only the onset pitch; timing, pressure and
			// timbre are the same curve.
			for i, point := range note.Expressions {
				was := unguided.Notes[0].Expressions[i]
				if point.Tick != was.Tick || point.Params.Pressure != was.Params.Pressure || point.Params.Timbre != was.Params.Timbre {
					t.Fatalf("glide %d changed gesture %d beyond pitch: %+v vs %+v", glide, i, point, was)
				}
			}
		}
	}
}

func TestSingSyllablesTimingBoundsAndShortNotes(t *testing.T) {
	for _, check := range []struct {
		duration    int64
		token       string
		wantTicks   []int64
		wantTimbres []float32
	}{
		{1, "ah", []int64{0}, []float32{.5}},
		{1, "ai", []int64{0}, []float32{.5}},
		{2, "ah", []int64{0, 1}, []float32{.5, .5}},
		{2, "ai", []int64{0, 1}, []float32{.5, 1}},
		{3, "ah", []int64{0, 1, 2}, []float32{.5, .5, .5}},
		{3, "ai", []int64{0, 1, 2}, []float32{.5, 1, 1}},
		{4, "ah", []int64{0, 1, 3}, []float32{.5, .5, .5}},
		{4, "ai", []int64{0, 1, 2, 3}, []float32{.5, .5, 1, 1}},
		{5, "ai", []int64{0, 1, 2, 4}, []float32{.5, .5, 1, 1}},
		{8, "ai", []int64{0, 2, 4, 7}, []float32{.5, .5, 1, 1}},
		{960, "ai", []int64{0, 240, 480, 959}, []float32{.5, .5, 1, 1}},
	} {
		p := singTestSinglePerformance(check.duration, 60, 127)
		if err := singSyllables(p, check.token, 40); err != nil {
			t.Fatalf("duration %d token %q refused: %v", check.duration, check.token, err)
		}
		if err := p.Validate(); err != nil {
			t.Fatalf("duration %d singing does not validate: %v", check.duration, err)
		}
		note := p.Notes[0]
		if note.Tick != 480 || note.EndTick != 480+check.duration {
			t.Fatalf("duration %d note moved: %+v", check.duration, note)
		}
		if got := singTestTicks(note); !reflect.DeepEqual(got, check.wantTicks) {
			t.Fatalf("duration %d token %q ticks = %v, want %v", check.duration, check.token, got, check.wantTicks)
		}
		singTestNearAll(t, "short-note timbres", singTestTimbres(note), check.wantTimbres)
		previous := int64(-1)
		for _, point := range note.Expressions {
			if point.Tick <= previous || point.Tick < 0 || point.Tick > check.duration {
				t.Fatalf("duration %d tick %d not strictly increasing within the gate", check.duration, point.Tick)
			}
			if !point.Params.Set {
				t.Fatalf("duration %d gesture at tick %d is not a set sample", check.duration, point.Tick)
			}
			previous = point.Tick
		}
		// The scoop is present at the onset; with a second tick to resolve
		// in, every later point sits at 0 cents.
		singTestNear(t, "short-note scoop", note.Expressions[0].Params.PitchCents, -40)
		for _, point := range note.Expressions[1:] {
			if point.Params.PitchCents != 0 {
				t.Fatalf("duration %d pitch %v after the onset, want resolved 0", check.duration, point.Params.PitchCents)
			}
		}
		if check.duration == 1 {
			// The one available tick carries full sustain pressure.
			singTestNear(t, "one-tick pressure", note.Expressions[0].Params.Pressure, 1)
		}
	}

	// A note filling the whole loop, and one ending exactly at the loop
	// end, keep their gestures inside the loop.
	for _, note := range []seq.PerformedNote{
		singTestNote(0, 1920, 60, 127),
		singTestNote(960, 1920, 60, 127),
	} {
		p := &seq.Performance{LengthTicks: 1920, Notes: []seq.PerformedNote{note}}
		if err := singSyllables(p, "ee", 100); err != nil {
			t.Fatal(err)
		}
		if err := p.Validate(); err != nil {
			t.Fatal(err)
		}
		last := p.Notes[0].Expressions[len(p.Notes[0].Expressions)-1]
		if last.Tick > p.Notes[0].EndTick-p.Notes[0].Tick {
			t.Fatalf("loop-boundary gesture tick %d outside its gate", last.Tick)
		}
	}
}

func TestSingSyllablesDeterministicAndOrderIndependent(t *testing.T) {
	build := func() *seq.Performance {
		legato := singTestNote(480, 960, 64, 80)
		legato.Articulation = expression.Legato
		staccato := singTestNote(480, 720, 60, 100)
		staccato.Articulation = expression.Staccato
		return &seq.Performance{LengthTicks: 1920, Notes: []seq.PerformedNote{
			legato,
			singTestNote(1440, 1680, 65, 90),
			staccato,
			singTestNote(0, 240, 72, 70),
		}}
	}
	run := func(p *seq.Performance) *seq.Performance {
		if err := singSyllables(p, "oh ai ee", 45); err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := run(clonePerformance(build()))
	second := run(clonePerformance(build()))
	if !reflect.DeepEqual(first, second) {
		t.Fatal("singing the same performance twice gave different gestures")
	}

	// Reversed slice order: assignment follows onset ticks, and the
	// reversed note order itself is preserved.
	reversed := clonePerformance(build())
	notes := reversed.Notes
	for i, j := 0, len(notes)-1; i < j; i, j = i+1, j-1 {
		notes[i], notes[j] = notes[j], notes[i]
	}
	run(reversed)
	var gotPitches []uint8
	for _, note := range reversed.Notes {
		gotPitches = append(gotPitches, note.Note)
	}
	if want := []uint8{72, 60, 65, 64}; !reflect.DeepEqual(gotPitches, want) {
		t.Fatalf("note order changed to %v, want preserved %v", gotPitches, want)
	}
	for _, pitch := range []uint8{60, 64, 65, 72} {
		if got, want := singTestByPitch(t, reversed, pitch), singTestByPitch(t, first, pitch); !reflect.DeepEqual(got, want) {
			t.Fatalf("pitch %d sang differently after shuffling: %+v vs %+v", pitch, got, want)
		}
	}
}

func TestSingSyllablesRefusesInvalidInputs(t *testing.T) {
	build := func() *seq.Performance {
		return &seq.Performance{LengthTicks: 960, Notes: []seq.PerformedNote{
			singTestNote(0, 240, 60, 90),
			singTestNote(480, 720, 64, 80),
		}}
	}
	withGesture := func(p *seq.Performance) {
		p.Notes[0].Expressions = []seq.PerformedExpression{
			{Tick: 0, Params: seq.Expression{Set: true, Pressure: .4, Timbre: .5}},
		}
	}
	withLane := func(p *seq.Performance) {
		p.Groups = []seq.ControlGroup{
			{Name: "swell", Points: []seq.GroupPoint{{Tick: 0, Value: expression.Controls{Timbre: .5}}}},
		}
	}
	withBoundNote := func(p *seq.Performance) {
		withLane(p)
		p.Notes[1].Group = 1
	}
	for _, check := range []struct {
		name   string
		lyrics string
		glide  int
		mutate func(*seq.Performance)
		want   []string
	}{
		{"glide below range", "ah ee", -1, nil, []string{"glide", "0 to 100"}},
		{"glide above range", "ah ee", 101, nil, []string{"glide", "0 to 100"}},
		{"empty lyrics", "", 0, nil, []string{"no syllables"}},
		{"separators only", " --\t- ", 0, nil, []string{"no syllables"}},
		{"too few syllables", "ah", 0, nil, []string{"1 syllable(s) for 2 distinct onset(s)", "one syllable per distinct onset"}},
		{"too many syllables", "ah ee oh", 0, nil, []string{"3 syllable(s) for 2 distinct onset(s)"}},
		{"missing vowel first", "mmm ee", 0, nil, []string{"no vowel", "mmm"}},
		{"missing vowel second", "ah sng", 0, nil, []string{"no vowel", "sng"}},
		{"hold with nothing before it", "_ ee", 0, nil, []string{"preceding vowel", "no preceding syllable"}},
		{"existing gesture", "ah ee", 0, withGesture, []string{"already has", "gesture"}},
		{"existing shared lane", "ah ee", 0, withLane, []string{"shared gesture lane"}},
		{"grouped note", "ah ee", 0, withBoundNote, []string{"shared gesture lane"}},
	} {
		t.Run(check.name, func(t *testing.T) {
			p := build()
			if check.mutate != nil {
				check.mutate(p)
			}
			before := clonePerformance(p)
			err := singSyllables(p, check.lyrics, check.glide)
			if err == nil {
				t.Fatalf("lyrics %q glide %d accepted, want a refusal", check.lyrics, check.glide)
			}
			for _, want := range check.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("refusal %q does not mention %q", err, want)
				}
			}
			if !reflect.DeepEqual(p, before) {
				t.Fatal("refused singing changed the performance")
			}
		})
	}

	// A nil or invalid performance is refused before anything else.
	if err := singSyllables(nil, "ah", 0); err == nil || !strings.Contains(err.Error(), "valid performance") {
		t.Fatalf("nil performance refusal = %v", err)
	}
	for _, breakIt := range []func(*seq.Performance){
		func(p *seq.Performance) { p.Notes[0].Velocity = 0 },
		func(p *seq.Performance) { p.Notes[0].EndTick = p.Notes[0].Tick },
		func(p *seq.Performance) { p.LengthTicks = 10 },
	} {
		p := build()
		breakIt(p)
		before := clonePerformance(p)
		if err := singSyllables(p, "ah ee", 0); err == nil || !strings.Contains(err.Error(), "valid performance") {
			t.Fatalf("invalid performance refusal = %v", err)
		}
		if !reflect.DeepEqual(p, before) {
			t.Fatal("refusing an invalid performance changed it")
		}
	}
}
