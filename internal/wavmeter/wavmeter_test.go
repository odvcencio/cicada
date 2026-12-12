package wavmeter

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/mewkiz/flac"
	"github.com/mewkiz/flac/frame"
	"github.com/mewkiz/flac/meta"
)

type wavSpec struct {
	rate        int
	bits        int
	float       bool
	extensible  bool
	listChunk   bool
	channels    [][]float64 // one slice per channel
	truncateBy  int
	extraBefore bool
}

func chunk(id string, body []byte) []byte {
	out := append([]byte(id), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(body)))
	out = append(out, body...)
	if len(body)&1 == 1 {
		out = append(out, 0)
	}
	return out
}

func wavBytes(s wavSpec) []byte {
	n := len(s.channels[0])
	ch := len(s.channels)
	width := s.bits / 8
	align := ch * width
	var f []byte
	put16 := func(v uint16) { f = binary.LittleEndian.AppendUint16(f, v) }
	put32 := func(v uint32) { f = binary.LittleEndian.AppendUint32(f, v) }
	code := uint16(1)
	if s.float {
		code = 3
	}
	if s.extensible {
		put16(0xfffe)
	} else {
		put16(code)
	}
	put16(uint16(ch))
	put32(uint32(s.rate))
	put32(uint32(s.rate * align))
	put16(uint16(align))
	put16(uint16(s.bits))
	if s.extensible {
		put16(22)
		put16(uint16(s.bits))
		mask := uint32(4)
		if ch == 2 {
			mask = 3
		}
		put32(mask)
		f = append(f, byte(code), 0, 0, 0, 0, 0, 0x10, 0, 0x80, 0, 0, 0xaa, 0, 0x38, 0x9b, 0x71)
	}
	data := make([]byte, 0, n*align)
	for i := 0; i < n; i++ {
		for c := 0; c < ch; c++ {
			x := s.channels[c][i]
			switch {
			case s.float:
				data = binary.LittleEndian.AppendUint32(data, math.Float32bits(float32(x)))
			case s.bits == 16:
				data = binary.LittleEndian.AppendUint16(data, uint16(int16(clampInt(x, 32768))))
			case s.bits == 24:
				v := clampInt(x, 8388608)
				data = append(data, byte(v), byte(v>>8), byte(v>>16))
			default:
				data = binary.LittleEndian.AppendUint32(data, uint32(int32(clampInt(x, 2147483648))))
			}
		}
	}
	body := []byte("WAVE")
	body = append(body, chunk("fmt ", f)...)
	if s.listChunk {
		body = append(body, chunk("LIST", append([]byte("INFOISFT"), 5, 0, 0, 0, 'c', 'i', 'c', 'a', 0, 0))...)
	}
	body = append(body, chunk("data", data)...)
	out := append([]byte("RIFF"), 0, 0, 0, 0)
	out = append(out, body...)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-8))
	return out[:len(out)-s.truncateBy]
}

func clampInt(x, scale float64) int64 {
	v := math.Round(x * scale)
	if v > scale-1 {
		v = scale - 1
	}
	if v < -scale {
		v = -scale
	}
	return int64(v)
}

func sine(rate int, seconds, freq, amp, phase float64, start int) []float64 {
	n := int(math.Round(seconds * float64(rate)))
	out := make([]float64, n)
	for i := range out {
		out[i] = amp * math.Sin(2*math.Pi*freq*float64(i+start)/float64(rate)+phase)
	}
	return out
}

type part struct{ db, seconds float64 }

func sequence(rate int, parts []part) []float64 {
	var out []float64
	for _, p := range parts {
		out = append(out, sine(rate, p.seconds, 1000, math.Pow(10, p.db/20), 0, len(out))...)
	}
	return out
}

func writeTemp(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func measure(t *testing.T, name string, s wavSpec) Report {
	t.Helper()
	rep, err := MeasureFile(writeTemp(t, name, wavBytes(s)))
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func near(t *testing.T, name string, got *float64, want, tol float64) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s is null, want %v", name, want)
	}
	if math.Abs(*got-want) > tol {
		t.Errorf("%s = %.4f, want %.4f +/- %.2f", name, *got, want, tol)
	}
}

func TestEBUTech3341Integrated(t *testing.T) {
	cases := []struct {
		name  string
		parts []part
		want  float64
	}{
		{"case1", []part{{-23, 20}}, -23},
		{"case2", []part{{-33, 20}}, -33},
		{"case3", []part{{-36, 10}, {-23, 60}, {-36, 10}}, -23},
		{"case4", []part{{-72, 10}, {-36, 10}, {-23, 60}, {-36, 10}, {-72, 10}}, -23},
	}
	for _, rate := range []int{48000, 44100} {
		for _, tc := range cases {
			if rate != 48000 && tc.name != "case1" {
				continue
			}
			t.Run(tc.name, func(t *testing.T) {
				x := sequence(rate, tc.parts)
				rep := measure(t, tc.name+".wav", wavSpec{rate: rate, bits: 32, float: true, channels: [][]float64{x, x}})
				near(t, "integrated_lufs", rep.IntegratedLUFS, tc.want, 0.1)
			})
		}
	}
}

func TestEBUTech3342Range(t *testing.T) {
	cases := []struct {
		levels []float64
		want   float64
	}{
		{[]float64{-20, -30}, 10},
		{[]float64{-20, -15}, 5},
		{[]float64{-40, -20}, 20},
		{[]float64{-50, -35, -20, -35, -50}, 15},
	}
	for i, tc := range cases {
		var parts []part
		for _, db := range tc.levels {
			parts = append(parts, part{db, 20})
		}
		x := sequence(48000, parts)
		rep := measure(t, "lra.wav", wavSpec{rate: 48000, bits: 32, float: true, channels: [][]float64{x, x}})
		near(t, "loudness_range_lu case "+string(rune('1'+i)), rep.LoudnessRangeLU, tc.want, 0.1)
	}
}

func TestTruePeakOfTwelveKilohertzSine(t *testing.T) {
	x := sine(48000, 2, 12000, 0.5, math.Pi/4, 0)
	// Taper 10 ms at each end, as EBU Tech 3341 tapers its true-peak
	// tones: the meter measures the file's boundaries too, and an
	// untapered edge adds its own overshoot.
	fade := 48000 / 100
	for i := 0; i < fade; i++ {
		x[i] *= float64(i) / float64(fade)
		x[len(x)-1-i] *= float64(i) / float64(fade)
	}
	rep := measure(t, "tp.wav", wavSpec{rate: 48000, bits: 32, float: true, channels: [][]float64{x, x}})
	near(t, "true_peak_dbtp", rep.TruePeakDBTP, -6.02, 0.1)
	near(t, "sample_peak_dbfs", rep.SamplePeakDBFS, -9.03, 0.05)
}

func TestMono16Bit(t *testing.T) {
	x := sine(48000, 5, 1000, math.Pow(10, -23.0/20), 0, 0)
	rep := measure(t, "mono.wav", wavSpec{rate: 48000, bits: 16, channels: [][]float64{x}})
	if rep.Channels != 1 || rep.BitDepth != 16 || rep.Format != "wav" || rep.Encoding != "pcm" {
		t.Fatalf("report header = %+v", rep)
	}
	// One channel counts once (no dual-mono doubling): a stereo copy of
	// this -23 dBFS tone reads -23 LUFS, so the mono file reads 3 LU lower.
	near(t, "integrated_lufs", rep.IntegratedLUFS, -26.02, 0.1)
	near(t, "rms_dbfs", rep.RMSDBFS, -26.01, 0.05)
	near(t, "crest_factor_db", rep.CrestFactorDB, 3.01, 0.05)
	if len(rep.DCDBFS) != 1 {
		t.Fatalf("dc_dbfs has %d entries, want 1", len(rep.DCDBFS))
	}
}

func TestExtensible24BitWithListChunk(t *testing.T) {
	x := sine(48000, 5, 1000, math.Pow(10, -20.0/20), 0, 0)
	rep := measure(t, "ext.wav", wavSpec{rate: 48000, bits: 24, extensible: true, listChunk: true, channels: [][]float64{x, x}})
	if rep.BitDepth != 24 || rep.Channels != 2 {
		t.Fatalf("report header = %+v", rep)
	}
	near(t, "integrated_lufs", rep.IntegratedLUFS, -20, 0.1)
	if *rep.Frames != int64(len(x)) {
		t.Fatalf("frames = %d, want %d", *rep.Frames, len(x))
	}
}

func TestSilenceIsNullAndSilent(t *testing.T) {
	z := make([]float64, 48000*4)
	rep := measure(t, "silence.wav", wavSpec{rate: 48000, bits: 16, channels: [][]float64{z, z}})
	if rep.Silent == nil || !*rep.Silent {
		t.Fatal("silent is not true")
	}
	for name, v := range map[string]*float64{
		"integrated": rep.IntegratedLUFS, "range": rep.LoudnessRangeLU, "momentary": rep.MaxMomentaryLUFS,
		"short": rep.MaxShortTermLUFS, "tp": rep.TruePeakDBTP, "sp": rep.SamplePeakDBFS, "rms": rep.RMSDBFS,
		"plr": rep.PLRDB, "crest": rep.CrestFactorDB,
	} {
		if v != nil {
			t.Errorf("%s = %v, want null", name, *v)
		}
	}
	if rep.DCDBFS[0] != nil || rep.DCDBFS[1] != nil {
		t.Error("dc_dbfs is not null")
	}
}

func TestShortFileHasNullRangeAndShortTerm(t *testing.T) {
	x := sine(48000, 1, 1000, 0.1, 0, 0)
	rep := measure(t, "short.wav", wavSpec{rate: 48000, bits: 16, channels: [][]float64{x, x}})
	if rep.IntegratedLUFS == nil || rep.LoudnessRangeLU != nil || rep.MaxShortTermLUFS != nil {
		t.Fatalf("integrated=%v range=%v short=%v", rep.IntegratedLUFS, rep.LoudnessRangeLU, rep.MaxShortTermLUFS)
	}
}

func TestClippedSamplesAndDC(t *testing.T) {
	x := make([]float64, 48000)
	for i := range x {
		x[i] = 0.1
	}
	x[10], x[20] = 1, -1
	rep := measure(t, "clip.wav", wavSpec{rate: 48000, bits: 16, channels: [][]float64{x, x}})
	if *rep.ClippedSamples != 4 {
		t.Fatalf("clipped = %d, want 4", *rep.ClippedSamples)
	}
	near(t, "dc ch1", rep.DCDBFS[0], -20, 0.05)
}

func TestUnsupportedSampleRate(t *testing.T) {
	x := sine(88200, 1, 1000, 0.1, 0, 0)
	_, err := MeasureFile(writeTemp(t, "88.wav", wavBytes(wavSpec{rate: 88200, bits: 16, channels: [][]float64{x}})))
	var me *Error
	if !errors.As(err, &me) || me.Code != CodeUnsupportedSampleRate {
		t.Fatalf("err = %v, want %s", err, CodeUnsupportedSampleRate)
	}
}

func TestTruncatedAndForeignFiles(t *testing.T) {
	x := sine(48000, 1, 1000, 0.1, 0, 0)
	rep, err := MeasureFile(writeTemp(t, "cut.wav", wavBytes(wavSpec{rate: 48000, bits: 16, channels: [][]float64{x}, truncateBy: 1000})))
	var me *Error
	if !errors.As(err, &me) || me.Code != CodeInvalidWAV || rep.Error == nil {
		t.Fatalf("truncated: err = %v", err)
	}
	if _, err := MeasureFile(writeTemp(t, "x.txt", []byte("hello world"))); !errors.As(err, &me) || me.Code != CodeUnknownFormat {
		t.Fatalf("foreign: err = %v", err)
	}
	if _, err := MeasureFile(filepath.Join(t.TempDir(), "missing.wav")); !errors.As(err, &me) || me.Code != CodeNotFound {
		t.Fatalf("missing: err = %v", err)
	}
}

func flacBytes(t *testing.T, rate, bits int, channels [][]float64) []byte {
	t.Helper()
	return flacBytesWithFrameRate(t, rate, rate, bits, channels)
}

// flacBytesWithFrameRate writes STREAMINFO with rate and every frame header
// with frameRate; 0 codes "sample rate from STREAMINFO".
func flacBytesWithFrameRate(t *testing.T, rate, frameRate, bits int, channels [][]float64) []byte {
	t.Helper()
	n := len(channels[0])
	info := &meta.StreamInfo{BlockSizeMin: 4096, BlockSizeMax: 4096, SampleRate: uint32(rate), NChannels: uint8(len(channels)), BitsPerSample: uint8(bits), NSamples: uint64(n)}
	var out bytes.Buffer
	enc, err := flac.NewEncoder(&out, info)
	if err != nil {
		t.Fatal(err)
	}
	scale := math.Ldexp(1, bits-1)
	layout := frame.ChannelsMono
	if len(channels) == 2 {
		layout = frame.ChannelsLR
	}
	for start, num := 0, uint64(0); start < n; start, num = start+4096, num+1 {
		end := min(start+4096, n)
		f := &frame.Frame{Header: frame.Header{HasFixedBlockSize: true, BlockSize: uint16(end - start), SampleRate: uint32(frameRate), Channels: layout, BitsPerSample: uint8(bits), Num: num}}
		for _, ch := range channels {
			samples := make([]int32, end-start)
			for i := range samples {
				samples[i] = int32(clampInt(ch[start+i], scale))
			}
			f.Subframes = append(f.Subframes, &frame.Subframe{SubHeader: frame.SubHeader{Pred: frame.PredVerbatim}, NSamples: end - start, Samples: samples})
		}
		if err := enc.WriteFrame(f); err != nil {
			t.Fatal(err)
		}
	}
	if err := enc.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestFLACMatchesWAV(t *testing.T) {
	x := sine(44100, 5, 1000, math.Pow(10, -23.0/20), 0, 0)
	y := sine(44100, 5, 440, 0.2, 0, 0)
	chans := [][]float64{x, y}
	want := measure(t, "ref.wav", wavSpec{rate: 44100, bits: 24, channels: chans})
	got, err := MeasureFile(writeTemp(t, "a.flac", flacBytes(t, 44100, 24, chans)))
	if err != nil {
		t.Fatal(err)
	}
	if got.Format != "flac" || got.BitDepth != 24 || got.Channels != 2 || *got.Frames != int64(len(x)) {
		t.Fatalf("flac header = %+v", got)
	}
	near(t, "integrated_lufs", got.IntegratedLUFS, *want.IntegratedLUFS, 1e-6)
	near(t, "true_peak_dbtp", got.TruePeakDBTP, *want.TruePeakDBTP, 1e-6)
	// A cut FLAC fails with its own code.
	full := flacBytes(t, 44100, 24, chans)
	_, err = MeasureFile(writeTemp(t, "cut.flac", full[:len(full)-3000]))
	var me *Error
	if !errors.As(err, &me) || me.Code != CodeInvalidFLAC {
		t.Fatalf("truncated flac: err = %v", err)
	}
}

func TestMonoFLAC(t *testing.T) {
	x := sine(48000, 5, 1000, math.Pow(10, -23.0/20), 0, 0)
	got, err := MeasureFile(writeTemp(t, "m.flac", flacBytes(t, 48000, 16, [][]float64{x})))
	if err != nil {
		t.Fatal(err)
	}
	if got.Channels != 1 {
		t.Fatalf("channels = %d", got.Channels)
	}
	near(t, "integrated_lufs", got.IntegratedLUFS, -26.02, 0.1)
}

func TestFLACFrameRateFromStreamInfo(t *testing.T) {
	x := sine(44100, 2, 1000, 0.3, 0, 0)
	want, err := MeasureFile(writeTemp(t, "ref.flac", flacBytes(t, 44100, 16, [][]float64{x})))
	if err != nil {
		t.Fatal(err)
	}
	got, err := MeasureFile(writeTemp(t, "zero.flac", flacBytesWithFrameRate(t, 44100, 0, 16, [][]float64{x})))
	if err != nil {
		t.Fatalf("a frame header that takes the rate from STREAMINFO must be accepted: %v", err)
	}
	if got.SampleRate != 44100 || *got.Frames != *want.Frames {
		t.Fatalf("got %+v want %+v", got, want)
	}
}
