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

// playbackWake cuts the adaptive poll short: a transport submit wakes
// publishPlayback at once, so Play (or Stop) is not delayed by the
// stopped-state backoff. It holds at most one wake-up.
var playbackWake = make(chan struct{}, 1)

func wakePlayback() {
	select {
	case playbackWake <- struct{}{}:
	default:
	}
}

// Arrangement and vocal cursors consume one projection, including when both
// surfaces are mounted. Hidden views do not need transport polling.
var playbackPublisher = &sharedLoop{start: func(ctx context.Context) { go publishPlayback(ctx) }}

// Full-width Code hides the arrangement and mixer. Their refresh loops
// must not force layout or scan thousands of hidden clips on each tick.
// Split keeps the song visible, so it continues to follow playback.
func songViewsHidden(document js.Value) bool {
	if document.Get("hidden").Bool() {
		return true
	}
	shell := document.Call("getElementById", "studio-shell")
	return workspacePresent(shell) && workspaceAttr(shell, "data-score-focused") == "true"
}

func playbackVisible() bool {
	document := js.Global().Get("document")
	if songViewsHidden(document) {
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
	// Adaptive polling: 250ms while playing, not yet ready, or for the
	// initial iterations, then 1000ms once steady-state stopped. A wake on
	// playbackWake (transport submit) polls immediately whatever the delay.
	delay := 250 * time.Millisecond
	iterations := 0
	for {
		if playbackVisible() {
			var state control.PlaybackState
			requested := time.Now()
			err := readNativeJSON(ctx, "/api/transport", 2*time.Second, 64<<10, &state)
			state.RoundTrip = time.Since(requested)
			if ctx.Err() != nil {
				return
			}
			ready := err == nil
			iterations++
			if ready && !state.Playing && iterations >= 8 {
				delay = 1000 * time.Millisecond
			} else {
				delay = 250 * time.Millisecond
			}
			nativePlayback.Set(playbackUpdate{State: state, At: time.Now(), Ready: ready})
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-playbackWake:
			timer.Stop()
		case <-timer.C:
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
		// Wake the playback poller now, not after its stopped-state backoff,
		// so the playhead follows this gesture promptly.
		wakePlayback()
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
