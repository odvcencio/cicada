//go:build js && wasm

package main

import (
	"fmt"
	"sync/atomic"
	"syscall/js"

	enginewasm "m31labs.dev/gosx/engine/wasm"
	"m31labs.dev/gosx/signal"
)

func setTakeSection(form js.Value, section string) bool {
	picker := workspaceField(form, "recordSection")
	if !workspacePresent(picker) || picker.Get("disabled").Bool() {
		return false
	}
	picker.Set("value", section)
	if picker.Get("value").String() != section {
		picker.Set("value", "")
		return false
	}
	if section != "" && workspaceFieldValue(form, "passes") == "1" {
		workspaceField(form, "passes").Set("value", "3")
	}
	return true
}

func mountTakes(host enginewasm.Context) (enginewasm.Handle, error) {
	var props struct {
		HasAudioTracks bool   `json:"hasAudioTracks"`
		Active         string `json:"active"`
		Timeline       bool   `json:"timeline"`
	}
	if err := host.DecodeProps(&props); err != nil {
		return nil, err
	}
	root := host.Mount()
	if root.IsNull() {
		return nil, fmt.Errorf("take panel is missing")
	}
	var closed atomic.Bool
	status := signal.New("Refreshing native capture…")
	watch := signal.Watch(func() {
		if !closed.Load() {
			root.Call("querySelector", "[data-capture-status]").Set("textContent", status.Get())
		}
	})
	fullSong := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if closed.Load() || len(args) == 0 {
			return nil
		}
		target := args[0].Get("target")
		if target.Get("closest").Type() != js.TypeFunction {
			return nil
		}
		button := target.Call("closest", "[data-capture-full-song],[data-capture-loop]")
		if !workspacePresent(button) || button.Get("disabled").Bool() {
			return nil
		}
		start, end := "@1.1.1", workspaceAttr(button, "data-capture-full-song")
		form := button.Call("closest", "form")
		if domHas(button, "data-capture-loop") {
			update := nativePlayback.Get()
			loop := update.State.Range
			if !update.Ready || loop == nil || !loop.Loop || loop.Kind == "pattern" || loop.Mode == "solo" {
				status.Set("Start a loop in the song to use it for this take.")
				return nil
			}
			if loop.Kind == "section" && setTakeSection(form, loop.Name) {
				return nil
			}
			start, end = fmt.Sprintf("%dticks", loop.Start), fmt.Sprintf("%dticks", loop.End)
		}
		setTakeSection(form, "")
		for name, value := range map[string]string{"recordStart": start, "recordEnd": end} {
			input := form.Call("querySelector", "[name="+name+"]")
			input.Set("value", value)
			input.Call("dispatchEvent", js.Global().Get("Event").New("input", map[string]any{"bubbles": true}))
		}
		return nil
	})
	root.Call("addEventListener", "click", fullSong)
	audio := root.Call("querySelector", "audio")
	var audioError js.Func
	if !audio.IsNull() {
		audioError = js.FuncOf(func(js.Value, []js.Value) any {
			if !closed.Load() {
				status.Set("Sample preview failed. Check the retained take and try again.")
			}
			return nil
		})
		audio.Call("addEventListener", "error", audioError)
	}
	releaseCapture := capturePublisher.acquire()
	releasePlayback := playbackPublisher.acquire()
	lastActive := props.Active
	releaseUnsaved := func() {}
	if js.Global().Get("location").Get("pathname").String() == "/studio" {
		releaseUnsaved = holdUnsavedWork("capture:"+root.Get("id").String(), func() bool { return lastActive != "" })
	}
	// paint draws the capture view from the current capture state: on each
	// change, and after a workspace patch, which descends into this engine's
	// markup (workspaceHTMLOpaque) and writes the server's placeholders back
	// ("Checking microphone state…") while the state itself stays the same.
	paint := func() {
		update := nativeCapture.Get()
		if !update.Ready || closed.Load() {
			return
		}
		state := update.State
		if update.Error {
			renderInputMeter(root, update)
			status.Set("Capture status is unavailable. Reload before recording.")
		} else if !closed.Load() {
			active, recording := state.Active != "", state.Capture != nil && state.Capture.Recording
			root.Call("setAttribute", "data-capture-active", fmt.Sprint(active))
			finished := lastActive != "" && state.Active == ""
			lastActive = state.Active
			if finished {
				workspaceRefreshRequested.Update(func(n uint64) uint64 { return n + 1 })
			}
			buttons := root.Call("querySelectorAll", "[data-capture-control]")
			for i := 0; i < buttons.Length(); i++ {
				b := buttons.Index(i)
				disabled := false
				switch b.Call("getAttribute", "data-capture-control").String() {
				case "arm", "record":
					hasTracks := props.HasAudioTracks
					if track := root.Call("querySelector", "select[name=track]"); workspacePresent(track) {
						hasTracks = track.Get("options").Length() > 0
					}
					disabled = active || !hasTracks
				case "start":
					disabled = !active || recording
				case "stop":
					disabled = !active
				default:
					disabled = active
				}
				b.Set("disabled", disabled)
			}
			text := "No active capture. Enable input in Audio, then arm an audio track."
			if props.Timeline {
				if node := root.Call("querySelector", "[data-capture-idle]"); workspacePresent(node) {
					text = workspaceAttr(node, "data-capture-idle")
				} else {
					text = "Choose your microphone in Recording setup before recording."
				}
			}
			if active {
				text = "Armed take " + state.Active + ". Press Record to start."
			}
			if recording {
				c := state.Capture
				text = fmt.Sprintf("Recording %s · %d frames saved", state.Active, c.WrittenFrames)
				if state.Rate > 0 {
					text = fmt.Sprintf("Recording %s · %.1f seconds saved", state.Active, float64(c.WrittenFrames)/float64(state.Rate))
				}
				if c.RemainingFrames > 0 && state.Rate > 0 {
					text = fmt.Sprintf("Count-in · %.1f seconds", float64(c.RemainingFrames)/float64(state.Rate))
				}
			}
			if state.Capture != nil && state.Capture.Completed {
				text = "Saving take and updating your vocal…"
				if state.Loop != nil && state.Loop.Section != "" {
					text = "Saving the section takes…"
				}
			}
			if state.Loop != nil && active {
				text = fmt.Sprintf("Pass %d of %d · %s", state.Loop.Pass, state.Loop.Passes, text)
				if state.Loop.Section != "" {
					text = state.Loop.Section + " · " + text
				}
			}
			if state.Capture != nil && state.Capture.Incomplete {
				text += " · incomplete input; the durable take will be retained"
			}
			if state.Capture != nil && state.Capture.Error != "" {
				text += " · " + state.Capture.Error
			}
			if button := root.Call("querySelector", "[data-capture-full-song]"); workspacePresent(button) {
				button.Set("disabled", active)
			}
			if button := root.Call("querySelector", "[data-capture-loop]"); workspacePresent(button) {
				button.Set("disabled", active)
			}
			renderInputMeter(root, update)
			fields := root.Call("querySelectorAll", ".vocal-record select, .vocal-record input:not([type=hidden]), [data-vocal-level-control]")
			for i := 0; i < fields.Length(); i++ {
				fields.Index(i).Set("disabled", active || fields.Index(i).Call("getAttribute", "data-meter-unavailable").String() == "true")
			}
			status.Set(text)
		}
	}
	captureWatch := signal.Watch(paint)
	releaseUpdated := workspaceUpdated.add(func() {
		if closed.Load() || !root.Get("isConnected").Bool() {
			return
		}
		paint()
		root.Call("querySelector", "[data-capture-status]").Set("textContent", status.Get())
	})
	return enginewasm.HandleFunc(func() {
		if closed.Swap(true) {
			return
		}
		releaseUpdated()
		releaseUnsaved()
		releaseCapture()
		releasePlayback()
		captureWatch.Dispose()
		watch.Dispose()
		root.Call("removeEventListener", "click", fullSong)
		fullSong.Release()
		if !audio.IsNull() {
			audio.Call("removeEventListener", "error", audioError)
			audioError.Release()
			audio.Call("pause")
			audio.Call("removeAttribute", "src")
			audio.Call("load")
		}
	}), nil
}
