//go:build !tinygo

package convolution

import (
	"math"
	"testing"
)

func stadiumPeakNear(samples []float32, target, window int) int {
	best, bestVal := target, -1.0
	for i := target - window; i <= target+window; i++ {
		if i < 0 || i >= len(samples) {
			continue
		}
		if v := math.Abs(float64(samples[i])); v > bestVal {
			bestVal, best = v, i
		}
	}
	return best
}

func stadiumWindowRMS(samples []float32, start, end int) float64 {
	var sum float64
	for i := start; i < end && i < len(samples); i++ {
		sum += float64(samples[i]) * float64(samples[i])
	}
	return math.Sqrt(sum / float64(end-start))
}

func stadiumHFProxy(samples []float32, start, end int) float64 {
	var diff, power float64
	for i := start + 1; i < end; i++ {
		d := float64(samples[i] - samples[i-1])
		diff += d * d
		power += float64(samples[i]) * float64(samples[i])
	}
	if power == 0 {
		return 0
	}
	return diff / power
}

func TestSynthesizeStadiumIR(t *testing.T) {
	if got := StadiumPresetNames(); len(got) != 2 || got[0] != "near-stand" || got[1] != "stadium-field" {
		t.Fatalf("StadiumPresetNames = %v", got)
	}
	var prevMeta StadiumIRMeta
	var prevLeft []float32
	for _, name := range StadiumPresetNames() {
		if !ValidStadiumPreset(name) {
			t.Fatalf("ValidStadiumPreset(%q) = false", name)
		}
		for _, rate := range []int{44100, 48000, 96000} {
			left, right, meta, err := SynthesizeStadiumIR(name, rate)
			if err != nil {
				t.Fatalf("%s @ %d: %v", name, rate, err)
			}
			left2, right2, meta2, err := SynthesizeStadiumIR(name, rate)
			if err != nil {
				t.Fatalf("%s @ %d repeat: %v", name, rate, err)
			}
			if len(left) == 0 || len(left) != len(right) || len(left) != meta.Frames {
				t.Fatalf("%s @ %d: length %d/%d meta %d", name, rate, len(left), len(right), meta.Frames)
			}
			if len(left) > MaxFrames {
				t.Fatalf("%s @ %d: length %d exceeds MaxFrames", name, rate, len(left))
			}
			if meta.Preset != name || meta.SampleRate != rate {
				t.Fatalf("%s @ %d: meta identity %+v", name, rate, meta)
			}
			if meta.LateDecaySec < 0.7 || meta.LateDecaySec > 1.6 {
				t.Fatalf("%s: LateDecaySec %g outside [0.7,1.6]", name, meta.LateDecaySec)
			}
			if want := 2 * meta.LateDecaySec; math.Abs(meta.DurationSec-want) > 0.01 {
				t.Fatalf("%s: duration %.3fs, want ~2x decay %.3fs", name, meta.DurationSec, want)
			}
			if meta.EarlyDampHz <= meta.LateDampHz {
				t.Fatalf("%s: early damp %g not brighter than late damp %g", name, meta.EarlyDampHz, meta.LateDampHz)
			}
			for n := range left {
				if left[n] != left2[n] || right[n] != right2[n] {
					t.Fatalf("%s @ %d: non-deterministic at %d", name, rate, n)
				}
				for _, s := range []float32{left[n], right[n]} {
					if math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
						t.Fatalf("%s @ %d: non-finite at %d", name, rate, n)
					}
				}
			}
			if meta != meta2 {
				t.Fatalf("%s @ %d: meta changed between runs", name, rate)
			}

			// Aligned 0 ms direct spike: frame 0, equal on both channels,
			// and the largest sample of the impulse.
			if left[0] <= 0 || right[0] <= 0 {
				t.Fatalf("%s @ %d: direct spike L=%g R=%g", name, rate, left[0], right[0])
			}
			if math.Abs(float64(left[0])-meta.DirectGain) > 1e-6 {
				t.Fatalf("%s @ %d: DirectGain %g vs left[0] %g", name, rate, meta.DirectGain, left[0])
			}
			for n := 1; n < len(left); n++ {
				if math.Abs(float64(left[n])) > math.Abs(float64(left[0])) ||
					math.Abs(float64(right[n])) > math.Abs(float64(left[0])) {
					t.Fatalf("%s @ %d: sample %d rivals the direct spike at 0", name, rate, n)
				}
			}

			// Early taps: peak within 2 ms of every configured tap, all in
			// [35,110] ms, and the channels genuinely asymmetric.
			search := int(0.005 * float64(rate))
			tol := int(0.002*float64(rate) + 0.5)
			asymmetric := false
			for i := 0; i < 6; i++ {
				for _, tc := range []struct {
					ch  string
					out []float32
					ms  float64
				}{{"L", left, meta.EarlyTapMsL[i]}, {"R", right, meta.EarlyTapMsR[i]}} {
					if tc.ms < 35 || tc.ms > 110 {
						t.Fatalf("%s tap %s%d at %g ms outside 35-110", name, tc.ch, i, tc.ms)
					}
					idx := int(tc.ms*0.001*float64(rate) + 0.5)
					peak := stadiumPeakNear(tc.out, idx, search)
					if d := peak - idx; d < -tol || d > tol {
						t.Fatalf("%s @ %d tap %s%d at %d: peak at %d (%.2f ms off)",
							name, rate, tc.ch, i, idx, peak, float64(d)/float64(rate)*1000)
					}
					if tc.out[peak] <= 0 {
						t.Fatalf("%s @ %d tap %s%d: peak %g not positive", name, rate, tc.ch, i, tc.out[peak])
					}
				}
				if meta.EarlyTapMsL[i] != meta.EarlyTapMsR[i] {
					asymmetric = true
				}
			}
			if !asymmetric {
				t.Fatalf("%s: tap times not asymmetric between channels", name)
			}

			// Distinct damping: the discrete taps are far brighter
			// (successive-difference energy in ±1 ms tap neighbourhoods)
			// than the late field behind them.
			var tapDiff, tapPower float64
			for i := 0; i < 6; i++ {
				idx := int(meta.EarlyTapMsL[i]*0.001*float64(rate) + 0.5)
				w := int(0.001 * float64(rate))
				for n := idx - w + 1; n <= idx+w && n < len(left); n++ {
					d := float64(left[n] - left[n-1])
					tapDiff += d * d
					tapPower += float64(left[n]) * float64(left[n])
				}
			}
			earlyHF := tapDiff / tapPower
			lateHF := stadiumHFProxy(left, int(0.400*float64(rate)), int(0.800*float64(rate)))
			if earlyHF < 1.4*lateHF {
				t.Fatalf("%s @ %d: tap HF proxy %g not >= 1.4x late %g", name, rate, earlyHF, lateHF)
			}

			// The tail decays and lands at finite zero.
			midRMS := stadiumWindowRMS(left, int(0.3*float64(rate)), int(0.4*float64(rate)))
			endRMS := stadiumWindowRMS(left, int(1.2*meta.LateDecaySec*float64(rate)), int(1.35*meta.LateDecaySec*float64(rate)))
			if midRMS <= 0 || midRMS < 10*endRMS {
				t.Fatalf("%s @ %d: tail not decaying: mid RMS %g, end RMS %g", name, rate, midRMS, endRMS)
			}
			if left[len(left)-1] != 0 || right[len(right)-1] != 0 {
				t.Fatalf("%s @ %d: final samples %g/%g, want exact zero", name, rate, left[len(left)-1], right[len(right)-1])
			}

			// Mono fold: L+R tap peaks stay positive (no cancellation).
			mono := make([]float32, int(0.115*float64(rate))+1)
			copy(mono, left)
			for i := range mono {
				mono[i] = left[i] + right[i]
			}
			for i := 0; i < 6; i++ {
				idx := int(meta.EarlyTapMsL[i]*0.001*float64(rate) + 0.5)
				peak := stadiumPeakNear(mono, idx, tol)
				if mono[peak] <= 0 {
					t.Fatalf("%s @ %d mono tap L%d peak %g not positive", name, rate, i, mono[peak])
				}
			}

			// The generated IR must load into the convolution engine.
			if _, err := New(rate, left, right, 256); err != nil {
				t.Fatalf("%s @ %d: convolution.New: %v", name, rate, err)
			}

			if rate == 48000 {
				if prevLeft != nil {
					different := false
					for i := range left {
						if left[i] != prevLeft[i] {
							different = true
							break
						}
					}
					if !different {
						t.Fatalf("%s identical to previous preset", name)
					}
					if meta.LateDecaySec <= prevMeta.LateDecaySec {
						t.Fatalf("stadium-field decay %g not longer than near-stand %g", meta.LateDecaySec, prevMeta.LateDecaySec)
					}
				}
				prevMeta, prevLeft = meta, left
			}
		}
	}
	if _, _, _, err := SynthesizeStadiumIR("cathedral", 48000); err == nil {
		t.Fatal("expected unknown stadium preset to error")
	}
	if _, _, _, err := SynthesizeStadiumIR("near-stand", 1000); err == nil {
		t.Fatal("expected invalid sample rate to error")
	}
	if _, _, _, err := SynthesizeStadiumIR("hall", 48000); err == nil {
		t.Fatal("expected non-stadium preset to error")
	}
}
