//go:build js && wasm

package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall/js"
	"time"

	"m31labs.dev/cicada/workstation/control"
	enginewasm "m31labs.dev/gosx/engine/wasm"
)

// The shell has ordinary forms as its source of truth. Commands submit those
// same forms rather than inventing a second mutation or revision path.
func mountShell(host enginewasm.Context) (enginewasm.Handle, error) {
	document := js.Global().Get("document")
	root := document.Call("getElementById", "studio-shell")
	if !workspacePresent(root) {
		return nil, fmt.Errorf("Studio shell is missing")
	}
	ctx, cancel := context.WithCancel(context.Background())
	var recoveryProps workspaceProps
	if err := host.DecodeProps(&recoveryProps); err != nil {
		cancel()
		return nil, err
	}
	confirmedWorkspaceVersion.Set(workspaceVersion{Revision: recoveryProps.Revision, SourceRevision: recoveryProps.SourceRevision})
	// The edit queue seeds the Code editor's clean baseline, so it binds first.
	releaseEdits := bindShellEdits(ctx, root, recoveryProps)
	releaseSourceRecovery := bindSourceRecovery(ctx, root, recoveryProps.CSRF)
	releaseNavigation, err := bindShellNavigation(host, root)
	if err != nil {
		releaseSourceRecovery()
		releaseEdits()
		cancel()
		return nil, err
	}
	releaseLayoutFit, err := bindShellLayoutFit(host, root)
	if err != nil {
		releaseSourceRecovery()
		releaseEdits()
		releaseNavigation()
		cancel()
		return nil, err
	}
	releaseDetailsDiscard := bindDetailsDiscard(root)
	releaseDesktopLayouts := bindDesktopLayouts(ctx, host, root, recoveryProps.CSRF)
	releasePlacementEditor := bindShellPlacementEditor(host, root)
	releaseClipToolbar := bindClipToolbar(root)
	releaseClipSource := bindClipSource(host, root)
	releaseStripCommit := bindStripCommit()
	releasePlacementCommands := watchPlacementCommands(host, root)
	releaseExportBusy := watchExportBusy(root)
	var busy atomic.Bool
	var lastSnap string
	command := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 || ctx.Err() != nil {
			return nil
		}
		id := workspaceString(args[0].Get("detail"), "id")
		switch id {
		case "zoom.selection", "zoom.back", "grid.narrower", "grid.wider", "grid.triplet", "grid.snap":
			if message := runLocalArrangeCommand(root, id, &lastSnap); message != "" {
				shellSay(message)
			}
			return nil
		case "transport.toggle", "transport.home", "transport.record", "transport.loop", "edit.undo", "edit.redo", "edit.save", "edit.duplicate", "edit.split", "edit.delete":
		default:
			if !strings.HasPrefix(id, "live.scene.") {
				return nil
			}
		}
		if busy.Swap(true) {
			shellSay("The last command is still running, so this one did nothing. Try again.")
			return nil
		}
		go func() {
			defer busy.Store(false)
			if id == "transport.loop" || id == "edit.duplicate" || id == "edit.split" || id == "edit.delete" {
				if message := submitPlacementCommand(ctx, root, id); message != "" {
					shellSay(message)
				}
				return
			}
			selector, launch := "", js.Undefined()
			switch id {
			case "transport.toggle":
				var state struct {
					Playing bool `json:"playing"`
				}
				if !readNativeProjection(ctx, "/api/transport", &state) {
					shellSay("Play did not start: Studio did not answer. Try again.")
					return
				}
				action := "play"
				if state.Playing {
					action = "pause"
				}
				selector = "#transport-form button[value='" + action + "']"
			case "transport.home":
				selector = "#transport-form button[value=home]"
			case "transport.record":
				if !revealVocalWorkspace(ctx, host, root, true, "") {
					return
				}
				action := "record"
				if nativeCapture.Get().State.Active != "" {
					action = "stop"
				}
				selector = ".vocal-record [data-capture-control='" + action + "']"
			case "edit.undo":
				selector = "#undo-form button[type=submit]"
			case "edit.redo":
				selector = "#redo-form button[type=submit]"
			case "edit.save":
				// Managed navigation may resolve the form action to an absolute URL.
				// The mounted Code editor remains the save target in either form.
				selector = "#score form[data-editor-native='true'] button[type=submit]"
			default:
				scene, err := strconv.Atoi(strings.TrimPrefix(id, "live.scene."))
				if err != nil || scene < 1 || scene > 8 {
					return
				}
				for _, form := range actionForms(root, "#live form", "/__actions/launch") {
					if found := form.Call("querySelector", fmt.Sprintf("[data-live-scene='%d'] button", scene)); workspacePresent(found) {
						launch = found
						break
					}
				}
			}
			if ctx.Err() != nil || !root.Get("isConnected").Bool() {
				return
			}
			button := launch
			if selector != "" {
				button = root.Call("querySelector", selector)
			}
			// A locked Undo or Redo stays focusable (aria-disabled); the lock refuses the press.
			if workspacePresent(button) && !button.Get("disabled").Bool() && !(history.Locked() && (id == "edit.undo" || id == "edit.redo")) {
				button.Call("closest", "form").Call("requestSubmit", button)
			} else {
				shellSay("That command is not available here now.")
			}
		}()
		return nil
	})
	document.Call("addEventListener", "gosx:command", command)
	root.Call("setAttribute", "data-shell-actions", "ready")
	releasePlacementView := placementViewPublisher.acquire()
	releaseAudio := audioPublisher.acquire()
	releaseCapture := capturePublisher.acquire()
	return enginewasm.HandleFunc(func() {
		cancel()
		releaseSourceRecovery()
		releaseEdits()
		releaseNavigation()
		releaseLayoutFit()
		releasePlacementCommands()
		releaseDetailsDiscard()
		releaseDesktopLayouts()
		releaseClipToolbar()
		releaseClipSource()
		releasePlacementEditor()
		releaseStripCommit()
		releaseExportBusy()
		releaseAudio()
		releasePlacementView()
		releaseCapture()
		root.Call("removeAttribute", "data-shell-actions")
		document.Call("removeEventListener", "gosx:command", command)
		command.Release()
	}), nil
}

func readNativeProjection(ctx context.Context, path string, target any) bool {
	return readNativeJSON(ctx, path, 2*time.Second, 64<<10, target) == nil
}

func runLocalArrangeCommand(root js.Value, id string, lastSnap *string) string {
	switch id {
	case "zoom.selection":
		button := root.Call("querySelector", "[data-placement-view=zoom-clip]")
		if !workspacePresent(button) {
			return "Select a placement to zoom to selection."
		}
		if button.Get("disabled").Bool() {
			return "Select a placement first."
		}
		button.Call("click")
		return ""
	case "zoom.back":
		button := root.Call("querySelector", "[data-placement-view=fit]")
		if !workspacePresent(button) {
			return "Fit view control is unavailable."
		}
		button.Call("click")
		return ""
	case "grid.narrower", "grid.wider", "grid.triplet", "grid.snap":
		snapSelect := root.Call("querySelector", "[name=placementSnap]")
		if !workspacePresent(snapSelect) {
			return "Grid snap control is unavailable."
		}
		enabled := snapSelectOptions(snapSelect)
		current := snapSelect.Get("value").String()
		var next string
		switch id {
		case "grid.narrower":
			next = control.StepSnap(current, enabled, 1)
		case "grid.wider":
			next = control.StepSnap(current, enabled, -1)
		case "grid.triplet":
			next = control.ToggleTripletSnap(current, enabled)
		case "grid.snap":
			next, *lastSnap = control.ToggleSnapEnabled(current, *lastSnap, enabled)
		}
		if next != "" && next != current {
			snapSelect.Set("value", next)
			snapSelect.Call("dispatchEvent", js.Global().Get("Event").New("change", map[string]any{"bubbles": true}))
		}
		return ""
	}
	return ""
}

func snapSelectOptions(selectEl js.Value) []string {
	options := selectEl.Get("options")
	length := options.Get("length").Int()
	values := make([]string, 0, length)
	for i := 0; i < length; i++ {
		values = append(values, options.Index(i).Get("value").String())
	}
	return values
}
