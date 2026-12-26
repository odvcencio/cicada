package elastic

import "math"

// A full hop plus this interval fits inside the streaming detector lookahead.
const releaseBins = 44

// Keep the last 88 ms of 2 ms peak measurements, not the audio. The end
// of a held note needs full overlap. A take fading to silence needs to
// keep its release even when a phase match comes from earlier in the note.
type releasePeaks struct {
	bin  [releaseBins]float64 // oldest at the end, bin zero touches the cut
	last float64
}

func (p *releasePeaks) observe(size int, remaining int64, left, right []float32) {
	if remaining >= int64(len(p.bin)*size) {
		return
	}
	n := len(left)
	if remaining == 0 {
		p.last = max(p.last, math.Abs(float64(left[n-1])), math.Abs(float64(right[n-1])))
	}
	for n > 0 {
		b := int(remaining) / size
		if b >= len(p.bin) {
			break
		}
		start := max(0, n-((b+1)*size-int(remaining)))
		peak := p.bin[b]
		for i := start; i < n; i++ {
			peak = max(peak, math.Abs(float64(left[i])), math.Abs(float64(right[i])))
		}
		p.bin[b] = peak
		remaining += int64(n - start)
		n = start
	}
}

type releaseCurve struct {
	checked bool
	level   [releaseBins + 1]float64
	step    float64
	sum     []float64
}

func (r *releaseCurve) prepare(p *releasePeaks, frames int64, rate, hop int) {
	r.checked = true
	size := rate / 500
	n := int(min(int64(len(p.bin)), frames/int64(size)))
	if n < 3 {
		return
	}
	for i := range n {
		r.level[i+1] = max(r.level[i], p.bin[i])
	}
	peak := r.level[n]
	if peak <= .001 || p.bin[0] > .21*peak || p.last > .03*peak {
		return
	}
	for i := 1; i < len(r.level); i++ {
		if i < n {
			r.level[i] /= peak
		} else {
			r.level[i] = 1
		}
	}
	r.step = 1 / float64(size)
	r.sum = make([]float64, hop)
}

func (r *releaseCurve) at(distance float64) float64 {
	if distance <= 0 {
		return 0
	}
	d := distance * r.step
	if d >= float64(len(r.level)-1) {
		return 1
	}
	i := int(d)
	a, b := r.level[i], r.level[i+1]
	return a + float64((d-float64(i))*(b-a))
}

// Attenuate only when the grains would turn a fading tail back up.
// Share the exact same normalization across all microphones. Recompute
// from the three preceding positions so a seek needs no additional state.
func (r *releaseCurve) apply(g *grainGroup, pos, remaining int64, scale float64, weight []float64) {
	n := len(weight)
	hop := len(g.window) / 4
	sum := r.sum[:n]
	clear(sum)
	for k := int(min(g.steps, 3)); k >= 0; k-- {
		start, size := pos, g.size(pos)
		if k > 0 {
			start, size = g.last[3-k], g.lastSize[3-k]
		}
		offset := k * hop
		w := g.weights(size)
		dist := g.end - start - int64(offset)
		for i := range min(n, size-offset) {
			sum[i] += float64(w[offset+i] * r.at(float64(dist-int64(i))))
		}
	}
	for i, v := range sum {
		desired := r.at(float64(remaining-int64(i)) * scale)
		if desired == 0 {
			// An entirely silent interval at the source end.
			weight[i] = math.MaxFloat64
		} else if desired < 1 {
			weight[i] = max(weight[i], v/desired)
		}
	}
}
