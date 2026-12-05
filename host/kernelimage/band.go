package kernelimage

import (
	"crypto/sha256"
	"encoding/binary"
	"math"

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

// assetID is the ID of a region's PCM.
func assetID(left, right []float32) uint64 {
	h := sha256.New()
	var b [4]byte
	for _, pcm := range [][]float32{left, right} {
		for _, x := range pcm {
			binary.LittleEndian.PutUint32(b[:], math.Float32bits(x))
			h.Write(b[:])
		}
	}
	var sum [sha256.Size]byte
	return binary.LittleEndian.Uint64(h.Sum(sum[:0]))
}

// AssetID returns the bank ID of a mono or stereo PCM asset (see Need).
func AssetID(left, right []float32) uint64 { return assetID(left, right) }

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
