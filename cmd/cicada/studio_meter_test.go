package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/project"
)

const studioWaltz = `cicada 2
title "Waltz"
tempo 120
meter 3/4
track bass acid {}
pattern riff { c3 . c4 . }
arrange {
  tempo @1.1.1 120
  place verse bass riff { at = @1.1.1 length = 4bars }
  marker chorus { at = @3.1.1 }
}
`

// Studio opens a song in 3/4: every read route answers without a server
// error, and the edit service, punch-range timeline, and live note recording
// all operate on the song's meter.
func TestStudioOpensASongInThreeFour(t *testing.T) {
	isolateState(t)
	path := filepath.Join(t.TempDir(), "waltz.cicada")
	if err := os.WriteFile(path, []byte(studioWaltz), 0600); err != nil {
		t.Fatal(err)
	}
	h, err := studioHandler(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/", "/api/state", "/api/workspace", "/api/files", "/api/revision", "/api/meters", "/api/takes", "/api/capture", "/api/instrument-state", "/api/mixer", "/api/transport", "/api/params", "/api/audio/config", "/api/export", "/api/history", "/api/library", "/api/collaboration/store"} {
		if r := studioCall(t, h, route, nil); r.Code >= 500 {
			t.Errorf("%s: %d %s", route, r.Code, r.Body.String())
		}
	}
	// Pattern audition and sound preview compile a copy of the project: it
	// keeps format /3, which a meter needs (#358 review).
	score, ds, err := project.LoadScore(path, nil)
	if err != nil || len(ds) != 0 {
		t.Fatal(ds, err)
	}
	p, _ := project.FromScore(score)
	listen, _, err := prepareStudioListening(p, studioListening{Kind: "pattern", Name: "riff", Loop: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := project.CompileEngine(listen, 48000, 128); err != nil {
		t.Fatalf("pattern audition in 3/4: %v", err)
	}
	body := `{"version":1,"revision":"` + edits.Revision([]byte(studioWaltz)) + `","intents":[{"kind":"addmarker","name":"drop","settings":{"at":"@2.3.1"}}]}`
	if r := studioCallRaw(t, h, "/api/intents", body); r.Code != http.StatusOK {
		t.Fatalf("intent in 3/4: %d %s", r.Code, r.Body.String())
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "marker drop { at = @2.3.1 }") {
		t.Fatalf("the 3/4 position was not written:\n%s", data)
	}
	body = `{"version":1,"revision":"` + edits.Revision(data) + `","intents":[{"kind":"addmarker","name":"late","settings":{"at":"@2.4.1"}}]}`
	if r := studioCallRaw(t, h, "/api/intents", body); r.Code == http.StatusOK || !strings.Contains(r.Body.String(), "which is in 3/4") {
		t.Fatalf("a fourth beat in 3/4: %d %s", r.Code, r.Body.String())
	}
	// Punch-range recording timeline resolves non-4/4 positions.
	tl, err := recordingTimeline(p, &studioRecordingSettings{Start: "@2.1.1", End: "@4.1.1"})
	if err != nil {
		t.Fatalf("recordingTimeline in 3/4: %v", err)
	}
	if tl.StartTick != 2880 || tl.EndTick != 3*2880 || tl.Meter == nil || tl.Meter.Beats != 3 || tl.Meter.Unit != 4 {
		t.Fatalf("unexpected 3/4 recordingTimeline: %+v", tl)
	}
	// Live note recording intent commits cleanly in 3/4.
	liveBody := `{"version":1,"revision":"` + edits.Revision(data) + `","intents":[{"kind":"recordoverdub","track":"bass","name":"bass_overdub","start_tick":0,"length_ticks":2880,"notes":[{"note":60,"tick":0,"endtick":480,"velocity":100}]}]}`
	if r := studioCallRaw(t, h, "/api/intents", liveBody, studioProjectReceipt(t, path)); r.Code != http.StatusOK {
		t.Fatalf("live note recording in 3/4 failed: %d %s", r.Code, r.Body.String())
	}
}
