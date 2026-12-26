package elastic

import "math"

// correlationReference shares the normalized overlap and its energy across
// all candidates. Keep left/right operations in sample order for bit parity.
type correlationReference struct {
	l, r  []float64
	power float64
}

func prepareReference(l, r, weight []float64, hop int) correlationReference {
	overlap := len(l) - hop
	samples := (min(overlap, len(weight)) + 3) / 4
	ref := correlationReference{l: l[overlap : overlap+samples]}
	ref.r = r[overlap : overlap+samples]
	for i := 0; i < samples; i++ {
		j := i * 4
		// A grain ending at an attack may not cover the full overlap.
		if weight[j] == 0 {
			ref.l = ref.l[:i]
			ref.r = ref.r[:i]
			break
		}
		x := l[j] / weight[j]
		ref.l[i] = x
		ref.power += float64(x * x)
		x = r[j] / weight[j]
		ref.r[i] = x
		ref.power += float64(x * x)
	}
	return ref
}

func (ref correlationReference) score(left, right []float32, start, search int) float64 {
	if ref.power == 0 {
		return -math.Abs(float64(start-search)) / float64(search)
	}
	var dot, y2 float64
	l := left[start:]
	r := right[start:]
	for i, x := range ref.l {
		dot, y2 = addStereo(dot, y2, x, ref.r[i], l[i*4], r[i*4])
	}
	return ref.match(dot, y2, start, search)
}

func (ref correlationReference) match(dot, y2 float64, start, search int) float64 {
	d := math.Abs(float64(start - search))
	if ref.power*y2 < 1e-18 {
		return -d / float64(search)
	}
	return dot/math.Sqrt(ref.power*y2) - .001*d/float64(search)
}

// Independent candidates can share the reference load and use separate
// floating-point pipelines. Keep left then right in the original order
// for each candidate. The caller breaks ties in ascending offset order.
func (ref correlationReference) scores4(left, right []float32, start, step, search int) [4]float64 {
	var d0, d1, d2, d3, e0, e1, e2, e3 float64
	r := ref.r[:len(ref.l)]
	for i, x := range ref.l {
		y := r[i]
		j := start + 4*i
		d0, e0 = addStereo(d0, e0, x, y, left[j], right[j])
		j += step
		d1, e1 = addStereo(d1, e1, x, y, left[j], right[j])
		j += step
		d2, e2 = addStereo(d2, e2, x, y, left[j], right[j])
		j += step
		d3, e3 = addStereo(d3, e3, x, y, left[j], right[j])
	}
	return [4]float64{
		ref.match(d0, e0, start, search),
		ref.match(d1, e1, start+step, search),
		ref.match(d2, e2, start+2*step, search),
		ref.match(d3, e3, start+3*step, search),
	}
}

func addStereo(dot, energy, x, y float64, l, r float32) (float64, float64) {
	a, b := float64(l), float64(r)
	dot += float64(x * a)
	energy += float64(a * a)
	dot += float64(y * b)
	energy += float64(b * b)
	return dot, energy
}
