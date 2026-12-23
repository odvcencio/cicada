package scoreaudition

import "math"

const (
	// PitchPeriodMinCycles applies after the normal attack and release cuts.
	PitchPeriodMinCycles      = 3
	PitchPeriodMinCorrelation = 0.995
	PitchPeriodMinHarmonics   = 2
	pitchPeriodStartMs        = 5
	pitchPeriodEndMs          = 2
)

// PitchPeriod is independent evidence for the pitch of a short note. Hz
// comes from waveform repetition. Correlation is the weaker of two matches.
type PitchPeriod struct {
	Hz          float64
	Correlation float64
	Harmonics   int
	SpreadCents float64
}

// Use a candidate from the audio, never the written note. At this length
// a lone peak can be a transient. Require two distinct overtones as well
// as a stable time-domain period before judging the original peaks.
func pitchRepetition(stem stereo, rate, from, to int, peaks []specPeak) (*PitchPeriod, string) {
	if len(peaks) == 0 {
		return nil, PitchSkipShort
	}
	top := peaks[0]
	for _, p := range peaks[1:] {
		if p.db > top.db {
			top = p
		}
	}
	period := float64(rate) / top.hz
	if period < 32 || float64(to-from) < PitchPeriodMinCycles*period {
		return nil, PitchSkipShort
	}
	harmonics, last := 0, 1
	// spectrumPeaks returns peaks in ascending frequency order. Only count
	// the first eight harmonics, well above the Hann side lobes.
	for _, p := range peaks {
		if p.db < top.db-24 {
			continue
		}
		order := int(math.Round(p.hz / top.hz))
		if order <= last || order > 8 || math.Abs(centsBetween(p.hz, float64(order)*top.hz)) > 10 {
			continue
		}
		harmonics++
		last = order
	}
	if harmonics < PitchPeriodMinHarmonics {
		return nil, PitchSkipShort
	}

	// Fit one cycle of lag independently in the first and second halves of
	// the overlap, leaving room for interpolation on either side of the peak.
	width := (to - from - int(math.Ceil(period*1.01)) - 1) / 2
	lo, hi, weakest := top.hz, top.hz, 1.0
	sum := 0.0
	for _, start := range []int{from, from + width} {
		lag, match := pitchLag(stem, start, width, period)
		if match < PitchPeriodMinCorrelation {
			return nil, PitchSkipUnstable
		}
		hz := float64(rate) / lag
		lo, hi = min(lo, hz), max(hi, hz)
		weakest = min(weakest, match)
		sum += hz
	}
	spread := round1(centsBetween(hi, lo))
	if spread > PitchSoloStabilityCents {
		return nil, PitchSkipUnstable
	}
	return &PitchPeriod{Hz: sum / 2, Correlation: weakest, Harmonics: harmonics, SpreadCents: spread}, ""
}

// Refine a spectral period by fitting the peak of the normalized
// autocorrelation. Keep the same samples in all three comparisons.
func pitchLag(stem stereo, from, width int, period float64) (float64, float64) {
	sample := func(i int) float64 { return float64((stem.L[i] + stem.R[i]) / 2) }
	correlation := func(lag float64) float64 {
		offset := int(lag)
		weight := lag - float64(offset)
		var xy, xx, yy float64
		for i := from; i < from+width; i++ {
			x := sample(i)
			a, b := sample(i+offset), sample(i+offset+1)
			y := a + float64(weight*(b-a))
			xy += float64(x * y)
			xx += float64(x * x)
			yy += float64(y * y)
		}
		if xx == 0 || yy == 0 {
			return 0
		}
		return xy / math.Sqrt(xx*yy)
	}
	step := period * 0.005
	a, b, c := correlation(period-step), correlation(period), correlation(period+step)
	if b <= a || b <= c {
		return 0, 0
	}
	lag := period + step*(a-c)/(2*(a-2*b+c))
	return lag, correlation(lag)
}

func judgePeriodicPitch(note *PitchNote, stem stereo, rate, from, to int, peaks []specPeak, sounding, ringing []float64, opts PitchOptions, muted bool) {
	if len(peaks) == 0 {
		judgeInto(note, peaks, sounding, ringing, opts, muted)
		return
	}
	period, skip := pitchRepetition(stem, rate, from, to, peaks)
	if skip != "" {
		note.Skip, note.SkipLoudest, note.SkipHarmonic = skip, skip, skip
		return
	}
	measured := *note
	judgeInto(&measured, peaks, sounding, ringing, opts, muted)
	// A borderline result must agree with the independent period estimate.
	agrees := false
	written := noteHz(note.Pitch)
	for _, ratio := range []float64{0.5, 1, 2, 4} {
		if math.Abs(round1(centsBetween(period.Hz, written*ratio))) <= opts.Cents {
			agrees = true
			break
		}
	}
	if agrees != measured.SoundsWritten {
		note.Skip, note.SkipLoudest, note.SkipHarmonic = PitchSkipUnstable, PitchSkipUnstable, PitchSkipUnstable
		return
	}
	measured.Period, measured.ShortWindow = period, true
	*note = measured
}
