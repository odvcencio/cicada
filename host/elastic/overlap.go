package elastic

import "math"

// overlap adds a four-hop window. Each column is independent. Emit the
// oldest hop into the final quarter (also used as search scratch), shift
// the next two sums while adding and start the last with a zero accumulator.
// Keep the product rounded before the sum for identical samples on ARM.
func overlap(acc []float64, input []float32, window []float64) bool {
	h := len(window) / 4
	a, b, c, out := acc[:h], acc[h:][:h], acc[2*h:][:h], acc[3*h:][:h]
	p, q, r, s := input[:h], input[h:][:h], input[2*h:][:h], input[3*h:][:h]
	w, x, y, z := window[:h], window[h:][:h], window[2*h:][:h], window[3*h:][:h]
	var sum float64
	for i := range a {
		v0 := float64(float64(p[i]) * w[i])
		v1 := float64(float64(q[i]) * x[i])
		v2 := float64(float64(r[i]) * y[i])
		v3 := float64(float64(s[i]) * z[i])
		out[i] = a[i] + v0
		a[i] = b[i] + v1
		b[i] = c[i] + v2
		c[i] = 0 + v3
		sum += (v0 + v1) + (v2 + v3)
	}
	// Every finite float32 grain fits in float64 even at full scale.
	// Any infinity or NaN survives multiplication by a finite weight
	// and addition, so a single check covers the whole plane.
	return !math.IsNaN(sum) && !math.IsInf(sum, 0)
}
