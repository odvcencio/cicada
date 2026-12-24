package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/sdk/gosxhost"
	"m31labs.dev/gosx/game/audio/worklet"
)

// StudioWorkletPrefix is the same-origin HTTP mount prefix for GoSX's
// versioned AudioWorklet processor asset.
const StudioWorkletPrefix = "/_gosx/audio/"

// StudioKernelWASMURL is the same-origin route serving the compiled Cicada
// audio reactor WASM for GoSX AudioWorklet playback.
const StudioKernelWASMURL = StudioWorkletPrefix + "cicada-kernel.wasm"

// StudioWorkletModuleURL returns the same-origin URL for GoSX's content-addressed
// gosx-wasm-audio processor script.
func StudioWorkletModuleURL() string {
	return StudioWorkletPrefix + worklet.Path()
}

// StudioAudioBackend returns the typed GoSX AudioWorklet backend and transport
// descriptor matching Cicada's gosx_audio_* WASM reactor ABI.
func StudioAudioBackend() worklet.Backend {
	base := gosxhost.DefaultBackend()
	opcodeCaps := make([]worklet.OpcodeCapability, len(base.OpcodeCapabilities))
	for i, c := range base.OpcodeCapabilities {
		opcodeCaps[i] = worklet.OpcodeCapability{Opcode: c.Opcode, Mask: c.Mask}
	}
	return worklet.Backend{
		ExportPrefix:          "gosx_audio_",
		MaxFrames:             base.MaxFrames,
		Channels:              base.Channels,
		CommandBytes:          cmd.CommandSize,
		MessageBytes:          cmd.MessageSize,
		MessageCapacity:       engine.MessageCapacity,
		SupportedCapabilities: gosxhost.SupportedCapabilities | kernelimage.CapabilityMeters,
		SharedBank:            base.SharedBank,
		FaultOpcode:           uint8(cmd.Fault),
		FaultArgumentOffset:   base.FaultArgumentOffset,
		OpcodeCapabilities:    opcodeCaps,
		Transport: &worklet.Transport{
			Play:               uint8(cmd.OpPlay),
			Stop:               uint8(cmd.OpStop),
			Seek:               uint8(cmd.OpSeek),
			Target:             base.Transport.Target,
			TicksPerBeat:       int(seq.PPQ),
			TicksPerBar:        base.Transport.TicksPerBar,
			SeekBarOffset:      base.Transport.SeekBarOffset,
			SeekTickOffset:     base.Transport.SeekTickOffset,
			BoundaryTickOffset: base.Transport.BoundaryTickOffset,
			QuantizedOpcodes:   []uint8{uint8(cmd.OpSelectPattern), uint8(cmd.OpLaunchScene)},
		},
	}
}

func proxyBackendStream(w http.ResponseWriter, r *http.Request, b *backend) {
	var body any
	if r.Method == http.MethodPost {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4097))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(raw) > 4096 {
			http.Error(w, "request exceeds 4096 bytes", http.StatusRequestEntityTooLarge)
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			var payload map[string]any
			if jsonErr := json.Unmarshal(raw, &payload); jsonErr != nil {
				http.Error(w, jsonErr.Error(), http.StatusBadRequest)
				return
			}
			if r.URL.Path == "/api/wingbeat" && (payload["mode"] == "place" || payload["mode"] == "comp") {
				// Match the agent's deadline for disk-backed take imports and prints.
				back, client := *b, *b.client
				client.Timeout = time.Hour
				back.client = &client
				b = &back
			}
			body = payload
		}
	}
	resp, err := b.request(r.Context(), r.Method, r.URL.RequestURI(), body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	// Buffer the reply under the limit before forwarding anything: an
	// oversized (or redirected) upstream body is refused by name instead of
	// being silently truncated at a copy limit.
	data, failure := readLimitedUpstreamResponse(resp, r.Method == http.MethodHead, browserStreamResponseLimit)
	if failure != nil {
		http.Error(w, failure.Message, failure.Status)
		return
	}
	for _, key := range browserForwardHeaders {
		if key == "Content-Length" {
			continue
		}
		if value := resp.Header.Get(key); value != "" {
			w.Header().Set(key, value)
		}
	}
	if r.Method == http.MethodHead {
		if value := resp.Header.Get("Content-Length"); value != "" {
			w.Header().Set("Content-Length", value)
		}
	} else {
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}
