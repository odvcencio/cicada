package audioasset

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"testing"
)

type shortPCMWriter struct{}

func (shortPCMWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func TestFloatWriter(t *testing.T) {
	for _, stereo := range []bool{false, true} {
		var data bytes.Buffer
		w := NewFloatWriter(&data)
		var expected []byte
		for _, size := range []int{0, 1, 511, 8199, 65537, 32} {
			l := make([]float32, size)
			var r []float32
			if stereo {
				r = make([]float32, size)
			}
			for i := range l {
				l[i] = float32(i-10) / 2048
				expected = binary.LittleEndian.AppendUint32(expected, math.Float32bits(l[i]))
				if stereo {
					r[i] = -l[i]
					expected = binary.LittleEndian.AppendUint32(expected, math.Float32bits(r[i]))
				}
			}
			if err := w.WriteFrames(l, r); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Flush(); err != nil || !bytes.Equal(data.Bytes(), expected) {
			t.Fatal("PCM bytes", err, data.Len())
		}
		if err := w.Flush(); err != nil || data.Len() != len(expected) {
			t.Fatal("repeated flush", err)
		}
	}
	w := NewFloatWriter(shortPCMWriter{})
	if err := w.WriteFrames(make([]float32, 8200), nil); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal(err)
	}
	w = NewFloatWriter(io.Discard)
	invalid := []float32{float32(math.NaN())}
	if w.WriteFrames(invalid, nil) == nil || w.WriteFrames([]float32{1}, invalid) == nil || w.WriteFrames([]float32{1}, []float32{}) == nil {
		t.Fatal("invalid PCM")
	}
}
