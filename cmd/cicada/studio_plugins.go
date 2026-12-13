package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/host/claphost"
	"m31labs.dev/cicada/host/liveplay"
)

type studioPluginSlotMetadata struct {
	Parameters []claphost.ParameterInfo `json:"parameters,omitempty"`
}

type studioPluginManager struct {
	mu      sync.Mutex
	bridge  *liveplay.CLAPBridge
	meta    map[string]studioPluginSlotMetadata
	watcher bool
	stopCh  chan struct{}
}

var studioPluginManagers sync.Map // map[*studio]*studioPluginManager

func studioPluginsFor(s *studio) *studioPluginManager {
	if s == nil {
		return nil
	}
	if v, ok := studioPluginManagers.Load(s); ok {
		return v.(*studioPluginManager)
	}
	mgr := &studioPluginManager{
		bridge: liveplay.NewCLAPBridge(),
		meta:   make(map[string]studioPluginSlotMetadata),
	}
	actual, _ := studioPluginManagers.LoadOrStore(s, mgr)
	return actual.(*studioPluginManager)
}

func closeStudioPlugins(s *studio) {
	if s == nil {
		return
	}
	v, ok := studioPluginManagers.LoadAndDelete(s)
	if !ok {
		return
	}
	mgr := v.(*studioPluginManager)
	mgr.mu.Lock()
	if mgr.stopCh != nil {
		close(mgr.stopCh)
		mgr.stopCh = nil
	}
	mgr.watcher = false
	mgr.meta = make(map[string]studioPluginSlotMetadata)
	mgr.mu.Unlock()
	mgr.bridge.Close()
}

func (m *studioPluginManager) bindTransport(t *studioTransport) {
	if m == nil || t == nil {
		return
	}
	t.mu.Lock()
	stream := t.stream
	t.mu.Unlock()
	if stream != nil {
		stream.SetCLAPBridge(m.bridge)
	}
}

func (m *studioPluginManager) ensureWatcher(t *studioTransport) {
	if m == nil || t == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.watcher {
		return
	}
	stopCh := make(chan struct{})
	m.stopCh = stopCh
	m.watcher = true
	go func() {
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		var lastStream *liveplay.Player
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				if len(m.bridge.Status()) == 0 {
					m.mu.Lock()
					if len(m.bridge.Status()) == 0 {
						if m.stopCh == stopCh {
							close(stopCh)
							m.stopCh = nil
							m.watcher = false
						}
						m.mu.Unlock()
						return
					}
					m.mu.Unlock()
				}
				t.mu.Lock()
				stream := t.stream
				t.mu.Unlock()
				if stream != nil && stream != lastStream {
					stream.SetCLAPBridge(m.bridge)
					lastStream = stream
				} else if stream == nil {
					lastStream = nil
				}
			}
		}
	}()
}

type studioFrozenTrack struct {
	SourceTrack  string                   `json:"source_track"`
	FrozenTrack  string                   `json:"frozen_track"`
	Mode         string                   `json:"mode"`
	Plugin       string                   `json:"plugin"`
	PluginID     string                   `json:"plugin_id"`
	PluginSHA256 string                   `json:"plugin_sha256"`
	WAV          string                   `json:"wav"`
	State        string                   `json:"state,omitempty"`
	Params       []claphost.ParamOverride `json:"params,omitempty"`
}

type studioLiveSlotView struct {
	liveplay.CLAPSlotStatus
	Parameters []claphost.ParameterInfo `json:"parameters,omitempty"`
}

func studioPluginError(w http.ResponseWriter, status int, code, msg string) {
	studioJSON(w, status, map[string]any{
		"error": msg,
		"code":  code,
	})
}

func decodePluginJSON(w http.ResponseWriter, r *http.Request, limit int64, dst any) bool {
	if !studioSameOrigin(r) {
		studioPluginError(w, http.StatusForbidden, "cross_origin", "cross-origin plugin requests are not allowed")
		return false
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		studioPluginError(w, http.StatusUnsupportedMediaType, "invalid_content_type", "expected application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		studioPluginError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		studioPluginError(w, http.StatusBadRequest, "invalid_json", "expected one JSON object")
		return false
	}
	return true
}

func readFrozenTracksFromScore(source []byte) map[string]studioFrozenTrack {
	out := make(map[string]studioFrozenTrack)
	const prefix = "// cicada-clap-freeze "
	for _, line := range strings.Split(string(source), "\n") {
		trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if !strings.HasPrefix(trimmed, prefix) {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
		var prov studioFrozenTrack
		if json.Unmarshal([]byte(raw), &prov) == nil && prov.SourceTrack != "" {
			out[prov.SourceTrack] = prov
		}
	}
	return out
}

func (s *studio) studioLiveSlotViews(mgr *studioPluginManager) map[string]studioLiveSlotView {
	statuses := mgr.bridge.Status()
	out := make(map[string]studioLiveSlotView, len(statuses))
	mgr.mu.Lock()
	metaCopy := make(map[string]studioPluginSlotMetadata, len(mgr.meta))
	for k, v := range mgr.meta {
		metaCopy[k] = v
	}
	mgr.mu.Unlock()

	for track, st := range statuses {
		view := studioLiveSlotView{CLAPSlotStatus: st}
		if meta, ok := metaCopy[track]; ok {
			params := append([]claphost.ParameterInfo(nil), meta.Parameters...)
			if slot, _, hasSlot := mgr.bridge.Slot(track); hasSlot && st.State == "ready" {
				if vals, err := slot.GetParams(); err == nil {
					valMap := make(map[uint32]float64, len(vals))
					for _, pv := range vals {
						valMap[pv.ID] = pv.Value
					}
					for i := range params {
						if v, ok := valMap[params[i].ID]; ok {
							params[i].Value = v
						}
					}
				}
			}
			view.Parameters = params
		}
		out[track] = view
	}
	return out
}

func (s *studio) pluginsState(w http.ResponseWriter, r *http.Request) {
	var plugins []claphost.DiscoveredPlugin
	var discoverErr error
	if dir := strings.TrimSpace(r.URL.Query().Get("dir")); dir != "" {
		plugins, discoverErr = claphost.DiscoverInDirs(dir)
	} else {
		var extraDirs []string
		if env := strings.TrimSpace(os.Getenv("CICADA_CLAP_DIR")); env != "" {
			extraDirs = append(extraDirs, filepath.SplitList(env)...)
		}
		plugins, discoverErr = claphost.Discover(extraDirs...)
	}
	if discoverErr != nil {
		studioPluginError(w, http.StatusInternalServerError, "discover_failed", discoverErr.Error())
		return
	}
	if plugins == nil {
		plugins = []claphost.DiscoveredPlugin{}
	}

	s.mu.Lock()
	source, readErr := os.ReadFile(s.path)
	s.mu.Unlock()
	if readErr != nil {
		studioPluginError(w, http.StatusInternalServerError, "unreadable_score", readErr.Error())
		return
	}
	frozen := readFrozenTracksFromScore(source)

	mgr := studioPluginsFor(s)
	mgr.bindTransport(s.transport)

	_, workerErr := claphost.FindWorker("")
	workerAvailable := workerErr == nil
	workerErrMsg := ""
	if workerErr != nil {
		workerErrMsg = workerErr.Error()
	}

	studioJSON(w, http.StatusOK, map[string]any{
		"plugins":          plugins,
		"frozen_tracks":    frozen,
		"live_slots":       s.studioLiveSlotViews(mgr),
		"worker_available": workerAvailable,
		"worker_error":     workerErrMsg,
		"revision":         studioRevision(source),
	})
}

type pluginInspectRequest struct {
	Plugin string `json:"plugin"`
	ID     string `json:"id,omitempty"`
}

func (s *studio) pluginsInspect(w http.ResponseWriter, r *http.Request) {
	var req pluginInspectRequest
	if !decodePluginJSON(w, r, 64<<10, &req) {
		return
	}
	if strings.TrimSpace(req.Plugin) == "" {
		studioPluginError(w, http.StatusBadRequest, "missing_plugin", "plugin path is required")
		return
	}
	res, err := claphost.Inspect("", req.Plugin, req.ID)
	if err != nil {
		studioPluginError(w, http.StatusUnprocessableEntity, "inspect_failed", err.Error())
		return
	}
	studioJSON(w, http.StatusOK, res)
}

type pluginFreezeRequest struct {
	Revision       string                   `json:"revision"`
	SourceRevision string                   `json:"source_revision,omitempty"`
	RequestID      string                   `json:"request_id,omitempty"`
	Generation     string                   `json:"generation,omitempty"`
	Track          string                   `json:"track"`
	Plugin         string                   `json:"plugin"`
	ID             string                   `json:"id,omitempty"`
	Mode           string                   `json:"mode,omitempty"`
	Params         []claphost.ParamOverride `json:"params,omitempty"`
	State          string                   `json:"state,omitempty"`
	TailMS         int                      `json:"tail_ms,omitempty"`
	Write          bool                     `json:"write"`
}

func (s *studio) pluginsFreeze(w http.ResponseWriter, r *http.Request) {
	var req pluginFreezeRequest
	if !decodePluginJSON(w, r, 256<<10, &req) {
		return
	}
	if strings.TrimSpace(req.Track) == "" {
		studioPluginError(w, http.StatusBadRequest, "missing_track", "track is required")
		return
	}
	if strings.TrimSpace(req.Plugin) == "" {
		studioPluginError(w, http.StatusBadRequest, "missing_plugin", "plugin path is required")
		return
	}
	if req.Write && strings.TrimSpace(req.Revision) == "" {
		studioPluginError(w, http.StatusBadRequest, "missing_revision", "revision is required when write is true")
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "" && mode != "instrument" && mode != "effect" {
		studioPluginError(w, http.StatusBadRequest, "invalid_mode", "mode must be instrument or effect")
		return
	}

	tail := 2 * time.Second
	if req.TailMS > 0 {
		tail = time.Duration(req.TailMS) * time.Millisecond
	} else if req.TailMS < 0 {
		studioPluginError(w, http.StatusBadRequest, "invalid_tail", "tail_ms must be non-negative")
		return
	}

	s.mu.Lock()
	scorePath := s.path
	current, err := os.ReadFile(scorePath)
	if err != nil {
		s.mu.Unlock()
		studioPluginError(w, http.StatusInternalServerError, "unreadable_score", err.Error())
		return
	}
	if req.Revision != "" && studioRevision(current) != req.Revision {
		s.mu.Unlock()
		studioJSON(w, http.StatusConflict, map[string]any{
			"error":    "score changed on disk; reload before freezing",
			"code":     "revision_conflict",
			"revision": studioRevision(current),
			"source":   string(current),
		})
		return
	}
	s.mu.Unlock()

	// Capture any live slot state on this track if no explicit state file was given.
	statePath := strings.TrimSpace(req.State)
	var tempState string
	if statePath == "" {
		mgr := studioPluginsFor(s)
		if slot, slotMode, ok := mgr.bridge.Slot(req.Track); ok && slot.State() == clap.StateReady {
			info := slot.Info()
			absReq, _ := filepath.Abs(req.Plugin)
			if absReq == info.PluginPath && (req.ID == "" || req.ID == info.PluginID) {
				if mode == "" {
					mode = slotMode.String()
				}
				if info.HasState {
					if blob, saveErr := slot.SaveState(); saveErr == nil && len(blob) > 0 {
						if tmp, tmpErr := os.CreateTemp("", "cicada-clap-live-*.clap-state"); tmpErr == nil {
							tempState = tmp.Name()
							_, writeErr := tmp.Write(blob)
							_ = tmp.Close()
							if writeErr == nil {
								statePath = tempState
							}
						}
					}
				}
			}
		}
	}
	if tempState != "" {
		defer os.Remove(tempState)
	}

	var outDir string
	if !req.Write {
		previewDir, mkErr := os.MkdirTemp(filepath.Dir(scorePath), ".cicada-clap-preview-")
		if mkErr != nil {
			studioPluginError(w, http.StatusInternalServerError, "freeze_failed", mkErr.Error())
			return
		}
		defer os.RemoveAll(previewDir)
		outDir = previewDir
	}

	opts := claphost.FreezeOptions{
		ScorePath:  scorePath,
		Track:      req.Track,
		PluginPath: req.Plugin,
		PluginID:   req.ID,
		Params:     req.Params,
		StatePath:  statePath,
		Tail:       tail,
		OutDir:     outDir,
		Write:      false,
	}
	var res *claphost.FreezeResult
	if mode == "effect" {
		res, err = claphost.FreezeEffect(r.Context(), opts)
	} else {
		res, err = claphost.FreezeInstrument(r.Context(), opts)
	}
	if err != nil {
		studioPluginError(w, http.StatusUnprocessableEntity, "freeze_failed", err.Error())
		return
	}

	if !req.Write {
		studioJSON(w, http.StatusOK, map[string]any{
			"freeze":        res,
			"score_written": false,
			"revision":      studioRevision(current),
		})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if recErr := studioRecoveryConflict(s.path); recErr != nil {
		studioPluginError(w, http.StatusConflict, "recovery_conflict", recErr.Error())
		return
	}
	latest, err := os.ReadFile(s.path)
	if err != nil {
		studioPluginError(w, http.StatusInternalServerError, "unreadable_score", err.Error())
		return
	}
	if s.history != nil {
		bar, step := s.historyPosition()
		s.history.setMultiFile(studioProjectHasSeveralFiles(s.path))
		s.history.observe(latest, bar, step)
	}
	if studioRevision(latest) != req.Revision {
		studioJSON(w, http.StatusConflict, map[string]any{
			"error":    "score changed during freeze; reload before committing",
			"code":     "revision_conflict",
			"revision": studioRevision(latest),
			"source":   string(latest),
		})
		return
	}
	if req.SourceRevision != "" {
		if srcErr := checkStudioSourceRevision(s.path, req.SourceRevision); srcErr != nil {
			studioPluginError(w, http.StatusConflict, "revision_conflict", srcErr.Error())
			return
		}
	}

	// Detach any active live slot on this track once frozen so it doesn't double-play.
	studioPluginsFor(s).bridge.Detach(req.Track)

	res.ScoreWritten = true
	edit := studioEdit{
		Revision:       req.Revision,
		SourceRevision: req.SourceRevision,
		Label:          fmt.Sprintf("Freeze %s (%s)", req.Track, res.Mode),
	}
	mutation := studioMutation{
		Source:        res.UpdatedSource,
		HistoryDetail: edit.Label,
		Response: map[string]any{
			"freeze":        res,
			"score_written": true,
		},
	}
	outcome := s.commitMutationLocked(edit, latest, mutation, nil, studioHistoryWriteNew, 0, commitHook{admission: studioAdmission(w)})
	outcome.write(w)
}

type pluginUnfreezeRequest struct {
	Revision       string `json:"revision"`
	SourceRevision string `json:"source_revision,omitempty"`
	RequestID      string `json:"request_id,omitempty"`
	Generation     string `json:"generation,omitempty"`
	Track          string `json:"track"`
	Write          bool   `json:"write"`
}

func (s *studio) pluginsUnfreeze(w http.ResponseWriter, r *http.Request) {
	var req pluginUnfreezeRequest
	if !decodePluginJSON(w, r, 64<<10, &req) {
		return
	}
	if strings.TrimSpace(req.Track) == "" {
		studioPluginError(w, http.StatusBadRequest, "missing_track", "track is required")
		return
	}
	if req.Write && strings.TrimSpace(req.Revision) == "" {
		studioPluginError(w, http.StatusBadRequest, "missing_revision", "revision is required when write is true")
		return
	}

	s.mu.Lock()
	scorePath := s.path
	current, err := os.ReadFile(scorePath)
	if err != nil {
		s.mu.Unlock()
		studioPluginError(w, http.StatusInternalServerError, "unreadable_score", err.Error())
		return
	}
	if req.Revision != "" && studioRevision(current) != req.Revision {
		s.mu.Unlock()
		studioJSON(w, http.StatusConflict, map[string]any{
			"error":    "score changed on disk; reload before unfreezing",
			"code":     "revision_conflict",
			"revision": studioRevision(current),
			"source":   string(current),
		})
		return
	}
	s.mu.Unlock()

	res, err := claphost.Unfreeze(claphost.UnfreezeOptions{
		ScorePath: scorePath,
		Track:     req.Track,
		Write:     false,
	})
	if err != nil {
		studioPluginError(w, http.StatusUnprocessableEntity, "unfreeze_failed", err.Error())
		return
	}
	if !req.Write {
		studioJSON(w, http.StatusOK, map[string]any{
			"unfreeze":      res,
			"score_written": false,
			"revision":      studioRevision(current),
		})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if recErr := studioRecoveryConflict(s.path); recErr != nil {
		studioPluginError(w, http.StatusConflict, "recovery_conflict", recErr.Error())
		return
	}
	latest, err := os.ReadFile(s.path)
	if err != nil {
		studioPluginError(w, http.StatusInternalServerError, "unreadable_score", err.Error())
		return
	}
	if s.history != nil {
		bar, step := s.historyPosition()
		s.history.setMultiFile(studioProjectHasSeveralFiles(s.path))
		s.history.observe(latest, bar, step)
	}
	if studioRevision(latest) != req.Revision {
		studioJSON(w, http.StatusConflict, map[string]any{
			"error":    "score changed during unfreeze; reload before committing",
			"code":     "revision_conflict",
			"revision": studioRevision(latest),
			"source":   string(latest),
		})
		return
	}
	if req.SourceRevision != "" {
		if srcErr := checkStudioSourceRevision(s.path, req.SourceRevision); srcErr != nil {
			studioPluginError(w, http.StatusConflict, "revision_conflict", srcErr.Error())
			return
		}
	}

	res.ScoreWritten = true
	edit := studioEdit{
		Revision:       req.Revision,
		SourceRevision: req.SourceRevision,
		Label:          fmt.Sprintf("Unfreeze %s", req.Track),
	}
	mutation := studioMutation{
		Source:        res.UpdatedSource,
		HistoryDetail: edit.Label,
		Response: map[string]any{
			"unfreeze":      res,
			"score_written": true,
		},
	}
	outcome := s.commitMutationLocked(edit, latest, mutation, nil, studioHistoryWriteNew, 0, commitHook{admission: studioAdmission(w)})
	outcome.write(w)
}

type pluginPreviewRequest struct {
	Action   string  `json:"action"`
	Track    string  `json:"track"`
	Plugin   string  `json:"plugin,omitempty"`
	ID       string  `json:"id,omitempty"`
	Mode     string  `json:"mode,omitempty"`
	ParamID  uint32  `json:"param_id,omitempty"`
	Value    float64 `json:"value,omitempty"`
	Bypass   bool    `json:"bypass,omitempty"`
	Note     int     `json:"note,omitempty"`
	Velocity int     `json:"velocity,omitempty"`
	On       bool    `json:"on,omitempty"`
}

func (s *studio) pluginsPreview(w http.ResponseWriter, r *http.Request) {
	var req pluginPreviewRequest
	if !decodePluginJSON(w, r, 64<<10, &req) {
		return
	}
	track := strings.TrimSpace(req.Track)
	if track == "" {
		studioPluginError(w, http.StatusBadRequest, "missing_track", "track is required")
		return
	}

	mgr := studioPluginsFor(s)
	switch req.Action {
	case "enable":
		if strings.TrimSpace(req.Plugin) == "" {
			studioPluginError(w, http.StatusBadRequest, "missing_plugin", "plugin path is required")
			return
		}
		p, _, err := s.liveProject()
		if err != nil || p == nil {
			studioPluginError(w, http.StatusUnprocessableEntity, "invalid_score", "score could not be compiled")
			return
		}
		trackExists := false
		for _, tr := range p.Tracks {
			if tr.ID == track {
				trackExists = true
				break
			}
		}
		if !trackExists {
			studioPluginError(w, http.StatusNotFound, "unknown_track", fmt.Sprintf("unknown track %q", track))
			return
		}

		insp, err := claphost.Inspect("", req.Plugin, req.ID)
		if err != nil {
			studioPluginError(w, http.StatusUnprocessableEntity, "inspect_failed", err.Error())
			return
		}
		chosenID := req.ID
		if chosenID == "" {
			chosenID = insp.PluginID
		}
		modeStr := strings.ToLower(strings.TrimSpace(req.Mode))
		if chosenID == "" {
			want := "instrument"
			if modeStr == "effect" {
				want = "audio-effect"
			}
			chosenID, err = claphost.ChoosePlugin(insp.Plugins, want)
			if err != nil {
				studioPluginError(w, http.StatusUnprocessableEntity, "inspect_failed", err.Error())
				return
			}
		}
		var desc *claphost.PluginDescriptor
		for i := range insp.Plugins {
			if insp.Plugins[i].ID == chosenID {
				desc = &insp.Plugins[i]
				break
			}
		}
		if desc == nil {
			studioPluginError(w, http.StatusUnprocessableEntity, "inspect_failed", fmt.Sprintf("plugin ID %q not found", chosenID))
			return
		}

		mode := liveplay.CLAPModeInstrument
		if modeStr == "effect" {
			mode = liveplay.CLAPModeEffect
		} else if modeStr == "" {
			for _, f := range desc.Features {
				if f == "audio-effect" {
					mode = liveplay.CLAPModeEffect
					break
				}
			}
		}

		rate := claphost.SampleRate
		if s.transport != nil {
			s.transport.mu.Lock()
			if s.transport.sampleRate > 0 {
				rate = s.transport.sampleRate
			}
			s.transport.mu.Unlock()
		}

		slot, err := clap.OpenSlot(r.Context(), clap.SlotConfig{
			PluginPath: req.Plugin,
			PluginID:   chosenID,
			SampleRate: rate,
			MaxFrames:  512,
			Async:      true,
			PipelineBlocks:        4,
			PipelineLatencyBlocks: 1,
		})
		if err != nil {
			studioPluginError(w, http.StatusUnprocessableEntity, "preview_failed", err.Error())
			return
		}
		if err := mgr.bridge.Attach(liveplay.CLAPSlotSpec{
			Track:      track,
			Mode:       mode,
			Slot:       slot,
			PluginPath: slot.Info().PluginPath,
			PluginID:   chosenID,
			PluginName: desc.Name,
			Bypass:     req.Bypass,
		}); err != nil {
			_ = slot.Close()
			studioPluginError(w, http.StatusInternalServerError, "preview_failed", err.Error())
			return
		}
		mgr.mu.Lock()
		mgr.meta[track] = studioPluginSlotMetadata{Parameters: desc.Parameters}
		mgr.mu.Unlock()
		mgr.bindTransport(s.transport)
		mgr.ensureWatcher(s.transport)

		studioJSON(w, http.StatusOK, map[string]any{
			"live_slots": s.studioLiveSlotViews(mgr),
		})

	case "disable":
		mgr.bridge.Detach(track)
		mgr.mu.Lock()
		delete(mgr.meta, track)
		mgr.mu.Unlock()
		studioJSON(w, http.StatusOK, map[string]any{
			"live_slots": s.studioLiveSlotViews(mgr),
		})

	case "set_param":
		slot, _, ok := mgr.bridge.Slot(track)
		if !ok {
			studioPluginError(w, http.StatusNotFound, "slot_not_found", fmt.Sprintf("no live CLAP slot on track %q", track))
			return
		}
		if err := slot.SetParam(req.ParamID, req.Value); err != nil {
			code := "preview_failed"
			status := http.StatusUnprocessableEntity
			if errors.Is(err, clap.ErrWorkerCrashed) {
				code = "worker_crashed"
				status = http.StatusServiceUnavailable
			}
			studioPluginError(w, status, code, err.Error())
			return
		}
		studioJSON(w, http.StatusOK, map[string]any{
			"live_slots": s.studioLiveSlotViews(mgr),
		})

	case "bypass":
		if !mgr.bridge.SetBypass(track, req.Bypass) {
			studioPluginError(w, http.StatusNotFound, "slot_not_found", fmt.Sprintf("no live CLAP slot on track %q", track))
			return
		}
		studioJSON(w, http.StatusOK, map[string]any{
			"live_slots": s.studioLiveSlotViews(mgr),
		})

	case "note":
		if req.Note < 0 || req.Note > 127 || req.Velocity < 0 || req.Velocity > 127 {
			studioPluginError(w, http.StatusBadRequest, "invalid_note", "note and velocity must be in 0..127")
			return
		}
		if !mgr.bridge.QueueNote(track, uint8(req.Note), uint8(req.Velocity), req.On, uint32(req.Note)+1) {
			studioPluginError(w, http.StatusNotFound, "slot_not_found", fmt.Sprintf("no live CLAP instrument slot on track %q", track))
			return
		}
		studioJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"live_slots": s.studioLiveSlotViews(mgr),
		})

	case "restart":
		slot, _, ok := mgr.bridge.Slot(track)
		if !ok {
			studioPluginError(w, http.StatusNotFound, "slot_not_found", fmt.Sprintf("no live CLAP slot on track %q", track))
			return
		}
		if err := slot.Restart(r.Context()); err != nil {
			studioPluginError(w, http.StatusServiceUnavailable, "worker_crashed", err.Error())
			return
		}
		mgr.bridge.ClearLastError(track)
		studioJSON(w, http.StatusOK, map[string]any{
			"live_slots": s.studioLiveSlotViews(mgr),
		})

	default:
		studioPluginError(w, http.StatusBadRequest, "invalid_action", fmt.Sprintf("unknown preview action %q", req.Action))
	}
}

var _ context.Context
