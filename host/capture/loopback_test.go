package capture

import (
	"errors"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
)

type lbxRand uint64

func (r *lbxRand) next() float32 {
	x := uint64(*r)
	x ^= x << 13
	x ^= x >> 7
	x ^= x << 17
	*r = lbxRand(x)
	return float32(float64(x>>11)/float64(uint64(1)<<53)*2 - 1)
}

func lbxAbsF(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

func lbxCfg(rate int) LoopbackConfig {
	return LoopbackConfig{SampleRate: rate, Order: 10}
}

// lbxDelayed builds a recording of total frames containing probe delayed by
// lag frames, optionally inverted and with deterministic noise added.
func lbxDelayed(probe []float32, lag, total int, invert bool, noise float32, seed uint64) []float32 {
	rec := make([]float32, total)
	sign := float32(1)
	if invert {
		sign = -1
	}
	for i, v := range probe {
		idx := lag + i
		if idx >= 0 && idx < total {
			rec[idx] += sign * v
		}
	}
	if noise != 0 {
		rng := lbxRand(seed | 1)
		for i := range rec {
			rec[i] += rng.next() * noise
		}
	}
	return rec
}

func lbxFractional(probe []float32, delay float64, total int) []float32 {
	rec := make([]float32, total)
	for n := 0; n < total; n++ {
		x := float64(n) - delay
		if x < 0 {
			continue
		}
		i := int(x)
		if i >= len(probe) {
			continue
		}
		frac := x - float64(i)
		v := float64(probe[i]) * (1 - frac)
		if i+1 < len(probe) {
			v += float64(probe[i+1]) * frac
		}
		rec[n] = float32(v)
	}
	return rec
}

func TestGenerateMLSLengthsBalanceAndDeterminism(t *testing.T) {
	for order := 10; order <= 15; order++ {
		amp := float32(0.25)
		a := GenerateMLS(order, amp)
		if want := (1 << uint(order)) - 1; len(a) != want {
			t.Fatalf("order %d: len = %d, want %d", order, len(a), want)
		}
		pos := 0
		for _, v := range a {
			if v == amp {
				pos++
			} else if v != -amp {
				t.Fatalf("order %d: sample %v is not ±%v", order, v, amp)
			}
		}
		// A maximal sequence has exactly 2^(n-1) positive samples; a
		// non-primitive polynomial would not, in general.
		if want := 1 << uint(order-1); pos != want {
			t.Fatalf("order %d: positives = %d, want %d (not maximal?)", order, pos, want)
		}
		b := GenerateMLS(order, amp)
		for i := range a {
			if a[i] != b[i] {
				t.Fatalf("order %d: not deterministic at %d", order, i)
			}
		}
	}
	def := GenerateMLS(0, 0)
	if len(def) != 16383 {
		t.Fatalf("default MLS len = %d, want 16383", len(def))
	}
	for _, v := range def {
		if lbxAbsF(float64(v)) != float64(loopbackDefaultAmplitude) {
			t.Fatalf("default MLS sample = %v, want ±%v", v, loopbackDefaultAmplitude)
		}
	}
}

func TestAnalyzeLoopbackExactLagRecovery(t *testing.T) {
	probe := GenerateMLS(10, loopbackDefaultAmplitude)
	wantPeakDB := float64(20) * detmath.Log10(float64(loopbackDefaultAmplitude))
	for _, rate := range []int{44100, 48000, 96000} {
		for _, lag := range []int{0, 37, 128, 311, 1024, 4800} {
			total := lag + len(probe) + 512
			cases := []struct {
				name   string
				invert bool
				noise  float32
			}{
				{"normal", false, 0},
				{"inverted", true, 0},
				{"noisy", false, 0.02},
			}
			for _, tc := range cases {
				rec := lbxDelayed(probe, lag, total, tc.invert, tc.noise, 0x1234567+uint64(lag))
				res, err := AnalyzeLoopback(lbxCfg(rate), probe, rec, nil, 0)
				if err != nil {
					t.Fatalf("rate %d lag %d %s: %v (res=%+v)", rate, lag, tc.name, err, res)
				}
				if res.TotalFrames != int64(lag) {
					t.Fatalf("rate %d lag %d %s: TotalFrames = %d (sub %v), want %d",
						rate, lag, tc.name, res.TotalFrames, res.SubSampleFrames, lag)
				}
				if frac := float64(res.TotalFrames) + res.SubSampleFrames; lbxAbsF(frac-float64(lag)) > 0.25 {
					t.Fatalf("rate %d lag %d %s: fractional lag = %v, want within 0.25 of %d",
						rate, lag, tc.name, frac, lag)
				}
				if res.Inverted != tc.invert {
					t.Fatalf("rate %d lag %d %s: Inverted = %v, want %v", rate, lag, tc.name, res.Inverted, tc.invert)
				}
				if res.SNRDB < 18 {
					t.Fatalf("rate %d lag %d %s: SNRDB = %v, want >= 18", rate, lag, tc.name, res.SNRDB)
				}
				if tc.noise == 0 && lbxAbsF(res.PeakDBFS-wantPeakDB) > 0.2 {
					t.Fatalf("rate %d lag %d %s: PeakDBFS = %v, want ~%v", rate, lag, tc.name, res.PeakDBFS, wantPeakDB)
				}
				if res.SampleRate != rate {
					t.Fatalf("SampleRate = %d, want %d", res.SampleRate, rate)
				}
				wantMS := float64(lag) * 1000 / float64(rate)
				if lbxAbsF(res.TotalMS-wantMS) > 0.25*1000/float64(rate) {
					t.Fatalf("rate %d lag %d %s: TotalMS = %v, want ~%v", rate, lag, tc.name, res.TotalMS, wantMS)
				}
			}
		}
	}
}

func TestAnalyzeLoopbackFractionalHalfSample(t *testing.T) {
	probe := GenerateMLS(10, loopbackDefaultAmplitude)
	for _, rate := range []int{44100, 48000, 96000} {
		for _, delay := range []float64{37.5, 311.5, 1024.5} {
			total := int(delay) + len(probe) + 512
			rec := lbxFractional(probe, delay, total)
			res, err := AnalyzeLoopback(lbxCfg(rate), probe, rec, nil, 0)
			if err != nil {
				t.Fatalf("rate %d delay %v: %v", rate, delay, err)
			}
			got := float64(res.TotalFrames) + res.SubSampleFrames
			if lbxAbsF(got-delay) > 0.25 {
				t.Fatalf("rate %d delay %v: recovered %v (total %d sub %v), want within 0.25",
					rate, delay, got, res.TotalFrames, res.SubSampleFrames)
			}
			if lbxAbsF(res.TotalMS*float64(rate)/1000-delay) > 0.25 {
				t.Fatalf("rate %d delay %v: TotalMS implies %v frames", rate, delay, res.TotalMS*float64(rate)/1000)
			}
		}
	}
}

func TestAnalyzeLoopbackRejections(t *testing.T) {
	probe := GenerateMLS(10, loopbackDefaultAmplitude)
	cfg := lbxCfg(48000)

	// Silence.
	if _, err := AnalyzeLoopback(cfg, probe, make([]float32, 8192), nil, 0); err == nil ||
		!errors.Is(err, ErrLoopbackNotDetected) || !strings.Contains(err.Error(), "loopback signal not detected") {
		t.Fatalf("silence err = %v, want loopback signal not detected", err)
	}

	// Noise only (no probe).
	rng := lbxRand(0xdeadbeef)
	rec := make([]float32, 8192)
	for i := range rec {
		rec[i] = rng.next() * 0.25
	}
	if _, err := AnalyzeLoopback(cfg, probe, rec, nil, 0); !errors.Is(err, ErrLoopbackNotDetected) {
		t.Fatalf("noise-only err = %v, want loopback signal not detected", err)
	}

	// Probe present but far below -50 dBFS.
	quiet := GenerateMLS(10, 0.001)
	rec = lbxDelayed(quiet, 311, 311+len(quiet)+512, false, 0, 0)
	res, err := AnalyzeLoopback(cfg, quiet, rec, nil, 0)
	if !errors.Is(err, ErrLoopbackNotDetected) {
		t.Fatalf("low-level err = %v, want loopback signal not detected (%+v)", err, res)
	}
	if res.PeakDBFS >= -50 {
		t.Fatalf("low-level PeakDBFS = %v, want < -50", res.PeakDBFS)
	}
}

func TestAnalyzeLoopbackAcousticWarning(t *testing.T) {
	probe := GenerateMLS(10, loopbackDefaultAmplitude)
	cfg := lbxCfg(48000)
	const lag = 311
	total := lag + 600 + len(probe) + 256
	rec := lbxDelayed(probe, lag, total, false, 0, 0)
	// Echo 600 frames later at half amplitude (-6 dB > -12 dB threshold).
	for i, v := range probe {
		rec[lag+600+i] += v * 0.5
	}
	res, err := AnalyzeLoopback(cfg, probe, rec, nil, 0)
	if err != nil {
		t.Fatalf("echo case: %v", err)
	}
	if !res.AcousticWarning {
		t.Fatalf("echo case: AcousticWarning = false, want true (%+v)", res)
	}
	if res.TotalFrames != lag {
		t.Fatalf("echo case: TotalFrames = %d, want %d", res.TotalFrames, lag)
	}

	// Clean single path: no warning.
	clean := lbxDelayed(probe, lag, total, false, 0, 0)
	res, err = AnalyzeLoopback(cfg, probe, clean, nil, 0)
	if err != nil {
		t.Fatalf("clean case: %v", err)
	}
	if res.AcousticWarning {
		t.Fatalf("clean case: AcousticWarning = true, want false (SNR %v)", res.SNRDB)
	}
}

func TestAnalyzeLoopbackCalibrationThroughBlock(t *testing.T) {
	probe := GenerateMLS(10, loopbackDefaultAmplitude)
	const rate = 48000
	const lag = 311
	total := lag + len(probe) + 512
	rec := lbxDelayed(probe, lag, total, false, 0, 0)

	// One timestamped block: input timestamps lag output by 311 frames, so
	// the clock mapping already accounts for 311 frames and only the 7-frame
	// residual remains for calibration.
	const epochNano = int64(8_000_000_000_000_000)
	// Round to nearest nanosecond as the host clock would report it.
	latencyNano := (int64(311)*1_000_000_000 + rate/2) / rate
	blk := Block{
		EngineEpoch: 2, DeviceEpoch: 3, EngineFrame: 10000, Frames: total, Period: total, SampleRate: rate,
		InputTime:   Timestamp{Nano: epochNano - latencyNano, Valid: true, Domain: ClockSimulation, Reference: ReferenceFirstFrame},
		OutputTime:  Timestamp{Nano: epochNano, Valid: true, Domain: ClockSimulation, Reference: ReferenceFirstFrame},
	}
	blocks := []RecordedBlock{{Timing: blk, Placement: Place(blk), RawFrame: 0}}
	// probeStart chosen so mapped peak (10000-311+311=10000) is 7 frames late.
	res, err := AnalyzeLoopback(lbxCfg(rate), probe, rec, blocks, 9993)
	if err != nil {
		t.Fatalf("calibration case: %v", err)
	}
	if res.Confidence != TimingTimestamps {
		t.Fatalf("Confidence = %v, want TimingTimestamps", res.Confidence)
	}
	if !res.Calibration.Valid || res.Calibration.DeviceEpoch != 3 {
		t.Fatalf("Calibration = %+v, want valid epoch 3", res.Calibration)
	}
	if res.Calibration.RemainingFrames != 7 || res.RemainingFrames != 7 {
		t.Fatalf("Remaining = %d calibration %d, want 7/7 (%+v)", res.RemainingFrames, res.Calibration.RemainingFrames, res)
	}
	if res.ReportedRTLFrames != 311 {
		t.Fatalf("ReportedRTLFrames = %d, want 311", res.ReportedRTLFrames)
	}
	if res.TotalFrames != 318 {
		t.Fatalf("TotalFrames = %d, want 318 (311 reported + 7 remaining)", res.TotalFrames)
	}
	if lbxAbsF(res.TotalMS-318*1000.0/rate) > 0.25*1000.0/rate {
		t.Fatalf("TotalMS = %v, want ~%v", res.TotalMS, 318*1000.0/rate)
	}

	// Same block without clock mapping: no calibration, total is the raw
	// engine-frame distance from probeStart.
	blk2 := blk
	blk2.InputTime.Valid = false
	blk2.OutputTime.Valid = false
	blocks2 := []RecordedBlock{{Timing: blk2, RawFrame: 0}}
	res, err = AnalyzeLoopback(lbxCfg(rate), probe, rec, blocks2, 10000)
	if err != nil {
		t.Fatalf("unmapped case: %v", err)
	}
	if res.Confidence != TimingUnavailable || res.Calibration.Valid {
		t.Fatalf("unmapped: Confidence=%v Calibration=%+v, want unavailable/invalid", res.Confidence, res.Calibration)
	}
	if res.TotalFrames != lag || res.RemainingFrames != lag || res.ReportedRTLFrames != 0 {
		t.Fatalf("unmapped: Total=%d Remaining=%d Reported=%d, want %d/%d/0",
			res.TotalFrames, res.RemainingFrames, res.ReportedRTLFrames, lag, lag)
	}
}

// lbxSimulateRunner drives a runner through a simulated duplex device with a
// fixed sample delay (and optional inversion), returning its result.
func lbxSimulateRunner(t *testing.T, rate, lag int, invert bool) LoopbackResult {
	t.Helper()
	cfg := LoopbackConfig{SampleRate: rate, Order: 10}
	r, err := NewLoopbackRunner(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.probe) != 1023 {
		t.Fatalf("runner probe len = %d, want 1023", len(r.probe))
	}
	total := r.totalFrames
	const period = 256
	history := make([]float32, total)
	out := [][]float32{make([]float32, period), make([]float32, period)}
	in := [][]float32{make([]float32, period), make([]float32, period)}
	sign := float32(1)
	if invert {
		sign = -1
	}
	for start := 0; start < total; start += period {
		r.Render(out)
		for i := 0; i < period && start+i < total; i++ {
			history[start+i] = out[0][i]
		}
		for i := 0; i < period; i++ {
			g := start + i
			var s float32
			if g-lag >= 0 && g-lag < total {
				s = sign * history[g-lag]
			}
			in[0][i] = s
			in[1][i] = 0
		}
		r.Capture(Block{
			EngineEpoch: 1, DeviceEpoch: 1, EngineFrame: int64(start),
			SampleRate: rate, Period: period, Frames: period, Layout: LayoutStereo,
		}, in)
	}
	if !r.Done() {
		t.Fatalf("runner not done after %d frames", total)
	}
	res, err := r.Result()
	if err != nil {
		t.Fatalf("runner result: %v", err)
	}
	return res
}

func TestLoopbackRunnerExactLag(t *testing.T) {
	cases := []struct {
		lag    int
		invert bool
	}{
		{0, false},
		{37, false},
		{311, true},
		{1024, false},
	}
	for _, tc := range cases {
		res := lbxSimulateRunner(t, 48000, tc.lag, tc.invert)
		if res.TotalFrames != int64(tc.lag) {
			t.Fatalf("lag %d invert %v: TotalFrames = %d, want %d (%+v)", tc.lag, tc.invert, res.TotalFrames, tc.lag, res)
		}
		if res.Inverted != tc.invert {
			t.Fatalf("lag %d: Inverted = %v, want %v", tc.lag, res.Inverted, tc.invert)
		}
	}
}

func TestLoopbackRunnerAllocations(t *testing.T) {
	r, err := NewLoopbackRunner(LoopbackConfig{SampleRate: 48000, Order: 10})
	if err != nil {
		t.Fatal(err)
	}
	const period = 128
	in := [][]float32{make([]float32, period), make([]float32, period)}
	out := [][]float32{make([]float32, period), make([]float32, period)}
	b := Block{EngineEpoch: 1, DeviceEpoch: 1, SampleRate: 48000, Period: period, Frames: period, Layout: LayoutStereo}
	if n := testing.AllocsPerRun(100, func() {
		r.Capture(b, in)
		r.Render(out)
	}); n != 0 {
		t.Fatalf("Capture+Render allocations = %g, want 0", n)
	}
}

func TestLoopbackRunnerValidation(t *testing.T) {
	if _, err := NewLoopbackRunner(LoopbackConfig{}); err == nil {
		t.Fatal("accepted zero sample rate")
	}
	if _, err := NewLoopbackRunner(LoopbackConfig{SampleRate: 48000, Channel: -1}); err == nil {
		t.Fatal("accepted negative channel")
	}
	r, err := NewLoopbackRunner(LoopbackConfig{SampleRate: 48000})
	if err != nil {
		t.Fatal(err)
	}
	if r.Done() {
		t.Fatal("fresh runner reports done")
	}
	if _, err := r.Result(); err == nil {
		t.Fatal("Result succeeded before capture completed")
	}
}
