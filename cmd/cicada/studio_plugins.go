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
	"slices"
	"strings"
	"sync"
	"time"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/host/claphost"
	"m31labs.dev/cicada/host/liveplay"
)

const pluginPreviewSchema = "cicada.plugin.preview.v1"

type studioPluginSlotMetadata struct {
	Vendor, Version string                   `json:"-"`
	Parameters      []claphost.ParameterInfo `json:"parameters,omitempty"`
}

type studioPluginManager struct {
	catalog map[string]claphost.DiscoveredPlugin
	// Serialize changes to the live graph with the final freeze commit. A
	// render runs unlocked and must still match the captured edit number.
	editMu     sync.Mutex
	rackIDs    map[string]string
	rackErrors map[string]string
	edits      map[string]uint64
	mu         sync.Mutex
	bridge     *liveplay.CLAPBridge
	meta       map[string]studioPluginSlotMetadata
	watcher    bool
	stopCh     chan struct{}
}

var studioPluginManagers sync.Map // map[*studio]*studioPluginManager

// A failed state snapshot must never turn a live preset into a default render.
func captureFreezeState(save func() ([]byte, error)) (string, error) {
	blob, err := save()
	if err != nil {
		return "", err
	}
	if len(blob) == 0 {
		return "", errors.New("the live plugin returned empty state")
	}
	f, err := os.CreateTemp("", "cicada-clap-live-*.clap-state")
	if err != nil {
		return "", err
	}
	_, writeErr := f.Write(blob)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func studioPluginsFor(s *studio) *studioPluginManager {
	if s == nil {
		return nil
	}
	if v, ok := studioPluginManagers.Load(s); ok {
		return v.(*studioPluginManager)
	}
	mgr := &studioPluginManager{
		edits:   make(map[string]uint64),
		rackIDs: make(map[string]string), rackErrors: make(map[string]string),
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
	mgr.editMu.Lock()
	defer mgr.editMu.Unlock()
	for track := range mgr.bridge.Status() {
		if _, err := s.storeRack(mgr, track, nil, ""); err != nil {
			fmt.Fprintln(os.Stderr, "Cicada could not save rack", track, err)
		}
	}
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
	Automation   []claphost.AutomationLane `json:"automation,omitempty"`
	Inserts      []claphost.FrozenInsert   `json:"inserts,omitempty"`
	Format       string                    `json:"format,omitempty"`
	SourceTrack  string                    `json:"source_track"`
	FrozenTrack  string                    `json:"frozen_track"`
	Mode         string                    `json:"mode"`
	Plugin       string                    `json:"plugin"`
	PluginID     string                    `json:"plugin_id"`
	PluginSHA256 string                    `json:"plugin_sha256"`
	WAV          string                    `json:"wav"`
	State        string                    `json:"state,omitempty"`
	Params       []claphost.ParamOverride  `json:"params,omitempty"`
}

type studioLiveSlotView struct {
	Automation []claphost.AutomationLane `json:"automation,omitempty"`
	Inserts    []studioInsertView        `json:"inserts,omitempty"`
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
		if slot, _, generation := mgr.bridge.SlotWithGeneration(track); slot != nil && generation == st.Generation {
			view.Automation = slot.Automation()
			view.Parameters = livePluginParameters(slot, metaCopy[track].Parameters)
			view.Inserts = liveInserts(slot)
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

	presets, presetErr := presetNames()
	if presetErr != nil {
		workerErrMsg = presetErr.Error()
	}
	studioJSON(w, http.StatusOK, map[string]any{
		"schema":           pluginPreviewSchema,
		"presets":          presets,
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
	manager := studioPluginsFor(s)
	bridge := manager.bridge
	manager.editMu.Lock()
	capturedEdit := manager.edits[req.Track]
	slot, slotMode, capturedGeneration := bridge.SlotWithGeneration(req.Track)
	manager.editMu.Unlock()
	var inserts []claphost.Insert
	var lanes []claphost.AutomationLane
	var pin string
	matchedLive := false
	if slot != nil {
		info := slot.Info()
		absReq, _ := claphost.ResolvePluginPath(req.Plugin)
		matchedLive = absReq == info.PluginPath && (req.ID == "" || req.ID == info.PluginID) && (mode == "" || mode == slotMode.String())
		if matchedLive {
			if hasSoundBindings(slot) {
				studioPluginError(w, 409, "macro_bound", "Print saved macro curves or unbind the controls before freezing this rack.")
				return
			}
			// A single plugin binary can expose several instruments or effects.
			// Bind saved state to the live instance's exact plugin ID.
			req.ID = info.PluginID
			mode = slotMode.String()
			pin = info.PluginSHA256
			lanes = slot.Automation()
			inserts, err = captureInserts(slot)
			defer removeInsertSnapshots(inserts)
			if err != nil {
				studioPluginError(w, http.StatusUnprocessableEntity, "state_capture_failed", err.Error())
				return
			}
			if statePath == "" {
				req.Params = mergePluginOverrides(slot.Overrides(), req.Params)
			}
			if statePath == "" && info.HasState {
				if slot.State() != clap.StateReady {
					studioPluginError(w, http.StatusConflict, "state_capture_failed", "The live plugin is not ready. Try again when it is running.")
					return
				}
				statePath, err = captureFreezeState(slot.SaveState)
				if err != nil {
					studioPluginError(w, http.StatusUnprocessableEntity, "state_capture_failed", err.Error())
					return
				}
				defer os.Remove(statePath)
			}
		}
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
		Automation:   lanes,
		Inserts:      inserts,
		PluginSHA256: pin,
		ScorePath:    scorePath,
		Track:        req.Track,
		PluginPath:   req.Plugin,
		PluginID:     req.ID,
		Params:       req.Params,
		StatePath:    statePath,
		Tail:         tail,
		OutDir:       outDir,
		Write:        false,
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

	// Until the score is committed, every output belongs to this attempt.
	// Discard only those files, even if another slot replaces the live one.
	defer res.DiscardUncommitted()
	manager.editMu.Lock()
	defer manager.editMu.Unlock()
	if matchedLive && manager.edits[req.Track] != capturedEdit {
		studioPluginError(w, http.StatusConflict, "revision_conflict", "Plugin controls or insert order changed during freeze. Preview the chain before saving.")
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

	if _, _, currentGeneration := bridge.SlotWithGeneration(req.Track); currentGeneration != capturedGeneration {
		studioPluginError(w, http.StatusConflict, "revision_conflict", "The live plugin changed during freeze. Preview the new sound before saving.")
		return
	}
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
	if outcome.Written {
		res.ScoreWritten = true
		if matchedLive {
			bridge.DetachIfGeneration(req.Track, capturedGeneration)
		}
	}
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
	Points         []claphost.AutomationPoint `json:"points,omitempty"`
	Curve          string                     `json:"curve,omitempty"`
	Preset         string                     `json:"preset,omitempty"`
	InsertID       uint64                     `json:"insert_id,omitempty"`
	SlotGeneration uint64                     `json:"slot_generation,omitempty"`
	Step           int                        `json:"step,omitempty"`
	Params         []clap.ParamValue          `json:"params,omitempty"`
	Action         string                     `json:"action"`
	Track          string                     `json:"track"`
	Plugin         string                     `json:"plugin,omitempty"`
	ID             string                     `json:"id,omitempty"`
	Mode           string                     `json:"mode,omitempty"`
	ParamID        uint32                     `json:"param_id,omitempty"`
	Value          float64                    `json:"value,omitempty"`
	Bypass         bool                       `json:"bypass,omitempty"`
	Note           int                        `json:"note,omitempty"`
	Velocity       int                        `json:"velocity,omitempty"`
	On             bool                       `json:"on,omitempty"`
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
	if req.Action != "note" {
		mgr.editMu.Lock()
		defer mgr.editMu.Unlock()
	}
	if req.SlotGeneration != 0 {
		if _, _, current := mgr.bridge.SlotWithGeneration(track); current != req.SlotGeneration {
			studioPluginError(w, http.StatusConflict, "slot_changed", "The live plugin changed. Refresh the rack.")
			return
		}
	}
	if req.Action == "set_automation" || req.Action == "clear_automation" {
		s.pluginAutomationAction(w, mgr, track, req)
		return
	}
	if req.InsertID != 0 || req.Action == "add_insert" || req.Action == "move_insert" || req.Action == "remove_insert" {
		s.pluginInsertAction(w, r, mgr, req)
		return
	}
	switch req.Action {
	case "save_preset":
		slot, mode, ok := mgr.bridge.Slot(track)
		if !ok {
			studioPluginError(w, http.StatusNotFound, "slot_not_found", "Start a live preview to save a preset.")
			return
		}
		if err := savePluginPreset(req.Preset, mode.String(), slot); err != nil {
			studioPluginError(w, http.StatusUnprocessableEntity, "preset_failed", err.Error())
			return
		}
		names, err := presetNames()
		if err != nil {
			studioPluginError(w, http.StatusInternalServerError, "preset_list_failed", err.Error())
			return
		}
		studioJSON(w, http.StatusOK, map[string]any{"schema": pluginPreviewSchema, "presets": names, "preset": req.Preset})
	case "enable", "load_preset":
		var preset *pluginPreset
		if req.Action == "load_preset" {
			var err error
			preset, err = readPluginPreset(req.Preset)
			if err != nil {
				studioPluginError(w, http.StatusUnprocessableEntity, "preset_failed", err.Error())
				return
			}
			req.Plugin, req.ID, req.Mode = preset.Stages[0].Plugin, preset.Stages[0].ID, preset.Mode
		}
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

		warning, err := s.openLiveRack(r.Context(), mgr, track, req, preset, "")
		if err != nil {
			studioPluginError(w, 422, warning, err.Error())
			return
		}
		s.previewUpdated(w, mgr, track, warning)

	case "disable":
		result := map[string]any{"schema": pluginPreviewSchema}
		if _, _, ok := mgr.bridge.Slot(track); ok {
			if _, err := s.closeRack(mgr, track); err != nil {
				studioPluginError(w, 409, "rack_save_failed", err.Error())
				return
			}
		}
		result["live_slots"] = s.studioLiveSlotViews(mgr)
		studioJSON(w, http.StatusOK, result)

	case "set_param":
		slot, _, ok := mgr.bridge.Slot(track)
		if !ok {
			studioPluginError(w, http.StatusNotFound, "slot_not_found", fmt.Sprintf("no live plugin slot on track %q", track))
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
		mgr.edits[track]++
		s.previewUpdated(w, mgr, track, "")

	case "bypass":
		if !mgr.bridge.SetBypass(track, req.Bypass) {
			studioPluginError(w, http.StatusNotFound, "slot_not_found", fmt.Sprintf("no live plugin slot on track %q", track))
			return
		}
		mgr.edits[track]++
		s.previewUpdated(w, mgr, track, "")

	case "note":
		if req.Note < 0 || req.Note > 127 || req.Velocity < 0 || req.Velocity > 127 {
			studioPluginError(w, http.StatusBadRequest, "invalid_note", "note and velocity must be in 0..127")
			return
		}
		if !mgr.bridge.QueueNote(track, uint8(req.Note), uint8(req.Velocity), req.On, uint32(req.Note)+1) {
			studioPluginError(w, http.StatusNotFound, "slot_not_found", fmt.Sprintf("no live instrument slot on track %q", track))
			return
		}
		studioJSON(w, http.StatusOK, map[string]any{
			"schema":     pluginPreviewSchema,
			"ok":         true,
			"live_slots": s.studioLiveSlotViews(mgr),
		})

	case "restart":
		slot, _, ok := mgr.bridge.Slot(track)
		if !ok {
			studioPluginError(w, http.StatusNotFound, "slot_not_found", fmt.Sprintf("no live plugin slot on track %q", track))
			return
		}
		if err := slot.Restart(r.Context()); err != nil {
			studioPluginError(w, http.StatusServiceUnavailable, "worker_crashed", err.Error())
			return
		}
		mgr.bridge.ClearLastError(track)
		mgr.edits[track]++
		s.previewUpdated(w, mgr, track, "")

	default:
		studioPluginError(w, http.StatusBadRequest, "invalid_action", fmt.Sprintf("unknown preview action %q", req.Action))
	}
}

// Build and restore every stage before replacing the track's running slot.
// The first return value is a warning on success or a refusal code on failure.
func (s *studio) openLiveRack(ctx context.Context, mgr *studioPluginManager, track string, req pluginPreviewRequest, preset *pluginPreset, pin string) (string, error) {
	insp, err := claphost.Inspect("", req.Plugin, req.ID)
	if err != nil {
		return "inspect_failed", err
	}
	if pin != "" && insp.PluginSHA256 != pin {
		return "plugin_changed", errRackChanged
	}
	chosenID := req.ID
	if chosenID == "" {
		chosenID = insp.PluginID
	}
	modeStr := strings.ToLower(strings.TrimSpace(req.Mode))
	if chosenID == "" && pin != "" && len(insp.Plugins) > 1 {
		return "class_required", fmt.Errorf("choose a plugin_id from inspect_plugin")
	}
	if chosenID == "" {
		want := "instrument"
		if modeStr == "effect" {
			want = "audio-effect"
		}
		chosenID, err = claphost.ChoosePlugin(insp.Plugins, want)
		if err != nil {
			return "inspect_failed", err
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
		return "inspect_failed", fmt.Errorf("plugin ID %q not found", chosenID)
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

	if pin != "" && preset == nil {
		feature := "instrument"
		if mode == liveplay.CLAPModeEffect {
			feature = "audio-effect"
		}
		if !slices.Contains(desc.Features, feature) {
			return "wrong_mode", fmt.Errorf("select a compatible plugin mode")
		}
	}
	rate := s.pluginRate()

	slot, err := clap.OpenSlot(ctx, clap.SlotConfig{
		ExpectedSHA256:        pin,
		PluginPath:            req.Plugin,
		PluginID:              chosenID,
		SampleRate:            rate,
		MaxFrames:             512,
		Async:                 true,
		PipelineBlocks:        4,
		PipelineLatencyBlocks: 1,
	})
	if err != nil {
		return "preview_failed", err
	}
	if pin != "" && slot.Info().PluginSHA256 != pin {
		_ = slot.Close()
		return "plugin_changed", errRackChanged
	}
	if preset != nil {
		if err := preset.restore(ctx, slot); err != nil {
			_ = slot.Close()
			return "preset_failed", err
		}
	}
	for _, param := range req.Params {
		if err := slot.SetParam(param.ID, param.Value); err != nil {
			_ = slot.Close()
			return "invalid_param", err
		}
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
		return "preview_failed", err
	}
	mgr.mu.Lock()
	mgr.meta[track] = studioPluginSlotMetadata{Vendor: desc.Vendor, Version: desc.Version, Parameters: desc.Parameters}
	mgr.mu.Unlock()
	warning := s.recallBindings(mgr, track, -1)
	mgr.bindTransport(s.transport)
	mgr.ensureWatcher(s.transport)

	return warning, nil
}

func (s *studio) pluginRate() int {
	rate := claphost.SampleRate
	if s.transport != nil {
		s.transport.mu.Lock()
		if s.transport.sampleRate > 0 {
			rate = s.transport.sampleRate
		}
		s.transport.mu.Unlock()
	}
	return rate
}

func (s *studio) previewUpdated(w http.ResponseWriter, m *studioPluginManager, track, warning string) {
	result := map[string]any{"schema": pluginPreviewSchema, "live_slots": s.studioLiveSlotViews(m), "binding_warning": warning}
	s.checkpointRack(m, track, result)
	studioJSON(w, http.StatusOK, result)
}
