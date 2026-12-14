package gosxhost

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"

	"m31labs.dev/cicada/sdk/director"
)

// Kernel flavors. A score needs the smallest kernel that has its features;
// cicada game-score picks one and records it in the pack.
const (
	KernelCore        = 0 // make build-kernel-wasm
	KernelVocals      = 1 // make build-vocals-wasm (track effects)
	KernelKeys        = 2 // make build-keys-wasm
	KernelModular     = 3 // make build-modular-wasm
	KernelKeysModular = 4 // make build-keys-modular-wasm
	KernelBand        = 5 // make build-band-wasm: 128 voices, sampler chords, kit lanes, sample bank
)

// KernelName returns the file name make writes for a kernel flavor.
func KernelName(flavor uint8) string {
	switch flavor {
	case KernelCore:
		return "cicada-kernel.wasm"
	case KernelVocals:
		return "cicada-vocals.wasm"
	case KernelKeys:
		return "cicada-keys.wasm"
	case KernelModular:
		return "cicada-modular.wasm"
	case KernelKeysModular:
		return "cicada-keys-modular.wasm"
	case KernelBand:
		return "cicada-band.wasm"
	}
	return ""
}

const (
	packMagic   = "CICSCORE"
	packVersion = 1
	packHeader  = 32
)

// Pack is the score artifact a game ships: a compiled kernel image plus the
// control manifest that names the score's scenes (states), intensity macros
// and stingers. Both are tied to one sample rate.
type Pack struct {
	// Kernel is the flavor of kernel module the image needs.
	Kernel uint8
	// SampleRate is the AudioContext rate the pack was compiled for.
	SampleRate int
	// TempoMilli is the score's opening tempo in thousandths of a BPM.
	TempoMilli uint32
	// RequiredCapabilities is the kernel capability mask the image needs.
	RequiredCapabilities uint32
	// Image is the compiled kernel image (CIC1).
	Image []byte
	// Surface is the Game Director control manifest.
	Surface director.Surface
	// Needs lists the sample assets the image reads from the host's sample
	// bank (a band image built with ExternalPCM). The host reserves each in
	// the kernel with gosx_audio_pcm_alloc and fills it before init. Empty for
	// every other image.
	Needs []Need
}

// Need is one sample asset of a band image: the ID the bank lists it under (see
// kernelimage.Need), its rate in Hz, its frame count and whether it has two
// channels. The kernel buffer holds Frames float32 samples per channel, left
// channel first.
type Need struct {
	ID     uint64
	Rate   uint32
	Frames uint32
	Stereo bool
}

const needSize = 17

// Info returns the metadata the GoSX host needs next to the image. Its fields
// match worklet.ImageInfo.
func (p *Pack) Info() (tempoMilli int, requiredCapabilities uint32) {
	return int(p.TempoMilli), p.RequiredCapabilities
}

// Check refuses a pack the backend cannot play, naming each missing
// capability. A game calls it after ParsePack and before kernel.Start and
// node.Replace. Skipping Check lets a metered pack play against this
// backend's fixed 4/4 bar clock: GoSX itself accepts it. With Check (see
// Backend.CheckRequiredCapabilities) it is refused by name here instead.
func (p *Pack) Check(backend Backend) error {
	return backend.CheckRequiredCapabilities(p.RequiredCapabilities)
}

// Marshal encodes the pack: a 32-byte little-endian header, the manifest JSON,
// the image, and a CRC-32 (IEEE) of everything before it.
//
//	0  magic "CICSCORE"      8  version u16     10 kernel u8   11 reserved
//	12 sample rate u32       16 tempo milli u32 20 capabilities u32
//	24 manifest length u32   28 image length u32
//
// Byte 11 is a flag set: bit 0 says a needs table follows the image, a count
// u32 and then per asset id u64, rate u32, frames u32, stereo u8. A pack with
// no needs keeps byte 11 zero and the layout above, byte for byte.
func (p *Pack) Marshal() ([]byte, error) {
	if p.SampleRate <= 0 {
		return nil, errors.New("gosxhost: pack needs an image and a sample rate")
	}
	// The image is the authority on what it requires: OR its derived
	// capabilities (version-implied bits and the meter bit) into the
	// header mask, so a pack cannot be written with a short mask that
	// hides a requirement its image carries.
	info, err := ParseCIC1Info(p.Image)
	if err != nil {
		return nil, err
	}
	required := p.RequiredCapabilities | info.RequiredCapabilities
	manifest, err := json.Marshal(p.Surface)
	if err != nil {
		return nil, err
	}
	out := make([]byte, packHeader, packHeader+len(manifest)+len(p.Image)+4)
	copy(out, packMagic)
	binary.LittleEndian.PutUint16(out[8:], packVersion)
	out[10] = p.Kernel
	binary.LittleEndian.PutUint32(out[12:], uint32(p.SampleRate))
	binary.LittleEndian.PutUint32(out[16:], p.TempoMilli)
	binary.LittleEndian.PutUint32(out[20:], required)
	binary.LittleEndian.PutUint32(out[24:], uint32(len(manifest)))
	binary.LittleEndian.PutUint32(out[28:], uint32(len(p.Image)))
	out = append(out, manifest...)
	out = append(out, p.Image...)
	if len(p.Needs) > 0 {
		out[11] |= 1
		out = binary.LittleEndian.AppendUint32(out, uint32(len(p.Needs)))
		for _, n := range p.Needs {
			out = binary.LittleEndian.AppendUint64(out, n.ID)
			out = binary.LittleEndian.AppendUint32(out, n.Rate)
			out = binary.LittleEndian.AppendUint32(out, n.Frames)
			stereo := byte(0)
			if n.Stereo {
				stereo = 1
			}
			out = append(out, stereo)
		}
	}
	return binary.LittleEndian.AppendUint32(out, crc32.ChecksumIEEE(out)), nil
}

// ParsePack decodes and checks a pack. The returned Image aliases data.
func ParsePack(data []byte) (*Pack, error) {
	if len(data) < packHeader+4 || string(data[:8]) != packMagic {
		return nil, errors.New("gosxhost: not a Cicada score pack")
	}
	if v := binary.LittleEndian.Uint16(data[8:]); v != packVersion {
		return nil, fmt.Errorf("gosxhost: unsupported pack version %d", v)
	}
	body, sum := data[:len(data)-4], binary.LittleEndian.Uint32(data[len(data)-4:])
	if crc32.ChecksumIEEE(body) != sum {
		return nil, errors.New("gosxhost: score pack is corrupt (checksum mismatch)")
	}
	manifestLen := uint64(binary.LittleEndian.Uint32(data[24:]))
	imageLen := uint64(binary.LittleEndian.Uint32(data[28:]))
	if packHeader+manifestLen+imageLen > uint64(len(body)) || data[11]&^1 != 0 {
		return nil, errors.New("gosxhost: score pack lengths do not match its size")
	}
	rest := uint64(len(body)) - packHeader - manifestLen - imageLen
	var needs []Need
	if data[11]&1 == 0 {
		if rest != 0 {
			return nil, errors.New("gosxhost: score pack lengths do not match its size")
		}
	} else {
		at := packHeader + manifestLen + imageLen
		if rest < 4 {
			return nil, errors.New("gosxhost: score pack needs table is truncated")
		}
		count := uint64(binary.LittleEndian.Uint32(body[at:]))
		if count == 0 || rest != 4+count*needSize {
			return nil, errors.New("gosxhost: score pack needs table does not match its size")
		}
		at += 4
		for i := uint64(0); i < count; i++ {
			needs = append(needs, Need{
				ID:     binary.LittleEndian.Uint64(body[at:]),
				Rate:   binary.LittleEndian.Uint32(body[at+8:]),
				Frames: binary.LittleEndian.Uint32(body[at+12:]),
				Stereo: body[at+16] == 1,
			})
			at += needSize
		}
	}
	p := &Pack{
		Kernel:               data[10],
		SampleRate:           int(binary.LittleEndian.Uint32(data[12:])),
		TempoMilli:           binary.LittleEndian.Uint32(data[16:]),
		RequiredCapabilities: binary.LittleEndian.Uint32(data[20:]),
		Needs:                needs,
	}
	if err := json.Unmarshal(data[packHeader:packHeader+manifestLen], &p.Surface); err != nil {
		return nil, fmt.Errorf("gosxhost: manifest: %w", err)
	}
	if err := p.Surface.Validate(); err != nil {
		return nil, err
	}
	if p.Surface.SampleRate != p.SampleRate {
		return nil, errors.New("gosxhost: manifest and pack sample rates differ")
	}
	p.Image = data[packHeader+manifestLen : packHeader+manifestLen+imageLen]
	// Only after the CRC above has passed is the image trusted enough to
	// read: derive its requirements from its own header and OR any the
	// pack header is missing. A legacy pack (written before the meter bit
	// existed) or a forged-short mask therefore cannot smuggle a metered
	// image past negotiation.
	info, err := ParseCIC1Info(p.Image)
	if err != nil {
		return nil, err
	}
	p.RequiredCapabilities |= info.RequiredCapabilities
	return p, nil
}
