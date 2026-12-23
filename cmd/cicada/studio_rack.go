package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"

	"m31labs.dev/cicada/project"
)

func (s *studio) listRacks(m *studioPluginManager, track string, result map[string]any) {
	racks, err := s.sessionRacks(track)
	views := make([]rackSummary, 0, len(racks))
	for _, r := range racks {
		views = append(views, r.view(m))
	}
	result["saved_racks"] = views
	if err != nil {
		result["rack_error"] = err.Error()
	}
	for t, msg := range m.rackErrors {
		if track == "" || track == t {
			result["rack_error"] = t + ": " + msg
			break
		}
	}
}

func (s *studio) closeRack(m *studioPluginManager, track string) (*sessionRack, error) {
	resume := false
	rack, err := s.storeRack(m, track, &resume, "")
	if err != nil {
		return nil, err
	}
	m.bridge.Detach(track)
	m.mu.Lock()
	delete(m.meta, track)
	m.mu.Unlock()
	return rack, nil
}

func (s *studio) loadRack(ctx context.Context, m *studioPluginManager, r *sessionRack) (string, error) {
	preset := &pluginPreset{Schema: pluginPresetSchema, Mode: r.Mode, Stages: r.Stages}
	if err := preset.verify("saved rack"); err != nil {
		return "", fmt.Errorf("a plugin or state file has changed or is missing on track %s", r.Track)
	}
	head := r.Stages[0]
	req := pluginPreviewRequest{Plugin: head.Plugin, ID: head.ID, Mode: r.Mode, Bypass: head.Bypass}
	warning, err := s.openLiveRack(ctx, m, r.Track, req, preset, head.Pin)
	if err != nil {
		return "", fmt.Errorf("cannot reopen rack on %s (%s), check its plugins and state", r.Track, warning)
	}
	m.rackIDs[r.Track] = r.id()
	delete(m.rackErrors, r.Track)
	return warning, nil
}

// Only the local per-score resume choice can request startup. A project file
// never supplies a module path. A failed chain leaves other tracks playable.
func (s *studio) resumeRacks(ctx context.Context) {
	racks, _ := s.sessionRacks("")
	if !slices.ContainsFunc(racks, func(r *sessionRack) bool { return r.Resume }) {
		return
	}
	m := studioPluginsFor(s)
	m.editMu.Lock()
	defer m.editMu.Unlock()
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	p, err := compileStudioSource(s.path, data)
	if err != nil || p == nil {
		return
	}
	frozen := readFrozenTracksFromScore(data)
	for _, r := range racks {
		if !r.Resume {
			continue
		}
		if _, isFrozen := frozen[r.Track]; isFrozen || !rackTrack(p, r.Track) {
			continue
		}
		if _, _, ok := m.bridge.Slot(r.Track); ok {
			continue
		}
		if _, err := s.loadRack(ctx, m, r); err != nil {
			m.rackErrors[r.Track] = err.Error()
		}
	}
}

func rackTrack(p *project.Project, track string) bool {
	return p != nil && slices.ContainsFunc(p.Tracks, func(t project.Track) bool { return t.ID == track })
}

func (s *studio) rackCommand(w http.ResponseWriter, r *http.Request, req soundRequest) {
	m := studioPluginsFor(s)
	m.editMu.Lock()
	defer m.editMu.Unlock()
	if req.Track == "" {
		studioPluginError(w, 400, "usage", "supply a track from studio_status")
		return
	}
	source, err := os.ReadFile(s.path)
	if err != nil || studioRevision(source) != req.Revision {
		studioPluginError(w, 409, "revision_mismatch", "refresh the score before managing racks")
		return
	}
	saved, err := s.trackRack(req.Track)
	if err != nil {
		studioPluginError(w, 409, "rack_store", err.Error())
		return
	}
	if observed, ok := m.rackIDs[req.Track]; ok && observed != saved.id() {
		if _, _, active := m.bridge.Slot(req.Track); active {
			studioPluginError(w, 409, "rack_changed", errRackChanged.Error())
			return
		}
	}
	if req.RackID != saved.id() {
		studioPluginError(w, 409, "rack_changed", errRackChanged.Error())
		return
	}
	live, _, gen := m.bridge.SlotWithGeneration(req.Track)
	if gen != req.SlotGeneration {
		studioPluginError(w, 409, "slot_changed", "use the current slot_generation from rack")
		return
	}
	var warning string
	switch req.Action {
	case "load_plugin", "load_preset", "save_preset", "add_insert", "move_insert", "remove_insert", "set_param", "bypass", "restart":
		s.editRack(w, r, m, req, saved, source)
		return
	case "plan_import", "import_rack":
		if live != nil {
			studioPluginError(w, 409, "rack_conflict", "close the live rack before importing")
			return
		}
		p, err := compileStudioSource(s.path, source)
		_, frozen := readFrozenTracksFromScore(source)[req.Track]
		if err != nil || !rackTrack(p, req.Track) || frozen {
			studioPluginError(w, 422, "track_unavailable", "choose a valid unfrozen track")
			return
		}
		s.rackImport(w, r, m, req, saved, p)
		return
	case "export_rack":
		if live != nil {
			saved, err = s.storeRack(m, req.Track, nil, "")
			if err != nil {
				studioPluginError(w, 409, "rack_store", err.Error())
				return
			}
		}
		bindings, err := s.savedBindings()
		if err != nil {
			studioPluginError(w, 409, "binding_store", err.Error())
			return
		}
		doc, err := portableRack(saved, bindings)
		if err != nil {
			studioPluginError(w, 422, "rack_file", err.Error())
			return
		}
		sha, err := s.writeRackFile(req.Preset, req.Library, doc)
		if err != nil {
			studioPluginError(w, 422, "rack_file", err.Error())
			return
		}
		studioJSON(w, 200, map[string]any{"file": req.Preset + rackExtension, "library": req.Library, "sha256": sha, "rack": saved.view(m)})
		return
	case "forget_rack":
		if saved == nil || live != nil {
			studioPluginError(w, 409, "rack_conflict", "close the rack before forgetting its saved state")
			return
		}
		if _, err := s.storeRack(m, req.Track, nil, req.RackID); err != nil {
			studioPluginError(w, 409, "rack_store", err.Error())
			return
		}
		studioJSON(w, 200, map[string]any{"forgotten": req.RackID})
		return
	case "load_rack":
		if saved == nil || live != nil {
			studioPluginError(w, 409, "rack_conflict", "choose an offline saved rack")
			return
		}
		p, compileErr := compileStudioSource(s.path, source)
		_, frozen := readFrozenTracksFromScore(source)[req.Track]
		if compileErr != nil || !rackTrack(p, req.Track) || frozen {
			studioPluginError(w, 422, "track_unavailable", "choose a valid unfrozen track")
			return
		}
		warning, err = s.loadRack(r.Context(), m, saved)
	case "save_rack", "close_rack":
		if live == nil {
			studioPluginError(w, 409, "slot_changed", "open the rack before managing it")
			return
		}
		if req.Action == "close_rack" {
			saved, err = s.closeRack(m, req.Track)
		} else {
			saved, err = s.storeRack(m, req.Track, req.Resume, "")
		}
	}
	if err != nil {
		studioPluginError(w, 409, "rack_failed", err.Error())
		return
	}
	studioJSON(w, 200, map[string]any{"rack": saved.view(m), "binding_warning": warning})
}
