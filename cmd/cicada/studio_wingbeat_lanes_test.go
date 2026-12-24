package main

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/internal/wingbeat"
)

func (b bindingSession) lanes() laneStatus {
	b.t.Helper()
	reply := b.call("studio_sound", map[string]any{"action": "wingbeat", "mode": "lanes"})
	var out laneStatus
	if err := json.Unmarshal(mustMarshal(reply), &out); err != nil || out.Schema != laneSchema || out.Generation == "" {
		b.t.Fatal(reply, err)
	}
	return out
}

func (b bindingSession) laneEdit(mode, id string) map[string]any {
	b.t.Helper()
	doc := b.lanes()
	for _, g := range doc.Groups {
		if g.ID != id {
			continue
		}
		if g.Error != "" {
			b.t.Fatal(g.Error)
		}
		req := map[string]any{"action": "wingbeat", "mode": mode, "take_id": id, "revision": doc.Revision, "source_revision": doc.SourceRevision, "generation": doc.Generation, "request_id": cic24c1ID(b.t)}
		if mode == "place" {
			req["plan_id"] = g.Plan
		}
		return req
	}
	b.t.Fatal("set missing", doc)
	return nil
}

func (b bindingSession) publishLanes(take *wingbeat.Take, seconds float64) string {
	b.t.Helper()
	id := rand.Text()
	job := visualJob{ID: id, PartSeconds: seconds, Live: true, AudioOnly: true, Multitrack: true}
	if _, _, err := b.s.wingbeat.publish(b.t.Context(), b.s.path, job, take, nil); err != nil {
		b.t.Fatal(err)
	}
	return id
}

func (b bindingSession) laneFixture(level float32, punch bool, split bool) string {
	t := b.t
	t.Helper()
	var stage wingbeat.Stage
	mix := wingbeat.InputMix{Source: "routed", Gain: 1, Routes: []wingbeat.InputRoute{{Track: "bass", Channel: 1, Gain: .5}, {Track: "Keys", Channel: 3, Right: 2, Gain: .5}}}
	source, _ := os.ReadFile(b.s.path)
	p, err := compileStudioSource(b.s.path, source)
	if err != nil {
		t.Fatal(err)
	}
	var req soundRequest
	if punch {
		a, z := 720., 1200.
		req.From, req.To = &a, &z
	}
	if err = preparePunch(&mix, p, req); err != nil {
		t.Fatal(err)
	}
	dir, err := b.s.wingbeatDir()
	if err != nil {
		t.Fatal(err)
	}
	take, err := stage.RecordSession(wingbeat.DefaultMix(), &mix, dir, studioRevision(source), true)
	if err != nil {
		t.Fatal(err)
	}
	if !split {
		defer take.Close()
	}
	in := [][]float32{make([]float32, 240), make([]float32, 240), make([]float32, 240)}
	for i := range in[0] {
		in[0][i], in[1][i], in[2][i] = level, -level, level*.5
	}
	silence := make([]float32, 240)
	for pos := 0; pos < 48000; pos += 240 {
		stage.ObserveInput(liveplay.Performance{Rate: 48000, Tick: int64(480 + pos/25)}, silence, silence, capture.Block{SampleRate: 48000}, 1, in, 0)
	}
	if !split {
		return b.publishLanes(take, 0)
	}
	id := take.RecordingID()
	if err := take.Release(true); err != nil {
		t.Fatal(err)
	}
	b.call("studio_sound", map[string]any{"action": "wingbeat", "mode": "recover_audio", "take_id": id, "part_seconds": .5})
	b.waitExport()
	job := b.recovery("recovery_status", "").Movie
	if job.State != "ready" || job.PartSeconds != .5 || len(job.Files) != 6 {
		t.Fatal(job)
	}
	return job.ID
}

func TestMCPWingbeatLanes(t *testing.T) {
	agentProject(t)
	b := openBindingSession(t)
	first := b.laneFixture(.125, false, true)
	g := b.lanes().Groups[0]
	if g.Parts != 2 || g.Frames != 48000 || len(g.PartFrames) != 2 || g.PartFrames[0] != 24000 || g.PartFrames[1] != 24000 || len(g.Tracks) != 2 || len(g.Tracks[1].Files) != 2 || g.Tracks[1].Files[1] != "track-02-Keys-002.wav" {
		t.Fatal(g)
	}
	req := b.laneEdit("place", first)
	if first == "" || req["plan_id"] == "" {
		t.Fatal(req)
	}
	bad := b.laneEdit("place", first)
	bad["plan_id"] = "stale"
	b.refuse(bad, "intent_refused")
	if s, _ := os.ReadFile(b.s.path); string(s) != agentSong {
		t.Fatal("invalid plan changed score")
	}
	b.call("studio_sound", req)
	b.call("studio_sound", req)
	doc := b.lanes()
	if len(doc.Groups) != 1 || !doc.Groups[0].Retained || doc.Groups[0].Parts != 2 || len(doc.Groups[0].Tracks) != 2 || doc.Groups[0].Start != 480 || doc.Groups[0].End != 2400 {
		t.Fatal(doc.Groups)
	}
	for _, lane := range doc.Groups[0].Tracks {
		if lane.Channels == 2 {
			take, err := b.s.takes.Get(lane.Take)
			if err != nil {
				t.Fatal(err)
			}
			w, err := analyzeVocalWaveform(t.Context(), takeRoot(b.s.path), take, 128)
			if err != nil || len(w.Peaks) != 128 || w.Peaks[0] != [2]float32{-.125, .0625} {
				t.Fatal("lost stereo peaks", err, w.Peak)
			}
		}
	}
	initial, _ := os.ReadFile(b.s.path)
	if !strings.Contains(string(initial), "track bass-in audio") || !strings.Contains(string(initial), "track keys audio") || !strings.Contains(string(initial), "track bass acid") {
		t.Fatal(string(initial))
	}
	second := b.laneFixture(.375, true, false)
	b.call("studio_sound", b.laneEdit("place", second))
	check := func(mono, stereo float32, nmono, nstereo int) {
		t.Helper()
		raw, _ := os.ReadFile(b.s.path)
		comps, err := vocalComps(raw)
		if err != nil || len(comps) != 2 {
			t.Fatal(err, string(raw))
		}
		p, err := compileStudioSource(b.s.path, raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range comps {
			n, level, width := nmono, mono, 1
			if c.Track == "keys" {
				n, level, width = nstereo, stereo, 2
			}
			if len(c.Segments) != n || c.Segments[0].Start != 480 || c.Segments[n-1].End != 2400 {
				t.Fatal(c)
			}
			if n == 3 && (c.Segments[1].Start != 720 || c.Segments[1].End != 1200) {
				t.Fatal(c)
			}
			found := false
			for _, a := range p.Assets {
				if a.Name != c.Asset {
					continue
				}
				found = true
				wav, err := os.ReadFile(filepath.Join(takeRoot(b.s.path), a.Path))
				if err != nil || a.Channels != width || a.Frames != 48000 {
					t.Fatal(a, err)
				}
				for _, at := range []int{1000, 10000, 23999, 24000, 30000} {
					want := float32(.125)
					if at == 10000 {
						want = level
					}
					for ch := 0; ch < width; ch++ {
						x := math.Float32frombits(binary.LittleEndian.Uint32(wav[44+4*(at*width+ch):]))
						expected := want
						if width == 2 {
							expected = want * .5
							if ch == 1 {
								expected = -want
							}
						}
						if x != expected {
							t.Fatalf("%s at %d/%d got %v want %v", c.Track, at, ch, x, expected)
						}
					}
				}
			}
			if !found {
				t.Fatal("no print", c)
			}
		}
	}
	check(.375, .375, 3, 3)
	// Select an earlier phrase after moving the original export away.
	if err := os.Rename("exports", "previous-exports"); err != nil {
		t.Fatal(err)
	}
	b.s.mu.Lock()
	err := b.s.takes.Close()
	b.s.takes = nil
	if err == nil {
		err = b.s.openTakes()
	}
	b.s.mu.Unlock()
	if err != nil {
		t.Fatal("reopening takes without exports", err)
	}
	req = b.laneEdit("comp", first)
	req["track"], req["from"], req["to"] = "keys", 720, 1200
	b.call("studio_sound", req)
	check(.375, .125, 3, 1)
	req = b.laneEdit("comp", first)
	req["from"], req["to"] = 479, 600
	b.refuse(req, "intent_refused")
	for range 2 {
		d := b.lanes()
		b.call("studio_apply", map[string]any{"history": "undo", "revision": d.Revision, "source_revision": d.SourceRevision, "generation": d.Generation, "request_id": cic24c1ID(t)})
	}
	if s, _ := os.ReadFile(b.s.path); string(s) != string(initial) {
		t.Fatal("linked punch did not undo in one step", string(s))
	}
	check(.125, .125, 1, 1)
	t.Log("two retained passes, mono and ordered stereo, ticks 480–2400, linked punch 720–1200, independent comp, receipt replay and Undo")
}

func TestWingbeatPunchGuards(t *testing.T) {
	for _, v := range [][2]float64{{0, 0}, {3, 1}, {.1, 1}, {-1, 2}, {0, 101}} {
		if _, err := punchRange(soundRequest{From: &v[0], To: &v[1]}, 0, 100); err == nil {
			t.Fatal(v)
		}
	}
}
func TestMCPWingbeatLaneGuards(t *testing.T) {
	agentProject(t)
	b := openBindingSession(t)
	id := b.laneFixture(.25, false, false)
	req := b.laneEdit("place", id)
	path := filepath.Join("exports", "wingbeat-"+id)
	if err := os.Truncate(filepath.Join(path, "track-02-Keys.wav"), 200); err != nil {
		t.Fatal(err)
	}
	bad := b.lanes().Groups[0]
	if bad.Error == "" || bad.Plan != "" {
		t.Fatal("corrupt WAV eligible", bad)
	}
	b.refuse(req, "intent_refused")
	if s, _ := os.ReadFile(b.s.path); string(s) != agentSong || len(b.s.takeProjection()) != 0 {
		t.Fatal("partial import")
	}
	id = b.laneFixture(.25, false, false)
	raw := strings.Replace(agentSong, "tempo 120", "tempo 135", 1)
	if err := os.WriteFile(b.s.path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	for _, g := range b.lanes().Groups {
		if g.ID == id && !strings.Contains(g.Error, "tempo") {
			t.Fatal("changed tempo map accepted", g)
		}
	}
}
func TestMCPWingbeatSplitGuards(t *testing.T) {
	agentProject(t)
	b := openBindingSession(t)
	id := b.laneFixture(.25, false, true)
	req := b.laneEdit("place", id)
	folder := filepath.Join("exports", "wingbeat-"+id)
	path := filepath.Join(folder, "lanes.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var meta laneMetadata
	if err = json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	for _, files := range [][]string{
		meta.Files[:5],
		{meta.Files[0], meta.Files[1], meta.Files[2], meta.Files[3], meta.Files[5], meta.Files[4]},
		{meta.Files[0], meta.Files[1], meta.Files[2], meta.Files[3], meta.Files[4], meta.Files[2]},
		{meta.Files[0], meta.Files[1], meta.Files[2], "program-003.wav", meta.Files[4], meta.Files[5]},
	} {
		bad := meta
		bad.Files = files
		if err = os.WriteFile(path, mustMarshal(bad), 0600); err != nil {
			t.Fatal(err)
		}
		g := b.lanes().Groups[0]
		if g.Error == "" || g.Plan != "" {
			t.Fatal("accepted partial or reordered export", files, g)
		}
		b.refuse(req, "intent_refused")
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	last := filepath.Join(folder, meta.Files[5])
	if err = os.Rename(last, last+".hold"); err != nil {
		t.Fatal(err)
	}
	if g := b.lanes().Groups[0]; g.Error == "" || g.Plan != "" {
		t.Fatal("missing final part accepted")
	}
	if err = os.Rename(last+".hold", last); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	g := b.lanes().Groups[0]
	if g.Error != "" || !g.Legacy || g.Parts != 2 || g.Frames != 48000 || g.Start != 0 {
		t.Fatal("legacy split", g)
	}
	b.refuse(req, "intent_refused")
	if s, _ := os.ReadFile(b.s.path); string(s) != agentSong || len(b.s.takeProjection()) != 0 {
		t.Fatal("partial import")
	}
	b.call("studio_sound", b.laneEdit("place", id))
}
