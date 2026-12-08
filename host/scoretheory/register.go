package scoretheory

import "sort"

// Register facts between tracks.
//
// Doublings. Two pitched tracks double when they sound the same pitch at the
// same time (a unison; Ticks) or the same pitch class in different octaves
// (OctaveTicks). A note sounds from its tick to its end (the gate is in the
// end; the gaps between ratchets count as sounding). Time is counted once per
// pair and pitch, even when notes overlap on one track. A pair is listed when
// its Ticks or its OctaveTicks reaches four beats (doublingMinBeats of the
// meter's beat length, c.grid.BeatTicks). Drum, audio and fx tracks are not
// pitched tracks here. The pair's two track ids are in track order, and the
// list is in the order of the first track, then the second.

// doublingMinBeats is how long two tracks must double, in beats, to be listed
// (4 beats or more in total).
const doublingMinBeats = 4

// lowClose is a pair of notes that start together, sound together for at
// least a set time, lie 1 to 7 semitones apart and have the lower note under
// the limit for that interval.
type lowClose struct {
	Lower, Upper Event // the events that hold the two notes
	LowPitch     int
	HighPitch    int
	Semitones    int
	Ticks        int64 // how long both sound
}

// lowClosePairs finds the close low intervals among the pitched events of a
// reading: two notes of one chord, or of two tracks, that start at one tick.
// Only pitched events of tracks that are not drums, audio or fx are looked at.
// It returns the pairs in the order of the events and, within an event, of the
// pitches. It is the register fact that becomes the voicing_low_close
// finding; it makes no finding here.
func lowClosePairs(r *Report, minTicks int64) []lowClose {
	var out []lowClose
	type note struct {
		e     Event
		pitch int
	}
	byTick := map[int64][]note{}
	var ticks []int64
	for _, e := range r.Events {
		if e.Drum || e.Track >= len(r.Tracks) || !pitchedRole(r.Tracks[e.Track].Role) {
			continue
		}
		if _, ok := byTick[e.Tick]; !ok {
			ticks = append(ticks, e.Tick)
		}
		for _, p := range e.Pitches {
			byTick[e.Tick] = append(byTick[e.Tick], note{e, p})
		}
	}
	sort.Slice(ticks, func(i, j int) bool { return ticks[i] < ticks[j] })
	for _, tick := range ticks {
		notes := byTick[tick]
		for i := range notes {
			for j := range notes {
				lo, hi := notes[i], notes[j]
				gap := hi.pitch - lo.pitch
				limit, ok := lowIntervalLimit(gap)
				if !ok || lo.pitch >= limit {
					continue
				}
				if i == j {
					continue
				}
				length := min(lo.e.End, hi.e.End) - tick
				if length < minTicks {
					continue
				}
				out = append(out, lowClose{Lower: lo.e, Upper: hi.e, LowPitch: lo.pitch, HighPitch: hi.pitch, Semitones: gap, Ticks: length})
			}
		}
	}
	return out
}

func pitchedRole(role string) bool {
	switch role {
	case TrackDrums, TrackAudio, TrackFX:
		return false
	}
	return true
}

type span2 struct{ from, to int64 }

// mergeSpans joins overlapping or touching spans; the input is changed.
func mergeSpans(list []span2) []span2 {
	sort.Slice(list, func(i, j int) bool { return list[i].from < list[j].from })
	out := list[:0]
	for _, s := range list {
		if n := len(out); n > 0 && s.from <= out[n-1].to {
			out[n-1].to = max(out[n-1].to, s.to)
			continue
		}
		out = append(out, s)
	}
	return out
}

// overlapTicks is the length of the intersection of two merged span lists.
func overlapTicks(a, b []span2) int64 {
	var total int64
	for i, j := 0, 0; i < len(a) && j < len(b); {
		lo, hi := max(a[i].from, b[j].from), min(a[i].to, b[j].to)
		if hi > lo {
			total += hi - lo
		}
		if a[i].to < b[j].to {
			i++
		} else {
			j++
		}
	}
	return total
}

// readDoublings fills r.Doublings.
func readDoublings(c *readCtx, r *Report) {
	sounding := make([]map[int][]span2, len(r.Tracks))
	for _, e := range r.Events {
		if e.Drum || e.Track >= len(r.Tracks) || !pitchedRole(r.Tracks[e.Track].Role) || e.End <= e.Tick {
			continue
		}
		if sounding[e.Track] == nil {
			sounding[e.Track] = map[int][]span2{}
		}
		for _, p := range e.Pitches {
			sounding[e.Track][p] = append(sounding[e.Track][p], span2{e.Tick, e.End})
		}
	}
	for _, m := range sounding {
		for p := range m {
			m[p] = mergeSpans(m[p])
		}
	}
	threshold := int64(doublingMinBeats) * c.grid.BeatTicks
	for a := range sounding {
		for b := a + 1; b < len(sounding); b++ {
			if sounding[a] == nil || sounding[b] == nil {
				continue
			}
			var unison, octave int64
			for pa, la := range sounding[a] {
				for pb, lb := range sounding[b] {
					if (pa-pb)%12 != 0 {
						continue
					}
					if pa == pb {
						unison += overlapTicks(la, lb)
					} else {
						octave += overlapTicks(la, lb)
					}
				}
			}
			if unison >= threshold || octave >= threshold {
				r.Doublings = append(r.Doublings, Doubling{Tracks: [2]string{r.Tracks[a].ID, r.Tracks[b].ID}, Ticks: unison, OctaveTicks: octave})
			}
		}
	}
}
