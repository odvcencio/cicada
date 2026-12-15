package wavmeter

import "m31labs.dev/cicada/kernel/dsp/detmath"

// All supported rates have an integer number of frames per 50 ms. Keep
// only the 27 most recent powers, independent of file and decoder block size.
// A complete burst window has 10 + 1 + 5 + 1 + 10 hops.
type dynamics struct {
	hop, frames  int
	steps        int64
	stereo, mono float64
	power        [27]float64
	fold         [5]float64
	burst, loss  powerPeak
}

type powerPeak struct {
	ratio, power float64
	step         int64
}

func (p *powerPeak) consider(ratio, power float64, start int64) {
	// Zero is reserved for no eligible window. Ties keep the first time.
	if ratio = max(1, ratio); ratio > p.ratio {
		p.ratio, p.power, p.step = ratio, power, start
	}
}

func (p powerPeak) report() (db, seconds, rmsDBFS *float64) {
	if p.ratio == 0 {
		return nil, nil, nil
	}
	return ptr(10 * detmath.Log10(p.ratio)), ptr(float64(p.step) / 20), ptr(10 * detmath.Log10(p.power))
}

func meanPower(bins []float64) float64 {
	var sum float64
	for _, x := range bins {
		sum += x
	}
	return sum / float64(len(bins))
}

// finishHop runs just 20 times per second. Recompute each short sum to
// avoid drift and cancellation when a loud passage gives way to silence.
func (d *dynamics) finishHop(channels int) {
	copy(d.power[:], d.power[1:])
	d.power[26] = d.stereo / float64(d.hop*channels)
	copy(d.fold[:], d.fold[1:])
	d.fold[4] = d.mono / float64(d.hop)
	d.steps++
	d.frames, d.stereo, d.mono = 0, 0, 0

	const gate = 1e-5 // -50 dBFS in mean-square units
	if channels == 2 && d.steps >= 5 {
		if power := meanPower(d.power[22:]); power > gate {
			// A perfectly cancelling pair still has a finite, checkable result.
			mono := meanPower(d.fold[:])
			loss := 1e12
			if mono > 0 {
				loss = min(loss, power/mono)
			}
			d.loss.consider(loss, power, d.steps-5)
		}
	}
	if d.steps >= 27 {
		left, right := meanPower(d.power[:10]), meanPower(d.power[17:])
		center := meanPower(d.power[11:16])
		if left > gate && right > gate && center > gate {
			// A sustained change has at least one loud side. Leave a 50 ms
			// gap on each side of the candidate for its attack and release.
			d.burst.consider(center/max(left, right), center, d.steps-16)
		}
	}
}
