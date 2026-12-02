//go:build js && wasm

package main

import (
	"sync"
	"syscall/js"

	audiohost "m31labs.dev/gosx/game/audio/host"
	"m31labs.dev/gosx/game/audio/worklet"
	"m31labs.dev/gosx/signal"
)

var studioWorkletStatus = signal.New(workletHostStatus{ModuleURL: studioWorkletModuleURL()})

// registerStudioWorklet loads GoSX's content-addressed gosx-wasm-audio
// processor module into host and records the load outcome in studioWorkletStatus.
func registerStudioWorklet(host *audiohost.HostJS) error {
	url := studioWorkletModuleURL()
	if err := host.AddWorkletModule(url); err != nil {
		studioWorkletStatus.Set(workletHostStatus{ModuleURL: url, Error: err.Error()})
		return err
	}
	cur := studioWorkletStatus.Get()
	cur.ModuleURL = url
	cur.Loaded = true
	cur.Error = ""
	studioWorkletStatus.Set(cur)
	return nil
}

// mountStudioWASMWorklet creates a GoSX WASM AudioWorklet node and keeps
// studioWorkletStatus synchronized with its processor messages and errors.
func mountStudioWASMWorklet(host *audiohost.HostJS, opts audiohost.WASMWorkletOptions) (*audiohost.WorkletNodeJS, error) {
	node, err := host.NewWASMWorklet(opts)
	if err != nil {
		cur := studioWorkletStatus.Get()
		cur.Error = err.Error()
		studioWorkletStatus.Set(cur)
		return nil, err
	}
	var mu sync.Mutex
	var state worklet.State
	node.OnMessage(func(data js.Value) {
		ev := decodeWorkletEvent(data)
		mu.Lock()
		status, returnBuf := applyStudioWorkletEvent(&state, ev)
		mu.Unlock()
		if returnBuf {
			buf := data.Get("bytes")
			_ = node.PostMessage(map[string]any{"t": "b", "bytes": buf}, buf)
		}
		studioWorkletStatus.Set(status)
	})
	node.OnError(func(err error) {
		mu.Lock()
		status, _ := applyStudioWorkletEvent(&state, worklet.Event{Type: worklet.MsgError, Err: err.Error()})
		mu.Unlock()
		studioWorkletStatus.Set(status)
	})
	return node, nil
}

func decodeWorkletEvent(data js.Value) worklet.Event {
	ev := worklet.Event{Type: data.Get("t").String()}
	switch ev.Type {
	case worklet.MsgMessage:
		ev.Frames = data.Get("f").Float()
	case worklet.MsgState:
		ev.Playing = data.Get("p").Bool()
	case worklet.MsgFault:
		ev.Fault = uint16(data.Get("a").Int())
	case worklet.MsgError, worklet.MsgReject:
		ev.Err = data.Get("e").String()
		if r := data.Get("r"); r.Type() == js.TypeString {
			ev.Request = r.String()
		}
	case worklet.MsgSwapped:
		if r := data.Get("r"); r.Type() == js.TypeString {
			ev.Request = r.String()
		}
	case worklet.MsgTiming:
		ev.Underruns = data.Get("u").Int()
		ev.MemoryBytes = data.Get("m").Int()
	}
	return ev
}
