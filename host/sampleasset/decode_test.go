package sampleasset

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/internal/testwav"
	"m31labs.dev/cicada/project"
)

func decodeFixture(t testing.TB, channels, bits, format, frames int) *WAVSource {
	t.Helper()
	dir := t.TempDir()
	data := testwav.Bytes(48000, channels, bits, frames, format)
	for i := range frames * channels {
		b := data[44+i*(bits/8):]
		// Exercise all low bits and both signs, including PCM values
		// that round when stored in float32.
		raw := uint32(i) * 0x9e3779b9
		switch {
		case format == 3:
			v := float32(int32(raw)) / 2147483648
			binary.LittleEndian.PutUint32(b, math.Float32bits(v))
		case bits == 16:
			binary.LittleEndian.PutUint16(b, uint16(raw))
		case bits == 24:
			b[0], b[1], b[2] = byte(raw), byte(raw>>8), byte(raw>>16)
		default:
			binary.LittleEndian.PutUint32(b, raw)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "edge.wav"), data, 0600); err != nil {
		t.Fatal(err)
	}
	a := project.Asset{Path: "edge.wav", Format: "wav", SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Frames: int64(frames), Channels: channels, RateHz: 48000}
	s, err := OpenStream(dir, a)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestStreamDecodePrecision(t *testing.T) {
	for _, channels := range []int{1, 2} {
		for _, enc := range [][2]int{{16, 1}, {24, 1}, {32, 1}, {32, 3}} {
			bits, format := enc[0], enc[1]
			s := decodeFixture(t, channels, bits, format, 3217)
			l, r := make([]float32, 3111), make([]float32, 3111)
			if err := s.ReadFrames(t.Context(), 67, l, r); err != nil {
				t.Fatal(err)
			}
			for ch, plane := range [][]float32{l, r} {
				for i, v := range plane {
					raw := uint32((i+67)*channels+ch%channels) * 0x9e3779b9
					scaled := int32(raw << (32 - bits))
					want := float32(float64(scaled) / 2147483648)
					if math.Float32bits(v) != math.Float32bits(want) {
						t.Fatalf("%d channels %d bit format %d sample %d channel %d: %g want %g", channels, bits, format, i, ch, v, want)
					}
				}
			}
		}
	}
}

func TestStreamFirstNonFinite(t *testing.T) {
	pcm := make([]byte, 2400*8)
	for _, order := range [][2]int{{1277, 1451}, {1732, 1277}} {
		clear(pcm)
		binary.LittleEndian.PutUint32(pcm[8*order[0]:], 0x7fc00000)
		binary.LittleEndian.PutUint32(pcm[8*order[1]+4:], 0xff800000)
		s := WAVSource{reader: bytes.NewReader(pcm), header: audioasset.WAVHeader{Frames: 2400, BitDepth: 32, Channels: 2, Encoding: "float"}}
		err := s.ReadFrames(t.Context(), 31, make([]float32, 2000), make([]float32, 2000))
		if err == nil || !strings.Contains(err.Error(), "frame 1277") {
			t.Fatal("expected first invalid frame in either plane", err)
		}
	}
}

func BenchmarkStreamDecode(b *testing.B) {
	const count = 48000
	for _, channels := range []int{1, 2} {
		for _, enc := range [][2]int{{16, 1}, {24, 1}, {32, 1}, {32, 3}} {
			bits, format := enc[0], enc[1]
			b.Run(fmt.Sprintf("%dch/%d/%d", channels, bits, format), func(b *testing.B) {
				s := decodeFixture(b, channels, bits, format, count)
				l, r := make([]float32, count), make([]float32, count)
				b.SetBytes(int64(count * channels * bits / 8))
				b.ReportAllocs()
				for b.Loop() {
					if err := s.ReadFrames(b.Context(), 0, l, r); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
