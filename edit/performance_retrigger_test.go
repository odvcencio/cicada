package edit_test

import (
	"testing"

	"m31labs.dev/cicada/edit"
)

func TestRecordedPerformancePreservesRapidRetriggersUnisonMPEAndExpressions(t *testing.T) {
	source := []byte(`cicada 2
instrument glass { voice poly { out=sine(pitch)*env(gate,80ms)*pressure } }
track lead glass {}
pattern take { . . . . }
scene main { lead=take }
song { main*4 }
`)
	// Pre-origin group points, unison MPE notes across two channels/groups,
	// rapid same-tick & micro-overlap retriggers on one group, and intra-tick
	// expression bursts all normalize and round-trip without error.
	result, err := applyM5(t, source, &edit.RecordTake{
		Timing: "played",
		Recordings: []edit.Recording{{
			Track:   "lead",
			Pattern: "take",
			Groups: []edit.TakeGroup{
				{Points: []edit.TakeExpression{{Tick: 100, PitchCents: 10, Timbre: 0.5}, {Tick: 200, PitchCents: 20, Pressure: 0.4, Timbre: 0.5}}},
				{Points: []edit.TakeExpression{{Tick: 190, PitchCents: -15, Timbre: 0.5}, {Tick: 220, Timbre: 0.7}}},
			},
			Notes: []edit.TakeNote{
				// Unison C4 on group 1 and overlapping C4 on group 2 (MPE member channels).
				{Tick: 200, EndTick: 400, Note: 60, Velocity: 100, Group: 1, Expressions: []edit.TakeExpression{
					{Tick: 200, PitchCents: 12, Pressure: 0.5, Timbre: 0},
					{Tick: 200, PitchCents: 0, Pressure: 0, Timbre: 0.8},
				}},
				{Tick: 220, EndTick: 420, Note: 60, Velocity: 92, Group: 2},
				// Rapid same-tick retrigger on D4 sharing group 1.
				{Tick: 500, EndTick: 500, Note: 62, Velocity: 88, Group: 1},
				{Tick: 500, EndTick: 560, Note: 62, Velocity: 99, Group: 1},
				// Micro-overlap (2-tick) retrigger on D4 sharing group 1.
				{Tick: 558, EndTick: 700, Note: 62, Velocity: 108, Group: 1},
			},
		}},
	})
	if err != nil {
		t.Fatalf("rapid retrigger / unison MPE capture refused: %v", err)
	}
	perf := result.Plan.Patterns[0].Performance
	if perf == nil || len(perf.Notes) != 5 {
		t.Fatalf("expected 5 preserved performance notes, got %+v", perf)
	}
	expr := perf.Notes[0].Expressions
	if len(expr) != 1 || expr[0].Params.PitchCents != 12 || expr[0].Params.Pressure != 0.5 || expr[0].Params.Timbre != 0.8 {
		t.Fatalf("intra-tick partial expression burst lost values: %+v", expr)
	}
}
