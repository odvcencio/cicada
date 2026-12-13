package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/musictime"
)

func TestStudioLiveParamCacheAvoidsRecompileAndRefreshesOnEdit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "score.cicada")
	initialSource := "cicada 2\ntempo 120\ntrack bass acid {}\npattern p { c3 . e3 . }\nscene main { bass = p }\nsong { main }\n"
	if err := os.WriteFile(path, []byte(initialSource), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	score, err := compileLiveScore(path)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := liveplay.New(score, liveSampleRate)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	s.transport.stream, s.transport.playing = stream, true

	// Backdate mtime beyond the 25 ms settle window so os.Stat hits the lock-free cache.
	stale := time.Now().Add(-time.Second)
	if err := os.Chtimes(path, stale, stale); err != nil {
		t.Fatal(err)
	}

	h := s.domainRoutes()
	poster := newLivePoster(h)
	requireLiveOK(t, poster.post(t, liveParamMessage("bass.cutoff", 900)))
	first := s.liveParamCache.Load()
	if first == nil || first.project == nil {
		t.Fatal("param call did not populate liveParamCache")
	}

	// Second call on unmodified file must reuse the exact cached snapshot pointer.
	requireLiveOK(t, poster.post(t, liveParamMessage("bass.cutoff", 1400)))
	if got := s.liveParamCache.Load(); got != first {
		t.Fatalf("repeated param call rebuilt liveParamCache (%p != %p)", got, first)
	}
	if v, ok := stream.OverrideValue(0, kernel.ParamAcidCutoff); !ok || v != 1400 {
		t.Fatalf("cutoff override = %v (%v), want 1400", v, ok)
	}

	// Mute bypasses liveProject compilation altogether.
	requireLiveOK(t, poster.post(t, liveToggleMessage("mute", "bass", true)))
	if v, ok := stream.OverrideValue(0, kernel.ParamMixMute); !ok || v != 1 {
		t.Fatalf("mute override = %v (%v), want 1", v, ok)
	}

	// Editing the score on disk invalidates the snapshot on the next param write.
	editedSource := "cicada 2\ntempo 120\nmaster { level = 0dB }\ntrack bass acid {}\ntrack lead acid {}\npattern p { c3 . e3 . }\nscene main { bass = p lead = p }\nsong { main }\n"
	if err := os.WriteFile(path, []byte(editedSource), 0600); err != nil {
		t.Fatal(err)
	}
	resp := poster.post(t, audioClientMessage{Type: "param", Address: "master.level", Value: json.RawMessage("-2.5")})
	if resp.Code != http.StatusOK {
		t.Fatalf("edited global param failed: %d %s", resp.Code, resp.Body.String())
	}
	second := s.liveParamCache.Load()
	if second == nil || second == first {
		t.Fatal("disk edit did not refresh liveParamCache")
	}
	if _, ok := second.params["lead.cutoff"]; !ok {
		t.Fatal("refreshed liveParamCache missing new lead.cutoff parameter")
	}
}

func TestStudioLiveControlDeliversRapidSamePitchRetriggersAndMPEIDs(t *testing.T) {
	s, stream, h := liveParitySetup(t, authoredLiveScore)
	defer stream.Close()
	_ = s
	poster := newLivePoster(h)

	note := 60
	velA, velB := 90, 120
	on, off := true, false
	// Same-batch [NoteOn, NoteOff, NoteOn] on the same pitch must all reach the stream.
	resp := poster.post(t,
		audioClientMessage{Type: "note", Track: "keys", Note: &note, Velocity: &velA, On: &on},
		audioClientMessage{Type: "note", Track: "keys", Note: &note, Velocity: &velA, On: &off},
		audioClientMessage{Type: "note", Track: "keys", Note: &note, Velocity: &velB, On: &on},
	)
	requireLiveOK(t, resp)

	// Distinct MPE NoteIDs on the same pitch must coexist inside one lease.
	resp = poster.post(t,
		audioClientMessage{Type: "note", Track: "mono", Note: &note, Velocity: &velA, On: &on, NoteID: float64(1)},
		audioClientMessage{Type: "note", Track: "mono", Note: &note, Velocity: &velB, On: &on, NoteID: float64(2)},
	)
	requireLiveOK(t, resp)
	lease := s.liveControls.leases[poster.owner]
	if _, ok := lease.Notes["mono:id:1"]; !ok {
		t.Fatal("missing first MPE NoteID in lease")
	}
	if _, ok := lease.Notes["mono:id:2"]; !ok {
		t.Fatal("missing second MPE NoteID in lease")
	}
}

func TestMIDIObservationCompensatesOutputAndLookaheadLatency(t *testing.T) {
	const wall = int64(1_700_000_000_000_000_000)
	const host = int64(time.Hour)
	src := "cicada 2\ntempo 120\nfx ceiling limiter { ceiling = -1dBTP lookahead = 4ms }\ntrack bass acid {}\nmaster { insert = ceiling }\npattern p { c3 . e3 . }\nscene main { bass = p }\nsong { main }\n"
	score, err := compileLiveScore(studioTestPath(t, src))
	if err != nil {
		t.Fatal(err)
	}
	stream, err := liveplay.New(score, liveSampleRate)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()

	a, _ := simulatedCaptureAudio(240, zeroAudioSource{})
	a.actual.Latency = 10 * time.Millisecond

	tpt := newStudioTransport("")
	tpt.playing = true
	tpt.sampleRate = liveSampleRate
	tpt.stream = stream
	tpt.audio = a
	tpt.midiTimeline.Reset(host - 1)

	expectedLatency := int64(10*time.Millisecond) + int64(stream.LatencyFrames())*int64(time.Second)/int64(liveSampleRate)
	if got := tpt.midiOutputLatencyNanosLocked(); got != expectedLatency {
		t.Fatalf("midiOutputLatencyNanosLocked = %d, want %d", got, expectedLatency)
	}

	// Render frame at bar 2 beat 1 (tick 3840) at `host`; performer hears it at `host + expectedLatency`.
	f := liveplay.TransportFrame{WallNanos: wall, Bar: 2, Beat: 1, TempoMilli: 120000, Playing: true}
	tpt.observeMIDIFrameLocked(f, musictime.ObservedTempoStep{}, wall, host)
	p := tpt.midiTimeline.PositionAt(host+expectedLatency, true)
	if !p.Valid || p.Tick != 3840 {
		t.Fatalf("compensated MIDI position = %+v, want Valid tick=3840", p)
	}
}
