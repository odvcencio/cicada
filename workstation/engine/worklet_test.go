package main

import (
	"strings"
	"testing"

	"m31labs.dev/gosx/game/audio/worklet"
)

func TestStudioWorkletModuleURL(t *testing.T) {
	got := studioWorkletModuleURL()
	want := "/_gosx/audio/" + worklet.Path()
	if got != want {
		t.Fatalf("studioWorkletModuleURL() = %q, want %q", got, want)
	}
	if !strings.HasPrefix(got, "/_gosx/audio/worklet/wasm-processor.") || !strings.HasSuffix(got, ".js") {
		t.Fatalf("unexpected module URL shape %q", got)
	}
}

func TestApplyStudioWorkletEventLifecycle(t *testing.T) {
	var state worklet.State

	status, returnBuf := applyStudioWorkletEvent(&state, worklet.Event{Type: worklet.MsgReady})
	if returnBuf || !status.Loaded || !status.State.Ready {
		t.Fatalf("ready status=%+v returnBuf=%v", status, returnBuf)
	}

	status, returnBuf = applyStudioWorkletEvent(&state, worklet.Event{Type: worklet.MsgState, Playing: true})
	if returnBuf || !status.State.Playing {
		t.Fatalf("playing status=%+v returnBuf=%v", status, returnBuf)
	}

	status, returnBuf = applyStudioWorkletEvent(&state, worklet.Event{Type: worklet.MsgMessage, Frames: 1024})
	if !returnBuf || status.State.Frames != 1024 {
		t.Fatalf("message status=%+v returnBuf=%v", status, returnBuf)
	}

	status, returnBuf = applyStudioWorkletEvent(&state, worklet.Event{Type: worklet.MsgFault, Fault: 20})
	if returnBuf || status.State.Playing || status.State.Fault == nil || *status.State.Fault != 20 {
		t.Fatalf("fault status=%+v returnBuf=%v", status, returnBuf)
	}

	status, returnBuf = applyStudioWorkletEvent(&state, worklet.Event{Type: worklet.MsgError, Err: "reactor closed"})
	if returnBuf || !status.State.Closed || status.Error != "reactor closed" {
		t.Fatalf("error status=%+v returnBuf=%v", status, returnBuf)
	}
}
