package scoreaudition

import (
	"math"
	"slices"

	"m31labs.dev/cicada/kernel/voice/piano"
)

// PitchChord is evidence for a direct (non-octave) peak in a chord.
type PitchChord struct {
	Hz, SpreadCents float64
}

// Analyze a simultaneous attack once, after the ordinary per-note workers.
// trackSpans and the measured notes have the same order after the pre-roll.
func measureChords(in pitchInput, ti int, plans *spectrumPlans, spans []pitchSpan, notes []PitchNote) {
	var scratch pitchScratch
	var keys *piano.Instrument
	isPiano := ti < len(in.kinds) && in.kinds[ti] == "piano"
	for start := 0; start < len(spans); {
		end := start + 1
		for end < len(spans) && spans[end].tick == spans[start].tick {
			end++
		}
		group := spans[start:end]
		start = end
		if !group[0].measurable {
			continue
		}
		chord := notes[:len(group)]
		notes = notes[len(group):]
		if len(group) < 2 || len(group) > 8 {
			continue
		}
		needed := false
		for _, n := range chord {
			if n.Skip == PitchSkipShort || isPiano && (n.SkipLoudest == PitchSkipShared || n.SkipHarmonic == PitchSkipShared) {
				needed = true
			}
		}
		if needed {
			if isPiano && keys == nil {
				keys, _ = piano.New(in.rate)
			}
			measureChord(in, ti, plans, &scratch, spans, group, chord, keys)
		}
	}
}

func measureChord(in pitchInput, ti int, plans *spectrumPlans, scratch *pitchScratch, spans, group []pitchSpan, notes []PitchNote, keys *piano.Instrument) {
	rate, stem := in.rate, in.stems[ti]
	ms := func(x float64) int { return int(math.Round(x * float64(rate) / 1000)) }
	s := group[0]
	if s.s0 < 0 || s.s1 > len(stem.L) {
		return
	}
	// A Hann taper plus a 2 ms guard at each edge keeps the widest
	// usable view inside the gate. Eligibility still uses the usual trim.
	lo := s.s0 + ms(2)
	hi := min(s.s1-ms(2), s.s0+ms(pitchMaxMs))
	if hi <= lo {
		return
	}
	sounding := make([]float64, len(group))
	for i, g := range group {
		if g.slide || g.s1 != s.s1 || float64(g.s1-g.s0-ms(pitchStartMs)-ms(pitchEndMs))*g.hz < float64(rate)*PitchSoloMinCycles {
			return
		}
		for _, other := range sounding[:i] {
			if math.Abs(other-g.hz)*float64(hi-lo) < pitchLobeWidths*float64(rate) || math.Abs(centsBetween(other, g.hz)) <= pitchCloseCents {
				return
			}
		}
		sounding[i] = g.hz
	}
	var ringing []float64
	for _, sp := range spans {
		if sp.tick == s.tick {
			continue
		}
		if sp.s0 < hi && sp.s1 > lo {
			return
		}
		if sp.s1 <= lo && sp.s1 > lo-ms(in.opts.TailMs) {
			ringing = append(ringing, sp.hz)
		}
	}
	// A tail in the score is only a potential source. If the stem stayed
	// below the silence floor for 60 ms it cannot supply a competing peak.
	if len(ringing) > 0 && s.s0 >= ms(pitchMinMs) {
		silent := true
		for i := s.s0 - ms(pitchMinMs); i < s.s0; i++ {
			if math.Abs(float64((stem.L[i]+stem.R[i])/2)) >= pitchSilentPeak {
				silent = false
				break
			}
		}
		if silent {
			ringing = nil
		}
	}
	mono := make([]float32, hi-lo)
	for i := range mono {
		mono[i] = (stem.L[lo+i] + stem.R[lo+i]) / 2
	}
	if slices.ContainsFunc(notes, func(n PitchNote) bool { return n.Skip == PitchSkipShort }) {
		measureShortChord(plans, scratch, mono, rate, notes, sounding, ringing, in.opts)
	}
	if keys != nil && slices.ContainsFunc(notes, func(n PitchNote) bool { return n.SkipLoudest == PitchSkipShared || n.SkipHarmonic == PitchSkipShared }) {
		resolvePiano(plans, scratch, keys, rate, lo-s.s0, mono, group, notes, in.opts)
	}
}

func measureShortChord(plans *spectrumPlans, scratch *pitchScratch, mono []float32, rate int, notes []PitchNote, sounding, ringing []float64, opts PitchOptions) {
	// Recheck with either end removed. Each FFT reuses scratch storage.
	var views [3][]specPeak
	cut := len(mono) / 8
	for i, w := range [3][2]int{{0, len(mono)}, {0, len(mono) - cut}, {cut, len(mono)}} {
		views[i] = slices.Clone(spectrumPeaks(plans, mono, w[0], w[1], rate, pitchLowHz, pitchHighHz, pitchKeepDB, scratch))
	}
	// Demand a distinct observed fundamental for every chord member.
	// A lone octave or a partial in place of a missing note is insufficient.
	for _, hz := range sounding {
		if !slices.ContainsFunc(views[0], func(p specPeak) bool { return math.Abs(centsBetween(p.hz, hz)) <= pitchSearchCents }) {
			return
		}
	}
	for i, written := range sounding {
		n := &notes[i]
		if n.Skip != PitchSkipShort {
			continue
		}
		evidence := chordFundamental(views, written, sounding, ringing, opts)
		if evidence == nil {
			continue
		}
		candidate := *n
		candidate.Skip, candidate.SkipLoudest, candidate.SkipHarmonic = "", "", ""
		judgeInto(&candidate, views[0], sounding, ringing, opts, false)
		// An octave alone must not rescue a detuned fundamental.
		if candidate.SoundsWritten != (math.Abs(round1(centsBetween(evidence.Hz, written))) <= opts.Cents) {
			continue
		}
		for _, peaks := range views[1:] {
			v := judge(peaks, written, sounding, ringing, opts)
			if v.loudestShared || v.loudestIs != candidate.LoudestIsWritten {
				candidate.SkipLoudest = PitchSkipShared
			}
			if v.harmonicShared || v.harmonic != candidate.HarmonicPartials {
				candidate.SkipHarmonic = PitchSkipShared
			}
		}
		candidate.ShortWindow, candidate.Chord = true, evidence
		*n = candidate
	}
}

// Search the observed peaks before testing the written tolerance. The
// fundamental must be distinct from every other note's harmonic series.
func chordFundamental(views [3][]specPeak, written float64, sounding, ringing []float64, th PitchOptions) *PitchChord {
	var first, low, high float64
	for i, peaks := range views {
		top := math.Inf(-1)
		for _, p := range peaks {
			top = max(top, p.db)
		}
		var hz float64
		for _, p := range peaks {
			if round1(p.db-top) < pitchWrittenDropDB || math.Abs(centsBetween(p.hz, written)) > pitchSearchCents {
				continue
			}
			if hz != 0 {
				return nil
			}
			hz = p.hz
		}
		if hz == 0 {
			return nil
		}
		if onAnySeries(hz, ringing, th.PartialCents) {
			return nil
		}
		for _, other := range sounding {
			if other != written && onSeries(hz, other, th.PartialCents) {
				return nil
			}
		}
		if i == 0 {
			first, low, high = hz, hz, hz
		}
		if (math.Abs(round1(centsBetween(hz, written))) <= th.Cents) != (math.Abs(round1(centsBetween(first, written))) <= th.Cents) {
			return nil
		}
		low, high = min(low, hz), max(high, hz)
	}
	spread := round1(centsBetween(high, low))
	if spread > PitchSoloStabilityCents {
		return nil
	}
	return &PitchChord{Hz: first, SpreadCents: spread}
}
