package edit_test

import (
	"encoding/json"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
)

const busSendScore = `cicada 2
tempo 120
key a minor
fx verb reverb {}

bus room { insert = verb }
bus drums { out = master }

track kick acid { out = drums }
track bass acid { send room = -12dB }
pattern p1 acid { 1 . 5 . }
scene main { kick = p1 bass = p1 }
song { main }
`

// setparam writes a send to a bus as it writes a send to a return: the level
// of an existing send, a new send, a pre send and a send from a bus.
func TestSetParamWritesSendsToBuses(t *testing.T) {
	for _, tc := range []struct {
		name, entity, value, want string
	}{
		{"change", "param:bass.send.room", `"-6dB"`, "send room = -6dB"},
		{"new track send", "param:kick.send.room", `"-9dB"`, "send room = -9dB"},
		{"new bus send", "param:drums.send.room", `"-15dB"`, "send room = -15dB"},
		{"pre", "param:kick.send.room", `{"level":"-9dB","pre":true}`, "send room = -9dB pre"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := applyBusIntent(t, busSendScore, &edits.SetParam{Entity: edits.EntityID(tc.entity), Value: json.RawMessage(tc.value)}, false)
			if err != nil || !strings.Contains(string(res.Source), tc.want) {
				t.Fatalf("setparam %s: %v\n%s", tc.entity, err, resSource(res))
			}
		})
	}
}

func resSource(res *edits.Result) string {
	if res == nil {
		return ""
	}
	return string(res.Source)
}
