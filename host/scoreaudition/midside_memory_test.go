package scoreaudition

import (
	"math"
	"reflect"
	"testing"

	"m31labs.dev/cicada/kernel/loudness"
)

func fullArrayStereoMix(mix stereo, rate int) *StereoMixReport {
	n := mix.Len()
	if n == 0 || rate <= 0 {
		return nil
	}
	mid, side := make([]float32, n), make([]float32, n)
	for i := range mid {
		l, r := float64(mix.L[i]), float64(mix.R[i])
		mid[i], side[i] = float32((l+r)/2), float32((l-r)/2)
	}
	out := &StereoMixReport{}
	out.LowSideVsMidDB = lowSideVsMid(mid, side, rate)
	out.SideVsMidLU = sideVsMidLU(mid, side, rate)
	if out.LowSideVsMidDB == nil && out.SideVsMidLU == nil {
		return nil
	}
	return out
}

func lowSideVsMid(mid, side []float32, rate int) *float64 {
	fm, fs := newLowpass100(rate), newLowpass100(rate)
	var sumMid, sumSide float64
	for i := range mid {
		m, s := fm.process(float64(mid[i])), fs.process(float64(side[i]))
		sumMid += m * m
		sumSide += s * s
	}
	if len(mid) == 0 {
		return nil
	}
	n := float64(len(mid))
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

func sideVsMidLU(mid, side []float32, rate int) *float64 {
	m, ok1 := monoIntegratedLUFS(mid, rate)
	s, ok2 := monoIntegratedLUFS(side, rate)
	if !ok1 || !ok2 {
		return nil
	}
	v := round(s-m, 1)
	return &v
}

// monoIntegratedLUFS measures one channel as a mono signal: it goes to the
// left input of the BS.1770 meter and the right input is silent, so the
// channel counts once. The mid and the side share this offset, so it cancels
// in their difference.
func monoIntegratedLUFS(sig []float32, rate int) (float64, bool) {
	meter, err := loudness.New(rate)
	if err != nil {
		return 0, false
	}
	const block = 4096
	zeros := make([]float32, block)
	for pos := 0; pos < len(sig); pos += block {
		end := min(len(sig), pos+block)
		if err := meter.ProcessBlock(sig[pos:end], zeros[:end-pos]); err != nil {
			return 0, false
		}
	}
	v := meter.Metrics().IntegratedLUFS
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func TestStreamingStereoMixMatchesFullArrays(t *testing.T) {
	for _, n := range []int{0, 17, 4095, 4096, 4097, 48000*4 + 113} {
		for mode := 0; mode < 4; mode++ {
			s := stereo{L: make([]float32, n), R: make([]float32, n)}
			for i := range s.L {
				l := float32(0.17*math.Sin(float64(i)*0.013) + 0.05*math.Cos(float64(i)*0.17))
				r := float32(0.12 * math.Sin(float64(i)*0.017))
				switch mode {
				case 0:
					s.L[i], s.R[i] = l, r
				case 1:
					s.L[i], s.R[i] = l, l
				case 2:
					s.L[i], s.R[i] = l, -l
				}
			}
			for _, rate := range []int{8000, 48000} {
				got, want := measureStereoMix(s, rate), fullArrayStereoMix(s, rate)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("n=%d mode=%d rate=%d: got %+v want %+v", n, mode, rate, got, want)
				}
			}
		}
	}
}
