//go:build !tinygo || band

package kernelimage

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
)

// assetID is the ID of a region's PCM: the first 8 little-endian bytes of
// the SHA-256 of its float32 PCM samples (left then right).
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
