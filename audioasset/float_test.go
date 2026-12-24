package audioasset

import (
	"bytes"
	"io"
	"math"
	"testing"
)

func TestFloatWAVSizes(t *testing.T) {
	for _, channels := range []int{1, 2} {
		stride := int64(4 * channels)
		last := int64(math.MaxUint32-36) / stride
		for _, frames := range []int64{1, last, last + 1, math.MaxUint32} {
			b, err := FloatWAVHeader(48000, channels, frames)
			if err != nil {
				t.Fatal(err)
			}
			id, n := "RIFF", 44
			if frames > last {
				id, n = "RF64", 80
			}
			if string(b[:4]) != id || len(b) != n {
				t.Fatalf("%d frames x %d: %q %d", frames, channels, b[:4], len(b))
			}
			// The reader advertises the whole file but only the header is readable.
			layout, err := ReadWAVLayout(io.NewSectionReader(bytes.NewReader(b), 0, int64(n)+frames*stride))
			h := layout.Header
			if err != nil || h.Frames != frames || h.DataBytes != frames*stride || h.DataOffset != int64(n) || h.Channels != channels || h.RateHz != 48000 || h.Encoding != "float" || layout.Chunks[len(layout.Chunks)-1].Size != frames*stride {
				t.Fatalf("%+v: %v", layout, err)
			}
		}
	}
	for _, frames := range []int64{-1, 0, math.MaxInt64} {
		if _, err := FloatWAVHeader(48000, 2, frames); err == nil {
			t.Fatalf("accepted %d frames", frames)
		}
	}
}

func TestRF64RejectsCorruption(t *testing.T) {
	for _, pos := range []int{4, 12, 16, 20, 28, 35, 36, 44, 76} {
		b, _ := FloatWAVHeader(48000, 2, 1<<30)
		b[pos] ^= 0x80
		if _, err := ReadWAVHeader(io.NewSectionReader(bytes.NewReader(b), 0, 80+8<<30)); err == nil {
			t.Fatalf("accepted corruption at byte %d", pos)
		}
	}
}
