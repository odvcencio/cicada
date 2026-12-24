package scoreaudition

import (
	"math"

	"m31labs.dev/cicada/kernel/loudness"
)

// StereoMixReport compares the side channel of the mix to its mid channel
// over the measured window: mid is (L+R)/2 and side is (L-R)/2. A measure
// that cannot be given is absent.
type StereoMixReport struct {
	// LowSideVsMidDB is 20*log10(rms_side/rms_mid) after both channels pass
	// a 100 Hz low-pass. Absent when the low mid and low side powers summed
	// are under -70 dBFS RMS, and when the low side is more than 120 dB under
	// the low mid (a mono low end). The value is capped at +120 dB, so a mid
	// that cancels exactly or almost exactly reads 120, never Inf.
	LowSideVsMidDB *float64 `json:"low_side_vs_mid_db,omitempty"`
	// SideVsMidLU is the integrated loudness of the side minus that of the
	// mid, each measured as a mono signal. Absent when either is below the
	// -70 LUFS gate.
	SideVsMidLU *float64 `json:"side_vs_mid_lu,omitempty"`
}

const (
	// lowSideCutoffHz is the low-pass corner of low_side_vs_mid_db.
	lowSideCutoffHz = 100.0
	// lowCombinedFloorDBFS is the combined low level (mid and side power
	// together) under which the low end is too quiet for a ratio to mean
	// anything. Gating on the mid alone would hide the strongest
	// cancellation, which drives the mid towards zero.
	lowCombinedFloorDBFS = -70.0
	// lowSideFloorDB is the lowest ratio reported; under it the low end is
	// mono for every practical purpose and the measure is left out.
	lowSideFloorDB = -120.0
	// lowSideCeilingDB is the highest ratio reported, the mirror of
	// lowSideFloorDB; exact cancellation in the mid reports this instead
	// of an infinite ratio.
	lowSideCeilingDB = 120.0
)

// biquad is one second-order section in transposed direct form II.
type biquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             float64
}

// newButterworthLowpass is a second-order Butterworth low-pass (Q = 1/sqrt 2)
// from the RBJ cookbook.
func newButterworthLowpass(rate int, cutoffHz float64) biquad {
	w0 := 2 * math.Pi * cutoffHz / float64(rate)
	cosW, alpha := math.Cos(w0), math.Sin(w0)/(2*math.Sqrt2/2)
	a0 := 1 + alpha
	b1 := (1 - cosW) / a0
	return biquad{b0: b1 / 2, b1: b1, b2: b1 / 2, a1: -2 * cosW / a0, a2: (1 - alpha) / a0}
}

func (f *biquad) process(x float64) float64 {
	y := f.b0*x + f.z1
	f.z1 = f.b1*x - f.a1*y + f.z2
	f.z2 = f.b2*x - f.a2*y
	return y
}

// lowpass100 is two cascaded second-order Butterworth sections at 100 Hz,
// which is a fourth-order Linkwitz-Riley response.
type lowpass100 [2]biquad

func newLowpass100(rate int) lowpass100 {
	s := newButterworthLowpass(rate, lowSideCutoffHz)
	return lowpass100{s, s}
}

func (f *lowpass100) process(x float64) float64 {
	return f[1].process(f[0].process(x))
}

// measureStereoMix measures the mid and side of the mix. It returns nil when
// neither measure can be given.
func measureStereoMix(mix stereo, rate int) *StereoMixReport {
	n := mix.Len()
	if n == 0 || rate <= 0 {
		return nil
	}
	// Process the mid and side in blocks. Keeping both full-song arrays
	// would duplicate the stereo mix just to feed stateful meters.
	const block = 4096
	var mid, side, zeros [block]float32
	fm, fs := newLowpass100(rate), newLowpass100(rate)
	var sumMid, sumSide float64
	midMeter, midErr := loudness.New(rate)
	sideMeter, sideErr := loudness.New(rate)
	for pos := 0; pos < n; pos += block {
		count := min(block, n-pos)
		for i := 0; i < count; i++ {
			l, r := float64(mix.L[pos+i]), float64(mix.R[pos+i])
			mid[i], side[i] = float32((l+r)/2), float32((l-r)/2)
			m, s := fm.process(float64(mid[i])), fs.process(float64(side[i]))
			sumMid += m * m
			sumSide += s * s
		}
		if midErr == nil {
			midErr = midMeter.ProcessBlock(mid[:count], zeros[:count])
		}
		if sideErr == nil {
			sideErr = sideMeter.ProcessBlock(side[:count], zeros[:count])
		}
	}
	out := &StereoMixReport{}
	out.LowSideVsMidDB = lowSideResult(sumMid, sumSide, n)
	if midErr == nil && sideErr == nil {
		m, s := midMeter.Metrics().IntegratedLUFS, sideMeter.Metrics().IntegratedLUFS
		if !math.IsNaN(m) && !math.IsInf(m, 0) && !math.IsNaN(s) && !math.IsInf(s, 0) {
			v := round(s-m, 1)
			out.SideVsMidLU = &v
		}
	}
	if out.LowSideVsMidDB == nil && out.SideVsMidLU == nil {
		return nil
	}
	return out
}

func lowSideResult(sumMid, sumSide float64, count int) *float64 {
	if count == 0 {
		return nil
	}
	n := float64(count)
	rmsMid, rmsSide := math.Sqrt(sumMid/n), math.Sqrt(sumSide/n)
	// Gate on the combined low level, not the low mid alone: anti-phase
	// lows drive the mid towards zero, so a mid-only floor removes the
	// measure exactly when the cancellation is strongest. The combined
	// power is at least the mid power, so this only adds values where the
	// old gate removed them.
	if !(rmsSide > 0) || !(10*math.Log10((sumMid+sumSide)/n) >= lowCombinedFloorDBFS) {
		return nil
	}
	if !(rmsMid > 0) {
		v := lowSideCeilingDB
		return &v
	}
	v := 20 * math.Log10(rmsSide/rmsMid)
	if math.IsNaN(v) {
		return nil
	}
	if math.IsInf(v, 0) || v > lowSideCeilingDB {
		v = lowSideCeilingDB
	}
	if v < lowSideFloorDB {
		return nil
	}
	v = round(v, 1)
	return &v
}
