// Package gosxhost runs a Cicada score as game music inside a GoSX
// AudioWorklet.
//
// GoSX hosts a generic WASM audio kernel (package game/audio/kernel in
// m31labs.dev/gosx); Cicada supplies the kernel (make build-kernel-wasm), the
// score artifact (cicada game-score) and the pieces in this package: the
// kernel's record layout for the host (Backend), the score artifact reader
// (Pack), and a scene and intensity controller (Music). The package imports
// nothing from GoSX, so GoSX does not depend on Cicada and Cicada does not
// depend on GoSX.
//
// This package is TinyGo-safe apart from encoding/json: a game's js/wasm
// build can import it to decode a score pack and drive the music.
package gosxhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Backend describes the Cicada kernel to a GoSX worklet host. Its JSON form is
// the same shape as worklet.Backend in m31labs.dev/gosx/game/audio/worklet, so
// a game decodes BackendJSON straight into that type:
//
//	var backend worklet.Backend
//	_ = json.Unmarshal(gosxhost.BackendJSON(), &backend)
type Backend struct {
	ExportPrefix          string             `json:"prefix,omitempty"`
	MaxFrames             int                `json:"maxFrames"`
	Channels              int                `json:"channels"`
	CommandBytes          int                `json:"commandBytes"`
	MessageBytes          int                `json:"messageBytes"`
	MessageCapacity       int                `json:"messageCapacity"`
	SupportedCapabilities uint32             `json:"supportedCapabilities"`
	SharedBank            bool               `json:"sharedBank,omitempty"`
	FaultOpcode           uint8              `json:"faultOpcode,omitempty"`
	FaultArgumentOffset   int                `json:"faultArgumentOffset,omitempty"`
	OpcodeCapabilities    []OpcodeCapability `json:"opcodeCapabilities,omitempty"`
	Transport             *Transport         `json:"transport,omitempty"`
}

// OpcodeCapability names the kernel capability bits an opcode needs.
type OpcodeCapability struct {
	Opcode uint8  `json:"opcode"`
	Mask   uint32 `json:"mask"`
}

// Transport describes the command fields the host needs to swap a score on a
// bar line. Offsets are byte offsets inside a 24-byte command record.
type Transport struct {
	Play               uint8            `json:"play"`
	Stop               uint8            `json:"stop"`
	Seek               uint8            `json:"seek"`
	Target             uint8            `json:"target"`
	TicksPerBeat       int              `json:"ticksPerBeat"`
	TicksPerBar        int              `json:"ticksPerBar"`
	SeekBarOffset      int              `json:"seekBarOffset"`
	SeekTickOffset     int              `json:"seekTickOffset"`
	BoundaryTickOffset int              `json:"boundaryTickOffset"`
	QuantizedOpcodes   quantizedOpcodes `json:"quantizedOpcodes,omitempty"`
}

// quantizedOpcodes is a []uint8 whose JSON form is an array of numbers,
// not the base64 string encoding/json gives a []byte: GoSX v0.61.0 ignored
// that string (so the deferral never took effect) and later GoSX refuses a
// non-array quantizedOpcodes outright.
type quantizedOpcodes []uint8

func (o quantizedOpcodes) MarshalJSON() ([]byte, error) {
	nums := make([]int, len(o))
	for i, v := range o {
		nums[i] = int(v)
	}
	return json.Marshal(nums)
}

// UnmarshalJSON reads a JSON array of numbers, and also the base64 string
// that encoding/json writes for a []uint8 (GoSX's own worklet.Transport, and
// this type before it marshaled numbers), so either descriptor decodes.
func (o *quantizedOpcodes) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		var raw []byte
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
		*o = quantizedOpcodes(raw)
		return nil
	}
	var nums []int
	if err := json.Unmarshal(data, &nums); err != nil {
		return err
	}
	out := make(quantizedOpcodes, len(nums))
	for i, n := range nums {
		if n < 0 || n > 255 {
			return fmt.Errorf("gosxhost: quantized opcode %d out of range", n)
		}
		out[i] = uint8(n)
	}
	*o = out
	return nil
}

// Kernel capability bits the host negotiates (see docs/manual/engine-host.md).
const (
	capChords         = 1 << 0
	capSpatial        = 1 << 17
	capSharedControls = 1 << 22
	// CapabilityMeters (bit 23) is required by an image whose flags word
	// carries the meter flag: the score's meter is not 4/4, so its bar
	// lines do not fall every TicksPerBar ticks.
	CapabilityMeters = 1 << 23
	// CapabilityBand (bit 24) marks the band kernel (cicada-band.wasm):
	// 128 voices, sampler chords, pack-backed kit lanes and external PCM banks.
	CapabilityBand = 1 << 24
	// SupportedCapabilities is every capability bit the mask sent to GoSX
	// may negotiate. It must cover every bit the stock kernel advertises
	// (including CapabilityMeters), or GoSX refuses the reactor before it
	// starts. It is NOT the mask packs are checked against: that is
	// PlayableCapabilities.
	SupportedCapabilities = 0x7fffff | CapabilityMeters | CapabilityBand
	// PlayableCapabilities is SupportedCapabilities without
	// CapabilityMeters: this backend's transport keeps a fixed bar clock
	// (TicksPerBar), so a metered pack must be refused by name rather
	// than played against the wrong meter.
	PlayableCapabilities = SupportedCapabilities &^ CapabilityMeters
)

// capabilityBitNames names the required-capability bits so a refusal can
// say what is missing instead of only showing a hex mask. Bits follow the
// kernel image header (bits 0-15) and the version- and flag-implied bits
// above 15; anything else is reported by number.
var capabilityBitNames = [...]string{
	0:  "chords",
	1:  "delay",
	2:  "piano",
	3:  "expression",
	4:  "neural-amp",
	5:  "pm",
	6:  "modal",
	7:  "ddsp",
	8:  "modeled-kit",
	9:  "keys",
	10: "pack",
	11: "track-effects",
	12: "amp-automation",
	13: "grid",
	14: "chain",
	15: "automation",
	16: "unified-image",
	17: "spatial",
	18: "performance",
	19: "gestures",
	20: "live-identity",
	21: "shared-controls",
	22: "live-groups",
	23: "meters",
	24: "band",
}

// CheckRequiredCapabilities refuses a requirement this backend cannot
// play, naming each missing bit. The check is against the playable mask
// (SupportedCapabilities without CapabilityMeters), not the mask sent to
// GoSX for negotiation, so a metered score is refused here by name rather
// than reaching kernel.Start. In particular a metered score
// (CapabilityMeters) is refused until the host transport follows the
// score's meter.
func (b Backend) CheckRequiredCapabilities(required uint32) error {
	missing := required &^ (b.SupportedCapabilities &^ CapabilityMeters)
	if missing == 0 {
		return nil
	}
	var names []string
	for bit := uint(0); bit < 32; bit++ {
		if missing&(1<<bit) == 0 {
			continue
		}
		name := "unknown"
		if int(bit) < len(capabilityBitNames) {
			name = capabilityBitNames[bit]
		}
		names = append(names, fmt.Sprintf("%s (bit %d)", name, bit))
	}
	msg := fmt.Sprintf("gosxhost: unsupported required capabilities %s (missing %#x): this host cannot play the capabilities the score requires", strings.Join(names, ", "), missing)
	if missing&CapabilityMeters != 0 {
		msg += "; a metered score is not in 4/4, and this host's transport has a fixed 4/4 bar"
	}
	return errors.New(msg)
}

// Command and message layout of the kernel ABI (kernel/cmd).
const (
	CommandBytes    = 24
	MessageBytes    = 16
	MessageCapacity = 512
	// MaxFrames is the block size the kernel renders per call. The worklet
	// splits each 128-frame browser quantum into blocks of at most this size.
	MaxFrames = 128
	// TicksPerBeat and TicksPerBar are the kernel's transport resolution. The
	// GoSX worklet keeps its own bar clock from TicksPerBar, so it assumes 4/4
	// until the descriptor carries the meter map (time-signatures phase 6).
	TicksPerBeat = 960
	TicksPerBar  = 3840
)

// DefaultBackend returns the layout of the Cicada kernel built by
// make build-kernel-wasm.
func DefaultBackend() Backend {
	return Backend{
		MaxFrames:             MaxFrames,
		Channels:              2,
		CommandBytes:          CommandBytes,
		MessageBytes:          MessageBytes,
		MessageCapacity:       MessageCapacity,
		SupportedCapabilities: SupportedCapabilities,
		SharedBank:            true,
		// Message kind 7 is Fault; the fault code is the 16-bit word at byte 2
		// (field A of the 16-byte record).
		FaultOpcode:         7,
		FaultArgumentOffset: 2,
		OpcodeCapabilities: []OpcodeCapability{
			{Opcode: 22, Mask: capChords},
			{Opcode: 26, Mask: capSpatial},
			{Opcode: 27, Mask: capSpatial},
			{Opcode: 28, Mask: capSpatial},
			{Opcode: 32, Mask: capSharedControls},
			{Opcode: 33, Mask: capSharedControls},
		},
		Transport: &Transport{
			Play: 1, Stop: 2, Seek: 3,
			Target:       255,
			TicksPerBeat: TicksPerBeat, TicksPerBar: TicksPerBar,
			SeekBarOffset: 4, SeekTickOffset: 8, BoundaryTickOffset: 16,
			// OpLaunchScene (10) and OpSelectPattern (9) wait for the next bar
			// while a replacement score is pending. Encoded as numbers (see
			// quantizedOpcodes): v0.61.0 ignored the base64 string a []byte
			// produces, and later GoSX refuses a non-array outright.
			QuantizedOpcodes: quantizedOpcodes{9, 10},
		},
	}
}

// BackendJSON returns DefaultBackend as JSON.
func BackendJSON() []byte {
	data, err := json.Marshal(DefaultBackend())
	if err != nil {
		panic(err) // a fixed struct always marshals
	}
	return data
}
