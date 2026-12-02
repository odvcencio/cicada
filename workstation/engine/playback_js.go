//go:build js && wasm

package main

import (
	"context"
	"strings"
	"syscall/js"
	"time"

	"m31labs.dev/cicada/workstation/control"
	"m31labs.dev/gosx/signal"
)

type playbackUpdate struct {
	State control.PlaybackState
	At    time.Time
	Ready bool
}

var nativePlayback = signal.New(playbackUpdate{})

// Arrangement and vocal cursors consume one projection, including when both
// surfaces are mounted. Hidden views do not need transport polling.
var playbackPublisher = &sharedLoop{start: func(ctx context.Context) { go publishPlayback(ctx) }}

func playbackVisible() bool {
	document := js.Global().Get("document")
	if document.Get("hidden").Bool() {
		return false
	}
	nodes := document.Call("querySelectorAll", ".placement-scroll, [data-scene-navigation] .timeline, [data-vocal-scroll], [data-capture-loop], #detail-panel-clip .clip-pitched-roll")
	for i := 0; i < nodes.Length(); i++ {
		if nodes.Index(i).Call("getClientRects").Length() > 0 {
			return true
		}
	}
	return false
}

func publishPlayback(ctx context.Context) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if playbackVisible() {
			var state control.PlaybackState
			requested := time.Now()
			err := readNativeJSON(ctx, "/api/transport", 2*time.Second, 64<<10, &state)
			state.RoundTrip = time.Since(requested)
			if ctx.Err() != nil {
				return
			}
			nativePlayback.Set(playbackUpdate{State: state, At: time.Now(), Ready: err == nil})
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func bindBrowserTransport(ctx context.Context) func() {
	document := js.Global().Get("document")
	submit := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if !browserAudioActive.Get() || len(args) == 0 || ctx.Err() != nil {
			return nil
		}
		event := args[0]
		form := event.Get("target")
		if !workspacePresent(form) {
			return nil
		}
		actionPath := workspaceActionPath(workspaceAttr(form, "action"))
		if actionPath != "/__actions/transport" {
			return nil
		}
		action := transportActionFromSubmit(event, form)
		switch action {
		case "play", "resume", "pause", "stop", "home":
		default:
			return nil
		}
		workspaceStop(event)
		// AudioContext.resume() must execute synchronously inside the user gesture.
		if action == "play" || action == "resume" {
			if err := browserWorklet.unlockFromGesture(); err != nil {
				browserWorklet.recordError(err)
				shellSay("Browser audio could not start: " + err.Error())
				return nil
			}
		}
		go func() {
			if err := browserWorklet.handleTransportAction(ctx, action); err != nil {
				shellSay("Browser audio: " + err.Error())
			}
		}()
		return nil
	})
	document.Call("addEventListener", "submit", submit, true)
	return func() {
		document.Call("removeEventListener", "submit", submit, true)
		submit.Release()
	}
}

func transportActionFromSubmit(event, form js.Value) string {
	submitter := event.Get("submitter")
	if workspacePresent(submitter) && workspaceAttr(submitter, "name") == "action" {
		if val := workspaceAttr(submitter, "value"); val != "" {
			return strings.TrimSpace(val)
		}
	}
	if active := js.Global().Get("document").Get("activeElement"); workspacePresent(active) && workspaceAttr(active, "name") == "action" {
		if val := workspaceAttr(active, "value"); val != "" {
			return strings.TrimSpace(val)
		}
	}
	if input := form.Call("querySelector", "input[name=action]"); workspacePresent(input) {
		return strings.TrimSpace(input.Get("value").String())
	}
	return ""
}
