package kernelimage

import (
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/limits"
)

// Options select the image flavours beyond the portable default.
//
// A band image is for the band kernel (build tag band, cicada-band.wasm). It
// may reserve up to limits.BandMaxVoices voices, play chords on sampler and
// pack tracks, and bind kit lanes to sample packs. With ExternalPCM it also
// leaves the audio of its packs out: each asset is a reference (an ID, a rate
// and a frame count) that the host fills before init with the PCM of its sample
// bank, see PCMProvider.
type Options struct {
	Band        bool
	ExternalPCM bool
}

func (o Options) maxVoices() int {
	if o.Band {
		return limits.BandMaxVoices
	}
	return limits.PortableMaxVoices
}

// BandSubstrateFlag is header flags bit 8: the image carries the band
// substrate (brass-section and band-chime voices, battery kit lanes,
// acoustic graph programs and/or an appended BandStage table). It is free
// beside bit 0, the modular flags (bits 1-6) and MeterFlag (bit 7), and is
// set only by a band encode that uses the substrate, so every legacy and
// non-band image keeps its exact header bytes.
const BandSubstrateFlag uint32 = 1 << 8

// bandSubstrateNeeded reports whether cfg uses any band-substrate feature:
// an enabled BandStage, a brass-section or band-chime track, a battery kit
// lane, or a graph program with flags set.
func bandSubstrateNeeded(cfg *engine.Config) bool {
	if cfg.BandStage != nil && cfg.BandStage.Enabled {
		return true
	}
	for track := 0; track < cfg.Tracks && track < len(cfg.Track); track++ {
		spec := &cfg.Track[track]
		if spec.Kind == engine.VoiceBrassSection || spec.Kind == engine.VoiceBandChimes {
			return true
		}
		if (spec.Kind == engine.VoiceGraph || spec.Kind == engine.VoiceGraphPoly) && spec.Graph.Flags != 0 {
			return true
		}
		if spec.Kit != nil {
			for i := range spec.Kit {
				if spec.Kit[i].Kind == engine.KitLaneBattery || spec.Kit[i].Program.Flags != 0 {
					return true
				}
			}
		}
	}
	return false
}

// bandSubstratePortableRefusal names the first band-substrate feature a
// portable (non-band) encode would have to drop, or "" when there is none.
// Graph program flags are not refused here: writeGraph carries them in the
// graph record itself (bit 0x80 of the output byte), so a portable image
// loses nothing by carrying them; the band flag, which gates the appended
// BandStage table, is set only by a band encode.
func bandSubstratePortableRefusal(cfg *engine.Config) string {
	if cfg.BandStage != nil && cfg.BandStage.Enabled {
		return "band stage requires a band image; encode it as a band image (EncodeBand) so the stage seating is carried"
	}
	for track := 0; track < cfg.Tracks && track < len(cfg.Track); track++ {
		spec := &cfg.Track[track]
		switch spec.Kind {
		case engine.VoiceBrassSection:
			return "brass section voices require the band kernel; encode the score as a band image (EncodeBand)"
		case engine.VoiceBandChimes:
			return "band chime voices require the band kernel; encode the score as a band image (EncodeBand)"
		}
		if spec.Kit != nil {
			for i := range spec.Kit {
				if spec.Kit[i].Kind == engine.KitLaneBattery {
					return "battery kit lanes require the band kernel; encode the score as a band image (EncodeBand)"
				}
			}
		}
	}
	return ""
}

// writeBandStage appends the BandStage table: an enabled byte, and when
// enabled the four seats, the field config and the drive latency. It runs
// only when the header's BandSubstrateFlag is set, never for legacy images.
func writeBandStage(w *writer, cfg *engine.Config) error {
	enabled := cfg.BandStage != nil && cfg.BandStage.Enabled
	w.byte(boolByte(enabled))
	if !enabled {
		return nil
	}
	stage := cfg.BandStage
	if stage.DriveLatencyFrames < 0 {
		return imageError("invalid band stage drive latency")
	}
	for i := range stage.Seats {
		seat := &stage.Seats[i]
		w.byte(byte(seat.Group))
		w.f64(seat.DistanceMeters)
		w.f64(seat.Pan)
		w.f64(seat.BellAngleDeg)
		w.byte(boolByte(seat.ExplicitMute))
		w.f64(seat.EarlyGain)
		w.f64(seat.HighShelfDB)
	}
	field := &stage.Field
	w.byte(byte(field.View))
	w.f64(field.DistanceMeters)
	w.f64(field.StandReturnGain)
	w.f64(field.LateDecaySec)
	w.f64(field.LateDampHz)
	w.f64(field.Width)
	w.u32(uint32(stage.DriveLatencyFrames))
	return nil
}

// EncodeBand encodes cfg as a band image and returns the assets the image
// needs from the host's sample bank when opts.ExternalPCM is set.
func EncodeBand(cfg engine.Config, opts Options) ([]byte, []Need, error) {
	opts.Band = true
	return encode(cfg, opts)
}

// Need is one sample asset a band image reads from the host's bank. ID names
// the asset's content: the first eight bytes, little endian, of the SHA-256 of
// its float32 PCM (channel after channel, little endian), as the compiler
// holds it. The bank manifest lists the same ID for the asset it ships.
type Need struct {
	ID     uint64
	Rate   int
	Frames int
	Stereo bool
	// Left and Right are the asset's PCM as the compiler holds it (Right is
	// empty for mono). They alias the loaded pack; a bank builder reads them,
	// and nothing writes them.
	Left, Right []float32
}

// needTable collects the external assets of one image in first-use order.
type needTable struct {
	external bool
	list     []Need
	byID     map[uint64]int
}

func (n *needTable) add(need Need) {
	if n.byID == nil {
		n.byID = map[uint64]int{}
	}
	if _, ok := n.byID[need.ID]; ok {
		return
	}
	n.byID[need.ID] = len(n.list)
	n.list = append(n.list, need)
}

// PCMProvider returns the planar PCM of an external asset. A host sets it
// before DecodeInto; the band kernel sets it to its asset table, which the
// worklet fills through gosx_audio_pcm_alloc. The returned slices must hold
// exactly frames samples and stay immutable.
type PCMProvider func(id uint64, rate, frames int, stereo bool) (left, right []float32, ok bool)

// ExternalPCM is the provider DecodeInto consults for external assets. Nil
// refuses every image that has one.
var ExternalPCM PCMProvider

func isSamplerKind(kind engine.VoiceKind) bool {
	return kind == engine.VoiceSample || kind == engine.VoicePrepared
}

func kitHasSampler(spec *engine.TrackConfig) bool {
	if spec.Kind != engine.VoiceDrums || spec.Kit == nil {
		return false
	}
	for i := range spec.Kit {
		if spec.Kit[i].Kind == engine.KitLaneSampler {
			return true
		}
	}
	return false
}
