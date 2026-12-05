package kernelimage

import (
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
)

// CapabilityChords retains the development opcode-22 command capability.
const CapabilityChords uint32 = 1

// CapabilityUnifiedImage is required for the explicit version-15 image layout.
// CapabilityChords alone does not imply support for version 15.
const CapabilityUnifiedImage uint32 = 1 << 16

// CapabilitySpatial supports track and listener commands (26 through 28).
const CapabilitySpatial uint32 = 1 << 17

// CapabilityLiveIdentity supports independent live notes in graph pools.
const CapabilityLiveIdentity uint32 = 1 << 20

// CapabilityLiveGroups supports owned live shared control bindings (32/33).
const CapabilityLiveGroups uint32 = 1 << 22

// CapabilityMeters reads the meter table behind header flag bit 7 (MeterFlag):
// a song in a meter other than 4/4.
const CapabilityMeters uint32 = 1 << 23

// PatternCommands uploads one melodic slot through the unchanged 24-byte ABI.
// A chord requires an advertised capability; no mono fallback is permitted.
// cfg describes the currently loaded kernel, not the source project. Gate and
// seed must match its preloaded slot (or blank defaults). Submit the returned
// commands in one batch before selecting/playing the slot.
func PatternCommands(pattern seq.Pattern, cfg *engine.Config, track, slot uint8, capabilities uint32) ([]cmd.Command, error) {
	if cfg == nil || cfg.Tracks < 1 || cfg.Tracks > 16 || int(track) >= cfg.Tracks || slot >= 16 || len(cfg.Patterns) != 0 && len(cfg.Patterns) != cfg.Tracks || cfg.Track[track].Kind != engine.VoiceAcid && cfg.Track[track].Kind != engine.VoiceGraph && (!keysImageEnabled || cfg.Track[track].Kind != engine.VoiceKeys) {
		return nil, imageError("invalid melodic pattern upload target")
	}
	if pattern.Expression != nil || len(cfg.Patterns) > 0 && cfg.Patterns[track].Slots[slot].Expression != nil {
		return nil, imageError("step expression requires a complete project image")
	}
	if pattern.Performance != nil || len(cfg.Patterns) > 0 && cfg.Patterns[track].Slots[slot].Performance != nil {
		return nil, imageError("performed note gates require a complete project image")
	}
	gate, seed := uint8(55), cfg.Seed
	if len(cfg.Patterns) > 0 {
		loaded := cfg.Patterns[track].Slots[slot]
		if loaded.Len > 0 {
			gate, seed = loaded.GatePercent, loaded.Seed
		}
	}
	if pattern.StepTicks != 0 && capabilities&uint32(GridCapability) == 0 {
		return nil, imageError("target kernel does not support flexible grids")
	}
	if pattern.GatePercent != gate || pattern.Seed != seed {
		return nil, imageError("command upload requires matching preloaded gate and seed metadata; use a complete project image")
	}
	if err := pattern.Validate(); err != nil {
		return nil, err
	}
	for _, chord := range pattern.Chords {
		if chord.Count > 0 && (capabilities&CapabilityChords == 0 || cfg.Track[track].Polyphony != 4 && (!keysImageEnabled || cfg.Track[track].Kind != engine.VoiceKeys)) {
			return nil, imageError("target kernel does not support polyphonic chord uploads")
		}
	}
	commands := make([]cmd.Command, 0, 66+int(pattern.Len)*2)
	// Clear both the loaded and replacement ranges before setting length/meta.
	// Shrinking retains scalar steps outside Len; expansion must clear them too.
	clearLen := pattern.Len
	if len(cfg.Patterns) > 0 {
		loaded := cfg.Patterns[track].Slots[slot]
		if loaded.Len > 0 {
			if err := loaded.Validate(); err != nil {
				return nil, err
			}
			clearLen = max(clearLen, loaded.Len)
		}
	}
	rest, _ := seq.PackStep(seq.Step{Ratchet: 1, Probability: 100})
	for i := uint8(0); i < clearLen; i++ {
		commands = append(commands, cmd.Command{Op: cmd.OpSetStep, Track: track, Index: uint16(i), Arg0: rest, Arg1: uint32(slot)})
	}
	commands = append(commands, cmd.Command{Op: cmd.OpSetPatternLen, Track: track, Index: uint16(pattern.Len), Arg1: uint32(slot)}, cmd.Command{Op: cmd.OpSetPatternMeta, Track: track, Index: pattern.StepTicks, Arg0: uint32(pattern.SwingPermille) | uint32(uint16(int16(pattern.Transpose)))<<16, Arg1: uint32(slot)})
	for i := uint8(0); i < pattern.Len; i++ {
		commands = append(commands, cmd.Command{Op: cmd.OpSetStep, Track: track, Index: uint16(i), Arg0: pattern.Steps[i], Arg1: uint32(slot)})
		chord := pattern.Chords[i]
		if chord.Count > 0 {
			c, err := cmd.ChordStepCommand(track, slot, i, chord.Notes, chord.Count)
			if err != nil {
				return nil, err
			}
			commands = append(commands, c)
		}
	}
	return commands, nil
}

// CapabilityBand marks the band kernel (build tag band): up to 128 voices,
// chords on sampler tracks, kit lanes bound to sample packs and sample assets
// that the host fills into the kernel before init (gosx_audio_pcm_alloc).
const CapabilityBand uint32 = 1 << 24
