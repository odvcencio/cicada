package main

import (
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/host/claphost"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/project"
)

// Only already supervised devices appear here. Never return a path, state
// blob or an instruction to load a module through the agent bridge.
type soundStage struct {
	DisplayName string                   `json:"display_name"`
	Bypass      bool                     `json:"bypass"`
	Track       string                   `json:"track"`
	Generation  uint64                   `json:"slot_generation"`
	InsertID    uint64                   `json:"insert_id"`
	Name        string                   `json:"name"`
	Parameters  []claphost.ParameterInfo `json:"parameters"`
	Bindings    []clap.MacroBinding      `json:"bindings"`
	slot        *clap.Slot
	stage       int
	mode        string
	device      string
}

func hasSoundBindings(head *clap.Slot) bool {
	if len(head.MacroBindings()) > 0 {
		return true
	}
	for _, fx := range head.Inserts() {
		if len(fx.Slot.MacroBindings()) > 0 {
			return true
		}
	}
	return false
}

func soundStages(m *studioPluginManager, track string) []soundStage {
	var tracks []string
	status := m.bridge.Status()
	for id := range status {
		if track == "" || track == id {
			tracks = append(tracks, id)
		}
	}
	slices.Sort(tracks)
	out := []soundStage{}
	for _, id := range tracks {
		head, mode, generation := m.bridge.SlotWithGeneration(id)
		if head == nil {
			continue
		}
		m.mu.Lock()
		catalog := m.meta[id].Parameters
		m.mu.Unlock()
		stages := append([]clap.Insert{{Slot: head, Parameters: catalog, Name: status[id].PluginName, Bypass: status[id].Bypass}}, head.Inserts()...)
		for i, fx := range stages {
			slot := fx.Slot
			if slot.State() != clap.StateReady {
				continue
			}
			view := soundStage{DisplayName: fx.Name, Bypass: fx.Bypass, Track: id, Generation: generation, InsertID: fx.ID, Name: slot.Info().PluginID, Bindings: slot.MacroBindings(), slot: slot, stage: i, mode: mode.String(), device: deviceKey(head.Info(), slot.Info())}
			lanes := slot.Automation()
			for _, p := range fx.Parameters {
				b := clap.MacroBinding{ParamID: p.ID, Macro: "check", From: p.Min, To: p.Max, Curve: "linear"}
				if b.Validate(p) == nil && !slices.ContainsFunc(lanes, func(l claphost.AutomationLane) bool { return l.ParamID == p.ID }) {
					view.Parameters = append(view.Parameters, p)
				}
			}
			out = append(out, view)
		}
	}
	return out
}

func presetEndpoint(stage soundStage, name string) (map[uint32]float64, error) {
	preset, err := readPluginPreset(name)
	if err != nil {
		return nil, fmt.Errorf("cannot verify local plugin preset %q", name)
	}
	if stage.mode != preset.Mode || stage.stage >= len(preset.Stages) {
		return nil, fmt.Errorf("preset %q has a different plugin chain", name)
	}
	saved, info := preset.Stages[stage.stage], stage.slot.Info()
	if saved.Pin != info.PluginSHA256 || saved.ID != info.PluginID || saved.Plugin != info.PluginPath {
		return nil, fmt.Errorf("preset %q does not match this plugin and stage", name)
	}
	vals := map[uint32]float64{}
	for _, v := range saved.Snapshot {
		vals[v.ID] = v.Value
	}
	// Older presets only saved manual overrides.
	if len(saved.Snapshot) == 0 {
		for _, v := range saved.Params {
			if id, err := strconv.ParseUint(v.ID, 10, 32); err == nil {
				vals[uint32(id)] = v.Value
			}
		}
	}
	for _, l := range saved.Automation {
		delete(vals, l.ParamID)
	}
	return vals, nil
}

func hostedPair(stage soundStage, req soundRequest) ([]clap.MacroBinding, []string, error) {
	a, err := presetEndpoint(stage, req.PresetA)
	if err != nil {
		return nil, nil, err
	}
	b, err := presetEndpoint(stage, req.PresetB)
	if err != nil {
		return nil, nil, err
	}
	var routes []clap.MacroBinding
	var skipped []string
	for _, p := range stage.Parameters {
		x, okA := a[p.ID]
		y, okB := b[p.ID]
		r := clap.MacroBinding{Macro: req.Macro, From: x, To: y, ParamID: p.ID, Curve: "linear"}
		if !okA || !okB || r.Validate(p) != nil || slices.ContainsFunc(stage.Bindings, func(bound clap.MacroBinding) bool { return bound.ParamID == p.ID }) {
			skipped = append(skipped, p.Name)
			continue
		}
		routes = append(routes, r)
	}
	if len(routes) == 0 {
		return nil, skipped, fmt.Errorf("no shared, differing controls are available for these saved presets")
	}
	if len(routes)+len(stage.Bindings) > claphost.MaxAutomationLanes {
		return nil, skipped, fmt.Errorf("this pair would exceed %d controls on one device. Bind individual parameters instead", claphost.MaxAutomationLanes)
	}
	return routes, skipped, nil
}

func printMacro(p *project.Project, macro project.LiveMacro, b clap.MacroBinding) (claphost.AutomationLane, error) {
	lane := claphost.AutomationLane{ParamID: b.ParamID, Curve: "linear"}
	saved, ok := macroLane(p, macro.Name)
	if !ok || len(saved.Points) == 0 {
		return lane, fmt.Errorf("keep a macro recording or add its score curve before printing")
	}
	// Retain every original endpoint. Subdivide curved segments and preserve
	// jumps to one tick. Refuse over-budget lanes instead of truncating them.
	ticks := []int64{0}
	for i, pt := range saved.Points {
		last := ticks[len(ticks)-1]
		if pt.Tick <= last {
			continue
		}
		if i == 0 || pt.Shape == "step" {
			if pt.Tick > last+1 {
				ticks = append(ticks, pt.Tick-1)
			}
		} else if pt.Shape == "curve" || pt.Shape == "smooth" || b.Curve == "exp" {
			for j := int64(1); j < 16; j++ {
				at := last + (pt.Tick-last)*j/16
				if at > ticks[len(ticks)-1] {
					ticks = append(ticks, at)
				}
			}
		}
		ticks = append(ticks, pt.Tick)
		if len(ticks) > claphost.MaxAutomationPoints {
			return lane, fmt.Errorf("printing needs more than %d plugin points. Simplify the curve first", claphost.MaxAutomationPoints)
		}
	}
	for _, tick := range ticks {
		x, ok := project.AutomationValue(p, saved, tick)
		if !ok {
			x = macro.Default
		}
		lane.Points = append(lane.Points, claphost.AutomationPoint{Beat: float64(tick) / float64(seq.PPQ), Value: b.Value(x)})
	}
	return lane, nil
}

func (s *studio) soundPlugin(w http.ResponseWriter, req soundRequest) {
	m := studioPluginsFor(s)
	m.editMu.Lock()
	defer m.editMu.Unlock()
	stages := soundStages(m, req.Track)
	if req.Action == "rack" {
		presets, _ := presetNames()
		for i := range stages {
			stages[i].Parameters = livePluginParameters(stages[i].slot, stages[i].Parameters)
		}
		saved, err := s.bindingViews(stages, req.Track)
		result := map[string]any{"stages": stages, "presets": presets, "saved_bindings": saved}
		s.listRacks(m, req.Track, result)
		if err != nil {
			result["binding_error"] = err.Error()
		}
		studioJSON(w, 200, result)
		return
	}
	if req.Action == "restore_binding" || req.Action == "forget" {
		s.manageBinding(w, m, stages, req)
		return
	}
	idx := slices.IndexFunc(stages, func(st soundStage) bool {
		return req.Track == st.Track && req.SlotGeneration != 0 && req.SlotGeneration == st.Generation && req.InsertID == st.InsertID
	})
	if idx < 0 {
		studioPluginError(w, 409, "slot_changed", "choose a current track, slot_generation and insert_id from rack")
		return
	}
	st := stages[idx]
	if req.Action == "unbind" {
		binding, err := selectedBinding(st, req)
		if err == nil {
			err = s.releaseAndForget(st, binding, nil)
		}
		if err != nil {
			studioPluginError(w, 422, "invalid_binding", err.Error())
			return
		}
		m.edits[req.Track]++
		studioJSON(w, 200, map[string]any{"released": true})
		return
	}
	source, err := os.ReadFile(s.path)
	if err != nil || studioRevision(source) != req.Revision {
		studioPluginError(w, 409, "revision_mismatch", "refresh the score before binding a macro")
		return
	}
	p, err := compileStudioSource(s.path, source)
	if err != nil || p == nil || p.Live == nil || !slices.ContainsFunc(p.Tracks, func(t project.Track) bool { return t.ID == st.Track }) {
		studioPluginError(w, 422, "invalid_score", "choose a track and a macro from the saved score")
		return
	}
	i := slices.IndexFunc(p.Live.Macros, func(m project.LiveMacro) bool { return m.Name == req.Macro })
	if i < 0 {
		studioPluginError(w, 422, "unknown_macro", "choose a declared macro")
		return
	}
	if req.Action == "print" {
		binding, err := selectedBinding(st, req)
		var lane claphost.AutomationLane
		if err == nil {
			lane, err = printMacro(p, p.Live.Macros[i], binding)
		}
		if err == nil {
			err = s.releaseAndForget(st, binding, &lane)
		}
		if err != nil {
			studioPluginError(w, 422, "invalid_print", err.Error())
			return
		}
		m.edits[st.Track]++
		result := map[string]any{"automation": lane}
		s.checkpointRack(m, req.Track, result)
		studioJSON(w, 200, result)
		return
	}
	var routes []clap.MacroBinding
	var skipped []string
	if req.Action == "bind" {
		if req.ParamID == nil || req.From == nil || req.To == nil {
			studioPluginError(w, 400, "usage", "supply param_id, from and to")
			return
		}
		if req.Curve == "" {
			req.Curve = "linear"
		}
		routes = []clap.MacroBinding{{Macro: req.Macro, ParamID: *req.ParamID, From: *req.From, To: *req.To, Curve: req.Curve}}
	} else {
		routes, skipped, err = hostedPair(st, req)
	}
	if err == nil && req.Action != "plan_bind" {
		err = s.bindAndSave(st, routes)
		if err == nil {
			m.edits[st.Track]++
		}
	}
	if err != nil {
		studioPluginError(w, 422, "invalid_binding", err.Error())
		return
	}
	studioJSON(w, 200, map[string]any{"bindings": routes, "skipped": skipped, "applied": req.Action != "plan_bind", "persisted": req.Action != "plan_bind"})
}

func selectedBinding(st soundStage, req soundRequest) (clap.MacroBinding, error) {
	for _, b := range st.Bindings {
		if req.ParamID != nil && b.ParamID == *req.ParamID && b.Macro == req.Macro {
			return b, nil
		}
	}
	return clap.MacroBinding{}, fmt.Errorf("refresh the macro name and parameter ID from rack")
}
