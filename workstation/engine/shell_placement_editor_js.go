//go:build js && wasm

package main

import (
	"net/url"
	"strconv"
	"syscall/js"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

// Studio gestures submit the same forms as the placement inspector. GoSX owns
// pending/error state and managed returns; no second save queue or polling
// workspace engine is mounted in the shell.
func bindShellPlacementEditor(host enginewasm.Context, root js.Value, fields *placementFields) func() {
	document := js.Global().Get("document")
	status := func(message string) {
		node := root.Call("querySelector", "[data-placement-edit-status]")
		if workspacePresent(node) && node.Get("textContent").String() != message {
			node.Set("textContent", message)
		}
	}
	// Browsing from the list never replaces a placement form. Leave
	// other editor drafts, pending actions and performance guards intact.
	placementBlocked := func(browsing bool) bool {
		reason := ""
		arrange := root.Call("querySelector", "#view-panel-arrange")
		switch {
		case !root.Get("isConnected").Bool(), workspaceAttr(root, "data-score-focused") == "true", !workspacePresent(arrange), arrange.Get("hidden").Bool():
			return true
		case nativeCapture.Get().State.Active != "":
			reason = "Finish recording before changing or opening placements."
		case workspacePresent(root.Call("querySelector", "[data-gosx-form-state=pending]")):
			reason = "Saving changes. Wait before editing another placement."
		case workspaceAttr(document.Get("documentElement"), "data-gosx-navigation-state") == "pending":
			reason = "Opening the workspace. Wait before editing a placement."
		case hasEngineUnsavedWork(), !browsing && controlsDirty(),
			browsing && editedControlsDiffer(root, "[data-edited]:not([data-placement-compact] [data-placement-inspector] *)"):
			reason = "Save or discard unsaved edits before changing or opening placements."
			heldLiveNotes.Range(func(_, check any) bool {
				if check.(func() bool)() {
					reason = "Release held notes before changing or opening placements."
					return false
				}
				return true
			})
		}
		if reason != "" {
			status(reason)
			return true
		}
		return false
	}
	blocked := func() bool { return placementBlocked(false) }
	// Both surfaces select by the same authored placement identity.
	u := &placementEditorUI{status: status, blocked: blocked, selectPlacement: func(block js.Value) { selectPlacement(root, block) }}
	u.owned = func(node js.Value) bool {
		return workspacePresent(node) && node.Get("closest").Type() == js.TypeFunction && root.Call("contains", node).Bool() && workspacePresent(node.Call("closest", "#view-panel-arrange"))
	}
	u.refresh = func(block js.Value) {
		if link := block.Call("querySelector", ".placement-select"); workspacePresent(link) {
			link.Call("click")
		}
	}
	placementLink := func(block js.Value) js.Value {
		if !workspacePresent(block) {
			return js.Undefined()
		}
		id := workspaceAttr(block, "data-placement-block")
		if inspector := placementInspector(root, id); workspacePresent(inspector) {
			return inspector.Call("querySelector", "[data-placement-open]")
		}
		return js.Undefined()
	}
	openPlacement := func(block js.Value, focusEditor bool) bool {
		link := placementLink(block)
		if !workspacePresent(link) {
			return false
		}
		if !blocked() {
			if control := block.Call("querySelector", ".placement-select"); workspacePresent(control) {
				markShellSelectionPending(root, control)
			}
			selectPlacement(root, block)
			root.Call("setAttribute", "data-phone-region", "detail")
			location := shellCurrentURL()
			params := location.Get("searchParams")
			if params.Call("get", "dock").String() != "clip" || params.Call("get", "region").String() != "detail" {
				params.Call("set", "dock", "clip")
				params.Call("set", "region", "detail")
				syncShellLocation(root, location)
			}
			_ = host.SetSignal("$dock", "clip")
			_ = host.SetSignal("$layout.detailOpen", true)
			if focusEditor {
				// GoSX focuses a managed navigation's fragment target. Keyboard
				// activation lands in the editor rather than the Arrange pane.
				destination := js.Global().Get("URL").New(link.Get("href"))
				destination.Set("hash", "patterns")
				link.Set("href", destination.Get("href"))
			}
			link.Call("click")
		}
		return true
	}
	u.open = func(block js.Value) bool { return openPlacement(block, false) }
	u.placementEdit = func(block js.Value, field string, value int64) {
		fields.withBlock(block, func() {
			if blocked() {
				return
			}
			id := workspaceAttr(block, "data-placement-block")
			if inspector := placementInspector(root, id); workspacePresent(inspector) {
				form := inspector.Call("querySelector", "form")
				control := workspaceField(form, field)
				submit := form.Call("querySelector", "button[type=submit]")
				if !workspacePresent(control) || !workspacePresent(submit) {
					return
				}
				// A prior rejected form may retain its fields. Read untouched
				// values from the canonical block, not that rejected draft.
				for name, canonical := range map[string]string{
					"track":   workspaceAttr(block, "data-placement-track"),
					"content": workspaceAttr(block, "data-placement-content"),
					"at":      workspaceAttr(block, "data-placement-at") + "ticks",
					"length":  workspaceAttr(block, "data-placement-length") + "ticks",
				} {
					if input := workspaceField(form, name); workspacePresent(input) {
						input.Set("value", canonical)
					}
				}
				control.Set("value", strconv.FormatInt(value, 10)+"ticks")
				focusControl := ".placement-select"
				if active := document.Get("activeElement"); workspacePresent(active) && active.Call("hasAttribute", "data-placement-resize").Bool() {
					focusControl = "[data-placement-resize]"
				}
				js.Global().Set(placementFocusKey, map[string]any{"id": id, "control": focusControl, "field": "data-placement-" + field, "value": strconv.FormatInt(value, 10)})
				status("Saving " + id + "…")
				form.Call("requestSubmit", submit)
				return
			}
		})
	}
	u.placementCopy = func(block js.Value, at int64) {
		fields.withBlock(block, func() {
			if blocked() {
				return
			}
			form, button, name := placementCopyForm(root, block)
			if name == "" {
				return
			}
			workspaceField(form, "newName").Set("value", name)
			workspaceField(form, "at").Set("value", strconv.FormatInt(at, 10)+"ticks")
			workspaceField(form, "__gosx_return_to").Set("value", placementCopyReturn(name))
			js.Global().Set(placementFocusKey, map[string]any{"id": name, "control": ".placement-select", "field": "data-placement-at", "value": strconv.FormatInt(at, 10)})
			status("Saving copy of " + workspaceAttr(block, "data-placement-block") + "…")
			form.Call("requestSubmit", button)
		})
	}
	u.placementClipEdit = func(block js.Value, fadeIn, fadeOut int64, gainDB float64) {
		fields.withBlock(block, func() {
			if blocked() {
				return
			}
			form := findClipSettingsForm(root, block)
			if !workspacePresent(form) {
				return
			}
			submit := form.Call("querySelector", "button[type=submit]")
			if !workspacePresent(submit) {
				return
			}
			for name, canonical := range map[string]string{
				"start":   workspaceAttr(block, "data-clip-start"),
				"end":     workspaceAttr(block, "data-clip-end"),
				"fadeIn":  strconv.FormatInt(fadeIn, 10),
				"fadeOut": strconv.FormatInt(fadeOut, 10),
				"gainDB":  strconv.FormatFloat(gainDB, 'f', -1, 64),
			} {
				if input := workspaceField(form, name); workspacePresent(input) {
					input.Set("value", canonical)
				}
			}
			id := workspaceAttr(block, "data-placement-block")
			clipName := workspaceAttr(block, "data-clip-name")
			focusControl := ".placement-select"
			if active := document.Get("activeElement"); workspacePresent(active) && active.Call("hasAttribute", "data-clip-handle").Bool() {
				focusControl = `[data-clip-handle="` + workspaceAttr(active, "data-clip-handle") + `"]`
			}
			js.Global().Set(placementFocusKey, map[string]any{"id": id, "control": focusControl, "field": "data-clip-name", "value": clipName})
			status("Saving " + clipName + "…")
			form.Call("requestSubmit", submit)
		})
	}
	var bindings []workspaceEvent
	listenTo := func(target js.Value, name string, fn func(js.Value)) {
		callback := js.FuncOf(func(_ js.Value, args []js.Value) any {
			if root.Get("isConnected").Bool() && len(args) > 0 {
				fn(args[0])
			}
			return nil
		})
		target.Call("addEventListener", name, callback, true)
		bindings = append(bindings, workspaceEvent{target, name, callback})
	}
	listen := func(name string, fn func(js.Value)) { listenTo(document, name, fn) }
	var browser placementBrowser
	listen("input", func(event js.Value) {
		target := event.Get("target")
		if u.owned(target) && domHas(target, "data-placement-filter") {
			browser.show(target.Call("closest", ".placement-list"), 0)
		}
	})
	listen("toggle", func(event js.Value) {
		inspector := event.Get("target")
		if u.owned(inspector) && inspector.Get("open").Truthy() && inspector.Call("matches", ".placement-list").Bool() {
			browser.show(inspector, 0)
		}
		if workspaceAttr(inspector, "data-placement-inspector") != "" && inspector.Get("open").Bool() && u.owned(inspector) && workspacePresent(deferredPlacement(inspector)) {
			go fields.load(inspector)
		}
	})
	listen("pointerdown", func(event js.Value) {
		fields.intent.Add(1)
		// A later pointer action belongs to the user, even while a save waits.
		js.Global().Set(placementFocusKey, js.Undefined())
		u.placementPointerDown(event)
	})
	listen("keyup", u.placementKeyUp)
	listen("pointermove", u.placementPointerMove)
	listen("pointerup", u.placementPointerUp)
	listen("pointercancel", u.placementPointerCancel)
	listen("lostpointercapture", u.placementPointerCancel)
	listen("keydown", func(event js.Value) {
		fields.intent.Add(1)
		if event.Get("key").String() == "Tab" {
			js.Global().Set(placementFocusKey, js.Undefined())
		}
		target := event.Get("target")
		if event.Get("key").String() == "Enter" && !event.Get("ctrlKey").Bool() && !event.Get("metaKey").Bool() && !event.Get("altKey").Bool() && !event.Get("shiftKey").Bool() && workspacePresent(target) && target.Get("closest").Type() == js.TypeFunction {
			control := target.Call("closest", ".placement-select")
			if workspacePresent(control) && u.owned(control) {
				block := control.Call("closest", "[data-placement-block]")
				if workspacePresent(placementLink(block)) {
					workspaceStop(event)
					openPlacement(block, true)
					return
				}
				if blocked() {
					workspaceStop(event)
					return
				}
			}
		}
		u.placementKeyDown(event)
	})
	listen("focusin", func(event js.Value) {
		pending := js.Global().Get(placementFocusKey)
		target := event.Get("target")
		if !workspacePresent(pending) || !workspacePresent(target) || workspaceAttr(target, "id") == "studio-center" {
			return
		}
		if target.Get("closest").Type() != js.TypeFunction || workspaceAttr(target.Call("closest", "[data-placement-block]"), "data-placement-block") != workspaceString(pending, "id") {
			js.Global().Set(placementFocusKey, js.Undefined())
		}
	})
	listen("gosx:form:result", func(event js.Value) {
		detail := event.Get("detail")
		if !workspacePresent(detail) {
			return
		}
		action, err := url.Parse(workspaceString(detail, "action"))
		if err == nil && (action.Path == "/__actions/arrange" || action.Path == "/__actions/clip") && detail.Get("ok").Type() == js.TypeBoolean && !detail.Get("ok").Bool() {
			js.Global().Set(placementFocusKey, js.Undefined())
		}
	})
	listen("click", func(event js.Value) {
		u.placementViewChanged(event)
		target := event.Get("target")
		if u.owned(target) {
			if step := workspaceAttr(target, "data-placement-page"); step != "" {
				workspaceStop(event)
				direction := 1
				if step == "previous" {
					direction = -1
				}
				browser.show(target.Call("closest", ".placement-list"), direction)
				return
			}
			if id := workspaceAttr(target, "data-placement-choose"); id != "" {
				workspaceStop(event)
				if block := placementBlockFor(root, id); workspacePresent(block) && !placementBlocked(true) {
					selectPlacement(root, block)
					inspector := placementInspector(root, id)
					if !workspacePresent(inspector) {
						status(missingPlacement)
						return
					}
					summary := inspector.Call("querySelector", "summary")
					summary.Call("focus", map[string]any{"preventScroll": true})
					summary.Call("scrollIntoView", map[string]any{"block": "start", "inline": "nearest"})
				}
				return
			}
		}
		if u.dragClick && workspacePresent(target) && target.Get("closest").Type() == js.TypeFunction && workspacePresent(target.Call("closest", "[data-placement-block]")) {
			u.dragClick = false
			workspaceStop(event)
			return
		}
	})
	listen("change", u.placementViewChanged)
	listen("visibilitychange", u.placementViewportChanged)
	listenTo(js.Global(), "blur", func(event js.Value) {
		fields.intent.Add(1)
		u.placementViewportChanged(event)
	})
	listenTo(js.Global(), "resize", u.placementViewportChanged)
	listen("gosx:navigate", func(js.Value) {
		fields.intent.Add(1)
		u.clearPlacementDrag()
		restorePlacementFocus(root)
	})
	root.Call("setAttribute", "data-shell-placement-editor", "ready")
	restorePlacementFocus(root)
	return func() {
		u.clearPlacementDrag()
		for _, b := range bindings {
			b.target.Call("removeEventListener", b.name, b.callback, true)
			b.callback.Release()
		}
		root.Call("removeAttribute", "data-shell-placement-editor")
	}
}

// A managed save disposes this engine before it moves focus to MAIN, then
// mounts a new engine after gosx:navigate. Keep only a data descriptor on the
// window across that handoff. A hard reload clears it; later pointer/Tab intent,
// a rejected action, or the destination consumes it without retaining callbacks.
const placementFocusKey = "__cicadaPlacementFocus"

func restorePlacementFocus(root js.Value) {
	pending := js.Global().Get(placementFocusKey)
	if !workspacePresent(pending) {
		return
	}
	document := js.Global().Get("document")
	id := workspaceString(pending, "id")
	active := document.Get("activeElement")
	if workspacePresent(active) && !active.Equal(document.Get("body")) && workspaceAttr(active, "id") != "studio-center" {
		if active.Get("closest").Type() == js.TypeFunction && workspaceAttr(active.Call("closest", "[data-placement-block]"), "data-placement-block") == id {
			return // Still focused before managed navigation's MAIN handoff.
		}
		js.Global().Set(placementFocusKey, js.Undefined())
		return // The user chose another control while this save was pending.
	}
	js.Global().Set(placementFocusKey, js.Undefined())
	arrange := root.Call("querySelector", "#view-panel-arrange")
	if !workspacePresent(arrange) || arrange.Get("hidden").Bool() {
		return
	}
	blocks := arrange.Call("querySelectorAll", "[data-placement-block][data-placement-selected=true]")
	for i := 0; i < blocks.Length(); i++ {
		block := blocks.Index(i)
		if workspaceAttr(block, "data-placement-block") == id && workspaceAttr(block, workspaceString(pending, "field")) == workspaceString(pending, "value") {
			block.Call("querySelector", workspaceString(pending, "control")).Call("focus", map[string]any{"preventScroll": true})
			return
		}
	}
}
