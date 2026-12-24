package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (b bindingSession) visual(mode, arg string) visualStatus {
	b.t.Helper()
	req := map[string]any{"action": "wingbeat", "mode": mode}
	switch mode {
	case "finish", "cancel":
		req["take_id"] = arg
	case "record":
		req["source_revision"] = arg
	case "mix":
		req["preset_a"], req["preset_b"], req["position"] = "Halo", "Ember", .75
	}
	var out visualStatus
	if err := json.Unmarshal(mustMarshal(b.call("studio_sound", req)), &out); err != nil {
		b.t.Fatal(err)
	}
	return out
}

func (b bindingSession) awaitVisual(timeout time.Duration, ok func(visualStatus) bool) visualStatus {
	b.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		v := b.visual("status", "")
		if ok(v) {
			return v
		}
		if time.Now().After(deadline) || v.Movie.State == "failed" {
			b.t.Fatalf("Wingbeat timed out or failed: %+v %+v", v.Frame, v.Movie)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestMCPWingbeatTakeGuards(t *testing.T) {
	agentProject(t)
	b := openBindingSession(t)
	v := b.visual("", "")
	b.refuse(map[string]any{"action": "wingbeat", "mode": "record", "source_revision": "old"}, "stale_source")
	armed := b.visual("record", v.SourceRevision)
	job := armed.Movie
	if job.ID == "" || job.State != "recording" || !job.Live || !armed.Cue.Recording {
		t.Fatal(job)
	}
	for _, mode := range []string{"record", "export"} {
		b.refuse(map[string]any{"action": "wingbeat", "mode": mode, "source_revision": v.SourceRevision}, "busy")
	}
	b.refuse(map[string]any{"action": "wingbeat", "mode": "finish", "take_id": "stale"}, "stale_job")
	b.visual("finish", job.ID)
	failed := b.awaitVisual(3*time.Second, func(v visualStatus) bool { return v.Movie.State == "failed" })
	if failed.Cue.Recording || !strings.Contains(failed.Movie.Error, "no playback") || failed.Artifact != nil {
		t.Fatal(failed)
	}
	b.s.browserAudio = true
	b.refuse(map[string]any{"action": "wingbeat", "mode": "record", "source_revision": v.SourceRevision}, "audio_backend")
}

// Run through the public Studio agent and the native plugin worker. The
// arrangement starts silent so a rendered note proves the live slot landed.
func TestStudioWingbeatLive(t *testing.T) {
	agentProject(t)
	src := strings.Replace(agentSong, "main*8 rest*2", "rest*8 main*2", 1)
	if err := os.WriteFile("mix.cicada", []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	plugin, name := os.Getenv("CICADA_TEST_BINDING_PLUGIN"), os.Getenv("CICADA_TEST_BINDING_PARAM")
	if plugin == "" {
		plugin, _ = bindingFixture(t)
		name = "Gain"
	}
	t.Setenv("CICADA_CLAP_DIR", filepath.Dir(plugin))
	b := openBindingSession(t)
	b.manage("load_plugin", map[string]any{"plugin_key": b.module(plugin, ""), "mode": "effect"})
	stage := soundStages(studioPluginsFor(b.s), "bass")[0]
	v := b.visual("", "")
	if !v.CanRecord || len(v.Frame.Voices) != 0 || v.Frame.Live {
		t.Fatal(v)
	}
	id := b.visual("record", v.SourceRevision).Movie.ID
	transport := func(action string) { t.Helper(); b.call("studio_transport", map[string]any{"action": action}) }
	transport("play")
	silent := b.awaitVisual(3*time.Second, func(v visualStatus) bool { return v.Frame.Live && v.Frame.Plugins > 0 && v.Movie.Progress.Samples > 0 })
	if len(silent.Frame.Voices) != 0 {
		t.Fatal(silent.Frame)
	}
	revision := b.call("studio_status", map[string]any{})["revision"]
	b.call("studio_transport", map[string]any{"action": "slot", "track": "bass", "pattern": "riff", "revision": revision})
	landed := b.awaitVisual(5*time.Second, func(v visualStatus) bool { return len(v.Frame.Voices) > 0 && v.Frame.Level > 0 })
	t.Logf("%s landed %v at %d, level %.4f", filepath.Base(plugin), landed.Frame.Voices, landed.Frame.Tick, landed.Frame.Level)
	for _, p := range stage.Parameters {
		if strings.EqualFold(p.Name, name) {
			b.manage("set_param", map[string]any{"param_id": p.ID, "value": p.Min + .625*(p.Max-p.Min)})
			break
		}
	}
	changed := b.awaitVisual(2*time.Second, func(v visualStatus) bool {
		return v.Frame.PluginChanges > landed.Frame.PluginChanges && v.Frame.Movement > 0
	})
	t.Logf("%s edit %d → %d, movement %.3f", name, landed.Frame.PluginChanges, changed.Frame.PluginChanges, changed.Frame.Movement)
	if mix := b.visual("mix", "").Mix; mix.Position != .75 {
		t.Fatal(mix)
	}
	transport("pause")
	time.Sleep(75 * time.Millisecond)
	paused := b.visual("", "").Movie.Progress
	time.Sleep(100 * time.Millisecond)
	if now := b.visual("", "").Movie.Progress; now != paused {
		t.Fatal("pause recorded extra samples", paused, now)
	}
	transport("play")
	b.awaitVisual(3*time.Second, func(v visualStatus) bool { return v.Movie.Progress.Samples > paused.Samples+4800 })
	if m := b.visual("finish", id).Movie; m.State != "rendering" {
		t.Fatal(m)
	}
	transport("stop")
	ready := b.awaitVisual(30*time.Second, func(v visualStatus) bool { return v.Movie.State == "ready" })
	m, a := ready.Movie, ready.Artifact
	if a == nil || a.ID != id || m.SampleRate <= 0 || m.Progress.Samples <= paused.Samples || m.Progress.Total != m.Progress.Frames {
		t.Fatal(m, a)
	}
	w := httptest.NewRecorder()
	b.s.domainRoutes().ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1/api/wingbeat/movie/"+id, nil))
	data := w.Body.Bytes()
	if w.Code != 200 || !bytes.Contains(data, []byte("lpcm")) {
		t.Fatal(w.Code, len(data))
	}
	// Follow the audio chunk offsets. Silence precedes the launch, then
	// the movie must contain actual non-silent stereo player output.
	offsets := data[bytes.LastIndex(data, []byte("co64"))+8:]
	n := int(binary.BigEndian.Uint32(offsets))
	step := m.SampleRate / 30
	if n != m.Progress.Frames || int64(n) != (m.Progress.Samples+step-1)/step {
		t.Fatal(n, m)
	}
	audible := false
	for i := range n {
		pos := binary.BigEndian.Uint64(offsets[4+8*i:])
		size := uint64(min(step, m.Progress.Samples-int64(i)*step) * 8)
		if len(bytes.Trim(data[pos:pos+size], "\x00")) != 0 {
			audible = true
		}
	}
	if !audible {
		t.Fatal("movie lost the live clip")
	}
	t.Logf("%d stereo frames at %d Hz, %d pictures, %d bytes", m.Progress.Samples, m.SampleRate, n, len(data))
	if path := os.Getenv("CICADA_WINGBEAT_PROOF"); path != "" {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	next := b.visual("record", ready.SourceRevision)
	b.visual("cancel", next.Movie.ID)
	cancelled := b.awaitVisual(3*time.Second, func(v visualStatus) bool { return v.Movie.State == "cancelled" })
	if cancelled.Artifact == nil || cancelled.Artifact.ID != id {
		t.Fatal("lost previous movie")
	}
}
