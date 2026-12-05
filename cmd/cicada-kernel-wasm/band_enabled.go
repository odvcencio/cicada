//go:build band

package main

import (
	"unsafe"

	"m31labs.dev/cicada/host/kernelimage"
)

const bandCapabilities = uint32(kernelimage.CapabilityBand)

// The sample bank of the band kernel. A band image names the PCM of its packs
// by ID and leaves it out (kernelimage.Options.ExternalPCM). Before init the
// host reserves one buffer per asset with gosx_audio_pcm_alloc, writes the
// planar float32 PCM into it, and init finds each by ID. The buffers live as
// long as the kernel (it never frees), so a pack's regions point into them.
const maxBankAssets = 512

type bankAsset struct {
	id           uint64
	rate, frames int
	stereo       bool
	left, right  []float32
}

var bankAssets [maxBankAssets]bankAsset
var bankCount int
var bankFrames int

func init() { kernelimage.ExternalPCM = lookupBank }

func lookupBank(id uint64, rate, frames int, stereo bool) ([]float32, []float32, bool) {
	for i := 0; i < bankCount; i++ {
		a := &bankAssets[i]
		if a.id == id {
			if a.rate != rate || a.frames != frames || a.stereo != stereo {
				return nil, nil, false
			}
			return a.left, a.right, true
		}
	}
	return nil, nil, false
}

// gosx_audio_pcm_alloc reserves the PCM buffer of one asset: its ID in two
// halves, rate, frames and 1 for stereo. It returns the byte address of the
// left channel, which the right channel follows. It returns 0 before it has
// room, after init, for an ID it already holds with other dimensions, and for
// an asset over 8 million frames. A second call with the same ID and
// dimensions returns the same buffer, so a host may repeat a call.
//
//go:wasmexport gosx_audio_pcm_alloc
func pcmAlloc(idLow, idHigh uint32, rate, frames, stereo int32) uint32 {
	if audioEngine != nil || frames < 1 || frames > 8<<20 || rate < 8000 || rate > 192000 || stereo < 0 || stereo > 1 {
		return 0
	}
	id := uint64(idLow) | uint64(idHigh)<<32
	for i := 0; i < bankCount; i++ {
		a := &bankAssets[i]
		if a.id == id {
			if a.rate != int(rate) || a.frames != int(frames) || a.stereo != (stereo == 1) {
				return 0
			}
			return uint32(uintptr(unsafe.Pointer(&a.left[0])))
		}
	}
	if bankCount == maxBankAssets {
		return 0
	}
	channels := 1 + int(stereo)
	pcm := make([]float32, int(frames)*channels)
	a := &bankAssets[bankCount]
	a.id, a.rate, a.frames, a.stereo = id, int(rate), int(frames), stereo == 1
	a.left = pcm[:frames]
	if stereo == 1 {
		a.right = pcm[frames:]
	}
	bankCount++
	bankFrames += int(frames) * channels
	return uint32(uintptr(unsafe.Pointer(&pcm[0])))
}

// gosx_audio_pcm_frames returns the sample frames the bank holds, for a host
// that checks what it has filled.
//
//go:wasmexport gosx_audio_pcm_frames
func pcmFrames() int32 { return int32(bankFrames) }
