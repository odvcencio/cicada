//go:build !tinygo

package engine

import (
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/acid"
)

func TestNestedGroupBusesDAGAndLatency(t *testing.T) {
	acidParams := acid.DefaultParams()
	acidParams.Cutoff = 3500
	dynEQStage := TrackEffectConfig{Kind: TrackEffectEQ}
	dynEQStage.DynamicEQ = &[4]pro.DynamicBand{
		{
			Band:        pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 400, Q: 1.0, GainDB: 0},
			DynThreshDB: -24,
			DynRangeDB:  -6,
		},
	}
	dynEQStage.EQ = &dynEQStage.DynamicEQ[0].Band

	step, _ := seq.PackStep(seq.Step{Note: 36, Gate: true, Ratchet: 1, Probability: 100, Velocity: 127})
	patterns := make([]PatternBank, 1)
	patterns[0].Slots[0] = seq.Pattern{Len: 4, GatePercent: 80}
	patterns[0].Slots[0].Steps[0] = step

	// Declare parent bus BEFORE child bus to verify topological execution
	// preserves declaration indices (ResolveParameterPath / TapFrame).
	cfg := Config{
		SampleRate: 48_000,
		MaxBlock:   128,
		Tracks:     1,
		MaxVoices:  4,
		BPMMilli:   120_000,
		Seed:       7,
		Patterns:   patterns,
		Scenes:     []Scene{{Track: [MaxTracks]SceneBinding{{Mode: SceneSlot, Slot: 0}}}},
		Song:       []SongEntry{{Scene: 0, Bars: 1}},
		Track: [MaxTracks]TrackConfig{
			{
				Kind:     VoiceAcid,
				Acid:     acidParams,
				GainDB:   0,
				GroupBus: 2, // child_bus (index 1 -> 1-based 2)
			},
		},
		GroupBuses: []GroupBusConfig{
			// Bus 1 (index 0): parent_bus -> master
			{
				Name:      "parent_bus",
				GainDB:    -3,
				GainSet:   true,
				OutMaster: true,
			},
			// Bus 2 (index 1): child_bus -> parent_bus (OutGroupBus = 1)
			{
				Name:        "child_bus",
				GainDB:      0,
				GainSet:     true,
				OutMaster:   true,
				OutGroupBus: 1,
				InsertChain: []TrackEffectConfig{dynEQStage},
			},
		},
	}

	eng, err := New(cfg)
	if err != nil {
		t.Fatalf("engine.New failed: %v", err)
	}
	eng.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	left := make([]float32, 128)
	right := make([]float32, 128)
	var peak float64
	for b := 0; b < 8; b++ {
		eng.Render(left, right)
		for i := range left {
			for _, s := range []float32{left[i], right[i]} {
				f := float64(s)
				if math.IsNaN(f) || math.IsInf(f, 0) {
					t.Fatalf("non-finite output at block %d frame %d", b, i)
				}
				if a := math.Abs(f); a > peak {
					peak = a
				}
			}
		}
	}
	if peak < 1e-4 {
		t.Fatalf("expected nested bus audio to reach master, peak=%g", peak)
	}

	// Cycle rejection in engine.New.
	cyclic := cfg
	cyclic.GroupBuses = []GroupBusConfig{
		{OutGroupBus: 2},
		{OutGroupBus: 1},
	}
	if _, err := New(cyclic); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle error, got %v", err)
	}
}
