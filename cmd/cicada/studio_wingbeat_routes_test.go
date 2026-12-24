package main

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"slices"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/internal/audiobackend"
)

func TestMCPWingbeatRouting(t *testing.T) {
	agentProject(t)
	b := openBindingSession(t)
	tr := b.s.transport
	a := &backendStudioAudio{actual: audiobackend.Format{CaptureID: "interface A", CaptureChannels: 8, SampleRate: 48000, FramesPerPeriod: 480}, pcm: make([]byte, 480*8), inputName: "Interface"}
	tr.mu.Lock()
	tr.audioNull = false
	tr.audioBackend = string(audiobackend.Tymbal)
	tr.audioOptions = defaultStudioAudioOptionsFor(audiobackend.Tymbal)
	tr.audioOptions.InputEnabled = true
	tr.audio = a
	tr.mu.Unlock()
	t.Cleanup(func() { tr.mu.Lock(); tr.audio = nil; tr.mu.Unlock() })
	a.reader = &wingbeatProbe{dev: a, stage: &tr.performance, signal: make([]float32, 480), silent: make([]float32, 480)}
	a.playing.Store(true)
	a.SetMonitor(studioAudioMonitor{Muted: true})

	v := b.visual("", "")
	if v.Input.Channels != 8 || len(v.Routing.Tracks) != 0 || v.Routing.Revision == "" || !slices.Contains(v.Modes, "arm") || !slices.Contains(v.Score.Tracks, "bass") {
		t.Fatal(v)
	}
	original := v.Routing.Revision
	if direct, err := v.Input.selection(soundRequest{Input: "mono8"}); err != nil || direct.MonoChannel() != 8 {
		t.Fatal(direct, err)
	}
	if _, err := v.Input.selection(soundRequest{Input: "mono9"}); err == nil {
		t.Fatal("accepted absent channel")
	}
	edit := func(mode, track, input string) {
		t.Helper()
		req := map[string]any{"action": "wingbeat", "mode": mode, "track": track, "revision": v.Routing.Revision}
		if input != "" {
			req["input"], req["input_gain"] = input, .5
		}
		if mode == "multitrack" {
			req["source_revision"] = v.SourceRevision
		}
		var next visualStatus
		if err := json.Unmarshal(mustMarshal(b.call("studio_sound", req)), &next); err != nil {
			t.Fatal(err)
		}
		v = next
	}
	for _, bad := range []string{"0", "9", "3+3", "2+0", "2+9", "4+", "3+4+5"} {
		b.refuse(map[string]any{"action": "wingbeat", "mode": "route", "track": "voice", "input": bad, "revision": original}, "input")
	}
	edit("route", "bass", "6")
	b.refuse(map[string]any{"action": "wingbeat", "mode": "arm", "track": "bass", "revision": original}, "stale_routing")
	b.refuse(map[string]any{"action": "wingbeat", "mode": "multitrack", "source_revision": v.SourceRevision, "revision": v.Routing.Revision}, "input")
	edit("route", "keys", "8+3")
	edit("route", "unused", "1")
	edit("arm", "bass", "")
	edit("arm", "keys", "")
	edit("arm", "unused", "")
	edit("disarm", "unused", "")
	if !v.Routing.Tracks[1].Armed || v.Routing.Tracks[2].Armed {
		t.Fatal(v.Routing)
	}
	edit("multitrack", "", "")
	live := v.Movie
	if !live.Multitrack || live.Input == nil || len(live.Input.Routes) != 2 {
		t.Fatal(live)
	}
	b.refuse(map[string]any{"action": "wingbeat", "mode": "disarm", "track": "keys", "revision": v.Routing.Revision}, "busy")
	in := make([][]float32, 8)
	for i := range in {
		in[i] = make([]float32, 480)
		in[i][17] = float32(i+1) / 16
	}
	out := [][]float32{make([]float32, 480), make([]float32, 480)}
	for range 55 {
		a.captureInput(capture.Block{SampleRate: 48000, Layout: 8, Frames: 480, DeviceEpoch: 1}, in)
		if err := a.renderPeriod(in, out); err != nil {
			t.Fatal(err)
		}
	}
	v = b.visual("", "")
	if !slices.Equal(v.Movie.Input.TrackPeaks, []float32{.1875, .25}) || out[0][17] != 0 || out[1][17] != 0 {
		t.Fatal(v.Movie.Input)
	}
	b.refuse(map[string]any{"action": "wingbeat", "mode": "finish", "take_id": live.ID, "part_seconds": .3}, "part_seconds")
	b.call("studio_sound", map[string]any{"action": "wingbeat", "mode": "finish", "take_id": live.ID, "part_seconds": .5})
	b.waitExport()
	v = b.visual("", "")
	if v.Movie.State != "ready" || len(v.Movie.Files) != 6 || !strings.HasSuffix(v.Movie.Files[1], "track-01-bass-001.wav") || !strings.HasSuffix(v.Movie.Files[5], "track-02-keys-002.wav") {
		t.Fatal(v.Movie)
	}
	for i, channels := range [][]int{{0, 0}, {6}, {8, 3}} {
		for j, periods := range []int{50, 5} {
			data, err := os.ReadFile(v.Movie.Files[i+j*3])
			if err != nil || len(data) != 44+periods*480*len(channels)*4 {
				t.Fatal(i, len(data), err)
			}
			for c, physical := range channels {
				if value := math.Float32frombits(binary.LittleEndian.Uint32(data[44+4*(17*len(channels)+c):])); value != float32(physical)/16 {
					t.Fatal(i, c, value)
				}
			}
		}
	}
	data, err := os.ReadFile(v.Artifact.Path)
	if err != nil {
		t.Fatal(err)
	}
	left, right := inputMovieChannels(t, data, 48000, 55*480)
	if left[17] != .4375 || right[17] != .28125 {
		t.Fatal(left[17], right[17])
	}
	edit("route", "bass", "7")
	if v.Routing.Tracks[0].Armed {
		t.Fatal("editing must disarm")
	}
	tr.mu.Lock()
	a.actual.CaptureID = "interface B"
	tr.mu.Unlock()
	if got := b.visual("", "").Routing; len(got.Tracks) != 0 {
		t.Fatal("routes leaked to another device", got)
	}
	tr.mu.Lock()
	a.actual.CaptureID = "interface A"
	tr.mu.Unlock()
	v = b.visual("", "")
	if len(v.Routing.Tracks) != 3 || len(v.Routing.armed()) != 0 || v.Routing.Tracks[0].Channel != 7 {
		t.Fatal("routes or arm state after reloading", v.Routing)
	}
	edit("unroute", "unused", "")
	if len(v.Routing.Tracks) != 2 {
		t.Fatal(v.Routing)
	}
	if src, err := os.ReadFile(b.s.path); err != nil || string(src) != agentSong {
		t.Fatal("score changed", err)
	}
}
