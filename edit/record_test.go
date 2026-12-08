package edit_test

import (
	"math"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func recordedPattern(t *testing.T, source []byte, id string) project.Pattern {
	t.Helper()
	score, diagnostics := notation.Parse(source)
	if score == nil || hasRecordErrors(diagnostics) {
		t.Fatalf("recorded source parse: %+v\n%s", diagnostics, source)
	}
	semantic, diagnostics := project.FromScore(score)
	if semantic == nil || hasRecordErrors(diagnostics) {
		t.Fatalf("recorded source compile: %+v\n%s", diagnostics, source)
	}
	for _, pattern := range semantic.Patterns {
		if pattern.ID == id {
			return pattern
		}
	}
	t.Fatalf("recorded pattern %q missing", id)
	return project.Pattern{}
}

// recordExpressiveScore plays the pattern through a graph voice, which plays
// all four expression rows; the acid voice plays bend and vibrato only.
const recordExpressiveScore = "title \"Studio\"\ninstrument lead { voice mono { out = saw(pitch) * env(gate, 300ms) * (0.5 + pressure * 0.5) * (1 - timbre * 0.5) } }\ntrack bass lead {}\ntrack drums drums {}\npattern pulse notes steps=4 { 1 . 5 . }\npattern beat drums steps=4 { bd: x... sd: .... }\nscene main { bass=pulse drums=beat }\nsong { main }\n"

func TestRecordedExpressionTakeWritesRowsOnHeldTies(t *testing.T) {
	source, err := recordTakeSource(t, []byte(recordExpressiveScore), "bass", "pulse", []edits.TakeNote{{
		Tick: 0, EndTick: 3 * seq.TicksPerStep, Note: 60, Velocity: 96, NoteID: 12, Channel: 1,
		Expressions: []edits.TakeExpression{
			{Tick: 0, PitchCents: 50, Pressure: .25, Timbre: .75},
			{Tick: seq.TicksPerStep, PitchCents: 100, Pressure: .5, Timbre: .25},
			{Tick: 2 * seq.TicksPerStep, PitchCents: -50, Pressure: 1, Timbre: 1},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	pattern := recordedPattern(t, source, "pulse")
	if pattern.Data[0].Note != 60 || !pattern.Data[1].Tie || !pattern.Data[2].Tie || pattern.Data[3] != nil {
		t.Fatalf("held take did not sustain through tied steps: %+v", pattern.Data)
	}
	want := []project.NoteExpression{
		{PitchCents: 50, Pressure: .25, Timbre: .75},
		{PitchCents: 100, Pressure: .5, Timbre: .25},
		{PitchCents: -50, Pressure: 1, Timbre: 1},
		{Timbre: .5},
	}
	for i, value := range want {
		if pattern.Expression[i] != value {
			t.Fatalf("expression step %d=%+v, want %+v\n%s", i, pattern.Expression[i], value, source)
		}
	}
	for _, row := range []string{"bend:", "vibrato:", "pressure:", "timbre:"} {
		if !strings.Contains(string(source), row) {
			t.Fatalf("take omitted %s", row)
		}
	}
}

func TestRecordedExpressionMovesWithQuantizedOnset(t *testing.T) {
	source := []byte("cicada 2\ntrack bass acid {}\nlive { record = 1/8 }\npattern pulse acid steps=8 { . . . . . . . . }\nscene main { bass=pulse }\nsong { main }\n")
	notes := []edits.TakeNote{{Tick: 260, EndTick: 740, Note: 60, Velocity: 96, Expressions: []edits.TakeExpression{{Tick: 260, PitchCents: 50, Timbre: .5}, {Tick: 500, PitchCents: 100, Timbre: .5}}}}
	updated, err := recordTakeSource(t, source, "bass", "pulse", notes)
	if err != nil {
		t.Fatal(err)
	}
	pattern := recordedPattern(t, updated, "pulse")
	if pattern.Data[2] == nil || pattern.Data[2].Note != 60 || pattern.Data[3] == nil || !pattern.Data[3].Tie || pattern.Expression[2].PitchCents != 50 || pattern.Expression[3].PitchCents != 100 {
		t.Fatalf("quantization lost length or expression offsets: %+v, %+v\n%s", pattern.Data, pattern.Expression, updated)
	}
	if notes[0].Tick != 260 || notes[0].EndTick != 740 || notes[0].Expressions[1].Tick != 500 {
		t.Fatal("mutated retained expressive take")
	}
}

func TestRecordedExpressionTakeSeparatesVibratoCenterAndDepth(t *testing.T) {
	source, err := recordTakeSource(t, []byte(recordExpressiveScore), "bass", "pulse", []edits.TakeNote{{
		Tick: 0, EndTick: 120, Note: 60, Velocity: 96,
		Expressions: []edits.TakeExpression{
			{Tick: 0, PitchCents: 30, Timbre: .5},
			{Tick: 10, PitchCents: 70, Timbre: .5},
			{Tick: 20, PitchCents: 30, Timbre: .5},
			{Tick: 30, PitchCents: 70, Timbre: .5},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	value := recordedPattern(t, source, "pulse").Expression[0]
	if value.PitchCents != 50 || value.VibratoDepthCents != 20 {
		t.Fatalf("oscillation lost center or depth: %+v\n%s", value, source)
	}
	bend, err := recordTakeSource(t, []byte(recordExpressiveScore), "bass", "pulse", []edits.TakeNote{{Note: 60, Velocity: 90, EndTick: 120, Expressions: []edits.TakeExpression{{Tick: 0, PitchCents: -20}, {Tick: 10, PitchCents: 0}, {Tick: 20, PitchCents: 10}, {Tick: 30, PitchCents: 20}}}})
	if err != nil {
		t.Fatal(err)
	}
	if recordedPattern(t, bend, "pulse").Expression[0].VibratoDepthCents != 0 {
		t.Fatal("a one-way bend was classified as vibrato")
	}
}

func TestRecordedExpressionTakeUpdatesRowsWithoutDuplicatingOrLosingComments(t *testing.T) {
	source := strings.Replace(recordExpressiveScore, "{ 1 . 5 . }", "{ 1 . 5 .\n  bend: 10ct . . . // keep bend comment\n  vibrato: 4ct . . .\n  pressure: 0 . . .\n  timbre: 0.5 . . .\n  // } keep closing-brace comment\n}", 1)
	updated, err := recordTakeSource(t, []byte(source), "bass", "pulse", []edits.TakeNote{{
		Tick: 0, EndTick: 120, Note: 60, Velocity: 96, Expressions: []edits.TakeExpression{{Tick: 0, PitchCents: 50, Timbre: .75}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	pattern := recordedPattern(t, updated, "pulse")
	if pattern.Expression[0].PitchCents != 50 || pattern.Expression[0].VibratoDepthCents != 0 || pattern.Expression[1].PitchCents != 0 {
		t.Fatalf("existing expression was not updated and reset: %+v", pattern.Expression)
	}
	for _, row := range []string{"bend:", "vibrato:", "pressure:", "timbre:"} {
		if strings.Count(string(updated), row) != 1 {
			t.Fatalf("duplicated expression row %q\n%s", row, updated)
		}
	}
	if !strings.Contains(string(updated), "// keep bend comment") || !strings.Contains(string(updated), "// } keep closing-brace comment") {
		t.Fatalf("recording discarded a comment\n%s", updated)
	}
}

func TestRecordedExpressionTakeSupportsProgrammableNoteTracks(t *testing.T) {
	source := []byte(`cicada 1
instrument voice { voice mono { out = saw(pitch); } }
track lead voice {}
pattern line notes steps=4 { c4 . . . }
scene main { lead=line }
song { main }
`)
	depth := float64(12)
	updated, err := recordTakeSource(t, source, "lead", "line", []edits.TakeNote{{
		Tick: 0, EndTick: 2 * seq.TicksPerStep, Note: 64, Velocity: 90, NoteID: 1, Channel: 14,
		Expressions: []edits.TakeExpression{{Tick: 0, PitchCents: 25, Pressure: .8, Timbre: .2, VibratoDepthCents: &depth}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	pattern := recordedPattern(t, updated, "line")
	if pattern.Data[0].Note != 64 || !pattern.Data[1].Tie || pattern.Expression[0].VibratoDepthCents != 12 {
		t.Fatalf("programmable voice capture was not preserved: %+v", pattern)
	}
}

func TestRecordedExpressionTakeRejectsAmbiguousPolyphonyAndInvalidSamples(t *testing.T) {
	base := edits.TakeNote{Tick: 0, EndTick: 240, Note: 60, Velocity: 96, Expressions: []edits.TakeExpression{{Tick: 0, Timbre: .5}}}
	for _, take := range [][]edits.TakeNote{
		{base, {Tick: 120, EndTick: 360, Note: 64, Velocity: 96}},
		{{Tick: 0, EndTick: 10, Note: 60, Velocity: 96, Expressions: base.Expressions}, {Tick: 20, EndTick: 40, Note: 64, Velocity: 96}},
		{{Tick: 0, EndTick: 5 * seq.TicksPerStep, Note: 60, Velocity: 96, Expressions: base.Expressions}},
	} {
		if _, err := recordTakeSource(t, []byte(recordScore), "bass", "pulse", take); err == nil {
			t.Fatalf("accepted ambiguous expressive take: %+v", take)
		}
	}
	for _, expression := range []edits.TakeExpression{
		{Tick: -1, Timbre: .5}, {Tick: 241, Timbre: .5}, {PitchCents: 9601}, {Pressure: 1.01}, {Timbre: -.01}, {PitchCents: math.NaN()},
	} {
		note := base
		note.Expressions = []edits.TakeExpression{expression}
		if _, err := recordTakeSource(t, []byte(recordScore), "bass", "pulse", []edits.TakeNote{note}); err == nil {
			t.Fatalf("accepted invalid expression: %+v", expression)
		}
	}
}

func TestRecordedExpressionTakeRefusesExistingChords(t *testing.T) {
	_, err := recordTakeSource(t, []byte(studioChordScore), "keys", "harmony", []edits.TakeNote{{
		Tick: 0, EndTick: seq.TicksPerStep, Note: 62, Velocity: 96,
		Expressions: []edits.TakeExpression{{Tick: 0, PitchCents: 20, Pressure: .5, Timbre: .5}},
	}})
	if err == nil || !strings.Contains(err.Error(), "without chord steps") {
		t.Fatalf("expressive recording could overwrite a chord: %v", err)
	}
}

const studioChordScore = `tempo 120
key d minor
instrument piano { voice poly { out = sine(pitch) * env(gate, 300ms) * 0.1 } }
track keys piano {}
pattern harmony notes gate=75 { [d4 f4 a4]^?70 - . c4 }
scene verse { keys=harmony }
song { verse }
`

func hasRecordErrors(ds []notation.Diagnostic) bool {
	for _, d := range ds {
		if d.Severity == "error" {
			return true
		}
	}
	return false
}
func patternProject(t *testing.T, source []byte) *project.Project {
	t.Helper()
	score, ds := notation.Parse(source)
	if score == nil || hasRecordErrors(ds) {
		t.Fatalf("parse: %+v", ds)
	}
	p, ds := project.FromScore(score)
	if p == nil || hasRecordErrors(ds) {
		t.Fatalf("compile: %+v", ds)
	}
	return p
}

// The acid voice plays bend and vibrato rows only. A take on an acid track
// keeps those two and leaves pressure and timbre out, so the saved score still
// passes check; a voice that plays no row refuses the take.
func TestRecordedExpressionWritesOnlyTheRowsTheVoicePlays(t *testing.T) {
	take := []edits.TakeNote{{
		Tick: 0, EndTick: 3 * seq.TicksPerStep, Note: 60, Velocity: 96,
		Expressions: []edits.TakeExpression{
			{Tick: 0, PitchCents: 50, Pressure: .25, Timbre: .75},
			{Tick: seq.TicksPerStep, PitchCents: 100, Pressure: .5, Timbre: .25},
		},
	}}
	source, err := recordTakeSource(t, []byte(recordScore), "bass", "pulse", take)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []string{"bend:", "vibrato:"} {
		if !strings.Contains(string(source), row) {
			t.Fatalf("acid take omitted %s\n%s", row, source)
		}
	}
	for _, row := range []string{"pressure:", "timbre:"} {
		if strings.Contains(string(source), row) {
			t.Fatalf("acid take wrote %s, which the acid voice ignores\n%s", row, source)
		}
	}
	patternProject(t, source) // the recorded score passes check

	poly := []byte("cicada 2\ninstrument ins { voice poly { out = sine(pitch) * env(gate, 20ms) } }\ntrack part ins {}\npattern take notes steps=4 { . . . . }\nscene main { part=take }\nsong { main }\n")
	if updated, err := recordTakeSource(t, poly, "part", "take", take); err == nil || updated != nil || !strings.Contains(err.Error(), "has no note expression") {
		t.Fatalf("a voice poly instrument that plays no chord must refuse an expressive take: %s %v", updated, err)
	}
}
