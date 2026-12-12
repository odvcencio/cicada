package edit_test

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
)

const channelStripScore = `cicada 2
tempo 120
key a minor

track vox acid { level = -6dB }
track snare drums {}
pattern p1 acid { 1 . 5 . }
pattern d1 drums { sd: x... }
scene main { vox = p1 snare = d1 }
song { main }
`

// setparam reaches the channel strip through the registry rows.
func TestSetParamWritesTheChannelStrip(t *testing.T) {
	for _, tc := range []struct{ path, value, want string }{
		{"vox.trim", `"-6dB"`, "trim = -6dB"},
		{"vox.polarity", `"invert"`, "polarity = invert"},
		{"vox.stereo", `"mono"`, "stereo = mono"},
		{"snare.stereo", `"dual"`, "stereo = dual"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			res, err := applyBusIntent(t, channelStripScore, &edits.SetParam{Entity: edits.EntityID("param:" + tc.path), Value: json.RawMessage(tc.value)}, false)
			if err != nil || !strings.Contains(string(res.Source), tc.want) {
				t.Fatalf("setparam %s: %v\n%s", tc.path, err, resSource(res))
			}
		})
	}
}

// A dual pan needs stereo = dual, and a refusal says so.
func TestSetParamRefusesADualPanWithoutDual(t *testing.T) {
	_, err := applyBusIntent(t, channelStripScore, &edits.SetParam{Entity: "param:vox.pan_left", Value: json.RawMessage(`-0.4`)}, false)
	if err == nil || !strings.Contains(err.Error(), "stereo = dual") {
		t.Fatalf("setparam pan_left without dual: %v", err)
	}
}

func TestSetParamRefusesAnOutOfRangeTrim(t *testing.T) {
	_, err := applyBusIntent(t, channelStripScore, &edits.SetParam{Entity: "param:vox.trim", Value: json.RawMessage(`"30dB"`)}, false)
	if err == nil || !strings.Contains(err.Error(), "trim") {
		t.Fatalf("setparam trim 30dB: %v", err)
	}
}

const dualStripScore = `cicada 2
tempo 120
key a minor

track vox acid {
  level = -6dB
  stereo = dual
  pan_left = -0.4
  pan_right = 0.9
}
pattern p1 acid { 1 . 5 . }
scene main { vox = p1 }
song { main }
`

// Leaving dual takes pan_left and pan_right out in the same edit, names the
// removal in the label, and is one Undo step.
func TestSetParamLeavingDualRemovesTheDualPans(t *testing.T) {
	for _, mode := range []string{"balance", "mono"} {
		t.Run(mode, func(t *testing.T) {
			res, err := applyBusIntent(t, dualStripScore, &edits.SetParam{Entity: "param:vox.stereo", Value: json.RawMessage(`"` + mode + `"`)}, false)
			if err != nil {
				t.Fatal(err)
			}
			got := string(res.Source)
			if !strings.Contains(got, "stereo = "+mode) || strings.Contains(got, "pan_left") || strings.Contains(got, "pan_right") {
				t.Fatalf("source after the edit:\n%s", got)
			}
			if !strings.Contains(res.Label, "removed pan_left and pan_right") {
				t.Fatalf("label %q does not name the removal", res.Label)
			}
			if value, _ := res.Response["value"].(string); value != mode {
				t.Fatalf("response value %q should be the stereo mode alone", value)
			}
			changed, _ := res.Response["changedRange"].(edits.LineRange)
			if changed.Start > 5 || changed.End < 7 {
				t.Fatalf("changed range %+v does not cover the track block (lines 5 to 10 before, 5 to 8 after)", changed)
			}
			scorePath := filepath.Join(t.TempDir(), "main.cicada")
			v0, v1 := []byte(dualStripScore), res.Source
			if err := editlog.RecordApply(scorePath, v0, v1, res.Label, "studio", "", time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			_, undone, err := editlog.PeekUndo(scorePath, v1)
			if err != nil || !bytes.Equal(undone, v0) {
				t.Fatalf("one Undo did not restore the dual score: %v", err)
			}
		})
	}
	// Staying in dual removes nothing.
	res, err := applyBusIntent(t, dualStripScore, &edits.SetParam{Entity: "param:vox.stereo", Value: json.RawMessage(`"dual"`)}, false)
	if err != nil || !strings.Contains(string(res.Source), "pan_left = -0.4") {
		t.Fatalf("dual to dual: %v\n%s", err, resSource(res))
	}
}

const declaredStereoScore = `cicada 2
tempo 120
instrument bell {
  param stereo: unit = 1
  voice mono {
    out = sine(pitch) * env(gate, 600ms) * velocity * 0.3 * stereo
  }
}
track chime bell { level = -6dB stereo = 0.25 }
pattern p { 1 . 5 . }
scene main { chime = p }
song { main }
`

// An instrument parameter named stereo is written as the instrument's.
func TestSetParamKeepsADeclaredStripName(t *testing.T) {
	res, err := applyBusIntent(t, declaredStereoScore, &edits.SetParam{Entity: "param:chime.stereo", Value: json.RawMessage(`0.5`)}, false)
	if err != nil || !strings.Contains(string(res.Source), "stereo = 0.5") {
		t.Fatalf("setparam chime.stereo: %v\n%s", err, resSource(res))
	}
}

const presetStereoScore = `cicada 2
tempo 120
instrument bell {
  param stereo: unit = 1
  voice mono {
    out = sine(pitch) * env(gate, 600ms) * velocity * 0.3 * stereo
  }
}
preset softbell { instrument = bell stereo = 0.2 }
track chime softbell { level = -6dB }
pattern p { 1 . 5 . }
scene main { chime = p }
song { main }
`

// A preset of an instrument that declares the name is read as the instrument.
func TestSetParamKeepsADeclaredStripNameThroughAPreset(t *testing.T) {
	res, err := applyBusIntent(t, presetStereoScore, &edits.SetParam{Entity: "param:chime.stereo", Value: json.RawMessage(`0.4`)}, false)
	if err != nil || !strings.Contains(string(res.Source), "stereo = 0.4") {
		t.Fatalf("setparam chime.stereo through a preset: %v\n%s", err, resSource(res))
	}
}
