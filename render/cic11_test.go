package render

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"m31labs.dev/cicada/internal/testwav"
	"m31labs.dev/cicada/notation"
)

// cic11Chunk builds one RIFF chunk (8-byte header, payload, pad byte when the
// payload is odd), as a BWF writer would emit it.
func cic11Chunk(id string, payload []byte) []byte {
	var b bytes.Buffer
	b.WriteString(id)
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(payload)))
	b.Write(payload)
	if len(payload)%2 == 1 {
		b.WriteByte(0)
	}
	return b.Bytes()
}

// cic11Offsets lists the (id, header offset, payload size) of every chunk in a
// plain render, whose layout is the fixed 44-byte header plus a trailing cica.
func cic11ChunkAt(t *testing.T, data []byte, id string) int {
	t.Helper()
	for at := 12; at+8 <= len(data); {
		size := int(binary.LittleEndian.Uint32(data[at+4 : at+8]))
		if string(data[at:at+4]) == id {
			return at
		}
		at += 8 + size + size%2
	}
	t.Fatalf("chunk %q not found", id)
	return -1
}

func cic11FixRIFFSize(data []byte) {
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(data)-8))
}

func cic11InsertBefore(t *testing.T, data, chunk []byte, id string) []byte {
	t.Helper()
	at := cic11ChunkAt(t, data, id)
	out := make([]byte, 0, len(data)+len(chunk))
	out = append(out, data[:at]...)
	out = append(out, chunk...)
	out = append(out, data[at:]...)
	cic11FixRIFFSize(out)
	return out
}

func cic11PlainWAV(t *testing.T, bits int) []byte {
	t.Helper()
	score, diagnostics := notation.Parse([]byte(testScore))
	if len(diagnostics) != 0 {
		t.Fatalf("score diagnostics: %+v", diagnostics)
	}
	var output bytes.Buffer
	if _, err := WAV(score, Options{SampleRate: 48_000, Bits: bits, Bars: 1, TailSec: .25}, &output); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func cic11Write(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cic11.wav")
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func cic11VerifyOptions(bits int) VerifyOptions {
	return VerifyOptions{SampleRate: 48_000, Bits: bits, Bars: 1, TailSec: .25, PeakMaxDB: 0, DCMaxDB: 0}
}

func cic11SameSignal(a, b VerifyReport) bool {
	return a.Frames == b.Frames && a.Peak == b.Peak && a.PeakDB == b.PeakDB &&
		a.TruePeakDBTP == b.TruePeakDBTP && a.RMSDBFS == b.RMSDBFS &&
		a.IntegratedLUFS == b.IntegratedLUFS && a.LoudnessRange == b.LoudnessRange &&
		a.MaxMomentaryLUFS == b.MaxMomentaryLUFS && a.MaxShortTermLUFS == b.MaxShortTermLUFS &&
		a.DC == b.DC && a.DCDB == b.DCDB && a.DCLeft == b.DCLeft && a.DCRight == b.DCRight &&
		a.ClippedSamples == b.ClippedSamples && a.CeilingSamples == b.CeilingSamples
}

func TestCIC11VerifyAcceptsTaggedLayoutsAtEveryDepth(t *testing.T) {
	for _, bits := range []int{16, 24, 32} {
		t.Run(strconv.Itoa(bits), func(t *testing.T) {
			plain := cic11PlainWAV(t, bits)
			opts := cic11VerifyOptions(bits)
			want, err := VerifyWAV(cic11Write(t, plain), opts)
			if err != nil {
				t.Fatalf("plain verify: %v", err)
			}
			wantMeasured, err := MeasureRenderedWAV(cic11Write(t, plain), 48_000, bits)
			if err != nil {
				t.Fatalf("plain measure: %v", err)
			}
			// A delivered file like InsertBWF writes: an odd-sized bext before
			// the PCM and an odd-sized ancillary chunk between PCM and the
			// trailing cica chunk.
			tagged := cic11InsertBefore(t, plain, cic11Chunk("bext", []byte(" odd")), "data")
			tagged = cic11InsertBefore(t, tagged, cic11Chunk("JUNK", []byte("12345")), "cica")
			got, err := VerifyWAV(cic11Write(t, tagged), opts)
			if err != nil {
				t.Fatalf("tagged verify: %v", err)
			}
			if !cic11SameSignal(want, got) {
				t.Fatalf("tagged report differs:\nplain  %+v\ntagged %+v", want, got)
			}
			gotMeasured, err := MeasureRenderedWAV(cic11Write(t, tagged), 48_000, bits)
			if err != nil {
				t.Fatalf("tagged measure: %v", err)
			}
			if !cic11SameSignal(wantMeasured, gotMeasured) {
				t.Fatalf("tagged measurement differs:\nplain  %+v\ntagged %+v", wantMeasured, gotMeasured)
			}
		})
	}
}

func TestCIC11VerifyRejectsMalformedTaggedLayouts(t *testing.T) {
	plain := cic11PlainWAV(t, 24)
	opts := cic11VerifyOptions(24)
	tagged := cic11InsertBefore(t, plain, cic11Chunk("bext", []byte("Desc")), "data")

	empty := func() []byte {
		dataAt := cic11ChunkAt(t, plain, "data")
		cicaAt := cic11ChunkAt(t, plain, "cica")
		out := make([]byte, 0, cicaAt+8+(len(plain)-cicaAt))
		out = append(out, plain[:dataAt+8]...)
		binary.LittleEndian.PutUint32(out[dataAt+4:dataAt+8], 0)
		out = append(out, plain[cicaAt:]...)
		cic11FixRIFFSize(out)
		return out
	}
	fmt18 := func() []byte {
		out := make([]byte, 0, len(plain)+2)
		out = append(out, plain[:36]...)
		out = append(out, 0, 0) // cbSize = 0: an 18-byte fmt chunk
		out = append(out, plain[36:]...)
		binary.LittleEndian.PutUint32(out[16:20], 18)
		cic11FixRIFFSize(out)
		return out
	}
	overflow := func() []byte {
		out := bytes.Clone(tagged)
		bextAt := cic11ChunkAt(t, out, "bext")
		binary.LittleEndian.PutUint32(out[bextAt+4:], 0xffffffff)
		return out
	}
	cases := map[string][]byte{
		"truncated file":       tagged[:len(tagged)-1],
		"chunk exceeds RIFF":   overflow(),
		"duplicate data chunk": cic11InsertBefore(t, tagged, cic11Chunk("data", make([]byte, 6)), "cica"),
		"duplicate fmt chunk":  cic11InsertBefore(t, tagged, plain[12:36], "data"),
		"duplicate cica chunk": func() []byte {
			cicaAt := cic11ChunkAt(t, plain, "cica")
			out := append(bytes.Clone(tagged), plain[cicaAt:]...)
			cic11FixRIFFSize(out)
			return out
		}(),
		"empty PCM":   empty(),
		"18-byte fmt": fmt18(),
		"mono WAV":    testwav.Bytes(48_000, 1, 24, 24, 1),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			path := cic11Write(t, data)
			if _, err := VerifyWAV(path, opts); err == nil {
				t.Fatal("verify accepted a malformed WAV")
			}
			if name == "duplicate cica chunk" {
				// Measuring needs no timing chunk, so a duplicated one is
				// only a verification failure, not a measurement one.
				return
			}
			if _, err := MeasureRenderedWAV(path, 48_000, 24); err == nil {
				t.Fatal("measure accepted a malformed WAV")
			}
		})
	}
}

func TestCIC11VerifyRejectsNonfiniteLimits(t *testing.T) {
	path := cic11Write(t, cic11PlainWAV(t, 24))
	for name, mutate := range map[string]func(*VerifyOptions){
		"NaN peak":     func(o *VerifyOptions) { o.PeakMaxDB = math.NaN() },
		"+Inf peak":    func(o *VerifyOptions) { o.PeakMaxDB = math.Inf(1) },
		"-Inf peak":    func(o *VerifyOptions) { o.PeakMaxDB = math.Inf(-1) },
		"NaN DC":       func(o *VerifyOptions) { o.DCMaxDB = math.NaN() },
		"+Inf DC":      func(o *VerifyOptions) { o.DCMaxDB = math.Inf(1) },
		"-Inf DC":      func(o *VerifyOptions) { o.DCMaxDB = math.Inf(-1) },
		"NaN tail":     func(o *VerifyOptions) { o.TailSec = math.NaN() },
		"NaN LUFS":     func(o *VerifyOptions) { o.CheckLUFS, o.LUFSTarget = true, math.NaN() },
		"NaN truepeak": func(o *VerifyOptions) { o.CheckTruePeak, o.TruePeakMaxDBTP = true, math.NaN() },
	} {
		t.Run(name, func(t *testing.T) {
			opts := cic11VerifyOptions(24)
			mutate(&opts)
			if _, err := VerifyWAV(path, opts); err == nil {
				t.Fatal("verify accepted a nonfinite limit")
			}
		})
	}
}
