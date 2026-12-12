package edit_test

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/kernel/seq"
)

const cic05Score = `cicada 2
tempo 120
instrument glass { voice poly { out=sine(pitch)*env(gate,300ms) } }
track keys glass {}
pattern phrase performance length=3840ticks {
 note 60 at=0ticks length=960ticks velocity=80;
 note 64 at=960ticks length=960ticks velocity=90 {
  gesture at=0ticks bend=0ct pressure=0.2 timbre=0.3;
  gesture at=120ticks bend=10ct pressure=0.9 timbre=0.8;
  gesture at=240ticks bend=20ct pressure=0.4 timbre=0.6;
 }
 note 67 at=1920ticks length=960ticks velocity=100;
}
scene main { keys=phrase }
song { main*1 }
`

func cic05Performance(t *testing.T, result *edit.Result) *seq.Performance {
	t.Helper()
	for _, p := range result.Plan.Patterns {
		if p.ID == "phrase" && p.Performance != nil {
			return p.Performance
		}
	}
	t.Fatal("phrase performance missing from result plan")
	return nil
}

func cic05Int(v int64) *int64 { return &v }
func cic05Pitch(v int) *int   { return &v }

// Drawing bend at ticks 0 and 240 must not erase the untouched pressure and
// timbre change at tick 120, nor the other lanes at the drawn ticks. The
// drawn lane follows the stroke across its span: at tick 120 the bend holds
// the stroke's value from tick 0, not the bend the stroke drew over.
func TestCIC05DrawBendPreservesInterveningLanes(t *testing.T) {
	result, err := applyM5(t, []byte(cic05Score), &edit.DrawPerformedExpression{
		Entity: "pattern:phrase",
		Lane:   "bend",
		Samples: []edit.ExpressionSample{
			{NoteIndex: 1, Tick: 0, Value: 100, NoteTick: cic05Int(960), NoteEndTick: cic05Int(1920), NotePitch: cic05Pitch(64)},
			{NoteIndex: 1, Tick: 240, Value: 200, NoteTick: cic05Int(960), NoteEndTick: cic05Int(1920), NotePitch: cic05Pitch(64)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	perf := cic05Performance(t, result)
	exprs := perf.Notes[1].Expressions
	if len(exprs) != 3 {
		t.Fatalf("expected 3 expression points (union), got %d: %+v", len(exprs), exprs)
	}
	byTick := map[int64]seq.PerformedExpression{}
	for _, e := range exprs {
		byTick[e.Tick] = e
	}
	mid := byTick[120]
	if mid.Params.PitchCents != 100 || mid.Params.Pressure != 0.9 || mid.Params.Timbre != 0.8 {
		t.Fatalf("intervening point changed: %+v", mid.Params)
	}
	if got := byTick[0].Params; got.PitchCents != 100 || got.Pressure != 0.2 || got.Timbre != 0.3 {
		t.Fatalf("drawn tick 0 lost untouched lanes: %+v", got)
	}
	if got := byTick[240].Params; got.PitchCents != 200 || got.Pressure != 0.4 || got.Timbre != 0.6 {
		t.Fatalf("drawn tick 240 lost untouched lanes: %+v", got)
	}
	// A and C untouched.
	if len(perf.Notes[0].Expressions) != 0 || len(perf.Notes[2].Expressions) != 0 {
		t.Fatalf("unrelated notes changed: A=%+v C=%+v", perf.Notes[0].Expressions, perf.Notes[2].Expressions)
	}
}

// A captured before A was deleted: B was index 1, but after deletion the
// note at index 1 is C. The stroke must be refused whole, naming the
// conflict, and C must not be drawn on at B's former index.
func TestCIC05StaleTargetRefusesStrokeAfterDeletion(t *testing.T) {
	// Delete A (index 0); B moves to index 0, C to index 1.
	deleted, err := applyM5(t, []byte(cic05Score), &edit.SetPerformedNote{
		Entity: "pattern:phrase", Index: 0, Remove: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	stroke := &edit.DrawPerformedExpression{
		Entity: "pattern:phrase",
		Lane:   "pressure",
		Samples: []edit.ExpressionSample{
			{NoteIndex: 1, Tick: 0, Value: 0.5, NoteTick: cic05Int(960), NoteEndTick: cic05Int(1920), NotePitch: cic05Pitch(64)},
			{NoteIndex: 1, Tick: 480, Value: 0.7, NoteTick: cic05Int(960), NoteEndTick: cic05Int(1920), NotePitch: cic05Pitch(64)},
		},
	}
	_, err = applyM5(t, deleted.Source, stroke)
	if err == nil {
		t.Fatal("stroke captured for B at index 1 was applied after A was deleted")
	}
	if !strings.Contains(err.Error(), "target") {
		t.Fatalf("refusal must name the target conflict, got: %v", err)
	}
	// The same stroke retargeted at B's new index with B's identity applies,
	// and C (now index 1) stays unchanged.
	stroke.Samples[0].NoteIndex, stroke.Samples[1].NoteIndex = 0, 0
	result, err := applyM5(t, deleted.Source, stroke)
	if err != nil {
		t.Fatal(err)
	}
	perf := cic05Performance(t, result)
	if len(perf.Notes) != 2 || perf.Notes[0].Note != 64 || perf.Notes[1].Note != 67 {
		t.Fatalf("unexpected notes after deletion: %+v", perf.Notes)
	}
	if len(perf.Notes[1].Expressions) != 0 {
		t.Fatalf("C gained expression points from B's stroke: %+v", perf.Notes[1].Expressions)
	}
	found := false
	for _, e := range perf.Notes[0].Expressions {
		if e.Tick == 480 && e.Params.Pressure == 0.7 {
			found = true
		}
		// B's intervening points keep their bend and timbre; their pressure
		// follows the stroke, held from tick 0.
		if (e.Tick == 120 || e.Tick == 240) && (e.Params.Pressure != 0.5 || e.Params.PitchCents != map[int64]float32{120: 10, 240: 20}[e.Tick] || e.Params.Timbre != map[int64]float32{120: 0.8, 240: 0.6}[e.Tick]) {
			t.Fatalf("intervening point at %d: %+v", e.Tick, e.Params)
		}
	}
	if !found {
		t.Fatalf("drawn pressure at tick 480 missing on B: %+v", perf.Notes[0].Expressions)
	}
}

func TestCIC05DrawRefusesIncompleteTargetAndOverLimitStroke(t *testing.T) {
	// Partial identity (pitch only) is refused rather than half-checked.
	_, err := applyM5(t, []byte(cic05Score), &edit.DrawPerformedExpression{
		Entity:  "pattern:phrase",
		Lane:    "bend",
		Samples: []edit.ExpressionSample{{NoteIndex: 1, Tick: 0, Value: 5, NotePitch: cic05Pitch(64)}},
	})
	if err == nil || !strings.Contains(err.Error(), "target") {
		t.Fatalf("incomplete target identity not refused by name: %v", err)
	}
	// 1,025 samples exceed the retained 1024-sample intent limit.
	samples := make([]edit.ExpressionSample, 0, 1025)
	for i := 0; i < 1025; i++ {
		samples = append(samples, edit.ExpressionSample{NoteIndex: 1, Tick: int64(i % 960), Value: float64(i % 40)})
	}
	_, err = applyM5(t, []byte(cic05Score), &edit.DrawPerformedExpression{
		Entity: "pattern:phrase", Lane: "bend", Samples: samples,
	})
	if err == nil {
		t.Fatal("1025-sample stroke accepted")
	}
}
