//go:build js && wasm

package main

import (
	"sync"
	"syscall/js"

	"m31labs.dev/gosx/signal"
)

// A refresh never discards unsaved work. Each engine that holds work the
// server has not seen registers a check here (the Sampler's performance, Live's
// note takes, the automation editor's points). A check reads the engine's real
// state, so gestures, key edits and programmatic writes all count, and it turns
// false only when the service accepted the work or the user discarded it. The
// refresh asks this registry plus the edited-controls check below, and nothing
// else. An engine that holds unsaved work and does not register is a bug.
var unsavedWork sync.Map   // map[string]func() bool
var heldLiveNotes sync.Map // map[string]func() bool

// holdUnsavedWork registers an engine's check and returns its removal.
func holdUnsavedWork(name string, dirty func() bool) (release func()) {
	unsavedWork.Store(name, dirty)
	return func() { unsavedWork.Delete(name) }
}

// markEdited tags a control that received an input or change event. Engines
// also set control values when they mount, but they do that without an event, so
// only user edits and the engines' own draft gestures (a waveform boundary drag,
// a vocal punch, a full-song button) count. Those gestures dispatch a synthetic
// input event on purpose, so untrusted events count too.
func markEdited(event js.Value) {
	if target := event.Get("target"); target.Type() == js.TypeObject && target.Get("setAttribute").Type() == js.TypeFunction && !target.Call("hasAttribute", "data-studio-view-control").Bool() {
		target.Call("setAttribute", "data-edited", "true")
	}
}

// controlValue is a control's current value as a string; a checkbox reports
// "true" or "false".
func controlValue(control js.Value) string {
	if t := control.Get("type").String(); t == "checkbox" || t == "radio" {
		if control.Get("checked").Bool() {
			return "true"
		}
		return "false"
	}
	return control.Get("value").String()
}

// baselineValue is what the control showed before the user touched it: the
// effective value captured at first interaction, which includes the browser's
// own default (a select with no selected option shows its first) and anything an
// engine restored at mount. A control reached only by an engine gesture has no
// captured baseline, so it falls back to the rendered default.
func baselineValue(control js.Value) string {
	if control.Call("hasAttribute", "data-baseline").Bool() {
		return control.Call("getAttribute", "data-baseline").String()
	}
	switch tag := control.Get("tagName").String(); {
	case tag == "SELECT":
		options := control.Get("options")
		for i := 0; i < options.Length(); i++ {
			if options.Index(i).Get("defaultSelected").Bool() {
				return options.Index(i).Get("value").String()
			}
		}
		if options.Length() > 0 {
			return options.Index(0).Get("value").String()
		}
		return ""
	case control.Get("type").String() == "checkbox" || control.Get("type").String() == "radio":
		if control.Get("defaultChecked").Bool() {
			return "true"
		}
		return "false"
	}
	return control.Get("defaultValue").String()
}

// captureBaseline records a control's effective value before its first edit.
func captureBaseline(event js.Value) {
	target := event.Get("target")
	if target.Type() != js.TypeObject || target.Get("tagName").Type() != js.TypeString {
		return
	}
	switch target.Get("tagName").String() {
	case "INPUT", "SELECT", "TEXTAREA":
		if !target.Call("hasAttribute", "data-baseline").Bool() {
			target.Call("setAttribute", "data-baseline", controlValue(target))
		}
	}
}

// acknowledgeSubmitted records that the service accepted the values an engine
// submitted from form. Each edited control whose current value is exactly what
// was submitted becomes the new baseline and loses its edited marker. A control
// changed after the submit keeps differing, and controls outside the form are
// untouched, so unrelated drafts stay protected.
func acknowledgeSubmitted(form js.Value, submitted map[string]string) {
	if form.IsNull() || form.IsUndefined() {
		return
	}
	controls := form.Call("querySelectorAll", "[data-edited]")
	for i := 0; i < controls.Length(); i++ {
		control := controls.Index(i)
		value, sent := submitted[control.Get("name").String()]
		current := controlValue(control)
		if t := control.Get("type").String(); t == "checkbox" || t == "radio" {
			value = map[bool]string{true: "true", false: "false"}[sent]
			sent = true
		}
		if sent && current == value {
			control.Call("setAttribute", "data-baseline", current)
			control.Call("removeAttribute", "data-edited")
		}
	}
}

// controlsDirty reports an edited control whose current value differs from its
// baseline, for example Code lens text typed since the last save. Changing a
// control and changing it back is clean.
func controlsDirty() bool {
	root := js.Global().Get("document").Call("getElementById", "studio-shell")
	if root.IsNull() {
		return false
	}
	return editedControlsDiffer(root, "[data-edited]")
}

func editedControlsDiffer(root js.Value, selector string) bool {
	controls := root.Call("querySelectorAll", selector)
	for i := 0; i < controls.Length(); i++ {
		if control := controls.Index(i); controlValue(control) != baselineValue(control) {
			return true
		}
	}
	return false
}

func hasUnsavedWork() bool {
	return controlsDirty() || hasEngineUnsavedWork()
}

// hasEngineUnsavedWork excludes ordinary form drafts; rename can preserve
// those, but an unfinished performance may still name the old track.
func hasEngineUnsavedWork() bool {
	dirty := false
	unsavedWork.Range(func(_, check any) bool {
		if check.(func() bool)() {
			dirty = true
		}
		return !dirty
	})
	return dirty
}

// refreshShell reads Studio regions in place when the edit queue is available.
// Unsaved controls retain their original revisions.
func refreshShell() {
	if js.Global().Get("location").Get("pathname").String() != "/studio" {
		return
	}
	if shellUI != nil && !shellUI.closed.Load() && !shellUI.blocked.Load() && !hasUnsavedWork() {
		if notice := js.Global().Get("document").Call("getElementById", "studio-refresh-notice"); !notice.IsNull() && !notice.IsUndefined() {
			notice.Set("hidden", true)
		}
		shellUI.queue(workspaceJob{method: methodGet, current: true, form: js.Undefined(), regions: shellUI.shellRegions(workspaceJob{}, regionsVisible)})
		return
	}
	if notice := js.Global().Get("document").Call("getElementById", "studio-refresh-notice"); !notice.IsNull() && !notice.IsUndefined() {
		notice.Set("hidden", false)
		if link := notice.Call("querySelector", "a"); !link.IsNull() && !link.IsUndefined() {
			link.Set("textContent", "update Studio in place")
		}
	}
}

func studioNavigate(target string) bool {
	if hasUnsavedWork() {
		return false
	}
	gosx := js.Global().Get("__gosx")
	if !workspacePresent(gosx) {
		return false
	}
	nav := gosx.Get("navigation")
	if !workspacePresent(nav) {
		return false
	}
	opts := js.ValueOf(map[string]any{"preserveScroll": true})
	if target == "" {
		if nav.Get("revalidate").Type() == js.TypeFunction {
			nav.Call("revalidate", opts)
			return true
		}
		return false
	}
	if nav.Get("navigate").Type() == js.TypeFunction {
		nav.Call("navigate", target, opts)
		return true
	}
	return false
}

// watchShellRefresh gives the /studio shell the refresh consumer the panel
// application gets from the workspace engine. Engines that save (sampler
// resample, retained Live note takes, finished takes) bump
// workspaceRefreshRequested; a "cicada:shell-refresh" event on the document asks
// for the same thing. S2 replaces the bump with hub telemetry.
func watchShellRefresh() {
	seen := workspaceRefreshRequested.Get()
	signal.Watch(func() {
		requested := workspaceRefreshRequested.Get()
		if requested == seen {
			return
		}
		seen = requested
		refreshShell()
	})
	for _, name := range []string{"focusin", "pointerdown", "keydown"} {
		js.Global().Get("document").Call("addEventListener", name, js.FuncOf(func(_ js.Value, args []js.Value) any {
			if len(args) > 0 {
				captureBaseline(args[0])
			}
			return nil
		}), true)
	}
	var refreshQueued bool
	refreshFrame := js.FuncOf(func(js.Value, []js.Value) any {
		refreshQueued = false
		if notice := js.Global().Get("document").Call("getElementById", "studio-refresh-notice"); !notice.IsNull() && !notice.IsUndefined() && !notice.Get("hidden").Bool() {
			refreshShell()
		}
		return nil
	})
	for _, name := range []string{"input", "change"} {
		js.Global().Get("document").Call("addEventListener", name, js.FuncOf(func(_ js.Value, args []js.Value) any {
			if len(args) > 0 {
				markEdited(args[0])
				if target := args[0].Get("target"); workspacePresent(target) && target.Get("matches").Type() == js.TypeFunction && target.Call("matches", "#score textarea").Bool() && workspacePresent(js.Global().Get("document").Call("querySelector", "[data-source-recovery-status]")) {
					return nil
				}
				if notice := js.Global().Get("document").Call("getElementById", "studio-refresh-notice"); !notice.IsNull() && !notice.IsUndefined() && !notice.Get("hidden").Bool() && !refreshQueued {
					refreshQueued = true
					js.Global().Call("requestAnimationFrame", refreshFrame)
				}
			}
			return nil
		}), true)
	}
	js.Global().Get("document").Call("addEventListener", "cicada:shell-refresh", js.FuncOf(func(js.Value, []js.Value) any {
		refreshShell()
		return nil
	}))
	js.Global().Get("document").Call("addEventListener", "click", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) > 0 {
			event := args[0]
			if target := event.Get("target"); !target.IsNull() && !target.IsUndefined() && target.Get("closest").Type() == js.TypeFunction {
				if link := target.Call("closest", "#studio-refresh-notice a"); !link.IsNull() && !link.IsUndefined() {
					workspaceStop(event)
					refreshShell()
				}
			}
		}
		return nil
	}), true)
}
