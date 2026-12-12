package loudness

import (
	"math"
	"testing"
)

// cic18DenseTruePeak is an independent reconstruction for CIC-18: it applies
// the meter's published coefficients directly to a zero-extended slice, one
// centre sample at a time, with no ring buffer, streaming threshold or drain.
// Centres run over the programme samples themselves (0..len-1); samples
// outside the slice are the virtual zeros of the zero-extension policy.
func cic18DenseTruePeak(t *testing.T, rate int, left, right []float32) float64 {
	t.Helper()
	ref, err := New(rate)
	if err != nil {
		t.Fatal(err)
	}
	peak := 0.0
	for i := range left {
		if a := math.Abs(float64(left[i])); a > peak {
			peak = a
		}
		if a := math.Abs(float64(right[i])); a > peak {
			peak = a
		}
	}
	for center := 0; center < len(left); center++ {
		for phase := 1; phase < ref.truePeakPhases; phase++ {
			peakL, peakR := 0.0, 0.0
			for tap := 0; tap < truePeakTaps; tap++ {
				idx := center + tap - (truePeakTaps/2 - 1)
				if idx < 0 || idx >= len(left) {
					continue
				}
				coeff := ref.truePeakCoeff[phase][tap]
				peakL += float64(float64(left[idx]) * coeff)
				peakR += float64(float64(right[idx]) * coeff)
			}
			if a := math.Abs(peakL); a > peak {
				peak = a
			}
			if a := math.Abs(peakR); a > peak {
				peak = a
			}
		}
	}
	return peak
}

func cic18Measure(t *testing.T, rate int, left, right []float32) Result {
	t.Helper()
	m, err := New(rate)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ProcessBlock(left, right); err != nil {
		t.Fatal(err)
	}
	if err := m.Finish(); err != nil {
		t.Fatal(err)
	}
	return m.Metrics()
}

func cic18Placed(pattern []float32, total, at int) []float32 {
	out := make([]float32, total)
	copy(out[at:], pattern)
	return out
}

func cic18Patterns() map[string][]float32 {
	quarter := make([]float32, 12)
	for i := range quarter {
		// Equal-sample pairs at a quarter of the sample rate: the
		// overshoot between a pair depends on the opposite pair after it.
		v := float32(0.7071067811865476)
		if i/2%2 == 1 {
			v = -v
		}
		quarter[i] = 0.9 * v
	}
	return map[string][]float32{
		"impulse":           {0.9},
		"two-sample":        {0.75, 0.75},
		"two-sample-signed": {-0.5, 0.85},
		"quarter-rate":      quarter,
	}
}

// TestCIC18TruePeakAtBoundariesMatchesDenseReconstruction moves identical
// patterns to the start, the middle and the end of a programme and requires
// the finished meter to agree bit-for-bit with the direct zero-extended
// reconstruction, including programmes shorter than the 24-tap window.
func TestCIC18TruePeakAtBoundariesMatchesDenseReconstruction(t *testing.T) {
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for name, pattern := range cic18Patterns() {
			for _, total := range []int{64, 25, 24, 23, 5, 2, 1} {
				if len(pattern) > total {
					continue
				}
				for _, at := range []int{0, (total - len(pattern)) / 2, total - len(pattern)} {
					left := cic18Placed(pattern, total, at)
					right := cic18Placed(pattern, total, at)
					for i := range right {
						right[i] = -right[i] / 2
					}
					got := cic18Measure(t, rate, left, right)
					want := cic18DenseTruePeak(t, rate, left, right)
					if got.TruePeak != want {
						t.Errorf("rate %d %s total %d at %d: true peak %v (%x), dense %v (%x)",
							rate, name, total, at, got.TruePeak, math.Float64bits(got.TruePeak), want, math.Float64bits(want))
					}
					if got.Frames != uint64(total) {
						t.Errorf("rate %d %s total %d: frames %d", rate, name, total, got.Frames)
					}
				}
			}
		}
		// Deterministic noise over the whole programme, shorter than and
		// longer than the interpolation window.
		for _, total := range []int{3, 17, 24, 100} {
			left, right := make([]float32, total), make([]float32, total)
			state := uint32(rate + total)
			for i := range left {
				left[i] = digestNoise(&state)
				right[i] = digestNoise(&state)
			}
			got := cic18Measure(t, rate, left, right)
			want := cic18DenseTruePeak(t, rate, left, right)
			if got.TruePeak != want {
				t.Errorf("rate %d noise total %d: true peak %v, dense %v", rate, total, got.TruePeak, want)
			}
		}
	}
}

// TestCIC18TruePeakIsPositionIndependent requires a pattern surrounded by
// silence to read the same wherever in the programme it sits.
func TestCIC18TruePeakIsPositionIndependent(t *testing.T) {
	for name, pattern := range cic18Patterns() {
		const total = 64
		peaks := make([]float64, 3)
		for slot, at := range []int{0, (total - len(pattern)) / 2, total - len(pattern)} {
			left := cic18Placed(pattern, total, at)
			zeros := make([]float32, total)
			peaks[slot] = cic18Measure(t, 48_000, left, zeros).TruePeak
		}
		if peaks[0] != peaks[1] || peaks[2] != peaks[1] {
			t.Errorf("%s: start %v middle %v end %v", name, peaks[0], peaks[1], peaks[2])
		}
	}
}

// TestCIC18FinishDrainsOnlyTruePeak proves the trailing-zero drain changes
// no duration, RMS or loudness reading, that Finish is idempotent, and that
// an empty or single-frame programme still measures.
func TestCIC18FinishDrainsOnlyTruePeak(t *testing.T) {
	left := cic18Placed([]float32{0.75, 0.75}, 40, 38)
	right := make([]float32, 40)
	m, err := New(48_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ProcessBlock(left, right); err != nil {
		t.Fatal(err)
	}
	before := m.Metrics()
	if err := m.Finish(); err != nil {
		t.Fatal(err)
	}
	after := m.Metrics()
	if err := m.Finish(); err != nil {
		t.Fatal(err)
	}
	again := m.Metrics()
	if after != again {
		t.Fatalf("second Finish changed readings: %v then %v", after, again)
	}
	if before.Frames != after.Frames || before.RMS != after.RMS || before.RMSDBFS != after.RMSDBFS ||
		before.IntegratedLUFS != after.IntegratedLUFS || before.LoudnessRange != after.LoudnessRange ||
		before.MomentaryLUFS != after.MomentaryLUFS || before.ShortTermLUFS != after.ShortTermLUFS ||
		before.MaxMomentaryLUFS != after.MaxMomentaryLUFS || before.MaxShortTermLUFS != after.MaxShortTermLUFS ||
		before.SamplePeak != after.SamplePeak {
		t.Fatalf("drain extended integration:\nbefore %v\nafter  %v", before, after)
	}
	if after.TruePeak != cic18DenseTruePeak(t, 48_000, left, right) {
		t.Fatalf("end two-sample peak %v, dense %v", after.TruePeak, cic18DenseTruePeak(t, 48_000, left, right))
	}

	empty := cic18Measure(t, 48_000, nil, nil)
	if empty.Frames != 0 || empty.TruePeak != 0 {
		t.Fatalf("empty programme: %v", empty)
	}
	single := cic18Measure(t, 48_000, []float32{-0.375}, []float32{0})
	if single.Frames != 1 || single.TruePeak != 0.375 {
		t.Fatalf("single frame rejects the drain or the sample peak: %v", single)
	}

	// Reset after a drained finish must restore the empty state.
	m.Reset()
	if got := m.Metrics(); got.Frames != 0 || got.TruePeak != 0 {
		t.Fatalf("after Reset: %v", got)
	}
	if err := m.ProcessBlock(left, right); err != nil {
		t.Fatal(err)
	}
	if err := m.Finish(); err != nil {
		t.Fatal(err)
	}
	if got := m.Metrics(); got.TruePeak != after.TruePeak {
		t.Fatalf("reused meter peak %v, first %v", got.TruePeak, after.TruePeak)
	}
}
