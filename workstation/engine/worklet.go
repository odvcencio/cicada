package main

import (
	"fmt"
	"strings"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/sdk/gosxhost"
	"m31labs.dev/gosx/game/audio/worklet"
)

const (
	studioWorkletPrefix = "/_gosx/audio/"
	studioKernelWASMURL = studioWorkletPrefix + "cicada-kernel.wasm"
	studioCapMeters     = gosxhost.CapabilityMeters
)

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

// studioWorkletBackend returns the typed GoSX AudioWorklet backend descriptor
// matching StudioAudioBackend() and Cicada's gosx_audio_* reactor ABI.
func studioWorkletBackend() worklet.Backend {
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
		MessageCapacity:       gosxhost.MessageCapacity,
		SupportedCapabilities: gosxhost.SupportedCapabilities | studioCapMeters,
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

func applyStudioWorkletEvent(state *worklet.State, ev worklet.Event) (workletHostStatus, bool) {
	returnBuf := state.Apply(ev)
	return workletHostStatus{
		ModuleURL: studioWorkletModuleURL(),
		Loaded:    true,
		State:     *state,
		Error:     state.Error,
	}, returnBuf
}

// parseCIC1ImageInfo extracts TempoMilli and RequiredCapabilities from a
// portable CIC1 project image header, via the shared SDK reader so Studio
// validates magic and length exactly like the pack boundary.
// A meter-required image carries the meters bit (studioCapMeters), which the
// Studio reactor advertises, so it is admitted and plays as before.
func parseCIC1ImageInfo(image []byte) (worklet.ImageInfo, error) {
	cic1, err := gosxhost.ParseCIC1Info(image)
	if err != nil {
		return worklet.ImageInfo{}, fmt.Errorf("audio: invalid CIC1 project image: %w", err)
	}
	info := worklet.ImageInfo{
		TempoMilli:           int(cic1.TempoMilli),
		RequiredCapabilities: cic1.RequiredCapabilities,
	}
	if err := studioWorkletBackend().ValidateImage(info); err != nil {
		return worklet.ImageInfo{}, err
	}
	return info, nil
}

// encodeWorkletTransportCommand encodes transport actions into 24-byte
// gosx_audio command batches validated against studioWorkletBackend().
func encodeWorkletTransportCommand(action string) ([]byte, error) {
	var cmds []cmd.Command
	switch action {
	case "play", "resume":
		cmds = []cmd.Command{{Op: cmd.OpPlay, Track: 0xff}}
	case "pause":
		cmds = []cmd.Command{{Op: cmd.OpStop, Track: 0xff}}
	case "stop":
		arg0, arg1 := cmd.SeekArgs(0)
		cmds = []cmd.Command{
			{Op: cmd.OpStop, Track: 0xff},
			{Op: cmd.OpSeek, Track: 0xff, Arg0: arg0, Arg1: arg1},
		}
	case "home":
		arg0, arg1 := cmd.SeekArgs(0)
		cmds = []cmd.Command{{Op: cmd.OpSeek, Track: 0xff, Arg0: arg0, Arg1: arg1}}
	default:
		return nil, fmt.Errorf("unsupported browser transport action %q", action)
	}
	batch := make([]byte, 0, len(cmds)*cmd.CommandSize)
	for _, c := range cmds {
		rec, err := cmd.EncodeCommand(c, 16)
		if err != nil {
			return nil, err
		}
		batch = append(batch, rec[:]...)
	}
	if err := studioWorkletBackend().CheckCommands(batch); err != nil {
		return nil, err
	}
	return batch, nil
}

func kernelWASMURLForFlavor(flavor string) string {
	switch strings.TrimSpace(flavor) {
	case "", "cicada-kernel.wasm":
		return studioKernelWASMURL
	case "cicada-vocals.wasm":
		return studioKernelWASMURL + "?flavor=vocals"
	case "cicada-keys.wasm":
		return studioKernelWASMURL + "?flavor=keys"
	case "cicada-modular.wasm":
		return studioKernelWASMURL + "?flavor=modular"
	case "cicada-keys-modular.wasm":
		return studioKernelWASMURL + "?flavor=keys-modular"
	default:
		return studioKernelWASMURL
	}
}

func formatStudioWorkletStatus(s workletHostStatus) string {
	if s.Error != "" {
		return "Browser AudioWorklet error: " + s.Error
	}
	if s.State.Fault != nil {
		return fmt.Sprintf("Browser AudioWorklet fault (%d).", *s.State.Fault)
	}
	if s.State.Playing {
		return "Browser WASM (AudioWorklet) playing."
	}
	if s.State.Ready {
		return "Browser WASM (AudioWorklet) ready."
	}
	if s.Loaded {
		return "Browser AudioWorklet module registered."
	}
	return "Browser WASM (AudioWorklet) active. Press Play in the transport bar to start WebAudio playback."
}
