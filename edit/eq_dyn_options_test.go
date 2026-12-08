package edit_test

import (
	"encoding/json"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
)

const eqDynScore = `cicada 2
tempo 120
key c major
fx duck eq { type = low_shelf frequency = 300Hz dyn_thresh = -26dB dyn_range = -9dB sidechain = kick }
track kick drums {}
track bass acid { insert = duck }
pattern beat drums { bd: x... }
scene main { kick = beat }
song { main }
`

// dyn_attack, dyn_release and key_highpass are settings of an eq that addeffect
// and setparam write, and the unknown-setting refusal lists each of them, and
// channel, once.
func TestEQDynOptionsSetParamAndAddEffect(t *testing.T) {
	for _, tc := range []struct{ setting, value, want string }{
		{"key_highpass", `"150Hz"`, "key_highpass = 150Hz"},
		{"key_highpass", `"off"`, "key_highpass = off"},
		{"dyn_attack", `"0.1ms"`, "dyn_attack = 0.1ms"},
		{"dyn_release", `"300ms"`, "dyn_release = 300ms"},
	} {
		res, err := applyProjectIntents(t, eqDynScore, &edits.SetParam{Entity: edits.EntityID("param:duck." + tc.setting), Value: json.RawMessage(tc.value)})
		if err != nil || !strings.Contains(string(res.Source), tc.want) {
			t.Errorf("setparam %s = %s: %v\n%v", tc.setting, tc.value, err, res)
		}
	}
	add := &edits.AddEffect{Name: "duck2", EffectKind: "eq", InsertOn: "bass", Settings: map[string]json.RawMessage{
		"type": json.RawMessage(`"low_shelf"`), "dyn_thresh": json.RawMessage(`"-26dB"`), "dyn_range": json.RawMessage(`"-9dB"`),
		"sidechain": json.RawMessage(`"kick"`), "dyn_release": json.RawMessage(`"40ms"`), "key_highpass": json.RawMessage(`"100Hz"`), "dyn_attack": json.RawMessage(`"2ms"`),
	}}
	res, err := applyProjectIntents(t, strings.Replace(eqDynScore, "insert = duck", "", 1), add)
	if err != nil || !strings.Contains(string(res.Source), "dyn_release = 40ms") || !strings.Contains(string(res.Source), "key_highpass = 100Hz") {
		t.Fatalf("addeffect with the three settings: %v\n%v", err, res)
	}
	// The unknown-setting refusal lists the settings of an eq, each once.
	_, err = applyProjectIntents(t, eqDynScore, &edits.SetParam{Entity: "param:duck.nope", Value: json.RawMessage(`1`)})
	if err == nil {
		t.Fatal("an unknown setting was accepted")
	}
	for _, name := range []string{"dyn_attack", "dyn_release", "key_highpass", "channel", "dyn_range", "sidechain"} {
		if n := strings.Count(err.Error(), name+","); n+strings.Count(err.Error(), name+"\n")+boolInt(strings.HasSuffix(err.Error(), name)) != 1 {
			t.Errorf("the setting list names %s %d times: %v", name, n, err)
		}
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
