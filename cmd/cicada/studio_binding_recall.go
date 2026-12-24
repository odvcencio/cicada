package main

import (
	"fmt"
	"net/http"
	"os"
	"slices"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/project"
)

// The public ID describes the saved mapping, independent of a running worker.
// Only a current slot generation and insert ID authorize changes to live audio.
type bindingView struct {
	savedBinding
	ID         string `json:"binding_id"`
	Status     string `json:"status"`
	Generation uint64 `json:"slot_generation,omitempty"`
	InsertID   uint64 `json:"insert_id,omitempty"`
}

func (st soundStage) target() bindingTarget {
	return bindingTarget{Track: st.Track, Mode: st.mode, Stage: st.stage, PluginID: st.Name, Device: st.device}
}

func (s *studio) bindingProject() *project.Project {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return nil
	}
	p, err := compileStudioSource(s.path, data)
	if err != nil {
		return nil
	}
	return p
}

func (b savedBinding) status(st soundStage, p *project.Project) string {
	for _, current := range st.Bindings {
		if current.ParamID == b.ParamID {
			if sameRoute(current, b.MacroBinding) {
				return "active"
			}
			return "control_in_use"
		}
	}
	if p == nil || !slices.ContainsFunc(p.Tracks, func(t project.Track) bool { return t.ID == b.Track }) {
		return "track_unavailable"
	}
	if p.Live == nil || !slices.ContainsFunc(p.Live.Macros, func(m project.LiveMacro) bool { return m.Name == b.Macro }) {
		return "macro_missing"
	}
	for _, lane := range st.slot.Automation() {
		if lane.ParamID == b.ParamID {
			return "automated"
		}
	}
	for _, param := range st.Parameters {
		if param.ID == b.ParamID && param.Name == b.Parameter && b.Validate(param) == nil {
			return "ready"
		}
	}
	return "parameter_unavailable"
}

func (s *studio) bindingViews(stages []soundStage, track string) ([]bindingView, error) {
	d, err := s.savedBindings()
	if err != nil {
		return nil, err
	}
	views := []bindingView{}
	var p *project.Project
	if len(d.Entries) > 0 && len(stages) > 0 {
		p = s.bindingProject()
	}
	for _, b := range d.Entries {
		if track != "" && b.Track != track {
			continue
		}
		view := bindingView{savedBinding: b, ID: b.id(), Status: "offline"}
		for _, st := range stages {
			if st.Track != b.Track || st.stage != b.Stage {
				continue
			}
			if st.target() != b.bindingTarget {
				view.Status = "device_changed"
				break
			}
			view.Status = b.status(st, p)
			view.Generation, view.InsertID = st.Generation, st.InsertID
			break
		}
		views = append(views, view)
	}
	return views, nil
}

// Called only after a user explicitly opens a preview or adds a device. Read
// the active score, never the last playable fallback after a failed edit.
func (s *studio) recallBindings(m *studioPluginManager, track string, onlyStage int) string {
	d, err := s.savedBindings()
	if err != nil {
		return err.Error()
	}
	if !slices.ContainsFunc(d.Entries, func(b savedBinding) bool { return b.Track == track }) {
		return ""
	}
	p := s.bindingProject()
	warning := ""
	for _, st := range soundStages(m, track) {
		if onlyStage >= 0 && onlyStage != st.stage {
			continue
		}
		for _, b := range d.Entries {
			if b.bindingTarget != st.target() || b.status(st, p) != "ready" {
				continue
			}
			if err := st.slot.BindMacros([]clap.MacroBinding{b.MacroBinding}, st.Parameters); err != nil {
				warning = "A saved control could not be restored. Check the hosted plugin macros."
				continue
			}
			m.edits[track]++
		}
	}
	return warning
}

func (s *studio) manageBinding(w http.ResponseWriter, m *studioPluginManager, stages []soundStage, req soundRequest) {
	if req.BindingID == "" || req.Track == "" {
		studioPluginError(w, 400, "usage", "supply track and binding_id from rack")
		return
	}
	if req.Action == "forget" {
		err := s.changeBindings(func(d *bindingStore) error {
			for i, b := range d.Entries {
				if b.Track != req.Track || b.id() != req.BindingID {
					continue
				}
				for _, st := range stages {
					if st.target() == b.bindingTarget && b.status(st, nil) == "active" {
						return fmt.Errorf("use unbind with the running device to release an active binding")
					}
				}
				d.Entries = slices.Delete(d.Entries, i, i+1)
				return nil
			}
			return fmt.Errorf("refresh the saved bindings for this track")
		}, nil)
		if err != nil {
			studioPluginError(w, 409, "binding_conflict", err.Error())
			return
		}
		studioJSON(w, 200, map[string]any{"forgotten": req.BindingID})
		return
	}
	data, err := os.ReadFile(s.path)
	if err != nil || studioRevision(data) != req.Revision {
		studioPluginError(w, 409, "revision_mismatch", "refresh the score before restoring a binding")
		return
	}
	p, err := compileStudioSource(s.path, data)
	if err != nil {
		studioPluginError(w, 422, "invalid_score", "repair the score before restoring a binding")
		return
	}
	d, err := s.savedBindings()
	if err != nil {
		studioPluginError(w, 409, "binding_store", err.Error())
		return
	}
	for _, b := range d.Entries {
		if b.Track != req.Track || b.id() != req.BindingID {
			continue
		}
		for _, st := range stages {
			if st.Generation != req.SlotGeneration || st.InsertID != req.InsertID || st.target() != b.bindingTarget {
				continue
			}
			status := b.status(st, p)
			if status == "ready" {
				if err := st.slot.BindMacros([]clap.MacroBinding{b.MacroBinding}, st.Parameters); err != nil {
					studioPluginError(w, 422, "invalid_binding", err.Error())
					return
				}
				m.edits[st.Track]++
			} else if status != "active" {
				studioPluginError(w, 409, "binding_conflict", "cannot restore binding: "+status)
				return
			}
			studioJSON(w, 200, map[string]any{"restored": req.BindingID})
			return
		}
	}
	studioPluginError(w, 409, "slot_changed", "refresh the binding and running device from rack")
}

// Follow insert moves by the current instance ID. On removal, drop only the
// removed device's routes and renumber the surviving devices together.
func (s *studio) editBoundInsert(m *studioPluginManager, req pluginPreviewRequest, updateInsert func() error) error {
	stages := soundStages(m, req.Track)
	at := slices.IndexFunc(stages, func(st soundStage) bool { return st.InsertID == req.InsertID })
	if at < 0 || req.InsertID == 0 {
		return updateInsert()
	}
	pos := stages[at].stage
	return s.changeBindings(func(d *bindingStore) error {
		kept := d.Entries[:0]
		for _, entry := range d.Entries {
			if slices.ContainsFunc(stages, func(st soundStage) bool { return st.target() == entry.bindingTarget }) {
				if req.Action == "remove_insert" {
					if entry.Stage == pos {
						continue
					}
					if entry.Stage > pos {
						entry.Stage--
					}
				} else if entry.Stage == pos {
					entry.Stage += req.Step
				} else if entry.Stage == pos+req.Step {
					entry.Stage -= req.Step
				}
			}
			kept = append(kept, entry)
		}
		d.Entries = kept
		return nil
	}, updateInsert)
}
