package elastic

import (
	"math"
	"testing"
)

func makeComparison(h int) (correlationReference, []float32, []float32) {
	l, r := make([]float32, 10*h), make([]float32, 10*h)
	for i := range l {
		l[i] = float32(((i+941)*93)%911-455) / 400
		r[i] = float32(((i+371)*33)%303-151) / 300
	}
	a, b, w := make([]float64, h*4), make([]float64, h*4), make([]float64, h*4)
	for i := range a {
		a[i] = float64(l[i+37])
		b[i] = float64(r[i+151])
		w[i] = float64(1+i%113) / 115
	}
	return prepareReference(a, b, w, h, true), l, r
}

func TestCandidateParity(t *testing.T) {
	for _, h := range []int{80, 441, 480, 1920} {
		ref, l, r := makeComparison(h)
		for _, step := range []int{1, 16, 48} {
			for start := 0; start+3*step <= 6*h; start += 4 * step {
				four := ref.scores4(l, r, start, step, 3*h)
				for j := range 4 {
					want := ref.score(l, r, start+j*step, 3*h)
					if math.Float64bits(four[j]) != math.Float64bits(want) {
						t.Fatal("score mismatch", h, start, j)
					}
				}
			}
		}
	}
}
