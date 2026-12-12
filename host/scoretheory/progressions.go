package scoretheory

import (
	"sort"
	"strings"

	"m31labs.dev/cicada/internal/musicmath"
)

// Progression facts.
//
// A progression is one ordered pair of chord steps that follow one another on
// one track, in the order playback plays them. Pairs come from the played
// events, so the loop point is a pair only when the song really plays the
// loop again: the last chord of a scene that plays four times is followed by
// the first chord of the next pass three times, and by nothing the fourth
// time. A chord step is a written step with two or more notes
// (Event.Chord), named by its pattern and step; notes a MIDI effect makes
// have no step and are left out.
//
// Rules for the numbers:
//
//   - written_motion is musicmath.Motion on the written pitches, each chord
//     sorted low to high. With equal sizes it is the sum of what voice i moves;
//     with different sizes it is the least sum over pairings that give every
//     note of both chords a partner and do not cross, with no octave shift.
//   - minimal_motion is musicmath.VoiceLeading on pitch classes (the least
//     total over one-to-one pairings, each voice the short way round the
//     circle); for chords of different sizes it is musicmath.VoiceLeadingUneven,
//     where a note may have several partners. It is -1 only when the sizes
//     differ and a chord has more than 6 notes (the function's limit).
//   - excess is written_motion minus minimal_motion (-1 when minimal is -1).
//     It is never negative otherwise, because a written pairing is also a
//     pairing of pitch classes and the circle distance is never longer.
//   - common_tones counts the pitch classes both chords hold.
//   - largest_motion is the longest single move of the written pairing: the
//     largest |v[i]-u[i]| for equal sizes (musicmath.MaxMotion); for different
//     sizes the longest pair of the same pairing that written_motion sums.
//   - connected: the first chord still sounds when the second starts, or ends
//     within one step of its pattern's grid before it. It is read at the
//     first time the pair occurs.
//   - planing: equal sizes, and every voice moves by one same nonzero amount.
//   - tonnetz: both chords hold exactly three distinct pitch classes that form
//     a major or a minor triad. The path is "" and the distance 0 for the same
//     triad.

// progKey identifies a distinct ordered pair of chord steps.
type progKey struct {
	track            string
	fromPat, toPat   string
	fromStep, toStep int
}

// readProgressions fills r.Progressions.
func readProgressions(c *readCtx, r *Report) {
	chordNames := map[chordID]string{}
	for _, ch := range r.Chords {
		if ch.Reading != nil && ch.Reading.Name != "" {
			chordNames[chordID{ch.Track, ch.Pattern, ch.Step}] = ch.Reading.Name
		}
	}
	nameOf := func(e Event) string {
		if n, ok := chordNames[chordID{e.TrackID, e.Pattern, e.Step}]; ok {
			return n
		}
		names := make([]string, len(e.Pitches))
		for i, p := range e.Pitches {
			names[i] = NoteName(p)
		}
		return strings.Join(names, " ")
	}
	perTrack := make([][]Event, len(r.Tracks))
	for _, e := range r.Events {
		if e.Drum || !e.Chord || !e.Named || e.Step < 0 || e.Track >= len(perTrack) {
			continue
		}
		switch r.Tracks[e.Track].Role {
		case TrackDrums, TrackAudio, TrackFX:
			continue
		}
		perTrack[e.Track] = append(perTrack[e.Track], e)
	}
	for t, events := range perTrack {
		index := map[progKey]int{}
		for i := 0; i+1 < len(events); i++ {
			a, b := events[i], events[i+1]
			key := progKey{a.TrackID, a.Pattern, b.Pattern, a.Step, b.Step}
			if at, ok := index[key]; ok {
				r.Progressions[at].Count++
				continue
			}
			index[key] = len(r.Progressions)
			r.Progressions = append(r.Progressions, c.progression(r.Tracks[t].ID, a, b, nameOf(a), nameOf(b)))
		}
	}
}

type chordID struct {
	track, pattern string
	step           int
}

// progression works out the numbers of one pair.
func (c *readCtx) progression(track string, a, b Event, aName, bName string) Progression {
	u, v := append([]int{}, a.Pitches...), append([]int{}, b.Pitches...)
	sort.Ints(u)
	sort.Ints(v)
	pr := Progression{
		Track:    track,
		From:     ChordRef{Pattern: a.Pattern, Step: a.Step, Name: aName, Pitches: u},
		To:       ChordRef{Pattern: b.Pattern, Step: b.Step, Name: bName, Pitches: v},
		Count:    1,
		FirstBar: a.Bar,
	}
	pr.WrittenMotion = musicmath.Motion(u, v)
	pr.LargestMotion = largestMotion(u, v)
	pr.MinimalMotion, _ = musicmath.VoiceLeading(u, v)
	pr.Excess = pr.WrittenMotion - pr.MinimalMotion
	if pr.MinimalMotion < 0 {
		pr.Excess = -1
	}
	pr.CommonTones = len(musicmath.CommonTones(u, v))
	pr.Planing = isPlaning(u, v)
	pr.Connected = c.connected(a, b)
	pr.Tonnetz = tonnetzOf(u, v)
	pr.Voices = []VoiceMove{}
	return pr
}

// connected is true when the first chord still sounds at the second's onset
// or ended no more than one step of the pattern's grid before it.
func (c *readCtx) connected(a, b Event) bool {
	step := int64(0)
	if bank := c.cfg.Patterns; a.Track < len(bank) && a.Slot >= 0 && a.Slot < len(bank[a.Track].Slots) {
		step = bank[a.Track].Slots[a.Slot].GridTicks()
	}
	return a.End+step >= b.Tick
}

// isPlaning: equal sizes and every voice moves by the same nonzero amount.
func isPlaning(u, v []int) bool {
	if len(u) != len(v) || len(u) == 0 {
		return false
	}
	d := v[0] - u[0]
	if d == 0 {
		return false
	}
	for i := range u {
		if v[i]-u[i] != d {
			return false
		}
	}
	return true
}

// largestMotion is the longest pair of the pairing that musicmath.Motion sums.
func largestMotion(u, v []int) int {
	if len(u) == len(v) {
		return musicmath.MaxMotion(u, v)
	}
	if len(u) == 0 || len(v) == 0 {
		return 0
	}
	best := 0
	for _, pair := range motionPairs(u, v) {
		if d := absInt(pair[0] - pair[1]); d > best {
			best = d
		}
	}
	return best
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// motionPairs returns a pairing that costs musicmath.Motion(u, v) for chords
// of different sizes. It repeats that function's table, then walks back from
// the last cell; when cells tie it prefers the diagonal, then the previous
// note of u, then the previous note of v. The sum of the pairs equals Motion
// (a test checks it).
func motionPairs(u, v []int) [][2]int {
	const inf = int(^uint(0) >> 2)
	n, m := len(u), len(v)
	d := make([][]int, n+1)
	for i := range d {
		d[i] = make([]int, m+1)
		for j := range d[i] {
			d[i][j] = inf
		}
	}
	d[0][0] = 0
	for i := 1; i <= n; i++ {
		for j := 1; j <= m; j++ {
			best := min(d[i-1][j], d[i][j-1], d[i-1][j-1])
			d[i][j] = best + absInt(u[i-1]-v[j-1])
		}
	}
	var pairs [][2]int
	i, j := n, m
	for i > 0 && j > 0 {
		pairs = append(pairs, [2]int{u[i-1], v[j-1]})
		diag, up, left := d[i-1][j-1], d[i-1][j], d[i][j-1]
		switch {
		case diag <= up && diag <= left:
			i, j = i-1, j-1
		case up <= left:
			i--
		default:
			j--
		}
	}
	for i, j := 0, len(pairs)-1; i < j; i, j = i+1, j-1 {
		pairs[i], pairs[j] = pairs[j], pairs[i]
	}
	return pairs
}

// triadOf reads a chord as a major or a minor triad when its pitch classes
// are exactly one of those.
func triadOf(p []int) (musicmath.Triad, bool) {
	set := musicmath.PCSetOf(p...)
	if set.Len() != 3 {
		return musicmath.Triad{}, false
	}
	for root := 0; root < 12; root++ {
		if set == musicmath.PCSetOf(root, root+4, root+7) {
			return musicmath.Triad{Root: root}, true
		}
		if set == musicmath.PCSetOf(root, root+3, root+7) {
			return musicmath.Triad{Root: root, Minor: true}, true
		}
	}
	return musicmath.Triad{}, false
}

func tonnetzOf(u, v []int) *Tonnetz {
	a, ok := triadOf(u)
	if !ok {
		return nil
	}
	b, ok := triadOf(v)
	if !ok {
		return nil
	}
	path := musicmath.TonnetzPath(a, b)
	return &Tonnetz{Path: path, Distance: len(path)}
}
