package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/testwav"
	"m31labs.dev/cicada/internal/warp"
)

func phaseProject(t *testing.T) (string, string, []byte) {
	t.Helper()
	dir, score := clipProject(t)
	wav := testwav.Bytes(48000, 1, 16, 96000, 1)
	clear(wav[44:])
	for at, v := range map[int]int16{10640: 30000, 48000 + 10777: -28000, 48000 + 28820: 25000} {
		binary.LittleEndian.PutUint16(wav[44+at*2:], uint16(v))
	}
	s := []byte("cicada 2\ntempo 120\n" + clipAssetLine(wav) + `
clip room tone { start = 48000frames end = 96000frames }
clip dry tone { start = 0frames end = 48000frames }
clip wrong tone { end = 12000frames }
track mic audio {}
track far audio {}
arrange {
 place take mic dry { at = 0ticks length = 2bars }
 place ambient far room { at = 0ticks length = 2bars }
 place other mic dry { at = 7680ticks length = 2bars }
}
`)
	if err := os.WriteFile(filepath.Join(dir, "audio", "tone.wav"), wav, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, s, 0600); err != nil {
		t.Fatal(err)
	}
	return dir, score, s
}

func TestClipGroupDiscovery(t *testing.T) {
	_, score, original := phaseProject(t)
	call := func(code int, args ...string) clipAnalysis {
		var log bytes.Buffer
		var d clipAnalysis
		if got := clipCommand(append([]string{"transients", score, "dry", "--json"}, args...), &log, &log); got != code || json.Unmarshal(log.Bytes(), &d) != nil || d.OK != (code == 0) {
			t.Fatalf("status %d: %s", got, log.String())
		}
		return d
	}
	call(2, "--split-group")
	call(2, "--split-group=maybe")
	call(2, "--split-group", "--placement=take", "--independent")
	call(2, "--split-group", "--placement=take", "--link=room")
	if failed := call(1, "--split-group", "--placement=take"); failed.Error == nil || failed.Error.Code != "split_group" {
		t.Fatal(failed)
	}
	d := call(0, "--grid=1/8")
	if !slices.Equal(d.Linkable, []string{"room"}) || len(d.Hits) != 1 || d.Hits[0].Source != 10640 {
		t.Fatal(d)
	}
	d = call(0, "--link", "room", "--strength=0")
	if !slices.Equal(d.Members, []string{"dry", "room"}) || len(d.Hits) != 2 || d.Hits[1].Source != 28820 || d.Request == nil || d.ProposedFrames != d.Duration {
		t.Fatal(d)
	}
	d = call(0, "--placement=take", "--independent", "--link=ambient", "--beats=4.5")
	if d.Request == nil || !slices.Equal(d.Linkable, []string{"ambient"}) || !slices.Equal(d.Members, []string{"take", "ambient"}) || d.ProposedFrames != 108000 || len(d.Hits) != 2 {
		t.Fatal(d)
	}
	intent := d.Request.Intents[0].(*edits.WarpClip)
	if intent.Map != "48000:108000" || intent.Entity != "placement:take" || !slices.Equal(intent.Link, []string{"ambient"}) {
		t.Fatal(intent)
	}
	for _, args := range [][]string{{"--link=wrong"}, {"--link=room,room"}, {"--link=room", "--link=room"}, {"--placement=take", "--independent", "--link=other"}, {"--link=lost"}} {
		if d := call(1, args...); d.Error == nil || d.Error.Code != "link" {
			t.Fatal(d)
		}
	}
	s := studio{path: score}
	w := httptest.NewRecorder()
	s.clipTransients(w, httptest.NewRequest("GET", "/api/clip/transients?clip=dry&placement=take&link=room&detail=1", nil))
	var doc clipAnalysis
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &doc) != nil || !slices.Equal(doc.Aligned, []string{"ambient"}) || len(doc.Hits) != 2 || len(doc.Peaks) != 2000 || doc.Peaks[28820/24] < .7 {
		t.Fatal(w.Code, doc.Error)
	}
	full := w.Body.Len()
	w = httptest.NewRecorder()
	s.clipTransients(w, httptest.NewRequest("GET", "/api/clip/transients?clip=dry&placement=take&link=ambient&independent=true&overview=1", nil))
	var overview warp.Overview
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &overview) != nil || overview.Schema != warp.OverviewSchema ||
		!slices.Equal(overview.Members, []string{"take", "ambient"}) || !slices.Equal(overview.Attacks, []int64{10640, 28820}) ||
		overview.Envelope != warp.Peaks(doc.Peaks) || overview.Map != doc.Map || overview.Revision != doc.Revision ||
		overview.SourceRevision != doc.SourceRevision || w.Body.Len() >= full || strings.Contains(w.Body.String(), "request") {
		t.Fatal(w.Code, w.Body.String())
	}
	t.Logf("full timing analysis %d bytes, editor overview %d", full, w.Body.Len())
	if got, _ := os.ReadFile(score); !bytes.Equal(got, original) {
		t.Fatal("analysis changed score")
	}
}

func TestClipGroupPreviewMatchesSavedGroup(t *testing.T) {
	dir, score, original := phaseProject(t)
	call := func(clip, name string, args ...string) (clipPreviewDocument, []byte) {
		t.Helper()
		out := filepath.Join(dir, name+".wav")
		var log bytes.Buffer
		var d clipPreviewDocument
		if code := clipCommand(append([]string{"preview", score, clip, "-o", out, "--json"}, args...), &log, &log); code != 0 || json.Unmarshal(log.Bytes(), &d) != nil || !d.OK {
			t.Fatal(code, log.String())
		}
		b, err := os.ReadFile(out)
		if err != nil || len(b) != 44+8*108000 || d.Frames != 108000 {
			t.Fatal(d, len(b), err)
		}
		return d, b
	}
	opts := []string{"--map=48000:108000", "--link=room"}
	dry, one := call("dry", "dry", opts...)
	room, two := call("dry", "room", append(opts, "--solo=room")...)
	mix, both := call("dry", "mix", append(opts, "--mix")...)
	if dry.Solo != "dry" || room.Solo != "room" || !mix.Mix || !slices.Equal(mix.Members, []string{"dry", "room"}) {
		t.Fatal(dry, room, mix)
	}
	sample := func(data []byte, i int) float32 {
		return math.Float32frombits(binary.LittleEndian.Uint32(data[44+8*i:]))
	}
	for i := range 108000 {
		x, y, z := sample(one, i), sample(two, i), sample(both, i)
		if z != (x+y)*.5 || x != 0 && i != 23940 || y != 0 && i != 24077 && i != 64845 {
			t.Fatalf("unexpected mix at %d: %g %g %g", i, x, y, z)
		}
	}
	if sample(one, 23940) < .9 || sample(two, 24077) > -.8 || sample(two, 64845) < .7 {
		t.Fatal("lost mic arrival")
	}
	p, local := call("dry", "private", "--map=48000:108000", "--placement=take", "--independent", "--link=ambient", "--mix")
	if !bytes.Equal(local, both) || !slices.Equal(p.Members, []string{"take", "ambient"}) {
		t.Fatal(p)
	}
	input := clipPreviewInput{Clip: "dry", Revision: mix.Revision, SourceRevision: mix.SourceRevision, Link: []string{"room"}, Mix: true, Map: "48000:108000"}
	w := httptest.NewRecorder()
	(&studio{path: score}).clipPreview(w, httptest.NewRequest("POST", "/api/clip/preview", bytes.NewReader(mustMarshal(input))))
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), both) {
		t.Fatal("HTTP preview differs", w.Code)
	}
	if got, _ := os.ReadFile(score); !bytes.Equal(got, original) {
		t.Fatal("preview changed score")
	}
	request := analyzeClip(t.Context(), score, "dry", clipTimingOptions{Link: []string{"room"}, Beats: "4.5"}, false)
	if !request.OK || request.Request == nil {
		t.Fatal(request)
	}
	file := filepath.Join(dir, "warp.json")
	if err := os.WriteFile(file, mustMarshal(request.Request), 0600); err != nil {
		t.Fatal(err)
	}
	for _, write := range []bool{false, true, true} {
		if _, err := runApply(score, file, write, "", "", requestPreconditions{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	saved, solo := call("room", "saved")
	_, together := call("room", "saved-mix", "--mix")
	if saved.Solo != "room" || !bytes.Equal(solo, two) || !bytes.Equal(together, both) {
		t.Fatal("reopening on a follower changed group timing")
	}
	analysis := analyzeClip(t.Context(), score, "room", clipTimingOptions{}, false)
	if !analysis.OK || !slices.Equal(analysis.Members, mix.Members) || len(analysis.Hits) != 2 || analysis.Hits[0].Source != 10640 || analysis.Hits[1].Source != 28820 {
		t.Fatal(analysis)
	}
	if got, _ := os.ReadFile(score); strings.Count(string(got), "warp = ") != 1 || bytes.Count(got, []byte("warp_guide")) != 2 {
		t.Fatal(string(got))
	}
	for _, bad := range []clipPreviewInput{{Clip: "room", Solo: "bad"}, {Clip: "room", Mix: true, Solo: "dry"}, {Clip: "dry", Independent: true, Placement: "take"}, {Clip: "wrong", Mix: true}} {
		if d, plan := previewClip(t.Context(), score, bad); d.OK || d.Error == nil || plan != nil {
			t.Fatal("accepted bad group preview", d)
		}
	}
	t.Log("137-frame mic delay and follower-only hit preserved in independent previews, saved solo and mix")
}
