//go:build js && wasm

package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"syscall/js"
	"time"
)

type liveInsert struct {
	Automation []pluginLane        `json:"automation"`
	ID         uint64              `json:"insert_id"`
	Name       string              `json:"plugin_name"`
	State      string              `json:"state"`
	LastError  string              `json:"last_error"`
	Bypass     bool                `json:"bypass"`
	Parameters []clapParameterInfo `json:"parameters"`
}

func (u *pluginsUI) focusedEffect() *liveInsert {
	if u.liveSlot != nil {
		for i := range u.liveSlot.Inserts {
			if fx := &u.liveSlot.Inserts[i]; fx.ID == u.insertID {
				return fx
			}
		}
	}
	return nil
}

func (u *pluginsUI) focusStage(btn js.Value) {
	id, err := strconv.ParseUint(workspaceAttr(btn, "data-insert-id"), 10, 64)
	if err != nil {
		return
	}
	u.mu.Lock()
	u.insertID = id
	u.mu.Unlock()
	u.renderControls()
	u.renderParams()
}

func (u *pluginsUI) renderChain(live *clapLiveSlot) {
	chain := u.rack.Call("querySelector", "[data-plugin-chain]")
	chain.Set("hidden", live == nil)
	u.rack.Call("querySelector", "[data-plugin-source]").Set("hidden", live != nil)
	u.rack.Call("querySelector", "[data-plugin-inserts]").Set("hidden", live == nil)
	fx := u.focusedEffect()
	if fx == nil {
		u.insertID = 0
	}
	if live == nil {
		return
	}
	doc := js.Global().Get("document")
	buttons := make([]any, 0, 1+len(live.Inserts))
	stage := func(id uint64, name string, bypass, crashed bool) {
		label := fmt.Sprintf("%02d  %s", len(buttons)+1, name)
		if crashed {
			label += " · stopped"
		} else if bypass {
			label += " · bypassed"
		}
		btn := createEl(doc, "button", label)
		btn.Set("type", "button")
		domSet(btn, "data-clap-action", "select-insert")
		domSet(btn, "data-insert-id", strconv.FormatUint(id, 10))
		domSet(btn, "aria-pressed", strconv.FormatBool(id == u.insertID))
		buttons = append(buttons, btn)
	}
	stage(0, live.PluginName, live.Bypass, live.State == "crashed")
	for _, item := range live.Inserts {
		stage(item.ID, item.Name, item.Bypass, item.State == "crashed")
	}
	chain.Call("replaceChildren", buttons...)
	u.rack.Call("querySelector", "[data-insert-actions]").Set("hidden", fx == nil)
	u.actionBtn("add-insert").Set("disabled", u.busy || len(live.Inserts) >= 8)
	if fx != nil {
		u.actionBtn("earlier").Set("disabled", live.Inserts[0].ID == fx.ID)
		u.actionBtn("later").Set("disabled", live.Inserts[len(live.Inserts)-1].ID == fx.ID)
		domSet(u.actionBtn("bypass-insert"), "aria-pressed", strconv.FormatBool(fx.Bypass))
		u.actionBtn("restart-insert").Set("hidden", fx.State != "crashed")
	}
}

func (u *pluginsUI) clearInsertClass() {
	u.field("insert-class").Set("hidden", true)
	u.field("insert-class").Call("replaceChildren")
}

func (u *pluginsUI) editChain(action string) {
	u.mu.Lock()
	if u.busy || u.liveSlot == nil {
		u.mu.Unlock()
		return
	}
	u.busy = true
	payload := map[string]any{"track": u.track, "slot_generation": u.liveSlot.Generation}
	fx := u.focusedEffect()
	if fx != nil && action != "add-insert" {
		payload["insert_id"] = fx.ID
	}
	u.mu.Unlock()
	u.renderControls()
	defer func() {
		u.mu.Lock()
		u.busy = false
		u.mu.Unlock()
		u.renderControls()
	}()
	switch action {
	case "add-insert":
		path := u.field("insert").Get("value").String()
		if path == "custom" {
			path = u.field("insert-path").Get("value").String()
		}
		if path == "" {
			u.setStatus("Choose an effect or enter its path.", true)
			return
		}
		id := u.field("insert-class").Get("value").String()
		if id == "" {
			u.setStatus("Checking the effect…", false)
			status, body, err := u.postJSON("/api/plugins/inspect", map[string]string{"plugin": path}, 20*time.Second)
			var inspection clapInspectResponse
			if err != nil || status != statusOK || json.Unmarshal(body, &inspection) != nil || len(inspection.Plugins) == 0 {
				u.setStatus(decodeAPIError(body, "Could not inspect this effect."), true)
				return
			}
			if len(inspection.Plugins) > 1 {
				choices := [][2]string{{"", "Choose an effect…"}}
				for _, desc := range inspection.Plugins {
					choices = append(choices, [2]string{desc.ID, desc.Name})
				}
				setSelectOptions(u.field("insert-class"), choices, "", "")
				u.field("insert-class").Set("hidden", false)
				u.setStatus("Choose an effect from the bundle and click Add effect.", false)
				return
			}
			id = inspection.Plugins[0].ID
		}
		payload["action"], payload["plugin"], payload["id"] = "add_insert", path, id
	case "earlier", "later":
		step := -1
		if action == "later" {
			step = 1
		}
		payload["action"], payload["step"] = "move_insert", step
	case "remove-insert":
		payload["action"] = "remove_insert"
	case "bypass-insert":
		if fx == nil {
			return
		}
		payload["action"], payload["bypass"] = "bypass", !fx.Bypass
	case "restart-insert":
		payload["action"] = "restart"
	}
	status, body, err := u.postJSON("/api/plugins/preview", payload, 20*time.Second)
	var reply clapStateResponse
	if err != nil || status != statusOK || json.Unmarshal(body, &reply) != nil {
		u.setStatus(decodeAPIError(body, "The effect chain could not be updated."), true)
		return
	}
	live, ok := reply.LiveSlots[u.track]
	if !ok {
		u.setStatus("The preview has stopped. Refresh the rack.", true)
		return
	}
	u.mu.Lock()
	if u.liveSlot == nil || u.liveSlot.Generation != live.Generation {
		u.mu.Unlock()
		return
	}
	u.liveSlot = &live
	u.params = live.Parameters
	if action == "add-insert" && len(live.Inserts) > 0 {
		u.insertID = live.Inserts[len(live.Inserts)-1].ID
	}
	if action == "remove-insert" {
		u.insertID = 0
	}
	u.mu.Unlock()
	if action == "add-insert" {
		u.field("insert").Set("value", "")
		u.field("insert-path").Set("hidden", true)
		u.clearInsertClass()
	}
	u.renderParams()
	count, noun := live.enabledInserts(), "inserts"
	if count == 1 {
		noun = "insert"
	}
	u.setStatus(fmt.Sprintf("%s · %d active %s · %d frames of plugin latency", u.track, count, noun, live.Latency), false)
}

func (l *clapLiveSlot) enabledInserts() int {
	active := 0
	for _, fx := range l.Inserts {
		if !fx.Bypass && fx.State == "ready" {
			active++
		}
	}
	return active
}

func (u *pluginsUI) renderPresetOptions(selected string) {
	options := make([][2]string, 0, len(u.presets))
	for _, name := range u.presets {
		options = append(options, [2]string{name, name})
	}
	if selected == "" && len(options) > 0 {
		selected = options[0][0]
	}
	setSelectOptions(u.field("preset"), options, selected, "")
}

func (u *pluginsUI) presetAction(action string) {
	saving := action == "save-preset"
	field, op := "preset", "load_preset"
	if saving {
		field, op = "preset-name", "save_preset"
	}
	name := u.field(field).Get("value").String()
	if name == "" {
		u.setStatus("Enter or select a preset name.", true)
		return
	}
	u.mu.Lock()
	if u.busy || len(u.pending) > 0 {
		u.mu.Unlock()
		return
	}
	u.busy = true
	payload := map[string]any{"action": op, "track": u.track, "preset": name}
	if u.liveSlot != nil {
		payload["slot_generation"] = u.liveSlot.Generation
	}
	u.mu.Unlock()
	u.renderControls()
	defer func() {
		u.mu.Lock()
		u.busy = false
		u.mu.Unlock()
		u.renderControls()
	}()
	if saving {
		u.setStatus("Saving "+name+"…", false)
	} else {
		u.setStatus("Opening "+name+"…", false)
	}
	status, body, err := u.postJSON("/api/plugins/preview", payload, 45*time.Second)
	if u.closed.Load() {
		return
	}
	if err != nil || status != statusOK {
		u.setStatus(decodeAPIError(body, "Could not access this preset."), true)
		return
	}
	var reply clapStateResponse
	if err := json.Unmarshal(body, &reply); err != nil {
		u.setStatus("Invalid preset response.", true)
		return
	}
	if saving {
		u.presets = reply.Presets
		u.renderPresetOptions(name)
		u.field("preset-name").Set("value", "")
		u.setStatus("Saved "+name+" in local presets.", false)
		return
	}
	live, ok := reply.LiveSlots[u.track]
	if !ok {
		u.setStatus("No preview opened for this preset.", true)
		return
	}
	u.mu.Lock()
	u.liveSlot = &live
	u.insertID = 0
	u.paramValues = make(map[uint32]float64)
	u.params = live.Parameters
	u.selectedID, u.selectedPath, u.mode = live.PluginID, live.Plugin, live.Mode
	u.mu.Unlock()
	u.field("custom-path").Set("value", "")
	u.rack.Call("querySelector", "[data-plugin-classes]").Set("hidden", true)
	u.renderPluginOptions()
	u.renderParams()
	u.setStatus("Loaded "+name+" on "+u.track+".", false)
}
