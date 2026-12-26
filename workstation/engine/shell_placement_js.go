//go:build js && wasm

package main

import (
	"context"
	"syscall/js"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

// Focused editors and other engines retain their keys, including Delete in
// the piano roll.
func placementCommandArrange(root js.Value) js.Value {
	if !workspacePresent(root) || !root.Get("isConnected").Bool() || workspaceAttr(root, "data-score-focused") == "true" || nativeCapture.Get().State.Active != "" {
		return js.Undefined()
	}
	arrange := root.Call("querySelector", "#view-panel-arrange")
	if !workspacePresent(arrange) || arrange.Get("hidden").Bool() || workspacePresent(arrange.Call("querySelector", "[data-placement-dragging]")) || hasUnsavedWork() {
		return js.Undefined()
	}
	active := js.Global().Get("document").Get("activeElement")
	if workspacePresent(active) && active.Get("closest").Type() == js.TypeFunction && workspacePresent(active.Call("closest", "input:not([form=placement-selection-form]), textarea, select, [contenteditable]:not([contenteditable=false]), [role=textbox], .piano-roll, #studio-detail, #studio-browser, #studio-code, [role=dialog]")) {
		return js.Undefined()
	}
	return arrange
}

func selectedPlacementInspector(arrange js.Value) js.Value {
	if !workspacePresent(arrange) || workspacePresent(arrange.Call("querySelector", ".placement-selection[open]")) {
		return js.Undefined()
	}
	blocks := arrange.Call("querySelectorAll", "[data-placement-block][data-placement-selected=true]")
	if blocks.Length() != 1 {
		return js.Undefined()
	}
	id := workspaceAttr(blocks.Index(0), "data-placement-block")
	return placementInspector(arrange, id)
}

// Capture-phase updates run before GoSX matches commands. The When guard then
// leaves unrelated keyboard behavior untouched, rather than consuming a key
// and discovering afterward that there was no eligible placement.
func watchPlacementCommands(host enginewasm.Context, root js.Value) func() {
	document := js.Global().Get("document")
	initialized, selectionActive, groupActive := false, false, false
	update := func() {
		arrange := placementCommandArrange(root)
		selection := workspacePresent(selectedPlacementInspector(arrange))
		active := false
		if workspacePresent(arrange) {
			active = workspacePresent(arrange.Call("querySelector", ".placement-selection[open]")) &&
				workspacePresent(arrange.Call("querySelector", ".placement-pick input:checked"))
		}
		// Capture listeners also run for typing and focus changes elsewhere.
		// Avoid notifying the reactive runtime when these guards did not change.
		if !initialized || selection != selectionActive {
			_ = host.SetSignal("$placementSelectionActive", selection)
			selectionActive = selection
		}
		if !initialized || active != groupActive {
			_ = host.SetSignal("$placementGroupActive", active)
			groupActive = active
		}
		initialized = true
	}
	callback := js.FuncOf(func(js.Value, []js.Value) any { update(); return nil })
	for _, name := range []string{"focusin", "pointerdown", "keydown", "input", "change"} {
		document.Call("addEventListener", name, callback, true)
	}
	observer := js.Global().Get("MutationObserver").New(callback)
	if arrange := root.Call("querySelector", "#view-panel-arrange"); workspacePresent(arrange) {
		observer.Call("observe", arrange, map[string]any{"subtree": true, "attributes": true, "attributeFilter": []any{"hidden", "data-placement-selected", "data-placement-dragging"}})
	}
	update()
	return func() {
		observer.Call("disconnect")
		for _, name := range []string{"focusin", "pointerdown", "keydown", "input", "change"} {
			document.Call("removeEventListener", name, callback, true)
		}
		callback.Release()
	}
}

const placementNeeded = "This command needs one selected placement in the Arrange view, and no unsaved edits."

// submitPlacementCommand runs a keyboard command on the selected placement.
// A command that cannot run returns why, for the shell's status line.
func submitPlacementCommand(ctx context.Context, root js.Value, fields *placementFields, id string) string {
	inspector := selectedPlacementInspector(placementCommandArrange(root))
	if !workspacePresent(inspector) {
		return placementNeeded
	}
	if workspacePresent(deferredPlacement(inspector)) {
		intent := fields.intent.Load()
		if message := fields.load(inspector); message != "" {
			return message
		}
		if fields.intent.Load() != intent || !selectedPlacementInspector(placementCommandArrange(root)).Equal(inspector) {
			return "Placement command canceled because the selection or focus changed."
		}
	}
	var button js.Value
	switch id {
	case "edit.duplicate":
		button = inspector.Call("querySelector", "[data-placement-command=duplicate]")
	case "edit.split":
		form := inspector.Call("querySelector", "form[action$='/__actions/split-placement']")
		if !workspacePresent(form) {
			return "The selected placement has no internal position to split."
		}
		if details := form.Call("closest", "details"); workspacePresent(details) {
			details.Set("open", true)
		}
		if picker := form.Call("querySelector", "select[name=at_tick]"); workspacePresent(picker) && picker.Get("value").String() == "" {
			if value := middleSplitBoundaryValue(picker); value != "" {
				picker.Set("value", value)
			} else {
				return "The selected placement has no internal position to split."
			}
		}
		button = form.Call("querySelector", "button[type=submit]")
	case "edit.delete":
		if root.Call("querySelectorAll", "#view-panel-arrange [data-placement-block]").Length() <= 1 {
			return "The song's only placement cannot be removed."
		}
		button = inspector.Call("querySelector", "[data-placement-command=delete]")
	case "transport.loop":
		var state struct {
			Listening *struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
				Loop bool   `json:"loop"`
			} `json:"listening"`
		}
		if !readNativeProjection(ctx, "/api/transport", &state) {
			return "Loop did not start: Studio did not answer. Try again."
		}
		// Recheck after the request. Managed navigation may have rendered the
		// inspector again (same placement: use the new one) or changed the
		// selection, form revision, or focused editor in the meantime.
		name := workspaceAttr(inspector, "data-placement-inspector")
		if inspector = selectedPlacementInspector(placementCommandArrange(root)); workspaceAttr(inspector, "data-placement-inspector") != name {
			return "Loop did not start: the selection changed while it was starting."
		}
		if state.Listening != nil && state.Listening.Kind == "placement" && state.Listening.Name == workspaceAttr(inspector, "data-placement-inspector") && state.Listening.Loop {
			button = root.Call("querySelector", "#view-panel-arrange .session-listening button[name=action][value=stop]")
		} else {
			forms := inspector.Call("querySelectorAll", ".placement-listening form")
			for i := 0; i < forms.Length(); i++ {
				form := forms.Index(i)
				if workspaceFieldValue(form, "mode") == "context" && workspaceFieldValue(form, "loop") == "true" {
					button = form.Call("querySelector", "button[type=submit]")
					break
				}
			}
		}
	}
	if ctx.Err() != nil || !root.Get("isConnected").Bool() {
		return ""
	}
	if !workspacePresent(button) || button.Get("disabled").Bool() {
		return "That command is not available for this placement now."
	}
	if form := button.Call("closest", "form"); workspacePresent(form) && form.Get("isConnected").Bool() {
		form.Call("requestSubmit", button)
	}
	return ""
}

func middleSplitBoundaryValue(picker js.Value) string {
	options := picker.Get("options")
	length := options.Get("length").Int()
	candidates := make([]string, 0, length)
	for i := 0; i < length; i++ {
		if value := options.Index(i).Get("value").String(); value != "" {
			candidates = append(candidates, value)
		}
	}
	if len(candidates) == 0 {
		return ""
	}
	return candidates[len(candidates)/2]
}
