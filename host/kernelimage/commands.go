package kernelimage

import (
	"strconv"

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

// KernelAdvertisedCapabilities is the capability mask the stock kernel
// reports from gosx_audio_capabilities, apart from the flavor-specific
// keyboard bits the kernel module ORs in. Its value also depends on the
// trackfx build tag (bits 11 and 12 are present only under !tinygo or
// trackfx), so native builds see that superset while the core TinyGo
// module reports fewer bits, and keys builds add KeysCapability on top.
// It is the single definition shared by the kernel module and by tests
// that check a host's supported mask covers it (a GoSX host refuses a
// reactor advertising any bit outside its supported mask).
const KernelAdvertisedCapabilities uint32 = CapabilityChords | CapabilityUnifiedImage | CapabilitySpatial | CapabilityPerformance | CapabilityGestures | CapabilityLiveIdentity | CapabilityLiveGroups | CapabilityMeters | CapabilitySharedControls | uint32(SupportedCapabilities)

// portablePatternField names the first field of p that neither a portable
// image nor the pattern-command ABI can carry: humanize, or pattern feel as
// "nudge" (DelayTicks), "lane swing" (LaneSwing), or both. It returns ""
// when p is admissible in this respect. Image encoding and command uploads
// share this admission so a field refused by one path is refused by both;
// callers phrase the refusal for their transport.
func portablePatternField(p *seq.Pattern) string {
	if p.Humanize != 0 {
		return "humanize"
	}
	if !seq.HasFeel(p) {
		return ""
	}
	field := ""
	if seq.FeelDelay(p, 0) != 0 {
		field = "nudge"
	}
	// An odd step carries the lane swing in place of the pattern swing, so a
	// lane swing shows as an odd-step delay the pattern swing cannot explain.
	// A lane swing numerically equal to the pattern swing needs the fallback:
	// the ABI still cannot clear or set it exactly.
	swing := (p.GridTicks()*int64(p.SwingPermille) + 500) / 1000
	if seq.FeelDelay(p, 1)-seq.FeelDelay(p, 0) != swing {
		if field != "" {
			field += " and "
		}
		field += "lane swing"
	}
	if field == "" {
		field = "lane swing"
	}
	return field
}

// patternUploadError identifies the target track and slot in an upload
// refusal while keeping the field-specific reason that follows it.
func patternUploadError(track, slot uint8, reason string) error {
	return imageError("track " + strconv.Itoa(int(track)) + " slot " + strconv.Itoa(int(slot)) + ": " + reason)
}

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
		return nil, patternUploadError(track, slot, "step expression requires a complete project image")
	}
	if pattern.Performance != nil || len(cfg.Patterns) > 0 && cfg.Patterns[track].Slots[slot].Performance != nil {
		return nil, patternUploadError(track, slot, "performed note gates require a complete project image")
	}
	// Neither humanize nor pattern feel can be set or cleared by the command
	// ABI (OpSetPatternMeta carries only grid, swing and transpose), so a
	// replacement carrying them, or a loaded slot still carrying them, would
	// play with different timing or dynamics than the pattern asked for.
	// Refuse before any command is built, naming the field and its source.
	if field := portablePatternField(&pattern); field != "" {
		return nil, patternUploadError(track, slot, "pattern command upload cannot carry "+field+"; use a complete project image")
	}
	if len(cfg.Patterns) > 0 {
		loaded := cfg.Patterns[track].Slots[slot]
		if field := portablePatternField(&loaded); field != "" {
			return nil, patternUploadError(track, slot, "loaded pattern "+field+" cannot be cleared by pattern commands; use a complete project image")
		}
	}
	gate, seed := uint8(55), cfg.Seed
	if len(cfg.Patterns) > 0 {
		loaded := cfg.Patterns[track].Slots[slot]
		if loaded.Len > 0 {
			gate, seed = loaded.GatePercent, loaded.Seed
		}
	}
	if pattern.StepTicks != 0 && capabilities&uint32(GridCapability) == 0 {
		return nil, patternUploadError(track, slot, "target kernel does not support flexible grids")
	}
	if pattern.GatePercent != gate || pattern.Seed != seed {
		return nil, patternUploadError(track, slot, "command upload requires matching preloaded gate and seed metadata; use a complete project image")
	}
	if err := pattern.Validate(); err != nil {
		return nil, err
	}
	for _, chord := range pattern.Chords {
		if chord.Count > 0 && (capabilities&CapabilityChords == 0 || cfg.Track[track].Polyphony != 4 && (!keysImageEnabled || cfg.Track[track].Kind != engine.VoiceKeys)) {
			return nil, patternUploadError(track, slot, "target kernel does not support polyphonic chord uploads")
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
