package edit_test

import (
	"encoding/json"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/project"
)

const eqChannelScore = `cicada 2
tempo 120
key c major
fx tone eq { type = high_shelf frequency = 8kHz gain = 1dB }
track drums drums { insert = tone }
pattern beat drums { bd: x... }
scene main { drums = beat }
song { main }
`

// The channel values of addeffect and setparam are the values the compiler
// reads, and nothing else.
func TestEQChannelSettingMatchesTheCompiler(t *testing.T) {
	for _, value := range edits.EQChannelValues() {
		effect := project.Effect{ID: "e", Kind: "eq", Params: map[string]project.Value{"channel": {Unit: "enum", Text: value}}}
		if _, err := project.EQChannelOf(effect); err != nil {
			t.Errorf("channel = %s is in the edit table but the compiler refuses it: %v", value, err)
		}
	}
	if got := strings.Join(edits.EQChannelValues(), ","); got != "stereo,mid,side" {
		t.Errorf("channel values = %s", got)
	}
}

func TestEQChannelSetParamAndAddEffect(t *testing.T) {
	res, err := applyProjectIntents(t, eqChannelScore, &edits.SetParam{Entity: "param:tone.channel", Value: json.RawMessage(`"side"`)})
	if err != nil || !strings.Contains(string(res.Source), "channel = side") {
		t.Fatalf("setparam channel: %v\n%v", err, res)
	}
	add := &edits.AddEffect{Name: "sides", EffectKind: "eq", InsertOn: "drums", Settings: map[string]json.RawMessage{
		"channel": json.RawMessage(`"side"`), "type": json.RawMessage(`"highpass"`), "frequency": json.RawMessage(`"100Hz"`), "q": json.RawMessage(`0.5412`),
	}}
	res, err = applyProjectIntents(t, eqChannelScore, add)
	if err != nil || !strings.Contains(string(res.Source), "channel = side") || !strings.Contains(string(res.Source), "fx sides eq") {
		t.Fatalf("addeffect with channel: %v\n%v", err, res)
	}
	// A value that is not a channel is refused with the choices, and nothing is written.
	for _, bad := range []string{`"left"`, `1`, `"Mid"`} {
		res, err := applyProjectIntents(t, eqChannelScore, &edits.SetParam{Entity: "param:tone.channel", Value: json.RawMessage(bad)})
		if err == nil || !strings.Contains(err.Error(), "channel must be one of stereo, mid, side") || res != nil && len(res.Source) != 0 && string(res.Source) != eqChannelScore {
			t.Errorf("channel = %s: err = %v", bad, err)
		}
	}
	// A mid EQ with a dynamic band is refused (the compiler's own message is
	// checked through apply in cmd/cicada's TestEQChannelApplyRefusesADynamicBand).
	res, err = applyProjectIntents(t, eqChannelScore, &edits.SetParam{Entity: "param:tone.channel", Value: json.RawMessage(`"mid"`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = applyProjectIntents(t, string(res.Source), &edits.SetParam{Entity: "param:tone.dyn_range", Value: json.RawMessage(`"3dB"`)}); err == nil {
		t.Error("a mid EQ took a dynamic band")
	}
}
