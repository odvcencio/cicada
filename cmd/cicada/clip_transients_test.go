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
)

func TestClipTransientProposal(t *testing.T) {
	dir, score := clipProject(t)
	data := testwav.Bytes(48000, 1, 16, clipToneFrames, 1)
	clear(data[44:])
	for _, at := range []int{9800, 22000, 33500} {
		binary.LittleEndian.PutUint16(data[44+2*at:], 24000)
	}
	path := filepath.Join(dir, "audio", "tone.wav")
	before := []byte("cicada 2\ntempo 120\n" + clipAssetLine(data) + `
clip beat tone { start = 1000frames end = 49000frames gain = -2dB }
track vox audio {}
arrange { place one vox beat { at = @1.1.1 length = 1bar } }
`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, before, 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := clipCommand([]string{"transients", score, "beat", "--grid", "1/8", "--strength=50", "--placement", "one", "--json"}, &out, &out); code != 0 {
		t.Fatal(code, out.String())
	}
	var d clipAnalysis
	if err := json.Unmarshal(out.Bytes(), &d); err != nil || !d.OK || len(d.Hits) != 3 || d.Hits[0].Source != 8800 || d.Hits[0].Target != 10400 || d.Request == nil {
		t.Fatal(err, out.String())
	}
	if len(d.Cuts) != 3 || d.Cuts[0].Tick != 352 || d.SplitRequest == nil || len(d.SplitRequest.Intents) != 3 {
		t.Fatal("missing cuts", out.String())
	}
	splitPath := filepath.Join(dir, "split.json")
	split, err := json.Marshal(d.SplitRequest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(splitPath, split, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := runApply(score, splitPath, false, "", "", requestPreconditions{}, nil); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	(&studio{path: score}).clipTransients(w, httptest.NewRequest("GET", "/api/clip/transients?clip=beat&grid=1%2F8&strength=50", nil))
	var httpDoc clipAnalysis
	if err := json.Unmarshal(w.Body.Bytes(), &httpDoc); err != nil || w.Code != 200 || len(httpDoc.Peaks) != 512 || httpDoc.Hits[0] != d.Hits[0] {
		t.Fatal(err, w.Body.String())
	}
	zoom := httptest.NewRecorder()
	(&studio{path: score}).clipTransients(zoom, httptest.NewRequest("GET", "/api/clip/transients?clip=beat&grid=1%2F8&strength=50&detail=1", nil))
	var detail clipAnalysis
	if err := json.Unmarshal(zoom.Body.Bytes(), &detail); err != nil || zoom.Code != 200 || len(detail.Peaks) != 2000 || detail.Peaks[8800/24] < .7 || !slices.Equal(detail.Hits, httpDoc.Hits) {
		t.Fatalf("detail response %d: %v, %d peaks, hits %v", zoom.Code, err, len(detail.Peaks), detail.Hits)
	}
	out.Reset()
	if code := clipCommand([]string{"transients", score, "beat", "--placement", "one", "--independent", "--strength", "50", "--json"}, &out, &out); code != 0 {
		t.Fatal(code, out.String())
	}
	var isolated clipAnalysis
	if err := json.Unmarshal(out.Bytes(), &isolated); err != nil || !isolated.OK || !isolated.Independent || isolated.Request == nil || isolated.Request.Intents[0].(*edits.WarpClip).Entity != "placement:one" || !slices.Equal(isolated.Hits, d.Hits) {
		t.Fatal(err, out.String())
	}
	if _, err := runApplyEnvelope(score, *isolated.Request, false, "", "", nil); err != nil {
		t.Fatal(err)
	}
	for arg, want := range map[string]int{"true": 200, "1": 200, "invalid": 400, "0&independent=1": 400} {
		w := httptest.NewRecorder()
		(&studio{path: score}).clipTransients(w, httptest.NewRequest("GET", "/api/clip/transients?clip=beat&placement=one&independent="+arg, nil))
		if w.Code != want || want == 200 && !strings.Contains(w.Body.String(), `"entity":"placement:one"`) {
			t.Errorf("independent=%s returned %d", arg, w.Code)
		}
	}
	req := filepath.Join(dir, "request.json")
	payload, err := json.Marshal(d.Request)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(req, payload, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := runApply(score, req, false, "", "", requestPreconditions{}, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(score); !bytes.Equal(got, before) {
		t.Fatal("preview changed score")
	}
	for range 2 {
		if _, err := runApply(score, req, true, "", "", requestPreconditions{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := os.ReadFile(score)
	if !strings.Contains(string(got), d.Request.Intents[0].(*edits.WarpClip).Map) || bytes.Count(got, []byte("warp =")) != 1 {
		t.Fatal(string(got))
	}
	if asset, _ := os.ReadFile(path); !bytes.Equal(asset, data) {
		t.Fatal("warp changed recording")
	}
	// Re-analyze the saved map. The original split proposal must now be stale.
	if _, err := runApply(score, splitPath, true, "", "", requestPreconditions{}, nil); err == nil {
		t.Fatal("pre-warp split request was accepted")
	}
	fresh := analyzeClip(t.Context(), score, "beat", clipTimingOptions{Grid: "1/8", Strength: "50", Placement: "one"}, false)
	if !fresh.OK || fresh.SplitRequest == nil || len(fresh.Cuts) != 3 || fresh.Cuts[0].Tick != 416 {
		t.Fatal("warped cuts", fresh.Error, fresh.Cuts)
	}
	// Fitting is a separate preview. It scales the saved interior pins too.
	var fitted clipAnalysis
	out.Reset()
	if code := clipCommand([]string{"transients", score, "beat", "--placement=one", "--beats", "2.5", "--json"}, &out, &out); code != 0 {
		t.Fatal(out.String())
	}
	if err := json.Unmarshal(out.Bytes(), &fitted); err != nil || fitted.Request == nil || fitted.ProposedFrames != 60000 || fitted.Hits[0].Target != 13000 || fitted.Hits[0].Status != "scaled" {
		t.Fatal(err, out.String())
	}
	if _, err := runApplyEnvelope(score, *fitted.Request, false, "", "", nil); err != nil {
		t.Fatal(err)
	}
	for _, flags := range [][]string{{"--independent"}, {"--independent=false"}, {"--beats", "NaN"}, {"--beats", "-2"}, {"--beats", "2", "--strength", "30"}, {"--beats="}} {
		out.Reset()
		if code := clipCommand(append([]string{"transients", score, "beat", "--json"}, flags...), &out, &out); code != 2 || !strings.Contains(out.String(), "usage") {
			t.Fatal(flags, code, out.String())
		}
	}
	whole := renderedSamples(t, renderClipScore(t, dir, score))
	if _, err := runApplyEnvelope(score, *fresh.SplitRequest, true, "", "", nil); err != nil {
		t.Fatal(err)
	}
	sliced := renderedSamples(t, renderClipScore(t, dir, score))
	if len(whole) != len(sliced) {
		t.Fatal("splitting changed duration")
	}
	worst := 0.0
	for i, v := range whole {
		worst = max(worst, math.Abs(float64(v-sliced[i])))
	}
	for _, at := range []int{10400, 22500, 34250} {
		if math.Abs(float64(whole[2*at])) < 0.01 || math.Abs(float64(sliced[2*at])) < 0.01 {
			t.Errorf("lost hit at frame %d: %g → %g", at, whole[2*at], sliced[2*at])
		}
	}
	if worst > 1e-3 {
		t.Errorf("split changed waveform by %g", worst)
	}
	t.Logf("3 warped attacks, %d output samples, largest split error %.9f", len(whole), worst)
	out.Reset()
	if code := clipCommand([]string{"transients", score, "beat", "--grid", "1/3", "--json"}, &out, &out); code != 2 || !strings.Contains(out.String(), "usage") {
		t.Fatal(code, out.String())
	}
}

// A split inside a fade-out would shorten it and restore full gain on the
// right. Exercise a hit just after the fade starts and another late in it.
func TestClipTransientProposalKeepsWarpedFade(t *testing.T) {
	dir, score := clipProject(t)
	data := testwav.Bytes(48000, 1, 16, clipToneFrames, 1)
	clear(data[44:])
	for _, at := range []int{12000, 24004, 36000} {
		binary.LittleEndian.PutUint16(data[44+2*at:], 24000)
	}
	if err := os.WriteFile(filepath.Join(dir, "audio", "tone.wav"), data, 0600); err != nil {
		t.Fatal(err)
	}
	body := "cicada 2\ntempo 120\n" + clipAssetLine(data) + `
clip beat tone { start = 0frames end = 48000frames warp = "48000:60000" fade_out = 30000frames fade_out_shape = smooth }
track vox audio {}
arrange { place one vox beat { at = @1.1.1 length = 1bar } }
`
	if err := os.WriteFile(score, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	a := analyzeClip(t.Context(), score, "beat", clipTimingOptions{Placement: "one"}, false)
	if !a.OK || a.SplitRequest == nil || len(a.Hits) != 3 || len(a.Cuts) != 2 || a.Cuts[1].Tick != 1200 || a.Cuts[1].LeadFrames != 5 {
		t.Fatal(a.Error, a.Hits, a.Cuts)
	}
	before := renderedSamples(t, renderClipScore(t, dir, score))
	if _, err := runApplyEnvelope(score, *a.SplitRequest, true, "", "", nil); err != nil {
		t.Fatal(err)
	}
	after := renderedSamples(t, renderClipScore(t, dir, score))
	if !slices.Equal(before, after) || math.Abs(float64(before[2*45000])) < .01 {
		t.Fatal("split changed the fade or lost the final attack")
	}
}
