package main

import (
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
