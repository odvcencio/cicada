package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/host/claphost"
)

type studioInsertView struct {
	Automation []claphost.AutomationLane `json:"automation,omitempty"`
	ID         uint64                    `json:"insert_id"`
	Name       string                    `json:"plugin_name"`
	Plugin     string                    `json:"plugin"`
	PluginID   string                    `json:"plugin_id"`
	Bypass     bool                      `json:"bypass"`
	State      string                    `json:"state"`
	LastError  string                    `json:"last_error,omitempty"`
	Latency    uint32                    `json:"latency_frames"`
	Parameters []claphost.ParameterInfo  `json:"parameters,omitempty"`
}

func livePluginParameters(slot *clap.Slot, catalog []claphost.ParameterInfo) []claphost.ParameterInfo {
	params := append([]claphost.ParameterInfo(nil), catalog...)
	if slot.State() != clap.StateReady {
		return params
	}
	values, err := slot.GetParams()
	if err != nil {
		return params
	}
	current := make(map[uint32]float64, len(values))
	for _, p := range values {
		current[p.ID] = p.Value
	}
	for i, p := range params {
		if value, ok := current[p.ID]; ok {
			params[i].Value = value
		}
	}
	return params
}

func liveInserts(head *clap.Slot) []studioInsertView {
	var views []studioInsertView
	for _, fx := range head.Inserts() {
		info := fx.Slot.Info()
		views = append(views, studioInsertView{
			ID: fx.ID, Name: fx.Name, Plugin: info.PluginPath, PluginID: info.PluginID, Bypass: fx.Bypass,
			State: fx.Slot.State().String(), LastError: fx.Slot.LastError(), Latency: info.LatencyFrames,
			Parameters: livePluginParameters(fx.Slot, fx.Parameters), Automation: fx.Slot.Automation(),
		})
	}
	return views
}

// The live chain is the authority for insert order and state. Never interpret
// file paths from a saved score as instructions to load executable code.
func captureInserts(head *clap.Slot) ([]claphost.Insert, error) {
	var captured []claphost.Insert
	for i, fx := range head.Inserts() {
		if fx.Bypass {
			continue
		}
		if fx.Slot.State() != clap.StateReady {
			return captured, fmt.Errorf("insert %d (%s) is unavailable. Restart or bypass it before freezing", i+1, fx.Name)
		}
		info := fx.Slot.Info()
		effect := claphost.Insert{Automation: fx.Slot.Automation(), PluginPath: info.PluginPath, PluginID: info.PluginID, PluginSHA256: info.PluginSHA256, Params: fx.Slot.Overrides()}
		if info.HasState {
			state, err := captureFreezeState(fx.Slot.SaveState)
			if err != nil {
				return captured, fmt.Errorf("insert %d (%s): %w", i+1, fx.Name, err)
			}
			effect.StatePath = state
		}
		captured = append(captured, effect)
	}
	return captured, nil
}

func removeInsertSnapshots(effects []claphost.Insert) {
	for _, effect := range effects {
		if effect.StatePath != "" {
			_ = os.Remove(effect.StatePath)
		}
	}
}

func mergePluginOverrides(cached, explicit []claphost.ParamOverride) []claphost.ParamOverride {
	provided := make(map[string]bool, len(explicit))
	for _, p := range explicit {
		provided[p.ID] = true
	}
	var merged []claphost.ParamOverride
	for _, p := range cached {
		if !provided[p.ID] {
			merged = append(merged, p)
		}
	}
	return append(merged, explicit...)
}

func inspectInsert(path, id string) (claphost.PluginDescriptor, error) {
	inspection, err := claphost.Inspect("", path, id)
	if err != nil {
		return claphost.PluginDescriptor{}, err
	}
	if inspection.PluginID == "" {
		return claphost.PluginDescriptor{}, fmt.Errorf("choose a plugin in this bundle before adding it")
	}
	for _, desc := range inspection.Plugins {
		if desc.ID != inspection.PluginID {
			continue
		}
		// Live responses don't need the thousands of hidden MIDI mappings
		// that some controllers expose.
		var visible []claphost.ParameterInfo
		for _, p := range desc.Parameters {
			if !p.Hidden {
				visible = append(visible, p)
			}
		}
		desc.Parameters = visible
		return desc, nil
	}
	return claphost.PluginDescriptor{}, fmt.Errorf("the selected effect is unavailable")
}

func changeInsert(ctx context.Context, head *clap.Slot, req pluginPreviewRequest) error {
	if req.Action == "add_insert" {
		desc, err := inspectInsert(req.Plugin, req.ID)
		if err != nil {
			return err
		}
		_, err = head.AddInsert(ctx, req.Plugin, desc, req.Params)
		return err
	}
	for _, fx := range head.Inserts() {
		if fx.ID != req.InsertID {
			continue
		}
		switch req.Action {
		case "remove_insert":
			return head.RemoveInsert(fx.ID)
		case "move_insert":
			return head.MoveInsert(fx.ID, req.Step)
		case "bypass":
			return head.BypassInsert(fx.ID, req.Bypass)
		case "set_param":
			return fx.Slot.SetParam(req.ParamID, req.Value)
		case "restart":
			return fx.Slot.Restart(ctx)
		default:
			return fmt.Errorf("invalid insert action %q", req.Action)
		}
	}
	return fmt.Errorf("insert %d is no longer on this track", req.InsertID)
}

// The preview edit lock guards both generation checks and instance lookup.
func (s *studio) pluginAutomationAction(w http.ResponseWriter, mgr *studioPluginManager, track string, req pluginPreviewRequest) {
	head, _, gen := mgr.bridge.SlotWithGeneration(track)
	if head == nil || gen != req.SlotGeneration || req.SlotGeneration == 0 {
		studioPluginError(w, http.StatusConflict, "slot_changed", "Refresh the rack and select a live plugin before editing automation.")
		return
	}
	target := head
	if req.InsertID != 0 {
		target = nil
		for _, fx := range head.Inserts() {
			if fx.ID == req.InsertID {
				target = fx.Slot
				break
			}
		}
		if target == nil {
			studioPluginError(w, http.StatusConflict, "slot_changed", "The selected effect has been removed.")
			return
		}
	}
	var err error
	if req.Action == "clear_automation" {
		err = target.ClearAutomation(req.ParamID)
	} else {
		err = target.SetAutomation(claphost.AutomationLane{ParamID: req.ParamID, Curve: req.Curve, Points: req.Points})
	}
	if err != nil {
		studioPluginError(w, http.StatusUnprocessableEntity, "invalid_automation", err.Error())
		return
	}
	mgr.edits[track]++
	studioJSON(w, http.StatusOK, map[string]any{"schema": pluginPreviewSchema, "live_slots": s.studioLiveSlotViews(mgr)})
}

func (s *studio) pluginInsertAction(w http.ResponseWriter, r *http.Request, mgr *studioPluginManager, req pluginPreviewRequest) {
	track := strings.TrimSpace(req.Track)
	head, _, _ := mgr.bridge.SlotWithGeneration(track)
	if head == nil {
		studioPluginError(w, http.StatusConflict, "slot_changed", "The preview changed. Refresh the plugin rack.")
		return
	}
	apply := func() error { return changeInsert(r.Context(), head, req) }
	var err error
	if req.Action == "move_insert" || req.Action == "remove_insert" {
		req.Track = track
		err = s.editBoundInsert(mgr, req, apply)
	} else {
		err = apply()
	}
	if err != nil {
		studioPluginError(w, http.StatusUnprocessableEntity, "insert_failed", err.Error())
		return
	}
	mgr.edits[track]++
	warning := ""
	if req.Action == "add_insert" {
		warning = s.recallBindings(mgr, track, len(head.Inserts()))
	}

	studioJSON(w, http.StatusOK, map[string]any{"binding_warning": warning, "schema": pluginPreviewSchema, "live_slots": s.studioLiveSlotViews(mgr)})
}
