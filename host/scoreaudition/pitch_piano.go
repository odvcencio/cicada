package scoreaudition

import (
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/voice/piano"
)

// For a simultaneous piano attack, use the same key model as the renderer
// to remove the other keys from the observed stem. No per-key gains, phase
// shifts, or pitch adjustments are fitted. Pedal, retrigger, processing and
// ringing that the model cannot account for must remain in the residual.
func separatePiano(keys *piano.Instrument, start int, observed []float32, group []pitchSpan) ([][]float32, float64) {
	components := make([][]float32, len(group))
	sum := make([]float64, len(observed))
	for i, g := range group {
		keys.Reset()
		if g.velocity == 0 || keys.NoteOn(uint8(g.pitch), g.velocity) != nil {
			return nil, 0
		}
		for j := 0; j < start; j++ {
			keys.NextStereo()
		}
		part := make([]float32, len(observed))
		for j := range part {
			l, r := keys.NextStereo()
			part[j] = (l + r) / 2
			sum[j] += float64(part[j])
		}
		components[i] = part
	}
	var xy, yy float64
	for i, y := range sum {
		xy += float64(observed[i]) * y
		yy += y * y
	}
	if xy <= 0 || yy <= 0 {
		return nil, 0
	}
	gain := xy / yy
	// A high correlation with the entire chord can hide a missing quiet
	// key. Bound the error relative to the quietest key, in each half.
	worst := 0.0
	mid := len(sum) / 2
	for _, w := range [2][2]int{{0, mid}, {mid, len(sum)}} {
		var energy float64
		for j := w[0]; j < w[1]; j++ {
			residual := float64(observed[j]) - gain*sum[j]
			energy += residual * residual
		}
		for _, part := range components {
			var power float64
			for _, v := range part[w[0]:w[1]] {
				x := gain * float64(v)
				power += x * x
			}
			if power <= 0 || energy > 0.001*power {
				return nil, 0
			}
			worst = max(worst, energy/power)
		}
	}
	for _, part := range components {
		for j, y := range part {
			part[j] = float32(float64(observed[j]) - gain*(sum[j]-float64(y)))
		}
	}
	return components, round1(10 * detmath.Log10(max(worst, 1e-15)))
}

// Only fill an undecided verdict. A failed pitch, an unaccounted peak or a
// contested isolated reading must never become a pass by subtraction.
func resolvePiano(plans *spectrumPlans, scratch *pitchScratch, keys *piano.Instrument, rate, start int, observed []float32, group []pitchSpan, notes []PitchNote, opts PitchOptions) {
	parts, residual := separatePiano(keys, start, observed, group)
	if parts == nil {
		return
	}
	allHarmonic := true
	loudest := make([]bool, len(parts))
	for i, part := range parts {
		peaks := spectrumPeaks(plans, part, 0, len(part), rate, pitchLowHz, pitchHighHz, pitchKeepDB, scratch)
		v := judge(peaks, group[i].hz, nil, nil, opts)
		if !v.sounds || v.offsetName != notes[i].Name {
			return
		}
		allHarmonic = allHarmonic && v.harmonic
		loudest[i] = v.loudestIs
	}
	for i := range notes {
		n := &notes[i]
		if n.Skip != "" || !n.SoundsWritten {
			continue
		}
		if n.SkipLoudest == PitchSkipShared && loudest[i] {
			n.LoudestIsWritten, n.SkipLoudest, n.PianoResidualDB = true, "", &residual
		}
		if n.SkipHarmonic == PitchSkipShared && allHarmonic {
			n.HarmonicPartials, n.SkipHarmonic, n.PianoResidualDB = true, "", &residual
		}
	}
}
