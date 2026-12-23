package scoreaudition

import "math"

const (
	// PitchSoloMinCycles is the minimum for the isolated-note stability check.
	PitchSoloMinCycles = 8
	// PitchSoloStabilityCents bounds the spread of the three dominant peaks.
	PitchSoloStabilityCents = 5
)

// PitchHoldMillis includes the time trimmed before measuring a standard
// window. The lowest reported frequency is rounded to two decimal places.
func PitchHoldMillis(hz float64) int {
	if hz <= 0.005 {
		return 0
	}
	// Leave two samples at 8 kHz for rounding the gate and window edges.
	const marginMs = 0.25
	return int(math.Ceil(pitchStartMs + pitchEndMs + marginMs + 1000*PitchMinCycles/(hz-0.005)))
}

// judgeShortPitch uses the full spectrum and two views of the attack and
// sustain. Each view must support the same conclusions, including failures.
// spectrum reuses its scratch slice so finish each judgment before the next.
func judgeShortPitch(note *PitchNote, start, end int, spectrum func(int, int) []specPeak, sounding, ringing []float64, opts PitchOptions, muted bool) {
	full := *note
	judgeInto(&full, spectrum(start, end), sounding, ringing, opts, muted)
	if full.NoSound || full.Skip != "" {
		*note = full
		return
	}
	trim := (end - start) / 4
	width := end - start - trim
	low, high := full.Loudest.Hz, full.Loudest.Hz
	for _, from := range []int{start, start + trim} {
		part := *note
		judgeInto(&part, spectrum(from, from+width), sounding, ringing, opts, muted)
		low, high = min(low, part.Loudest.Hz), max(high, part.Loudest.Hz)
		if part.NoSound || part.Skip != "" || low <= 0 || round1(math.Abs(centsBetween(high, low))) > PitchSoloStabilityCents ||
			part.SoundsWritten != full.SoundsWritten {
			note.Skip, note.SkipLoudest, note.SkipHarmonic = PitchSkipUnstable, PitchSkipUnstable, PitchSkipUnstable
			return
		}
		// A borderline overtone cannot erase a clear fundamental failure.
		if part.LoudestIsWritten != full.LoudestIsWritten || part.SkipLoudest != full.SkipLoudest {
			full.SkipLoudest = PitchSkipUnstable
		}
		if part.HarmonicPartials != full.HarmonicPartials || part.SkipHarmonic != full.SkipHarmonic {
			full.SkipHarmonic = PitchSkipUnstable
		}
	}
	full.ShortWindow = true
	*note = full
}
