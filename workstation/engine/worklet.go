package main

import "m31labs.dev/gosx/game/audio/worklet"

const studioWorkletPrefix = "/_gosx/audio/"

// workletHostStatus holds the status of GoSX's AudioWorklet host in the
// Studio WASM engine.
type workletHostStatus struct {
	ModuleURL string
	Loaded    bool
	State     worklet.State
	Error     string
}

func studioWorkletModuleURL() string {
	return studioWorkletPrefix + worklet.Path()
}

func applyStudioWorkletEvent(state *worklet.State, ev worklet.Event) (workletHostStatus, bool) {
	returnBuf := state.Apply(ev)
	return workletHostStatus{
		ModuleURL: studioWorkletModuleURL(),
		Loaded:    true,
		State:     *state,
		Error:     state.Error,
	}, returnBuf
}
