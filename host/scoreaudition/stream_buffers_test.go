package scoreaudition

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func writeMonoFloatWAV(t *testing.T, path string, samples []float32) {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+len(samples)*4))
	b.WriteString("WAVEfmt ")
	_ = binary.Write(&b, binary.LittleEndian, uint32(16))
	_ = binary.Write(&b, binary.LittleEndian, uint16(3))
	_ = binary.Write(&b, binary.LittleEndian, uint16(1))
	_ = binary.Write(&b, binary.LittleEndian, uint32(48000))
	_ = binary.Write(&b, binary.LittleEndian, uint32(48000*4))
	_ = binary.Write(&b, binary.LittleEndian, uint16(4))
	_ = binary.Write(&b, binary.LittleEndian, uint16(32))
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(samples)*4))
	for _, sample := range samples {
		_ = binary.Write(&b, binary.LittleEndian, math.Float32bits(sample))
	}
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadFloatWAVFramesBufferedAccessEquivalence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "stereo.wav")
	sig := stereo{L: make([]float32, 40000), R: make([]float32, 40000)}
	for i := range sig.L {
		sig.L[i] = float32(i) / 17
		sig.R[i] = -float32(i) / 29
	}
	writeTestFloatStem(t, path, sig)

	// Mix nearby, repeated, backward, negative and past-end requests. This
	// crosses read-block boundaries while preserving caller request order.
	frames := []int{0, 1, 8191, 8192, 16383, 16384, 39999, 100, 8192, -1, 40000}
	got, err := readFloatWAVFrames(path, frames)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(frames) {
		t.Fatalf("returned %d samples for %d frames", len(got), len(frames))
	}
	for i, frame := range frames {
		var want [2]float64
		if frame >= 0 && frame < sig.Len() {
			want = [2]float64{float64(sig.L[frame]), float64(sig.R[frame])}
		}
		if got[i] != want {
			t.Errorf("request %d (frame %d): got %v, want %v", i, frame, got[i], want)
		}
	}
}

func TestReadFloatWAVFramesMonoAndEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mono.wav")
	samples := []float32{0.25, -0.5, 1}
	writeMonoFloatWAV(t, path, samples)
	got, err := readFloatWAVFrames(path, []int{2, 0, 3, -1, 1})
	if err != nil {
		t.Fatal(err)
	}
	for i, frame := range []int{2, 0, 3, -1, 1} {
		var want [2]float64
		if frame >= 0 && frame < len(samples) {
			want = [2]float64{float64(samples[frame]), float64(samples[frame])}
		}
		if got[i] != want {
			t.Errorf("request %d (frame %d): got %v, want %v", i, frame, got[i], want)
		}
	}
	empty, err := readFloatWAVFrames(path, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty request: got %v, err %v", empty, err)
	}
}
