package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/gamescore"
	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/internal/audiobackend"
	"m31labs.dev/cicada/sdk/gosxhost"
)

type browserPlanWire struct {
	Schema         string `json:"schema"`
	Version        int    `json:"version"`
	ImageID        string `json:"imageId"`
	Revision       string `json:"revision"`
	SourceRevision string `json:"sourceRevision"`
	Rate           int    `json:"rate"`
	Capture        bool   `json:"capture"`
	Flavor         string `json:"flavor"`
	TempoMilli     int64  `json:"tempoMilli"`
	CountInBars    int    `json:"countInBars"`
	Meter          struct {
		Numerator   int `json:"numerator"`
		Denominator int `json:"denominator"`
		BarTicks    int `json:"barTicks"`
		BeatTicks   int `json:"beatTicks"`
		BeatsPerBar int `json:"beatsPerBar"`
	} `json:"meter"`
	Live struct {
		Land        string `json:"land"`
		PhraseBars  int    `json:"phraseBars"`
		Record      string `json:"record"`
		CountInBars int    `json:"countInBars"`
	} `json:"live"`
	Entries []struct {
		Index         int    `json:"index"`
		SceneIndex    int    `json:"sceneIndex"`
		SceneID       string `json:"sceneId"`
		StartTick     int64  `json:"startTick"`
		DurationTicks int64  `json:"durationTicks"`
		Bars          int    `json:"bars"`
		Bar           int64  `json:"bar"`
		Beat          int64  `json:"beat"`
	} `json:"entries"`
	Scenes []struct {
		Index    int    `json:"index"`
		ID       string `json:"id"`
		Bindings []struct {
			TrackIndex int    `json:"trackIndex"`
			TrackID    string `json:"trackId"`
			Mode       string `json:"mode"`
			Slot       *int   `json:"slot,omitempty"`
			PatternID  string `json:"patternId,omitempty"`
			Clip       *int   `json:"clip,omitempty"`
			ClipID     string `json:"clipId,omitempty"`
		} `json:"bindings"`
		Settings []struct {
			TrackIndex int     `json:"trackIndex"`
			TrackID    string  `json:"trackId,omitempty"`
			ParamID    int     `json:"paramId"`
			Value      float32 `json:"value"`
		} `json:"settings"`
	} `json:"scenes"`
	Tracks []struct {
		Index int    `json:"index"`
		ID    string `json:"id"`
		Kind  string `json:"kind"`
		Slots []struct {
			Slot      int    `json:"slot"`
			PatternID string `json:"patternId"`
		} `json:"slots"`
	} `json:"tracks"`
	ParamAddresses []struct {
		Address string `json:"address"`
		Param   string `json:"param"`
		Track   string `json:"track,omitempty"`
	} `json:"paramAddresses"`
	Clicks []struct {
		Frame     int64   `json:"frame"`
		Amplitude float32 `json:"amplitude"`
		Frames    int     `json:"frames"`
	} `json:"clicks"`
}

func browserPlanStudio(t *testing.T, source string) (*studio, string) {
	t.Helper()
	path := studioTestPath(t, source)
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.shutdown() })
	s.browserAudio = true
	if err := s.transport.initializeAudio(audiobackend.Null); err != nil {
		t.Fatal(err)
	}
	return s, path
}

func fetchBrowserImage(t *testing.T, handler http.Handler, query string) *httptest.ResponseRecorder {
	t.Helper()
	resp := studioCall(t, handler, "/api/audio/image?"+query, nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("browser image %s = %d %s", query, resp.Code, resp.Body.String())
	}
	return resp
}

func fetchBrowserPlan(t *testing.T, handler http.Handler, img *httptest.ResponseRecorder, query string) browserPlanWire {
	t.Helper()
	resp := studioCall(t, handler, "/api/browser/v1/plan?"+browserPlanQuery(img, query), nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("browser plan %s = %d %s", query, resp.Code, resp.Body.String())
	}
	var plan browserPlanWire
	if err := json.Unmarshal(resp.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	return plan
}

func browserPlanQuery(img *httptest.ResponseRecorder, extra string) string {
	q := fmt.Sprintf("id=%s&revision=%s&sourceRevision=%s", img.Header().Get("X-Cicada-Image-ID"), img.Header().Get("X-Cicada-Revision"), img.Header().Get("X-Cicada-Source-Revision"))
	if extra != "" {
		q += "&" + extra
	}
	return q
}

func TestBrowserPlanMatchesImageSnapshot(t *testing.T) {
	s, path := browserPlanStudio(t, "cicada 2\n"+studioScore+"live { land = bar phrase = 2bars count_in = 2bars }\n")
	handler := s.domainRoutes()

	img := fetchBrowserImage(t, handler, "rate=48000")
	// Response bytes are exactly the kernel image encoded from the resident
	// compile, and the pre-existing headers keep their values.
	sum := sha256.Sum256(img.Body.Bytes())
	imageID := hex.EncodeToString(sum[:])
	if img.Header().Get("X-Cicada-Image-ID") != imageID {
		t.Fatalf("image id header = %q, want sha256 %q", img.Header().Get("X-Cicada-Image-ID"), imageID)
	}
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	revision := studioRevision(source)
	if img.Header().Get("X-Cicada-Revision") != revision {
		t.Fatalf("revision header = %q, want %q", img.Header().Get("X-Cicada-Revision"), revision)
	}
	_, sources, err := compileStudioSourceSnapshot(path, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := img.Header().Get("X-Cicada-Source-Revision"); got != sources.ScoreRevision() {
		t.Fatalf("source revision header = %q, want %q", got, sources.ScoreRevision())
	}
	p, err := compileStudioSource(path, source)
	if err != nil {
		t.Fatal(err)
	}
	root, err := studioProjectRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := schedule.CompileResident(p, root, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	wantImage, err := kernelimage.Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(img.Body.Bytes(), wantImage) {
		t.Fatal("browser image bytes changed from the resident kernel image")
	}
	if ct := img.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("content type = %q", ct)
	}
	if img.Header().Get("Cache-Control") != "no-store" || img.Header().Get("X-Cicada-Count-In-Bars") != "2" {
		t.Fatalf("preserved headers = %v", img.Header())
	}
	if img.Header().Get("X-Cicada-Tempo-Milli") == "" || img.Header().Get("X-Cicada-Required-Capabilities") == "" {
		t.Fatalf("tempo/capability headers = %v", img.Header())
	}
	flavor := gosxhost.KernelName(gamescore.KernelFlavor(wantImage))
	if flavor != "" && img.Header().Get("X-Cicada-Kernel-Flavor") != flavor {
		t.Fatalf("flavor header = %q, want %q", img.Header().Get("X-Cicada-Kernel-Flavor"), flavor)
	}
	etag := img.Header().Get("ETag")
	if etag == `"`+revision+`"` || len(etag) != 66 || !strings.HasPrefix(etag, "\"") {
		t.Fatalf("etag must derive from the full snapshot key, got %q", etag)
	}

	plan := fetchBrowserPlan(t, handler, img, "rate=48000")
	if plan.Schema != "cicada.browser-plan/v1" || plan.Version != 1 {
		t.Fatalf("plan schema/version = %q/%d", plan.Schema, plan.Version)
	}
	if plan.ImageID != imageID || plan.Revision != revision || plan.SourceRevision != sources.ScoreRevision() {
		t.Fatalf("plan identity = %+v", plan)
	}
	if plan.Rate != 48000 || plan.Capture || plan.CountInBars != 2 || plan.Flavor != flavor {
		t.Fatalf("plan rate/capture/count-in/flavor = %d/%v/%d/%q", plan.Rate, plan.Capture, plan.CountInBars, plan.Flavor)
	}
	if plan.Live.Land != "bar" || plan.Live.PhraseBars != 2 || plan.Live.CountInBars != 2 {
		t.Fatalf("plan live = %+v", plan.Live)
	}
	if plan.Meter.Numerator != 4 || plan.Meter.Denominator != 4 || plan.Meter.BarTicks != 3840 || plan.Meter.BeatTicks != 960 {
		t.Fatalf("plan meter = %+v", plan.Meter)
	}
	if len(plan.Clicks) != 8 || plan.Clicks[0].Frame != 0 || plan.Clicks[4].Frame <= plan.Clicks[0].Frame {
		t.Fatalf("plan clicks = %+v", plan.Clicks)
	}
	if len(plan.ParamAddresses) == 0 {
		t.Fatal("plan has no parameter addresses")
	}
	if len(plan.Tracks) != 2 || plan.Tracks[0].ID != "bass" || plan.Tracks[1].ID != "drums" {
		t.Fatalf("plan tracks = %+v", plan.Tracks)
	}
	if len(plan.Scenes) != 1 || plan.Scenes[0].ID != "main" || len(plan.Scenes[0].Bindings) != 2 {
		t.Fatalf("plan scenes = %+v", plan.Scenes)
	}
	for _, binding := range plan.Scenes[0].Bindings {
		if binding.Slot == nil {
			t.Fatalf("binding for %s has no compiled slot: %+v", binding.TrackID, binding)
		}
		track := p.Tracks[binding.TrackIndex]
		if track.ID != binding.TrackID || track.Slots[*binding.Slot] == nil || *track.Slots[*binding.Slot] != binding.PatternID {
			t.Fatalf("binding %s slot %d pattern %q does not match compiled track slots", binding.TrackID, *binding.Slot, binding.PatternID)
		}
	}
	if len(plan.Entries) != 1 || plan.Entries[0].SceneID != "main" || plan.Entries[0].StartTick != 0 || plan.Entries[0].Bar != 0 || plan.Entries[0].Beat != 0 {
		t.Fatalf("plan entries = %+v", plan.Entries)
	}

	// Repeat fetch of the same image returns the same snapshot identity.
	again := fetchBrowserImage(t, handler, "rate=48000")
	if again.Header().Get("X-Cicada-Image-ID") != imageID || again.Header().Get("ETag") != etag {
		t.Fatal("repeat image fetch changed snapshot identity")
	}
}

func TestBrowserPlanReorderedSlotsAndRepeatEntries(t *testing.T) {
	score := "cicada 2\ntempo 120\n" +
		"track bass acid {}\ntrack drums drums {}\n" +
		"pattern second acid steps=4 { 5 . . . }\n" +
		"pattern first acid steps=4 { 1 . . . }\n" +
		"pattern beat drums steps=4 { bd: x... }\n" +
		"scene alpha { bass=first drums=beat }\n" +
		"scene beta { bass=second }\n" +
		"song { alpha beta alpha }\n" +
		"live { land = phrase phrase = 2bars }\n"
	s, path := browserPlanStudio(t, score)
	handler := s.domainRoutes()
	img := fetchBrowserImage(t, handler, "rate=48000")
	plan := fetchBrowserPlan(t, handler, img, "rate=48000")

	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := compileStudioSource(path, source)
	if err != nil {
		t.Fatal(err)
	}
	// Compiled slot indices come from the track's slot table, never from
	// declaration or scene order.
	slotOf := func(pattern string) int {
		for i, slot := range p.Tracks[0].Slots {
			if slot != nil && *slot == pattern {
				return i
			}
		}
		t.Fatalf("pattern %s not in bass slots %v", pattern, p.Tracks[0].Slots)
		return -1
	}
	if len(plan.Scenes) != 2 {
		t.Fatalf("scenes = %+v", plan.Scenes)
	}
	bassBinding := func(scene int) (int, string) {
		for _, b := range plan.Scenes[scene].Bindings {
			if b.TrackID == "bass" {
				if b.Slot == nil {
					t.Fatalf("scene %d bass binding has no slot", scene)
				}
				return *b.Slot, b.PatternID
			}
		}
		t.Fatalf("scene %d has no bass binding", scene)
		return -1, ""
	}
	if slot, pattern := bassBinding(0); pattern != "first" || slot != slotOf("first") {
		t.Fatalf("alpha bass = slot %d pattern %q, want compiled %d/first", slot, pattern, slotOf("first"))
	}
	if slot, pattern := bassBinding(1); pattern != "second" || slot != slotOf("second") {
		t.Fatalf("beta bass = slot %d pattern %q, want compiled %d/second", slot, pattern, slotOf("second"))
	}
	if len(plan.Entries) != 3 {
		t.Fatalf("entries = %+v", plan.Entries)
	}
	wantScenes := []string{"alpha", "beta", "alpha"}
	for i, entry := range plan.Entries {
		if entry.Index != i || entry.SceneID != wantScenes[i] || entry.Bar != int64(i) || entry.Beat != 0 || entry.StartTick != int64(i)*3840 {
			t.Fatalf("entry %d = %+v", i, entry)
		}
	}
	if plan.Entries[0].SceneIndex != plan.Entries[2].SceneIndex || plan.Entries[0].SceneIndex == plan.Entries[1].SceneIndex {
		t.Fatalf("repeat entries share the wrong compiled scene index: %+v", plan.Entries)
	}
	if plan.Live.Land != "phrase" || plan.Live.PhraseBars != 2 {
		t.Fatalf("live land values = %+v", plan.Live)
	}
}

func TestBrowserPlanMeterRateAndCaptureBacking(t *testing.T) {
	score := "cicada 2\ntempo 120\nmeter 3/4\n" +
		"track bass acid {}\npattern pulse acid steps=4 { 1 . 5 . }\n" +
		"scene main { bass=pulse }\nsong { main main }\n" +
		"live { count_in = 1bars }\n"
	s, _ := browserPlanStudio(t, score)
	handler := s.domainRoutes()

	img44 := fetchBrowserImage(t, handler, "rate=44100")
	plan44 := fetchBrowserPlan(t, handler, img44, "rate=44100")
	if plan44.Rate != 44100 || plan44.Meter.Numerator != 3 || plan44.Meter.Denominator != 4 ||
		plan44.Meter.BarTicks != 2880 || plan44.Meter.BeatTicks != 960 || plan44.Meter.BeatsPerBar != 3 {
		t.Fatalf("44100 3/4 plan = rate %d meter %+v", plan44.Rate, plan44.Meter)
	}
	if len(plan44.Entries) != 2 || plan44.Entries[1].StartTick != 2880 || plan44.Entries[1].Bar != 1 {
		t.Fatalf("3/4 entries = %+v", plan44.Entries)
	}
	if len(plan44.Clicks) != 3 {
		t.Fatalf("3/4 clicks = %+v", plan44.Clicks)
	}

	// Rate is part of the snapshot key: same score, different rate, different
	// ETag, but the same musical ticks.
	img48 := fetchBrowserImage(t, handler, "rate=48000")
	if img48.Header().Get("ETag") == img44.Header().Get("ETag") {
		t.Fatal("rate change reused the snapshot etag")
	}
	plan48 := fetchBrowserPlan(t, handler, img48, "rate=48000")
	if plan48.Entries[1].StartTick != 2880 || plan48.Rate != 48000 {
		t.Fatalf("48000 plan entries = %+v rate %d", plan48.Entries, plan48.Rate)
	}

	// capture=1 goes through captureBacking: a distinct snapshot (different
	// ETag and plan flag) over the same compiled tracks and image bytes.
	imgCap := fetchBrowserImage(t, handler, "rate=48000&capture=1")
	if imgCap.Header().Get("ETag") == img48.Header().Get("ETag") {
		t.Fatal("capture change reused the snapshot etag")
	}
	if !bytes.Equal(imgCap.Body.Bytes(), img48.Body.Bytes()) {
		t.Fatal("capture backing changed the compiled image bytes")
	}
	planCap := fetchBrowserPlan(t, handler, imgCap, "rate=48000&capture=1")
	if !planCap.Capture || len(planCap.Tracks) != 1 || planCap.Tracks[0].ID != "bass" || len(planCap.Clicks) != 3 {
		t.Fatalf("capture plan = capture %v tracks %+v clicks %+v", planCap.Capture, planCap.Tracks, planCap.Clicks)
	}
	// A plan request for a rate/capture pair that was never prepared is stale
	// (the capture snapshot at 48000 does not answer for 44100 capture).
	stale := studioCall(t, handler, "/api/browser/v1/plan?"+browserPlanQuery(imgCap, "rate=44100&capture=1"), nil)
	if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "browser_plan_stale") {
		t.Fatalf("capture-mismatched plan = %d %s", stale.Code, stale.Body.String())
	}
}

func TestBrowserPlanImportedFileOnlyEditChangesSnapshot(t *testing.T) {
	root := t.TempDir()
	main := filepath.Join(root, "main.cicada")
	part := filepath.Join(root, "part.cicada")
	manifest := filepath.Join(root, "cicada.mod")
	files := map[string]string{
		main:     "cicada 2\ntrack bass acid {}\nscene main { bass=line }\nsong { main }\n",
		part:     "pattern line acid { c4 . }\n",
		manifest: "project receipt\ncicada 2\nentry \"main.cicada\"\nsource \"part.cicada\"\n",
	}
	for path, text := range files {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := newStudio(main)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.shutdown() })
	s.browserAudio = true
	if err := s.transport.initializeAudio(audiobackend.Null); err != nil {
		t.Fatal(err)
	}
	handler := s.domainRoutes()

	before := fetchBrowserImage(t, handler, "rate=48000")
	planBefore := fetchBrowserPlan(t, handler, before, "rate=48000")

	if err := os.WriteFile(part, []byte("pattern line acid { d4 . }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	after := fetchBrowserImage(t, handler, "rate=48000")
	if after.Header().Get("X-Cicada-Revision") != before.Header().Get("X-Cicada-Revision") {
		t.Fatal("imported-only edit changed the main-file revision")
	}
	if after.Header().Get("X-Cicada-Source-Revision") == before.Header().Get("X-Cicada-Source-Revision") {
		t.Fatal("imported-only edit reused the source revision")
	}
	if after.Header().Get("X-Cicada-Image-ID") == before.Header().Get("X-Cicada-Image-ID") {
		t.Fatal("imported-only edit reused the image id")
	}
	if after.Header().Get("ETag") == before.Header().Get("ETag") {
		t.Fatal("imported-only edit reused the etag")
	}
	planAfter := fetchBrowserPlan(t, handler, after, "rate=48000")
	if planAfter.SourceRevision == planBefore.SourceRevision || planAfter.ImageID == planBefore.ImageID {
		t.Fatalf("plan did not track the imported edit: before %+v after %+v", planBefore, planAfter)
	}
	// The stale pre-edit snapshot is still cached under its own key; a request
	// pairing the old ID with the new revisions is refused as stale.
	stale := studioCall(t, handler, "/api/browser/v1/plan"+"?id="+before.Header().Get("X-Cicada-Image-ID")+"&revision="+after.Header().Get("X-Cicada-Revision")+"&sourceRevision="+after.Header().Get("X-Cicada-Source-Revision")+"&rate=48000", nil)
	if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "browser_plan_stale") {
		t.Fatalf("stale pairing = %d %s", stale.Code, stale.Body.String())
	}
}

func TestBrowserPlanRefusesStaleUnsupportedAndEvicted(t *testing.T) {
	s, path := browserPlanStudio(t, "cicada 2\n"+studioScore)
	handler := s.domainRoutes()
	img := fetchBrowserImage(t, handler, "rate=48000")
	id := img.Header().Get("X-Cicada-Image-ID")

	// Only the private domain mux mounts the plan; the qualification mux 404s.
	if resp := studioCall(t, s.routes(), "/api/browser/v1/plan?"+browserPlanQuery(img, "rate=48000"), nil); resp.Code != http.StatusNotFound {
		t.Fatalf("qualification mux plan = %d, want 404", resp.Code)
	}
	// Missing and malformed IDs are named refusals.
	if resp := studioCall(t, handler, "/api/browser/v1/plan?rate=48000", nil); resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "browser_plan_id_required") {
		t.Fatalf("missing id = %d %s", resp.Code, resp.Body.String())
	}
	if resp := studioCall(t, handler, "/api/browser/v1/plan?id=not-an-image-id&rate=48000", nil); resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "browser_plan_id_unsupported") {
		t.Fatalf("malformed id = %d %s", resp.Code, resp.Body.String())
	}
	if resp := studioCall(t, handler, "/api/browser/v1/plan?id="+id+"&rate=22050", nil); resp.Code != http.StatusBadRequest {
		t.Fatalf("unsupported rate = %d %s", resp.Code, resp.Body.String())
	}
	// A well-formed ID that was never prepared (or was evicted) asks for a
	// refresh by name.
	unknown := strings.Repeat("ab", 32)
	if resp := studioCall(t, handler, "/api/browser/v1/plan?id="+unknown+"&rate=48000", nil); resp.Code != http.StatusConflict || !strings.Contains(resp.Body.String(), "browser_plan_refresh_required") {
		t.Fatalf("unknown id = %d %s", resp.Code, resp.Body.String())
	}
	// Eviction: prepare more distinct snapshots than the bounded cache holds
	// (a tempo edit per fetch, so each image ID is its own cache entry).
	for i := 0; i < 4; i++ {
		score := strings.Replace("cicada 2\n"+studioScore, "cicada 2\n", fmt.Sprintf("cicada 2\ntempo %d\n", 121+i), 1)
		if err := os.WriteFile(path, []byte(score), 0o600); err != nil {
			t.Fatal(err)
		}
		fetchBrowserImage(t, handler, "rate=48000")
	}
	if resp := studioCall(t, handler, "/api/browser/v1/plan?"+browserPlanQuery(img, "rate=48000"), nil); resp.Code != http.StatusConflict || !strings.Contains(resp.Body.String(), "browser_plan_refresh_required") {
		t.Fatalf("evicted plan = %d %s", resp.Code, resp.Body.String())
	}
}

func TestBrowserPlanRefusesGlobalTempoScenes(t *testing.T) {
	score := "cicada 2\ntempo 120\ntrack bass acid {}\n" +
		"pattern hook acid steps=4 { 3 . 5 . }\n" +
		"scene a { bass=hook }\nscene b { bass=hook tempo = 60 }\n" +
		"song { a b }\n"
	s, _ := browserPlanStudio(t, score)
	// The existing Studio page still loads and plays the score's image.
	resp := studioCall(t, s.domainRoutes(), "/api/audio/image?rate=48000", nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("global tempo browser image = %d %s", resp.Code, resp.Body.String())
	}
	// The plan cannot place bars across a tempo change yet, so it refuses by name.
	id := resp.Header().Get("X-Cicada-Image-ID")
	plan := studioCall(t, s.domainRoutes(), "/api/browser/v1/plan?id="+id+"&rate=48000", nil)
	if plan.Code != http.StatusUnprocessableEntity || !strings.Contains(plan.Body.String(), "browser_global_tempo_unsupported") {
		t.Fatalf("global tempo browser plan = %d %s", plan.Code, plan.Body.String())
	}
	// The qualification kernel image still serves the same score.
	kernel := studioCall(t, s.routes(), "/api/kernel-image?rate=48000", nil)
	if kernel.Code != http.StatusOK {
		t.Fatalf("kernel image for tempo score = %d %s", kernel.Code, kernel.Body.String())
	}
}

// Two cached snapshots sharing one image ID (rate and capture equal) can
// differ only by revision: the refusal is the distinct ambiguous code
// naming sourceRevision (which always separates matches), not rate or
// capture advice.
func TestBrowserPlanAmbiguousSnapshotsSharingImageID(t *testing.T) {
	s, _ := browserPlanStudio(t, "cicada 2\n"+studioScore)
	handler := s.domainRoutes()
	imageID := strings.Repeat("ef", 32)
	for _, rev := range []string{"rev-one", "rev-two"} {
		s.browserSnapshots.put(&browserSnapshot{
			key:      browserSnapshotKey{ImageID: imageID, SourceRevision: "source-" + rev, Rate: 48000, Capture: false},
			revision: rev,
		})
	}
	rec := studioCall(t, handler, "/api/browser/v1/plan?id="+imageID+"&rate=48000&capture=0", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "browser_plan_ambiguous") {
		t.Fatalf("ambiguous plan = %d %s, want 409 browser_plan_ambiguous", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "add sourceRevision") {
		t.Fatalf("ambiguous refusal does not name sourceRevision: %s", rec.Body.String())
	}
	rec = studioCall(t, handler, "/api/browser/v1/plan?id="+imageID+"&revision=rev-one&rate=48000&capture=0", nil)
	if strings.Contains(rec.Body.String(), "browser_plan_ambiguous") {
		t.Fatalf("disambiguated plan still ambiguous: %d %s", rec.Code, rec.Body.String())
	}
}

// Two cached snapshots sharing image ID and revision (an imported-file
// comment edit) differ only in source revision: revision alone cannot
// separate them, sourceRevision can, and the refusal must say so.
func TestBrowserPlanAmbiguousSnapshotsSharingRevision(t *testing.T) {
	s, _ := browserPlanStudio(t, "cicada 2\n"+studioScore)
	handler := s.domainRoutes()
	imageID := strings.Repeat("ef", 32)
	for _, src := range []string{"source-one", "source-two"} {
		s.browserSnapshots.put(&browserSnapshot{
			key:      browserSnapshotKey{ImageID: imageID, SourceRevision: src, Rate: 48000, Capture: false},
			revision: "same-revision",
		})
	}
	rec := studioCall(t, handler, "/api/browser/v1/plan?id="+imageID+"&rate=48000&capture=0", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "browser_plan_ambiguous") {
		t.Fatalf("ambiguous plan = %d %s, want 409 browser_plan_ambiguous", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "add sourceRevision") || strings.Contains(rec.Body.String(), "specify the revision or") {
		t.Fatalf("ambiguous refusal does not name only sourceRevision as separator: %s", rec.Body.String())
	}
	rec = studioCall(t, handler, "/api/browser/v1/plan?id="+imageID+"&revision=same-revision&rate=48000&capture=0", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "browser_plan_ambiguous") {
		t.Fatalf("revision-only plan = %d %s, want still ambiguous", rec.Code, rec.Body.String())
	}
	rec = studioCall(t, handler, "/api/browser/v1/plan?id="+imageID+"&sourceRevision=source-one&rate=48000&capture=0", nil)
	if strings.Contains(rec.Body.String(), "browser_plan_ambiguous") {
		t.Fatalf("sourceRevision plan still ambiguous: %d %s", rec.Code, rec.Body.String())
	}
}
