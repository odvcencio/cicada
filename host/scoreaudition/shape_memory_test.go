package scoreaudition

import (
	"math"
	"sort"
	"testing"
)

func fullPrefixNoteShape(s stereo, peaks []int, rate int) (attackMs, decayMs float64, lowerBound bool) {
	// 5 ms centered RMS envelope.
	blk := int(float64(rate) * 0.005)
	prefix := make([]float64, s.Len()+1)
	for i := range s.L {
		prefix[i+1] = prefix[i] + (float64(s.L[i])*float64(s.L[i])+float64(s.R[i])*float64(s.R[i]))/2
	}
	env := func(i int) float64 {
		lo, hi := max(0, i-blk/2), min(s.Len(), i+blk/2+1)
		return math.Sqrt(math.Max(0, prefix[hi]-prefix[lo])/float64(hi-lo) + 1e-12)
	}
	type dec struct {
		ms    float64
		bound bool
	}
	var attacks []float64
	var decays []dec
	limit := len(peaks)
	if limit > 400 {
		limit = 400
	}
	for n := 0; n < limit; n++ {
		t0 := max(0, peaks[n]*onsetHop-int(float64(rate)*0.012))
		t1 := min(s.Len(), t0+2*rate)
		if n+1 < len(peaks) {
			t1 = min(t1, max(0, peaks[n+1]*onsetHop-int(float64(rate)*0.012)))
		}
		if t1-t0 < blk*2 {
			continue
		}
		window := min(t1-t0, int(float64(rate)*0.15))
		pk, pv := 0, 0.0
		for i := 0; i < window; i++ {
			if e := env(t0 + i); e > pv {
				pk, pv = i, e
			}
		}
		if pv < 1e-4 {
			continue
		}
		attacks = append(attacks, float64(pk)/float64(rate)*1000)
		d := dec{ms: float64(t1-t0-pk) / float64(rate) * 1000, bound: true}
		for i := pk + 1; t0+i < t1; i++ {
			if env(t0+i) <= pv*0.1 {
				d = dec{ms: float64(i-pk) / float64(rate) * 1000}
				break
			}
		}
		decays = append(decays, d)
	}
	if len(attacks) == 0 {
		return 0, 0, false
	}
	sort.Float64s(attacks)
	sort.SliceStable(decays, func(i, j int) bool { return decays[i].ms < decays[j].ms })
	m := decays[len(decays)/2]
	return round(attacks[len(attacks)/2], 1), round(m.ms, 0), m.bound
}

func TestBoundedNoteShapeMatchesFullPrefix(t *testing.T) {
	const rate = 8000
	s := stereo{L: make([]float32, 180000), R: make([]float32, 180000)}
	for i := range s.L {
		envelope := math.Exp(-float64(i%17000) / 1800)
		s.L[i] = float32(envelope * math.Sin(float64(i)*0.31))
		s.R[i] = float32(envelope * math.Cos(float64(i)*0.27) * 0.4)
	}
	for _, peaks := range [][]int{nil, {0, 35, 70, 150, 400, 600, 900}, {10, 13, 80, 81, 82, 700, 1200, 1500}} {
		a, b, c := noteShape(s, peaks, rate)
		x, y, z := fullPrefixNoteShape(s, peaks, rate)
		if a != x || b != y || c != z {
			t.Fatalf("bounded shape %v %v %v, full prefix %v %v %v", a, b, c, x, y, z)
		}
	}
}

func BenchmarkNoteShapeBounded(b *testing.B) {
	s := stereo{L: make([]float32, 48000*180), R: make([]float32, 48000*180)}
	peaks := make([]int, 300)
	for i := range peaks {
		peaks[i] = i * 1000
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		noteShape(s, peaks, 48000)
	}
}
