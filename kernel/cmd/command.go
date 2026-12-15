// Package cmd defines the fixed command and message ABI shared by native and
// WASM hosts. It has no host dependencies and performs no allocation.
package cmd

import (
	"math"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/limits"
)

const (
	CommandSize = 24
	MessageSize = 16
)

// SeekUnit is the weight of an OpSeek Arg0: the target tick is
// Arg0*SeekUnit + Arg1, with Arg1 below SeekUnit. It encodes a tick and is not
// a bar length; build the arguments with SeekArgs.
const SeekUnit = 3840

// SeekArgs encodes a nonnegative tick as OpSeek's Arg0 and Arg1.
func SeekArgs(tick int64) (arg0, arg1 uint32) {
	return uint32(tick / SeekUnit), uint32(tick % SeekUnit)
}

// LiveIdentity opts OpNoteOn/OpNoteOff into independent live-note ownership.
// Arg1=0 retains the legacy routing. In this mode Index is 1..65534, with
// 65535 on NoteOff releasing live notes only. Hosts negotiate bit 20 first.
const LiveIdentity uint32 = 1
const NoteArticulationShift = 18

// MaxNoteArticulation is the highest core articulation code. Native, modular
// and band players also accept recorded techniques after the band phrase codes.
const MaxNoteArticulation uint32 = 2

func validNoteArticulation(a uint32) bool {
	return a <= MaxNoteArticulation || kernel.RecordedArticulations && a >= 9 && a <= 11
}

type Error string

func (e Error) Error() string { return string(e) }

type Op uint8

const (
	OpPlay Op = iota + 1
	OpStop
	OpSeek
	OpSetTempo
	OpSetParam
	OpSetStep
	OpSetPatternLen
	OpSetPatternMeta
	OpSelectPattern
	OpLaunchScene
	OpSetChain
	OpNoteOn
	OpNoteOff
	// OpCue (14) is reserved. The engine has no cue behavior, so Validate rejects
	// it. The number stays fixed to keep the wire ABI stable.
	OpCue
	OpSetLayerMask
	OpMeterRate
	// OpDefineMacro carries the macro ID in Index, initial float32 bits in Arg0, and requires Arg1 = 0.
	OpDefineMacro
	// OpSetMacro carries the macro ID in Index, target float32 bits in Arg0, and smoothing frames in Arg1.
	OpSetMacro
	OpSetLayers
	OpSetLayerMasks
	OpSetPhraseBars
	// OpSetChordStep (22) supplies an additive chord payload after OpSetStep.
	// Arg0 packs four 7-bit pitches. Arg1 low4bits slot, bits4..6 count2..4.
	OpSetChordStep
	// OpSetState: Index=state ID, Arg0=scene ID | quantize<<16, Arg1=crossfade frames.
	OpSetState
	// OpTriggerStinger: Track=dedicated track, Index=slot, Arg0=quantize, Arg1=fade frames.
	OpTriggerStinger
	// OpNoteExpression targets the OpNoteOn identity in Index. Arg0 carries
	// float32 pitch cents, Arg1 pressure, and Pad timbre (both normalized 0..1).
	OpNoteExpression Op = 25
	// Spatial positions carry X/Y/Z float32 bits in Arg0/Arg1/Pad.
	// OpSetTrackPosition: Index=1 enables positioning; Index=0 restores stereo.
	OpSetTrackPosition    Op = 26
	OpSetListenerPosition Op = 27
	// OpSetListenerRotation carries yaw/pitch/roll radians in Arg0/Arg1/Pad.
	OpSetListenerRotation Op = 28
	// OpRetire (29) and OpSetLoop (30) are reserved numbers. Validate refuses
	// both until the engine implements them, so none can latch a fault.
	OpRetire  Op = 29
	OpSetLoop Op = 30
	// OpSetSceneBinding (31) rewrites one track's binding in one scene for its
	// next launch. Track=255, Index=scene, Arg0=track | mode<<8 | slot<<16
	// (mode 0 keep, 1 off, 2 slot, 3 clip) and Arg1=clip index. Unused fields
	// are zero. The engine faults on a scene, slot or clip it does not have.
	OpSetSceneBinding Op = 31
	// OpBindNoteGroup binds a held live identity in Index to Arg0's shared
	// group (1..65534). OpSetLiveGroup updates that group through release tails.
	// Hosts negotiate live shared controls (bit 22) before using either opcode.
	OpBindNoteGroup Op = 32
	OpSetLiveGroup  Op = 33
	// OpNoteVibrato targets a held sample-pack identity in Index. Arg0 is
	// depth in cents and Arg1 is rate in Hz, both float32.
	OpNoteVibrato Op = 34
)

// Negotiated capability bits for the command families hosts gate before
// sending. They mirror the gosx_audio_capabilities word; the JS SDK carries
// the same values.
const (
	CapabilityChords       uint32 = 1
	CapabilitySpatial      uint32 = 1 << 17
	CapabilityLiveIdentity uint32 = 1 << 20
	CapabilityLiveGroups   uint32 = 1 << 22
)

// RequiredCapabilities returns the negotiated capability bits a command
// needs before a host may send it, or zero for commands every kernel takes.
// Validate stays capability-free; hosts combine the two so admission matches
// what the target kernel was negotiated to accept.
func RequiredCapabilities(c Command) uint32 {
	switch c.Op {
	case OpSetChordStep:
		return CapabilityChords
	case OpSetTrackPosition, OpSetListenerPosition, OpSetListenerRotation:
		return CapabilitySpatial
	case OpBindNoteGroup, OpSetLiveGroup:
		return CapabilityLiveGroups
	case OpNoteOn, OpNoteOff:
		if c.Arg1 == LiveIdentity {
			return CapabilityLiveIdentity
		}
	}
	return 0
}

type Quantize uint32

// QuantizePhrase follows the live phrase length (1 to 64 bars).
const QuantizePhrase Quantize = 21

// Command is one audio-kernel operation. For OpSetParam, Arg0 contains the
// float32 bits of the registry value in its declared unit. A descriptor with
// off=true uses negative infinity to carry the source value off; all other
// parameters must be finite. OpNoteOn and OpNoteOff use Index as a melodic
// note identity (drum commands retain their lane index). OpNoteExpression uses
// all three payload words as float32 controls, as do OpSetLiveGroup and spatial commands;
// other commands require Pad=0.
type Command struct {
	Op    Op
	Track uint8
	Index uint16
	Arg0  uint32
	Arg1  uint32
	Pad   uint32
	Tick  int64
}

type Kind uint8

const (
	Playhead Kind = iota + 1
	Meter
	NoteOn
	NoteOff
	Switched
	Overload
	Fault
	Late
	Bar
	PhraseEnd
	LayerChanged
	MacroReached
	StateChanged
	StingerStarted
	StingerEnded
)

type Message struct {
	Kind  Kind
	Track uint8
	A     uint16
	B     uint32
	Tick  int64
}

// EncodeCommand returns the exact 24-byte little-endian wire record.
func EncodeCommand(c Command, tracks uint8) ([CommandSize]byte, error) {
	var data [CommandSize]byte
	if err := c.Validate(tracks); err != nil {
		return data, err
	}
	data[0], data[1] = byte(c.Op), c.Track
	put16(data[2:4], c.Index)
	put32(data[4:8], c.Arg0)
	put32(data[8:12], c.Arg1)
	put32(data[12:16], c.Pad)
	put64(data[16:24], uint64(c.Tick))
	return data, nil
}

// DecodeCommand rejects malformed records before the engine receives them.
func DecodeCommand(data []byte, tracks uint8) (Command, error) {
	if len(data) != CommandSize {
		return Command{}, validationError("command must be exactly 24 bytes")
	}
	c := Command{
		Op: Op(data[0]), Track: data[1], Index: get16(data[2:4]),
		Arg0: get32(data[4:8]), Arg1: get32(data[8:12]),
		Pad: get32(data[12:16]), Tick: int64(get64(data[16:24])),
	}
	return c, c.Validate(tracks)
}

// DecodeCommands validates a whole batch before writing any command to dst.
func DecodeCommands(data []byte, tracks uint8, dst []Command) (int, error) {
	if len(data)%CommandSize != 0 {
		return 0, validationError("command batch has a partial record")
	}
	count := len(data) / CommandSize
	if count > len(dst) {
		return 0, validationError("command batch exceeds destination capacity")
	}
	for i := 0; i < count; i++ {
		if _, err := DecodeCommand(data[i*CommandSize:(i+1)*CommandSize], tracks); err != nil {
			return 0, err
		}
	}
	for i := 0; i < count; i++ {
		dst[i], _ = DecodeCommand(data[i*CommandSize:(i+1)*CommandSize], tracks)
	}
	return count, nil
}

// Validate checks the opcode, routing, reserved bytes, and structural bounds.
// Parameter-specific ranges are checked by the host parameter registry.
func (c Command) Validate(tracks uint8) error {
	if tracks < 1 || tracks > limits.MaxTracks {
		return validationError("track count exceeds runtime capacity")
	}
	if c.Op < OpPlay || c.Op > OpNoteVibrato || c.Op == OpRetire || c.Op == OpSetLoop {
		return validationError("unknown command opcode")
	}
	if c.Op == OpCue {
		// Accepting a command that the engine cannot apply would queue it and then
		// stop the engine with a fault, so refuse it here like any invalid command.
		// Remove this check when the engine implements cues.
		return validationError("cue command is not implemented")
	}
	if c.Op != OpNoteExpression && c.Op != OpSetLiveGroup && !spatialOp(c.Op) && c.Pad != 0 && !(c.Pad == PatternEditNow && patternEditOp(c.Op)) || c.Tick < 0 {
		return validationError("nonzero command padding or negative tick")
	}
	if globalOp(c.Op) {
		if c.Track != 0xff {
			return validationError("global command requires track 255")
		}
	} else if c.Track >= tracks && !(c.Op == OpSetParam && (c.Track == 0xff || busParamSupported)) {
		return validationError("command track is out of range")
	}
	switch c.Op {
	case OpSetTrackPosition, OpSetListenerPosition, OpSetListenerRotation:
		limit := float32(10000)
		if c.Op == OpSetListenerRotation {
			limit = 2 * math.Pi
		}
		for _, bits := range [3]uint32{c.Arg0, c.Arg1, c.Pad} {
			value := math.Float32frombits(bits)
			if math.IsNaN(float64(value)) || value < -limit || value > limit {
				return validationError("spatial coordinate is out of range")
			}
		}
		if c.Op == OpSetTrackPosition {
			if c.Index > 1 || c.Index == 0 && (c.Arg0 != 0 || c.Arg1 != 0 || c.Pad != 0) {
				return validationError("invalid spatial track mode")
			}
		} else if c.Index != 0 {
			return validationError("listener command has unexpected index")
		}
	case OpPlay, OpStop:
		if c.Index != 0 || c.Arg0 != 0 || c.Arg1 != 0 {
			return validationError("transport command has unexpected payload")
		}
	case OpSeek:
		if c.Arg1 >= SeekUnit {
			return validationError("seek tick must be within one bar")
		}
	case OpSetTempo:
		if c.Arg0 < 20_000 || c.Arg0 > 300_000 {
			return validationError("tempo must be 20 to 300 BPM")
		}
	case OpSetParam:
		spec, ok := kernel.Param(kernel.ParamID(c.Index))
		if !ok {
			return validationError("unknown parameter ID")
		}
		// One numeric gate for every boundary: bounds, whole numbers,
		// toggles and the permitted negative-infinity off sentinel.
		switch kernel.ValidateParamValue(kernel.ParamID(c.Index), math.Float32frombits(c.Arg0)) {
		case kernel.ParamNotLive:
			return validationError("parameter is not live")
		case kernel.ParamNotFinite:
			return validationError("parameter must be finite")
		case kernel.ParamOutOfRange:
			return validationError("parameter is out of range")
		case kernel.ParamNotToggle:
			return validationError("toggle parameter must be zero or one")
		case kernel.ParamNotWhole:
			return validationError("parameter must be a whole number")
		}
		if busParamSupported && spec.Scope == "bus" {
			if c.Track >= 8 {
				return validationError("parameter track scope is invalid")
			}
		} else if spec.Scope == "global" && c.Track != 0xff || spec.Scope == "track" && c.Track >= tracks {
			return validationError("parameter track scope is invalid")
		}
		if c.Arg1 != 0 {
			return validationError("parameter command has unexpected payload")
		}
	case OpSetStep:
		if c.Index >= 64 || c.Arg1 >= 16 || c.Arg0>>28 != 0 || c.Arg0>>14&0x7f > 100 || c.Arg0&(1<<10) != 0 && (c.Arg0&(1<<9) == 0 || c.Arg0>>11&7 != 0) {
			return validationError("step or slot is out of range")
		}
	case OpSetChordStep:
		if _, _, err := DecodeChordPayload(c); err != nil {
			return err
		}
	case OpSetPatternLen:
		if c.Index < 1 || c.Index > 64 || c.Arg1 >= 16 {
			return validationError("pattern length or slot is out of range")
		}
	case OpSetPatternMeta:
		transpose := int16(c.Arg0 >> 16)
		if c.Index != 0 && (c.Index < 30 || c.Index > 3840) || c.Arg0&0xffff > 500 || transpose < -24 || transpose > 24 || c.Arg1 >= 16 {
			return validationError("pattern metadata is out of range")
		}
	case OpSelectPattern:
		if c.Index >= 16 || !validQuantize(c.Arg0) || c.Arg1 > 1 {
			return validationError("pattern slot or quantize is out of range")
		}
	case OpLaunchScene, OpCue:
		if !validQuantize(c.Arg0) {
			return validationError("quantize is out of range")
		}
	case OpSetChain:
		if c.Index >= 32 || c.Arg0>>16 != 0 || c.Arg0&0xff >= 16 || c.Arg0>>8&0xff == 0 || c.Arg1 != 0 {
			return validationError("chain entry is out of range")
		}
	case OpNoteOn:
		articulation := c.Arg0 >> NoteArticulationShift
		if c.Arg0&0xff >= 128 || c.Arg0>>8&0xff >= 128 || !validNoteArticulation(articulation) || c.Arg1 > LiveIdentity ||
			articulation != 0 && c.Arg1 != LiveIdentity || c.Arg1 == LiveIdentity && (c.Index == 0 || c.Index == 65535 || c.Arg0&(1<<17) != 0) {
			return validationError("live note is out of range")
		}
	case OpNoteOff:
		if c.Arg1 > LiveIdentity || c.Arg1 == LiveIdentity && (c.Index == 0 || c.Arg0 != 0) {
			return validationError("live note is out of range")
		}
	case OpBindNoteGroup:
		if c.Index == 0 || c.Index == 65535 || c.Arg0 == 0 || c.Arg0 >= 65535 || c.Arg1 != 0 {
			return validationError("live group binding is out of range")
		}
	case OpNoteExpression, OpSetLiveGroup:
		if c.Op == OpSetLiveGroup && (c.Index == 0 || c.Index == 65535) {
			return validationError("live group identity is out of range")
		}
		pitch, pressure, timbre := math.Float32frombits(c.Arg0), math.Float32frombits(c.Arg1), math.Float32frombits(c.Pad)
		if math.IsNaN(float64(pitch)) || math.IsInf(float64(pitch), 0) || pitch < -9600 || pitch > 9600 || math.IsNaN(float64(pressure)) || pressure < 0 || pressure > 1 || math.IsNaN(float64(timbre)) || timbre < 0 || timbre > 1 {
			return validationError("note expression is out of range")
		}
	case OpNoteVibrato:
		depth, rate := math.Float32frombits(c.Arg0), math.Float32frombits(c.Arg1)
		if c.Index == 0 || c.Index == 65535 || !(depth >= 0 && depth <= 9600 && rate >= 0 && rate <= 100) {
			return validationError("live vibrato identity, depth or rate is out of range")
		}
	case OpSetLayerMask:
		if (uint64(c.Arg0)|uint64(c.Arg1)<<32)>>tracks != 0 || limits.MaxTracks <= 32 && c.Arg1 != 0 {
			return validationError("layer mask exceeds track count")
		}
	case OpSetLayers:
		thresholds := c.Arg0
		if thresholds>>24 != 0 {
			return validationError("at most three layer thresholds")
		}
		previous := uint32(0)
		hasUnused := false
		for level := range 4 {
			threshold := thresholds & 0xff
			if threshold == 0 {
				hasUnused = true
			} else if hasUnused || level > 0 && threshold <= previous {
				return validationError("layer thresholds must be strictly ascending")
			}
			if threshold != 0 {
				previous = threshold
			}
			thresholds >>= 8
		}
		if c.Index >= 16 || c.Arg1 > 16 {
			return validationError("layer macro ID or release bars are out of range")
		}
	case OpSetLayerMasks:
		chunk := int(c.Index >> 4)
		chunkTracks := min(16, int(tracks)-chunk*16)
		maskLimit := uint32(0)
		if chunkTracks > 0 {
			maskLimit = uint32(1)<<chunkTracks - 1
		}
		if chunk >= (limits.MaxTracks+15)/16 || chunkTracks <= 0 || uint32(uint16(c.Arg0))&^maskLimit != 0 || uint32(uint16(c.Arg0>>16))&^maskLimit != 0 ||
			uint32(uint16(c.Arg1))&^maskLimit != 0 || uint32(uint16(c.Arg1>>16))&^maskLimit != 0 {
			return validationError("layer mask table exceeds macro or track count")
		}
	case OpSetState:
		if c.Index >= 64 || !validDirectorQuantize(c.Arg0>>16) {
			return validationError("state ID or quantize is out of range")
		}
	case OpTriggerStinger:
		if c.Index >= 16 || !validDirectorQuantize(c.Arg0) {
			return validationError("stinger slot or quantize is out of range")
		}
	case OpSetPhraseBars:
		if c.Index != 0 || c.Arg0 < 1 || c.Arg0 > 64 || c.Arg1 != 0 {
			return validationError("phrase length must be 1 to 64 bars")
		}
	case OpMeterRate:
		if c.Arg0 == 0 {
			return validationError("meter rate must be positive")
		}
	case OpSetSceneBinding:
		track, mode, slot, spare := c.Arg0&0xff, c.Arg0>>8&0xff, c.Arg0>>16&0xff, c.Arg0>>24
		if track >= limits.MaxTracks || mode > 3 || slot >= 16 || spare != 0 || c.Arg1 >= 65536 {
			return validationError("scene binding track, mode, slot or clip is out of range")
		}
	case OpDefineMacro, OpSetMacro:
		value := math.Float32frombits(c.Arg0)
		if c.Index >= 16 || math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) || value < 0 || value > 1 {
			return validationError("macro ID or value is out of range")
		}
		if c.Op == OpDefineMacro && c.Arg1 != 0 {
			return validationError("macro definition has unexpected smoothing")
		}
	}
	return nil
}

// PatternEditNow, set in Pad of a step, chord, length or metadata command with
// Tick=0, applies the edit at once. Without it a Tick=0 edit waits for the next
// bar. A host uses it where no later boundary can be reached, such as a loop
// shorter than a bar.
const PatternEditNow uint32 = 1

func patternEditOp(op Op) bool {
	return op == OpSetStep || op == OpSetChordStep || op == OpSetPatternLen || op == OpSetPatternMeta
}

func globalOp(op Op) bool {
	switch op {
	case OpPlay, OpStop, OpSeek, OpSetTempo, OpLaunchScene, OpCue, OpSetLayerMask, OpMeterRate, OpDefineMacro, OpSetMacro,
		OpSetLayers, OpSetLayerMasks, OpSetPhraseBars, OpSetState, OpSetSceneBinding:
		return true
	case OpSetListenerPosition, OpSetListenerRotation:
		return true
	}
	return false
}

func spatialOp(op Op) bool { return op >= OpSetTrackPosition && op <= OpSetListenerRotation }

func validDirectorQuantize(value uint32) bool {
	return value == 0 || value == 1 || value == 2 || value >= 5 && value <= 20 || value == uint32(QuantizePhrase)
}

func validQuantize(value uint32) bool { return value <= 3 || value >= 5 && value <= 20 }

func EncodeMessage(m Message) [MessageSize]byte {
	var data [MessageSize]byte
	data[0], data[1] = byte(m.Kind), m.Track
	put16(data[2:4], m.A)
	put32(data[4:8], m.B)
	put64(data[8:16], uint64(m.Tick))
	return data
}

func DecodeMessage(data []byte) (Message, error) {
	if len(data) != MessageSize {
		return Message{}, validationError("message must be exactly 16 bytes")
	}
	m := Message{Kind: Kind(data[0]), Track: data[1], A: get16(data[2:4]), B: get32(data[4:8]), Tick: int64(get64(data[8:16]))}
	if m.Kind < Playhead || m.Kind > StingerEnded {
		return Message{}, validationError("unknown message kind")
	}
	return m, nil
}

func put16(dst []byte, value uint16) { dst[0], dst[1] = byte(value), byte(value>>8) }
func put32(dst []byte, value uint32) {
	for i := range 4 {
		dst[i] = byte(value >> (8 * i))
	}
}
func put64(dst []byte, value uint64) {
	for i := range 8 {
		dst[i] = byte(value >> (8 * i))
	}
}
func get16(src []byte) uint16 { return uint16(src[0]) | uint16(src[1])<<8 }
func get32(src []byte) uint32 {
	return uint32(src[0]) | uint32(src[1])<<8 | uint32(src[2])<<16 | uint32(src[3])<<24
}
func get64(src []byte) uint64 { return uint64(get32(src)) | uint64(get32(src[4:]))<<32 }

// ChordStepCommand encodes an additive payload without changing any existing
// command record. Hosts must negotiate chord capability before use.
func ChordStepCommand(track, slot, index uint8, notes [4]uint8, count uint8) (Command, error) {
	if track >= limits.MaxTracks || slot >= 16 || index >= 64 {
		return Command{}, validationError("chord command target is out of range")
	}
	if count < 2 || count > 4 {
		return Command{}, validationError("chord count must be 2 to 4")
	}
	for i, note := range notes {
		if note > 127 || i >= int(count) && note != 0 {
			return Command{}, validationError("invalid original chord pitch")
		}
		for j := 0; j < i && i < int(count); j++ {
			if note == notes[j] {
				return Command{}, validationError("chord pitches must be distinct")
			}
		}
	}
	c := Command{Op: OpSetChordStep, Track: track, Index: uint16(index), Arg1: uint32(slot) | uint32(count)<<4}
	for i := 0; i < 4; i++ {
		c.Arg0 |= uint32(notes[i]) << uint(i*7)
	}
	_, _, err := DecodeChordPayload(c)
	return c, err
}

func DecodeChordPayload(c Command) (notes [4]uint8, count uint8, err error) {
	count = uint8(c.Arg1 >> 4)
	if c.Index >= 64 || c.Arg1>>7 != 0 || count < 2 || count > 4 || c.Arg0>>28 != 0 {
		return notes, count, validationError("invalid chord step payload")
	}
	for i := 0; i < 4; i++ {
		notes[i] = uint8(c.Arg0 >> uint(i*7) & 127)
		if i >= int(count) && notes[i] != 0 {
			return notes, count, validationError("unused chord pitch must be zero")
		}
		for j := 0; j < i && i < int(count); j++ {
			if notes[i] == notes[j] {
				return notes, count, validationError("chord pitches must be distinct")
			}
		}
	}
	return notes, count, nil
}

// FaultPolyLive is additive and distinct from the existing arrangement faults.
const FaultPolyLive uint16 = 20
const PolyLiveUnsupported = "polyphonic tracks require handle-aware live commands; legacy NoteOn/NoteOff are unsupported"

// Director faults are distinct from the polyphonic live-command fault.
const FaultDirectorQuantize uint16 = 21
const FaultDirectorStinger uint16 = 22
