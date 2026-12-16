package render

import (
	"bytes"
	"io"
	"math"
	"testing"

	"m31labs.dev/cicada/audioasset"
)

type shortStereoWriter struct{ calls int }

func (w *shortStereoWriter) Write(b []byte) (int, error) {
	w.calls++
	if w.calls > 1 {
		return len(b) - 1, nil
	}
	return len(b), nil
}

func TestWAVStereo24(t *testing.T) {
	var b bytes.Buffer
	pcm := make([][2]float32, 4201)
	pcm[0] = [2]float32{.9, -.9}
	if err := WriteStereo24(&b, 48000, pcm, 3); err != nil {
		t.Fatal(err)
	}
	h, err := audioasset.ReadWAVHeader(bytes.NewReader(b.Bytes()))
	if err != nil || h.Frames != 4201 || h.BitDepth != 24 || h.RateHz != 48000 {
		t.Fatal(h, err)
	}
	if err := WriteStereo24(&shortStereoWriter{}, 48000, pcm, 3); err != io.ErrShortWrite {
		t.Fatal(err)
	}
	pcm[0][1] = float32(math.NaN())
	if err := WriteStereo24(io.Discard, 48000, pcm, 3); err == nil {
		t.Fatal("accepted nonfinite input")
	}
}
