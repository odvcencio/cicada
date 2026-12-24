package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/internal/wingbeat"
)

func (b bindingSession) recovery(mode, id string) recoveryStatus {
	b.t.Helper()
	var result recoveryStatus
	doc := b.call("studio_sound", map[string]any{"action": "wingbeat", "mode": mode, "take_id": id})
	if err := json.Unmarshal(mustMarshal(doc), &result); err != nil || result.Schema != wingbeat.RecoverySchema {
		b.t.Fatal(err, doc)
	}
	return result
}

func (b bindingSession) waitExport() {
	b.t.Helper()
	v := &b.s.wingbeat
	v.mu.Lock()
	done := v.done
	v.mu.Unlock()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		b.t.Fatal("recovery timed out")
	}
}

func TestMCPWingbeatRecovery(t *testing.T) {
	agentProject(t)
	b := openBindingSession(t)
	dir, err := b.s.wingbeatDir()
	if err != nil {
		t.Fatal(err)
	}
	var stage wingbeat.Stage
	take, err := stage.RecordSession(wingbeat.DefaultMix(), &wingbeat.InputMix{Source: "stereo", Gain: .5}, dir, "previous", true)
	if err != nil {
		t.Fatal(err)
	}
	id := take.RecordingID()
	signal := []float32{0, .125, 0}
	for range 600 {
		stage.ObserveInput(liveplay.Performance{Rate: 48000}, signal, signal, capture.Block{SampleRate: 48000}, 1, [][]float32{signal, signal}, 0)
	}
	if err = take.Release(true); err != nil {
		t.Fatal(err)
	}
	// Recovery is independent of the current project and works before the
	// first status request, even if the score has a syntax error.
	if err = os.WriteFile(b.s.path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := b.recovery("recoveries", "").Recoveries; len(got) != 1 || got[0].ID != id || got[0].Samples != 1800 || !got[0].Multitrack {
		t.Fatal(got)
	}
	b.refuse(map[string]any{"action": "wingbeat", "mode": "recover", "take_id": "../bad"}, "recovery")
	// An unwritable export must leave a retryable original.
	if err = os.WriteFile("exports", []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	b.recovery("recover_audio", id)
	b.waitExport()
	failed := b.recovery("recoveries", "")
	if failed.Movie.State != "failed" || len(failed.Recoveries) != 1 || failed.Artifact != nil {
		t.Fatal(failed)
	}
	if err = os.Remove("exports"); err != nil {
		t.Fatal(err)
	}
	job := b.recovery("recover", id).Movie
	if job.State != "rendering" || job.RecordingID != id || job.ID == id || job.SourceRevision != "previous" {
		t.Fatal(job)
	}
	b.waitExport()
	if status := b.recovery("recovery_status", ""); status.Movie.State != "ready" || status.Recoveries != nil {
		t.Fatal(status)
	}
	ready := b.recovery("recoveries", "")
	if ready.Movie.State != "ready" || ready.Movie.ID != job.ID || ready.Artifact == nil || ready.Artifact.ID != job.ID || len(ready.Movie.Files) != 3 || len(ready.Recoveries) != 0 {
		t.Fatal(ready)
	}
	data, err := os.ReadFile(ready.Artifact.Path)
	if err != nil {
		t.Fatal(err)
	}
	left, right := inputMovieChannels(t, data, 48000, 1800)
	if left[1] != .1875 || right[1] != .1875 {
		t.Fatal("movie gain")
	}
	wav, err := os.ReadFile(ready.Movie.Files[2])
	if err != nil || len(wav) != 44+1800*4 {
		t.Fatal(len(wav), err)
	}
	fetch := func(i string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		b.s.domainRoutes().ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1/api/wingbeat/movie/"+job.ID+"?track="+i, nil))
		return w
	}
	if w := fetch("2"); w.Code != 200 || w.Header().Get("Content-Type") != "audio/wav" || !bytes.Equal(w.Body.Bytes(), wav) {
		t.Fatal(w.Code)
	}
	if fetch("-1").Code != 404 || fetch("../bad").Code != 404 || fetch("3").Code != 404 {
		t.Fatal("unsafe track index")
	}
	if err = os.Rename(ready.Movie.Files[2], ready.Movie.Files[2]+".old"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(ready.Movie.Files[2], []byte("replacement"), 0600); err != nil || fetch("2").Code != 404 {
		t.Fatal("served a replacement", err)
	}
	if src, err := os.ReadFile(b.s.path); err != nil || string(src) != "broken" {
		t.Fatal("changed score", err)
	}
	b.refuse(map[string]any{"action": "wingbeat", "mode": "recover", "take_id": id}, "recovery")
}

func TestMCPWingbeatRecoveryShutdown(t *testing.T) {
	agentProject(t)
	s, cleanup := openAgentProject(t)
	b := bindingSession{t, s}
	rev := b.visual("", "").SourceRevision
	b.refuse(map[string]any{"action": "wingbeat", "mode": "multitrack", "source_revision": rev}, "input")
	start := func() string {
		job := b.visual("record", rev).Movie
		if job.RecordingID != job.ID {
			t.Fatal(job)
		}
		if got := b.recovery("recoveries", "").Recoveries; len(got) != 0 {
			t.Fatal("active recording listed", got)
		}
		b.refuse(map[string]any{"action": "wingbeat", "mode": "forget_recording", "take_id": job.ID}, "recovery")
		samples := make([]float32, 240)
		for range 105 {
			b.s.transport.performance.Observe(liveplay.Performance{Rate: 48000}, samples, samples)
		}
		return job.ID
	}
	b.visual("cancel", start())
	b.waitExport()
	if got := b.recovery("recoveries", "").Recoveries; len(got) != 0 {
		t.Fatal("discarded set retained", got)
	}
	id := start()
	b.s.wingbeat.close()
	cleanup()
	b = openBindingSession(t)
	got := b.recovery("recoveries", "")
	if len(got.Recoveries) != 1 || got.Recoveries[0].ID != id || got.Recoveries[0].Samples != 25200 {
		t.Fatal(got)
	}
	b.recovery("recover_audio", id)
	b.waitExport()
	ready := b.recovery("recoveries", "")
	if ready.Movie.State != "ready" || !ready.Movie.AudioOnly || ready.Artifact != nil || len(ready.Movie.Files) != 1 || filepath.Base(ready.Movie.Files[0]) != "mix.wav" || len(ready.Recoveries) != 0 {
		t.Fatal(ready)
	}
	id = start()
	b.call("studio_sound", map[string]any{"action": "wingbeat", "mode": "finish_audio", "take_id": id})
	b.waitExport()
	if job := b.visual("", "").Movie; job.State != "ready" || !job.AudioOnly || job.SavedSamples != 25200 || len(job.Files) != 1 {
		t.Fatal(job)
	}
	dir, err := b.s.wingbeatDir()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, id+".wbr"), []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := b.recovery("recoveries", "").Recoveries; len(got) != 1 || got[0].Error == "" {
		t.Fatal(got)
	}
	if got := b.recovery("forget_recording", id).Recoveries; len(got) != 0 {
		t.Fatal(got)
	}
}

func TestMCPWingbeatRecoveryCancel(t *testing.T) {
	agentProject(t)
	b := openBindingSession(t)
	dir, err := b.s.wingbeatDir()
	if err != nil {
		t.Fatal(err)
	}
	var stage wingbeat.Stage
	take, err := stage.RecordSession(wingbeat.DefaultMix(), nil, dir, "prior", false)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]float32, 240)
	for range 800 {
		stage.Observe(liveplay.Performance{Rate: 48000}, data, data)
	}
	if err = take.Release(true); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(b.s.path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	job := b.recovery("recover", take.RecordingID()).Movie
	b.refuse(map[string]any{"action": "wingbeat", "mode": "cancel", "take_id": job.RecordingID}, "stale_job")
	b.visual("cancel", job.ID)
	b.waitExport()
	if got := b.recovery("recoveries", ""); got.Movie.State != "cancelled" || len(got.Recoveries) != 1 || got.Recoveries[0].Samples != 192000 {
		t.Fatal(got)
	}
	if files, err := os.ReadDir("exports"); len(files) != 0 || err != nil && !os.IsNotExist(err) {
		t.Fatal("partial export visible", files, err)
	}
	b.recovery("recover_audio", job.RecordingID)
	b.waitExport()
	if job := b.recovery("recovery_status", "").Movie; job.State != "ready" || job.SavedSamples != 192000 || len(job.Files) != 1 {
		t.Fatal(job)
	}
}
