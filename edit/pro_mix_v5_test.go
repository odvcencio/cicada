package edit_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
)

func TestEditSubmixBusDAGAndDynamicEQAndProceduralIR(t *testing.T) {
	base := []byte(`cicada 2
tempo 120
bus drum_bus { out = master }
track kick acid {}
track bass acid {}
pattern p { c2 . }
scene main { kick = p bass = p }
song { main }
`)

	// AddBus targeting another user group bus.
	res, err := edits.Apply(base, edits.Envelope{
		Version: 1,
		Intents: []edits.Intent{
			&edits.AddBus{Name: "kick_bus", Out: "drum_bus"},
		},
	}, edits.Options{Compiler: m5Compiler{}})
	if err != nil {
		t.Fatalf("AddBus to user bus failed: %v", err)
	}
	withKickBus := res.Source

	// Removing drum_bus while kick_bus routes into it is refused with still_used.
	_, err = edits.Apply(withKickBus, edits.Envelope{
		Version: 1,
		Intents: []edits.Intent{&edits.RemoveBus{Bus: "drum_bus"}},
	}, edits.Options{Compiler: m5Compiler{}})
	var refused *edits.ReasonError
	if !errors.As(err, &refused) || refused.Reason != "still_used" {
		t.Fatalf("expected still_used removing parent bus, got %v", err)
	}

	// Setting drum_bus.out = kick_bus introduces cycle -> refused with CICADA-ROUTE.
	_, err = edits.Apply(withKickBus, edits.Envelope{
		Version: 1,
		Intents: []edits.Intent{&edits.SetParam{Entity: edits.EntityID("param:drum_bus.out"), Value: json.RawMessage(`"kick_bus"`)}},
	}, edits.Options{Compiler: m5Compiler{}})
	if err == nil || !strings.Contains(err.Error(), "CICADA-ROUTE") {
		t.Fatalf("expected CICADA-ROUTE on bus cycle edit, got %v", err)
	}

	// AddEffect procedural convolution IR on master.
	res, err = edits.Apply(withKickBus, edits.Envelope{
		Version: 1,
		Intents: []edits.Intent{
			&edits.AddEffect{
				Name:       "space",
				EffectKind: "convolution",
				InsertOn:   "master",
				Settings:   map[string]json.RawMessage{"preset": json.RawMessage(`"plate"`), "mix": json.RawMessage(`0.3`)},
			},
		},
	}, edits.Options{Compiler: m5Compiler{}})
	if err != nil {
		t.Fatalf("AddEffect procedural convolution failed: %v", err)
	}

	// AddEffect dynamic EQ on bass sidechained from kick.
	res, err = edits.Apply(res.Source, edits.Envelope{
		Version: 1,
		Intents: []edits.Intent{
			&edits.AddEffect{
				Name:       "deq",
				EffectKind: "eq",
				InsertOn:   "bass",
				Settings: map[string]json.RawMessage{
					"frequency":  json.RawMessage(`"100Hz"`),
					"dyn_thresh": json.RawMessage(`"-24dB"`),
					"dyn_range":  json.RawMessage(`"-6dB"`),
					"sidechain":  json.RawMessage(`"kick"`),
				},
			},
		},
	}, edits.Options{Compiler: m5Compiler{}})
	if err != nil {
		t.Fatalf("AddEffect dynamic EQ with sidechain failed: %v", err)
	}

	// Static EQ (without non-zero dyn_range) cannot take a sidechain.
	_, err = edits.Apply(base, edits.Envelope{
		Version: 1,
		Intents: []edits.Intent{
			&edits.AddEffect{
				Name:       "seq",
				EffectKind: "eq",
				InsertOn:   "bass",
				Settings:   map[string]json.RawMessage{"sidechain": json.RawMessage(`"kick"`)},
			},
		},
	}, edits.Options{Compiler: m5Compiler{}})
	if !errors.As(err, &refused) || refused.Reason != "sidechain_unavailable" {
		t.Fatalf("expected sidechain_unavailable on static eq, got %v", err)
	}
}
