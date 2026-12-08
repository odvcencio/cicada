package edit_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
)

const convolutionAssetScore = `cicada 2
tempo 120
asset vocal "v.wav" { sha256 = "0000000000000000000000000000000000000000000000000000000000000000" format = wav frames = 4800 rate = 48000Hz channels = 1 }
track kick acid {}
pattern p1 acid { 1 . 5 . }
scene main { kick = p1 }
song { main }
`

func TestAddEffectConvolutionOnATrackAndABusTakesAPreset(t *testing.T) {
	res, err := applyBusIntent(t, busBaseScore, &edits.AddBus{Name: "drums"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"bass", "drums"} {
		added, err := applyBusIntent(t, string(res.Source), &edits.AddEffect{
			Name: "room_ir", EffectKind: "convolution", InsertOn: target,
			Settings: map[string]json.RawMessage{"preset": json.RawMessage(`"room"`), "mix": json.RawMessage(`0.25`)},
		}, false)
		if err != nil {
			t.Fatalf("convolution preset on %s: %v", target, err)
		}
		got := string(added.Source)
		if !strings.Contains(got, "fx room_ir convolution {") || !strings.Contains(got, "preset = room") || !strings.Contains(got, "insert = room_ir") {
			t.Fatalf("convolution not inserted on %s:\n%s", target, got)
		}
	}
}

func TestAddEffectConvolutionAssetIsRefusedOffTheMaster(t *testing.T) {
	res, err := applyBusIntent(t, convolutionAssetScore, &edits.AddBus{Name: "drums"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"kick", "drums"} {
		_, err := applyBusIntent(t, string(res.Source), &edits.AddEffect{
			Name: "ir", EffectKind: "convolution", InsertOn: target,
			Settings: map[string]json.RawMessage{"asset": json.RawMessage(`"vocal"`)},
		}, false)
		var reason *edits.ReasonError
		if !errors.As(err, &reason) || reason.Reason != "invalid_value" || reason.Field != "settings.asset" ||
			!strings.Contains(reason.Message, "a track or bus convolution takes a preset; an impulse asset works on the master only") {
			t.Fatalf("asset on %s: got %v", target, err)
		}
	}
	// The master still takes the asset.
	if _, err := applyBusIntent(t, string(res.Source), &edits.AddEffect{
		Name: "ir", EffectKind: "convolution", InsertOn: "master",
		Settings: map[string]json.RawMessage{"asset": json.RawMessage(`"vocal"`)},
	}, false); err != nil {
		t.Fatalf("asset on master: %v", err)
	}
}

// With no inserton the request names no track or bus, so the asset is not
// refused as a track convolution; the missing chain is what the intent reports.
func TestAddEffectConvolutionAssetWithoutInsertonNeedsAnInsert(t *testing.T) {
	_, err := applyBusIntent(t, convolutionAssetScore, &edits.AddEffect{
		Name: "ir", EffectKind: "convolution",
		Settings: map[string]json.RawMessage{"asset": json.RawMessage(`"vocal"`)},
	}, false)
	var reason *edits.ReasonError
	if !errors.As(err, &reason) || reason.Reason != "effect_needs_insert" {
		t.Fatalf("got %v, want effect_needs_insert", err)
	}
}
