package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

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
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			var payload map[string]any
			if jsonErr := json.Unmarshal(raw, &payload); jsonErr != nil {
				http.Error(w, jsonErr.Error(), http.StatusBadRequest)
				return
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
	for _, key := range []string{
		"Content-Type",
		"Cache-Control",
		"ETag",
		"X-Content-Type-Options",
		"Content-Length",
		"X-Cicada-Revision",
		"X-Cicada-Count-In-Bars",
		"X-Cicada-Tempo-Milli",
		"X-Cicada-Required-Capabilities",
		"X-Cicada-Kernel-Flavor",
	} {
		if value := resp.Header.Get(key); value != "" {
			w.Header().Set(key, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 16<<20))
	}
}
