package mastercheck

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/loudness"
)

// wav makes a small conventional RIFF file from interleaved stereo samples.
func wav(rate, bits, channels int, floating bool, samples []float32) []byte {
	var data bytes.Buffer
	for _, sample := range samples {
		if floating {
			_ = binary.Write(&data, binary.LittleEndian, math.Float32bits(sample))
			continue
		}
		scale := int64(1) << (bits - 1)
		n := int64(math.Round(float64(sample) * float64(scale)))
		n = max(-scale, min(scale-1, n))
		for i := 0; i < bits/8; i++ {
			data.WriteByte(byte(n >> (8 * i)))
		}
	}
	var out bytes.Buffer
	out.WriteString("RIFF")
	_ = binary.Write(&out, binary.LittleEndian, uint32(36+data.Len()+(data.Len()&1)))
	out.WriteString("WAVEfmt ")
	_ = binary.Write(&out, binary.LittleEndian, uint32(16))
	code := uint16(1)
	if floating {
		code = 3
	}
	_ = binary.Write(&out, binary.LittleEndian, code)
	_ = binary.Write(&out, binary.LittleEndian, uint16(channels))
	_ = binary.Write(&out, binary.LittleEndian, uint32(rate))
	align := channels * bits / 8
	_ = binary.Write(&out, binary.LittleEndian, uint32(rate*align))
	_ = binary.Write(&out, binary.LittleEndian, uint16(align))
	_ = binary.Write(&out, binary.LittleEndian, uint16(bits))
	out.WriteString("data")
	_ = binary.Write(&out, binary.LittleEndian, uint32(data.Len()))
	out.Write(data.Bytes())
	if data.Len()&1 != 0 {
		out.WriteByte(0)
	}
	return out.Bytes()
}

func tone(rate, frames int, amplitude float64, invert bool) []float32 {
	out := make([]float32, 2*frames)
	for i := 0; i < frames; i++ {
		v := float32(amplitude * math.Sin(2*math.Pi*997*float64(i)/float64(rate)))
		out[2*i], out[2*i+1] = v, v
		if invert {
			out[2*i+1] = -v
		}
	}
	return out
}

func checkNear(t *testing.T, label string, got *float64, want, tolerance float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > tolerance {
		t.Fatalf("%s = %v, want %.5f ± %.5f", label, got, want, tolerance)
	}
}

func hasWarning(r Report, code string) bool {
	for _, w := range r.Warnings {
		if w.Code == code {
			return true
		}
	}
	return false
}

func TestFormatsAndMeterAgreement(t *testing.T) {
	for _, tc := range []struct {
		rate, bits int
		floating   bool
	}{
		{44100, 16, false}, {48000, 24, false}, {48000, 32, false}, {48000, 32, true}, {96000, 32, true},
	} {
		samples := tone(tc.rate, tc.rate/2, 0.2, false)
		r, err := Analyze(context.Background(), bytes.NewReader(wav(tc.rate, tc.bits, 2, tc.floating, samples)), -14, -1)
		if err != nil {
			t.Fatalf("%+v: %v", tc, err)
		}
		if r.Schema != Schema || r.SampleRate != tc.rate || r.BitDepth != tc.bits || r.Frames != int64(tc.rate/2) {
			t.Fatalf("%+v: bad metadata %+v", tc, r)
		}
		checkNear(t, "sample peak", r.SamplePeakDBFS, 20*math.Log10(.2), .001)
		checkNear(t, "RMS", r.RMSDBFS, 20*math.Log10(.2/math.Sqrt2), .002)
		checkNear(t, "correlation", r.PhaseCorrelation, 1, 1e-10)
		checkNear(t, "mono loss", r.MonoLossDB, 0, 1e-10)
		if r.SideRMSDBFS != nil || r.SideToMidDB != nil || r.IntegratedLUFS == nil || r.TruePeakDBTP == nil {
			t.Fatalf("bad measurements: %+v", r)
		}
		if tc.floating {
			m, _ := loudness.New(tc.rate)
			for i := 0; i < len(samples); i += 2 {
				m.ProcessSample(samples[i], samples[i+1])
			}
			if err := m.Finish(); err != nil {
				t.Fatal(err)
			}
			res := m.Metrics()
			checkNear(t, "integrated", r.IntegratedLUFS, res.IntegratedLUFS, 0)
			checkNear(t, "true peak", r.TruePeakDBTP, res.TruePeakDBTP, 0)
		}
	}
}

func TestGainAndWarnings(t *testing.T) {
	const rate = 48000
	samples := tone(rate, rate/2, .1, true)
	samples[0] = 1.1
	r, err := Analyze(context.Background(), bytes.NewReader(wav(rate, 32, 2, true, samples)), -5, -1)
	if err != nil {
		t.Fatal(err)
	}
	if r.ClippedSamples != 1 || !hasWarning(r, "clipped_samples") || !hasWarning(r, "ceiling_exceeded") ||
		!hasWarning(r, "target_limited") || !hasWarning(r, "mono_cancellation") {
		t.Fatalf("missing warnings: %+v", r)
	}
	if r.TargetReachable == nil || *r.TargetReachable || r.SafeGainDB == nil || r.CeilingMarginDB == nil {
		t.Fatalf("bad gain recommendation: %+v", r)
	}
	checkNear(t, "safe gain", r.SafeGainDB, *r.CeilingMarginDB, 1e-9)

	r, err = Analyze(context.Background(), bytes.NewReader(wav(rate, 32, 2, true, tone(rate, rate/2, .2, false))), -25, -1)
	if err != nil {
		t.Fatal(err)
	}
	if r.TargetReachable == nil || !*r.TargetReachable || r.RequestedGainDB == nil {
		t.Fatalf("target should be reachable: %+v", r)
	}
	checkNear(t, "safe gain", r.SafeGainDB, *r.RequestedGainDB, 0)
}

func TestSilenceShortAndInvalid(t *testing.T) {
	for _, samples := range [][]float32{make([]float32, 48000), tone(48000, 100, .1, false)} {
		r, err := Analyze(context.Background(), bytes.NewReader(wav(48000, 32, 2, true, samples)), -14, -1)
		if err != nil {
			t.Fatal(err)
		}
		if r.IntegratedLUFS != nil || r.TargetReachable != nil || r.SafeGainDB != nil {
			t.Fatalf("unexpected loudness: %+v", r)
		}
		if _, err := json.Marshal(r); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
	}
	bad := tone(48000, 100, .1, false)
	bad[17] = float32(math.NaN())
	cases := []struct {
		data            []byte
		target, ceiling float64
		want            string
	}{
		{[]byte("bad"), -14, -1, "invalid WAV"},
		{wav(48000, 32, 2, true, bad), -14, -1, "non-finite"},
		{wav(32000, 16, 2, false, tone(32000, 100, .1, false)), -14, -1, "sample rate"},
		{wav(48000, 16, 1, false, []float32{0, 0}), -14, -1, "stereo"},
		{wav(48000, 16, 2, false, []float32{0, 0}), math.NaN(), -1, "finite"},
		{wav(48000, 16, 2, false, []float32{0, 0}), -14, 1, "finite"},
	}
	for _, tc := range cases {
		_, err := Analyze(context.Background(), bytes.NewReader(tc.data), tc.target, tc.ceiling)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("want %q, got %v", tc.want, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Analyze(ctx, bytes.NewReader(nil), -14, -1); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestSectionsCoverFile(t *testing.T) {
	const rate = 44100
	r, err := Analyze(context.Background(), bytes.NewReader(wav(rate, 16, 2, false, tone(rate, 5*rate+rate/2, .1, false))), -14, -1)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Sections) != 2 || r.Sections[0].StartSeconds != 0 || r.Sections[0].EndSeconds != 5 ||
		r.Sections[1].StartSeconds != 5 || r.Sections[1].EndSeconds != 5.5 {
		t.Fatalf("bad sections: %+v", r.Sections)
	}
	for _, s := range r.Sections {
		if s.RMSDBFS == nil || s.SamplePeakDBFS == nil || s.PhaseCorrelation == nil || s.MonoLossDB == nil {
			t.Fatalf("missing section metrics: %+v", s)
		}
	}
}
