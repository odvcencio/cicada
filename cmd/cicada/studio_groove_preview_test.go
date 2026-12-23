package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/monitor"
	"m31labs.dev/cicada/internal/production"
	"m31labs.dev/cicada/render"
)

func TestStudioGrooveAudition(t *testing.T) {
	isolateState(t)
	const main = `cicada 2
tempo 115
track keys piano {}
track bass acid {}
pattern low performance length=3840ticks {
 note 36 at=240ticks length=180ticks velocity=72;
 note 38 at=2160ticks length=180ticks velocity=82;
}
scene start {keys=riff bass=low}
song {start*4}
`
	pr := newRenderProposalProject(t, main, groovePhrase)
	revision, err := capturedScoreRevision(pr.path, []byte(main))
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/production/preview"
	input := production.Preview{Target: production.Target{Mode: "groove"}, Bar: 2, Bars: 1, Revision: studioRevision([]byte(main)), SourceRevision: revision, Generation: readGenerationBestEffort(pr.path)}
	for _, target := range []string{"riff", "low"} {
		input.Grooves = append(input.Grooves, edit.ApplyGroove{Entity: edit.EntityID("pattern:" + target), Guide: "pocket", Timing: 75, Velocity: 50, StepTicks: 240})
	}
	bad := input
	bad.Grooves = []edit.ApplyGroove{input.Grooves[0], input.Grooves[0]}
	if got := studioCall(t, pr.handler, path, bad); got.Code != 422 {
		t.Fatalf("duplicate targets: %d", got.Code)
	}
	bad = input
	bad.Target.Mode = "voice"
	if got := studioCall(t, pr.handler, path, bad); got.Code != 400 {
		t.Fatalf("mixed preview: %d", got.Code)
	}
	resp := studioCall(t, pr.handler, path, input)
	if resp.Code != http.StatusOK {
		t.Fatal(resp.Code, resp.Body)
	}
	var pair monitor.Pair
	if err := json.Unmarshal([]byte(resp.Header().Get(monitor.Header)), &pair); err != nil || !pair.Valid() || pair.Identical || pair.ABytes+pair.BBytes != resp.Body.Len() {
		t.Fatal("invalid audition", pair, err)
	}
	for f, want := range map[string]string{pr.path: main, pr.peer: groovePhrase} {
		if data, err := os.ReadFile(f); err != nil || string(data) != want {
			t.Fatal("preview changed source", f, err)
		}
	}
	env, err := input.GrooveEnvelope()
	if err != nil {
		t.Fatal(err)
	}
	if got := studioCall(t, pr.handler, "/api/intents", env); got.Code != 200 {
		t.Fatal(got.Code, got.Body)
	}
	if got := studioCall(t, pr.handler, path, input); got.Code != 409 {
		t.Fatalf("stale preview: %d", got.Code)
	}
	saved, err := inspectScore(pr.path)
	if err != nil {
		t.Fatal(err)
	}
	var audio bytes.Buffer
	if _, err := render.WAV(saved.score, render.Options{SampleRate: 48000, Bits: 24, From: 1, Bars: 1}, &audio); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(audio.Bytes(), resp.Body.Bytes()[pair.ABytes:]) {
		t.Fatal("committed audio differs from B")
	}
	for _, f := range []string{pr.path, pr.peer} {
		data, err := os.ReadFile(f)
		if err != nil || !bytes.Contains(data, []byte("at=285ticks")) {
			t.Fatal("missing groove", f, err)
		}
	}
}
