package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const proofDetunedBass = `cicada 2
tempo 120
key a minor
instrument sub {
 voice poly {
  out = (sine(pitch * 1.03) + sine(pitch * 2.06) * 0.3 + sine(pitch * 3.09) * 0.2) * env(gate,300ms) * 0.12
 }
}
track bass sub {}
pattern pulse performance length=3840ticks {
 note 33 at=0ticks length=204ticks velocity=96;
 note 33 at=1920ticks length=90ticks velocity=96;
}
scene a { bass=pulse }
song { a }
`

func TestMCPProveReportsDetuningAndSkippedNotes(t *testing.T) {
	path := proveTempScore(t, proofDetunedBass)
	startMCPIn(t, filepath.Dir(path), false)
	const args = `{"score":"main.cicada","pitch_detail":"bass","from":1,"bars":1,"cents":20,"strict":true}`
	got, bad := mcpDocument(t, "prove", args)
	code, _, out := proveJSON(t, "main.cicada", "--pitch-detail", "bass", "--from", "1", "--bars", "1", "--cents", "20", "--strict")
	var want map[string]any
	if err := json.Unmarshal([]byte(out), &want); err != nil || bad || code != proveExitNotProved || !reflect.DeepEqual(got, want) || got["proved"] != false || got["ok"] != true {
		t.Fatalf("exit %d isError %v diff from CLI: %.600s / %.600s", code, bad, mustMarshal(got), out)
	}
	var result proveDocument
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	if result.PitchDetail == nil || len(result.PitchDetail.Notes) != 2 {
		t.Fatal(result.PitchDetail)
	}
	a, b := result.PitchDetail.Notes[0], result.PitchDetail.Notes[1]
	if a.Method != "period" || a.SoundsWritten != "fail" || a.OffsetCents == nil || *a.OffsetCents < 40 || a.PeriodHz < 56 || a.PeriodHz > 57 || b.Method != "skipped" || b.SoundsWritten != "short" || b.OffsetCents != nil || b.LoudestHz != 0 {
		t.Errorf("wrong readings: %+v %+v", a, b)
	}
	if code, text, _ := runProve("main.cicada", "--pitch-detail", "bass"); code != 3 || !strings.Contains(text, "correlation") || !strings.Contains(text, "skipped  short") {
		t.Errorf("exit %d: %s", code, text)
	}
	compact, _ := mcpDocument(t, "prove", `{"score":"main.cicada"}`)
	if _, ok := compact["pitch_detail"]; ok {
		t.Error("detail must be opt-in")
	}
	if data, err := os.ReadFile("main.cicada"); err != nil || string(data) != proofDetunedBass {
		t.Error("proof changed the score")
	}
}

func TestMCPProveRefusals(t *testing.T) {
	startMCPIn(t, filepath.Dir(proveTempScore(t, proofDetunedBass)), false)
	for _, tc := range []struct{ args, code string }{
		{`{"score":"../other.cicada"}`, "path_outside_root"},
		{`{"score":"main.cicada","pitch_detail":"--json=false"}`, "usage"},
		{`{"score":"main.cicada","pitch_detail":""}`, "usage"},
		{`{"score":"main.cicada","unpitched":["a,b"]}`, "usage"},
		{`{"score":"main.cicada","cents":0}`, "usage"},
		{`{"score":"main.cicada","require_measured":["bass","bass"]}`, "usage"},
		{`{"score":"main.cicada","require_measured":["bass"],"unmeasured":["bass"]}`, "usage"},
		{`{"score":"main.cicada","require_measured":["bass"],"unpitched":["bass"]}`, "usage"},
		{`{"score":"main.cicada","require_measured":["missing"]}`, "unknown_track"},
		{`{"score":"main.cicada","ignore":true}`, "usage"},
		{`{"score":"main.cicada","unmeasured":["bass"]}`, "measured_track"},
		{`{"score":"main.cicada","pitch_detail":"missing"}`, "unknown_track"},
	} {
		doc, bad := mcpDocument(t, "prove", tc.args)
		if !bad || documentError(doc) != tc.code || doc["schema"] != proveSchema {
			t.Errorf("%s: isError %v: %.500s", tc.args, bad, mustMarshal(doc))
		}
		if tc.code == "unknown_track" && !strings.Contains(string(mustMarshal(doc["error"])), `"valid_tracks":["bass"]`) {
			t.Errorf("missing suggestions: %v", doc["error"])
		}
	}
}
