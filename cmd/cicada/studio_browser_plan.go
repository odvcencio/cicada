package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/gamescore"
	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/sdk/gosxhost"
)

// browserSnapshotCacheMax bounds the prepared browser snapshots Studio keeps
// for plan fetches. The image route is the refresh path: an evicted snapshot
// is refused by name (browser_plan_refresh_required) rather than rebuilt
// silently behind a plan request.
const browserSnapshotCacheMax = 4

// browserSnapshotKey is the full identity of one prepared snapshot: the
// SHA-256 image ID, the project source revision (every score file, imported
// ones included), the sample rate and the capture flag. The ETag derives from
// all of it, so an imported-file-only edit cannot reuse stale metadata.
type browserSnapshotKey struct {
	ImageID        string
	SourceRevision string
	Rate           int
	Capture        bool
}

func (k browserSnapshotKey) etag() string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%t", k.ImageID, k.SourceRevision, k.Rate, k.Capture)))
	return hex.EncodeToString(sum[:])
}

// browserSnapshot is one prepared image plus the plan derived from the same
// compiled configuration. GET /api/audio/image and GET /api/browser/v1/plan
// share it; neither derives wire indices from anything but the compiled
// configuration the image was encoded from.
type browserSnapshot struct {
	key          browserSnapshotKey
	etag         string
	revision     string
	image        []byte
	plan         browserPlan
	countInBars  int
	tempoMilli   uint32
	requiredCaps uint32
	flavor       string
	globalTempo  bool
}

type browserSnapshotCache struct {
	mu    sync.Mutex
	order []browserSnapshotKey
	byKey map[browserSnapshotKey]*browserSnapshot
}

func (c *browserSnapshotCache) put(snap *browserSnapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byKey == nil {
		c.byKey = map[browserSnapshotKey]*browserSnapshot{}
	}
	if _, ok := c.byKey[snap.key]; ok {
		c.byKey[snap.key] = snap
		return
	}
	c.byKey[snap.key] = snap
	c.order = append(c.order, snap.key)
	for len(c.order) > browserSnapshotCacheMax {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.byKey, oldest)
	}
}

// byImageID returns every cached snapshot for one image. Order is insertion
// order; callers filter by the rest of the key.
func (c *browserSnapshotCache) byImageID(imageID string) []*browserSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []*browserSnapshot
	for _, key := range c.order {
		if key.ImageID == imageID {
			out = append(out, c.byKey[key])
		}
	}
	return out
}

type browserSnapshotError struct {
	status  int
	code    string
	message string
}

func (e *browserSnapshotError) Error() string { return e.message }

func browserSnapshotFailure(status int, code, message string) *browserSnapshotError {
	return &browserSnapshotError{status: status, code: code, message: message}
}

// prepareBrowserSnapshot compiles the current score once and derives both the
// CIC1 image and its BrowserPlan from that one configuration. capture
// selects the captureBacking project, exactly as the kernel-image route does.
func (s *studio) prepareBrowserSnapshot(rate int, capture bool) (*browserSnapshot, *browserSnapshotError) {
	s.mu.Lock()
	source, err := os.ReadFile(s.path)
	if err != nil {
		s.mu.Unlock()
		return nil, browserSnapshotFailure(http.StatusInternalServerError, "browser_snapshot_read_failed", err.Error())
	}
	revision := studioRevision(source)
	p, sources, err := compileStudioSourceSnapshot(s.path, source, nil)
	s.mu.Unlock()
	if err != nil {
		return nil, browserSnapshotFailure(http.StatusUnprocessableEntity, "browser_snapshot_compile_failed", err.Error())
	}
	sourceRevision := sources.ScoreRevision()
	effective := p
	if capture {
		effective = captureBacking(p)
	}
	root, err := studioProjectRoot(s.path)
	if err != nil {
		return nil, browserSnapshotFailure(http.StatusUnprocessableEntity, "browser_snapshot_compile_failed", err.Error())
	}
	cfg, err := schedule.CompileResident(effective, root, rate, 128)
	if err != nil {
		return nil, browserSnapshotFailure(http.StatusUnprocessableEntity, "browser_snapshot_compile_failed", err.Error())
	}
	image, err := kernelimage.Encode(cfg)
	if err != nil {
		return nil, browserSnapshotFailure(http.StatusUnprocessableEntity, "browser_snapshot_compile_failed", err.Error())
	}
	countInBars := 1
	if effective.Live != nil && effective.Live.CountInBars != nil {
		countInBars = *effective.Live.CountInBars
	}
	var tempoMilli, reqCaps uint32
	if len(image) >= 32 {
		tempoMilli = binary.LittleEndian.Uint32(image[12:16])
		reqCaps = gamescore.ImageCapabilities(image)
	}
	imageSum := sha256.Sum256(image)
	key := browserSnapshotKey{
		ImageID:        hex.EncodeToString(imageSum[:]),
		SourceRevision: sourceRevision,
		Rate:           rate,
		Capture:        capture,
	}
	plan, err := buildBrowserPlan(effective, cfg, key, revision, countInBars)
	if err != nil {
		return nil, browserSnapshotFailure(http.StatusUnprocessableEntity, "browser_plan_build_failed", err.Error())
	}
	plan.Flavor = gosxhost.KernelName(gamescore.KernelFlavor(image))
	snap := &browserSnapshot{
		key:          key,
		etag:         key.etag(),
		revision:     revision,
		image:        image,
		plan:         plan,
		countInBars:  countInBars,
		tempoMilli:   tempoMilli,
		requiredCaps: reqCaps,
		flavor:       gosxhost.KernelName(gamescore.KernelFlavor(image)),
		globalTempo:  browserConfigHasGlobalTempo(cfg),
	}
	s.browserSnapshots.put(snap)
	return snap, nil
}

// browserConfigHasGlobalTempo reports whether the prepared configuration
// carries a scene global-tempo setting. The plan's bar and tick positions do
// not follow a tempo change yet, so the plan route refuses such a snapshot by
// name; the image route still serves it to the existing Studio page.
func browserConfigHasGlobalTempo(cfg engine.Config) bool {
	for _, scene := range cfg.Scenes {
		for _, setting := range scene.Settings {
			if setting.ID == kernel.ParamGlobalTempo {
				return true
			}
		}
	}
	return false
}

// browserPlan is the versioned plan served at GET /api/browser/v1/plan. Every
// index is a compiled-configuration index (scene, track and slot) paired with
// the score ID it names, so a client never has to guess an index from display
// or declaration order.
type browserPlan struct {
	Schema         string                 `json:"schema"`
	Version        int                    `json:"version"`
	ImageID        string                 `json:"imageId"`
	Revision       string                 `json:"revision"`
	SourceRevision string                 `json:"sourceRevision"`
	Rate           int                    `json:"rate"`
	Capture        bool                   `json:"capture"`
	Flavor         string                 `json:"flavor,omitempty"`
	TempoMilli     int64                  `json:"tempoMilli"`
	CountInBars    int                    `json:"countInBars"`
	Meter          browserPlanMeter       `json:"meter"`
	Live           browserPlanLive        `json:"live"`
	Entries        []browserPlanEntry     `json:"entries"`
	Scenes         []browserPlanScene     `json:"scenes"`
	Tracks         []browserPlanTrack     `json:"tracks"`
	ParamAddresses []project.ParamAddress `json:"paramAddresses"`
	Clicks         []browserPlanClick     `json:"clicks"`
}

type browserPlanMeter struct {
	Numerator   int `json:"numerator"`
	Denominator int `json:"denominator"`
	BarTicks    int `json:"barTicks"`
	BeatTicks   int `json:"beatTicks"`
	BeatsPerBar int `json:"beatsPerBar"`
}

type browserPlanLive struct {
	Land        string `json:"land"`
	PhraseBars  int    `json:"phraseBars"`
	Record      string `json:"record"`
	CountInBars int    `json:"countInBars"`
}

type browserPlanEntry struct {
	Index         int    `json:"index"`
	SceneIndex    int    `json:"sceneIndex"`
	SceneID       string `json:"sceneId"`
	StartTick     int64  `json:"startTick"`
	DurationTicks int64  `json:"durationTicks"`
	Bars          int    `json:"bars"`
	Bar           int64  `json:"bar"`
	Beat          int64  `json:"beat"`
}

type browserPlanBinding struct {
	TrackIndex int    `json:"trackIndex"`
	TrackID    string `json:"trackId"`
	Mode       string `json:"mode"`
	Slot       *int   `json:"slot,omitempty"`
	PatternID  string `json:"patternId,omitempty"`
	Clip       *int   `json:"clip,omitempty"`
	ClipID     string `json:"clipId,omitempty"`
}

type browserPlanSceneSetting struct {
	TrackIndex int     `json:"trackIndex"`
	TrackID    string  `json:"trackId,omitempty"`
	ParamID    int     `json:"paramId"`
	Value      float32 `json:"value"`
}

type browserPlanScene struct {
	Index    int                       `json:"index"`
	ID       string                    `json:"id"`
	Bindings []browserPlanBinding      `json:"bindings"`
	Settings []browserPlanSceneSetting `json:"settings"`
}

type browserPlanTrackSlot struct {
	Slot      int    `json:"slot"`
	PatternID string `json:"patternId"`
}

type browserPlanTrack struct {
	Index int                    `json:"index"`
	ID    string                 `json:"id"`
	Kind  string                 `json:"kind"`
	Slots []browserPlanTrackSlot `json:"slots"`
}

type browserPlanClick struct {
	Frame     int64   `json:"frame"`
	Amplitude float32 `json:"amplitude"`
	Frames    int     `json:"frames"`
}

func buildBrowserPlan(p *project.Project, cfg engine.Config, key browserSnapshotKey, revision string, countInBars int) (browserPlan, error) {
	meterMap := p.MeterMap()
	numerator, denominator := 4, 4
	if p.Meter != nil {
		numerator, denominator = p.Meter.Numerator, p.Meter.Denominator
	}
	plan := browserPlan{
		Schema:         "cicada.browser-plan/v1",
		Version:        1,
		ImageID:        key.ImageID,
		Revision:       revision,
		SourceRevision: key.SourceRevision,
		Rate:           key.Rate,
		Capture:        key.Capture,
		TempoMilli:     cfg.BPMMilli,
		CountInBars:    countInBars,
		Meter: browserPlanMeter{
			Numerator:   numerator,
			Denominator: denominator,
			BarTicks:    int(meterMap.BarTicks(0)),
			BeatTicks:   int(meterMap.BeatTicks(0)),
			BeatsPerBar: int(meterMap.BeatsInBar(0)),
		},
		Live:           browserPlanLive{CountInBars: countInBars},
		Entries:        []browserPlanEntry{},
		Scenes:         []browserPlanScene{},
		Tracks:         []browserPlanTrack{},
		ParamAddresses: []project.ParamAddress{},
		Clicks:         []browserPlanClick{},
	}
	if p.Live != nil {
		plan.Live.Land = p.Live.Land
		plan.Live.PhraseBars = p.Live.PhraseBars
		plan.Live.Record = p.Live.Record
	}

	var bar int64
	for i, entry := range cfg.Song {
		sceneID := ""
		if int(entry.Scene) < len(p.Scenes) {
			sceneID = p.Scenes[entry.Scene].ID
		}
		start := meterMap.BarStart(bar)
		duration := meterMap.BarStart(bar+int64(entry.Bars)) - start
		plan.Entries = append(plan.Entries, browserPlanEntry{
			Index:         i,
			SceneIndex:    int(entry.Scene),
			SceneID:       sceneID,
			StartTick:     start,
			DurationTicks: duration,
			Bars:          int(entry.Bars),
			Bar:           bar,
			Beat:          0,
		})
		bar += int64(entry.Bars)
	}

	for ti, track := range p.Tracks {
		out := browserPlanTrack{Index: ti, ID: track.ID, Kind: track.Kind, Slots: []browserPlanTrackSlot{}}
		for slot, stored := range track.Slots {
			if stored != nil {
				out.Slots = append(out.Slots, browserPlanTrackSlot{Slot: slot, PatternID: *stored})
			}
		}
		plan.Tracks = append(plan.Tracks, out)
	}

	for si, scene := range cfg.Scenes {
		out := browserPlanScene{Index: si, Bindings: []browserPlanBinding{}, Settings: []browserPlanSceneSetting{}}
		if si < len(p.Scenes) {
			out.ID = p.Scenes[si].ID
		}
		for ti := 0; ti < cfg.Tracks && ti < len(scene.Track); ti++ {
			binding := scene.Track[ti]
			trackID := ""
			if ti < len(p.Tracks) {
				trackID = p.Tracks[ti].ID
			}
			outBinding := browserPlanBinding{TrackIndex: ti, TrackID: trackID}
			switch binding.Mode {
			case engine.SceneKeep:
				outBinding.Mode = "keep"
			case engine.SceneOff:
				outBinding.Mode = "off"
			case engine.SceneClip:
				outBinding.Mode = "clip"
				clip := int(binding.Clip)
				outBinding.Clip = &clip
				if clip < len(p.Clips) {
					outBinding.ClipID = p.Clips[clip].Name
				}
			default: // SceneSlot, the compiled default for a pattern binding.
				outBinding.Mode = "slot"
				slot := int(binding.Slot)
				outBinding.Slot = &slot
				if ti < len(p.Tracks) && slot < len(p.Tracks[ti].Slots) && p.Tracks[ti].Slots[slot] != nil {
					outBinding.PatternID = *p.Tracks[ti].Slots[slot]
				}
			}
			out.Bindings = append(out.Bindings, outBinding)
		}
		for _, setting := range scene.Settings {
			outSetting := browserPlanSceneSetting{
				TrackIndex: int(setting.Track),
				ParamID:    int(setting.ID),
				Value:      setting.Value,
			}
			if int(setting.Track) < len(p.Tracks) {
				outSetting.TrackID = p.Tracks[setting.Track].ID
			}
			out.Settings = append(out.Settings, outSetting)
		}
		plan.Scenes = append(plan.Scenes, out)
	}

	plan.ParamAddresses = project.ParamAddresses(p)

	countIn, err := capture.NewCountIn(meterMap, key.Rate, cfg.BPMMilli, countInBars)
	if err != nil {
		return browserPlan{}, err
	}
	for _, click := range countIn.Clicks() {
		plan.Clicks = append(plan.Clicks, browserPlanClick{Frame: click.Frame, Amplitude: click.Amplitude, Frames: click.Frames})
	}
	return plan, nil
}

func browserPlanError(w http.ResponseWriter, status int, code, message string) {
	studioJSON(w, status, map[string]string{"error": message, "code": code})
}

// browserPlanHandler serves the plan prepared for one image snapshot. The
// caller identifies it by image ID plus any of the revision pair, rate and
// capture flag from the image response; a mismatch is a named stale refusal,
// and an ID with no cached snapshot is a named refresh refusal.
func (s *studio) browserPlanHandler(w http.ResponseWriter, r *http.Request) {
	if !s.browserAudio {
		browserPlanError(w, http.StatusConflict, "browser_audio_required", "browser plan requires --audio browser mode")
		return
	}
	query := r.URL.Query()
	id := query.Get("id")
	if id == "" {
		id = query.Get("imageID")
	}
	if id == "" {
		browserPlanError(w, http.StatusBadRequest, "browser_plan_id_required", "browser plan requires an image id")
		return
	}
	decoded, err := hex.DecodeString(id)
	if err != nil || len(decoded) != sha256.Size {
		browserPlanError(w, http.StatusBadRequest, "browser_plan_id_unsupported", "browser plan image id must be the SHA-256 image id from the image response")
		return
	}
	id = strings.ToLower(id)

	rateFilter := 48_000
	if raw := query.Get("rate"); raw != "" {
		rate, err := strconv.Atoi(raw)
		if err != nil || rate != 44_100 && rate != 48_000 && rate != 96_000 {
			browserPlanError(w, http.StatusBadRequest, "browser_plan_rate_unsupported", "rate must be 44100, 48000, or 96000")
			return
		}
		rateFilter = rate
	}
	captureFilter, captureSet := false, true
	switch query.Get("capture") {
	case "":
	case "1", "true":
		captureFilter, captureSet = true, true
	case "0", "false":
		captureFilter, captureSet = false, true
	default:
		browserPlanError(w, http.StatusBadRequest, "browser_plan_capture_unsupported", "capture must be 0 or 1")
		return
	}

	candidates := s.browserSnapshots.byImageID(id)
	if len(candidates) == 0 {
		browserPlanError(w, http.StatusConflict, "browser_plan_refresh_required", "browser plan snapshot is no longer cached; fetch the image again")
		return
	}
	revision, sourceRevision := query.Get("revision"), query.Get("sourceRevision")
	var matches []*browserSnapshot
	for _, snap := range candidates {
		if revision != "" && snap.revision != revision {
			continue
		}
		if sourceRevision != "" && snap.key.SourceRevision != sourceRevision {
			continue
		}
		if snap.key.Rate != rateFilter {
			continue
		}
		if captureSet && snap.key.Capture != captureFilter {
			continue
		}
		matches = append(matches, snap)
	}
	if len(matches) == 0 {
		browserPlanError(w, http.StatusConflict, "browser_plan_stale", "browser plan does not match the requested revision, source revision, rate or capture mode; fetch the image again")
		return
	}
	if len(matches) > 1 {
		browserPlanError(w, http.StatusConflict, "browser_plan_stale", "browser plan is ambiguous for this image id; specify the rate and capture mode from the image response")
		return
	}
	snap := matches[0]
	if snap.globalTempo {
		browserPlanError(w, http.StatusUnprocessableEntity, "browser_global_tempo_unsupported", "browser plan does not support scenes that set a tempo yet; play this score through the existing Studio page or natively")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Cicada-Image-ID", snap.key.ImageID)
	w.Header().Set("X-Cicada-Revision", snap.revision)
	w.Header().Set("X-Cicada-Source-Revision", snap.key.SourceRevision)
	w.Header().Set("X-Cicada-Count-In-Bars", strconv.Itoa(snap.countInBars))
	if snap.flavor != "" {
		w.Header().Set("X-Cicada-Kernel-Flavor", snap.flavor)
	}
	w.Header().Set("ETag", `"`+snap.etag+`"`)
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(snap.plan)
}
