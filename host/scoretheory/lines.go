package scoretheory

import (
	"sort"
)

// Line facts.
//
// What a line is. One line is one pattern as played on one track whose role
// is line or bass. Its notes are the pattern's single-note steps in step
// order; each note's pitch is the pitch that playback plays for that step
// (transpose included), taken from the earliest time the song plays the step.
//
//   - A chord step is not a line note. It is left out, and the notes on each
//     side of it are then neighbours in the line. A track that mixes chords
//     and single notes therefore gets a line of its single notes only.
//   - A rest does not split the line. The count (the demo's tune has
//     rests between most notes) takes the interval across every rest.
//   - The line runs round the loop: with n notes there are n intervals, and
//     the last is from the last note back to the first. A pattern with one
//     note has no interval; a pattern with no note has no line.
//   - A note a MIDI effect makes (arp, chord, strum, scale_lock) has no step
//     and is not in a line; a tied step starts no note of its own.
//
// Measures, all in whole numbers:
//
//   - An interval is the next pitch minus this pitch, in semitones, signed.
//   - A step is |interval| of 1 or 2; a repeat is 0; a leap is 3 or more
//     (leapSemitones).
//   - steps, repeats and leaps are each 1000 * count / n, rounded down.
//   - A leap with no turn is a leap whose next interval (round the loop) has
//     the same sign as the leap. A repeat or an opposite interval after the
//     leap is a turn. The test does not ask whether the
//     leap came from the edge of the range; the literature it cites explains
//     reversal as regression toward the middle of the range, so a reader
//     should weigh a leap that starts at the edge less.
//   - lowest, highest, range = highest - lowest.
//   - median is the lower median of the sorted pitches, element (n-1)/2.
//     quartile_low is the lower median of the lower half (the first n/2
//     elements) and quartile_high that of the upper half (the last n/2
//     elements); for odd n the middle element is in neither half. With
//     n = 1 both quartiles are the one note.
//   - root_on_downbeat_permille and downbeats (bass role only): a downbeat is
//     a bar start at which the track starts a single note of this pattern and
//     a written chord sounds (the harmony segments, whether or not the
//     chord has a name); the share is 1000 * (notes whose pitch class is the
//     chord's root) / downbeats, rounded down, and is left out when there are
//     no downbeats or no harmony.

type lineKey struct {
	track   int
	pattern string
}

// lineNotes collects the notes of a line in step order.
type lineNotes struct {
	key    lineKey
	first  int64 // tick of the earliest event, to order lines
	steps  map[int]Event
	events []Event // every single-note event of the pattern on the track
}

// readLines fills r.Lines.
func readLines(c *readCtx, r *Report) {
	byKey := map[lineKey]*lineNotes{}
	var order []*lineNotes
	for _, e := range r.Events {
		if e.Drum || e.Chord || !e.Named || e.Step < 0 || e.Origin != "" || len(e.Pitches) != 1 || e.Track >= len(r.Tracks) {
			continue
		}
		if role := r.Tracks[e.Track].Role; role != TrackLine && role != TrackBass {
			continue
		}
		key := lineKey{e.Track, e.Pattern}
		ln := byKey[key]
		if ln == nil {
			ln = &lineNotes{key: key, first: e.Tick, steps: map[int]Event{}}
			byKey[key] = ln
			order = append(order, ln)
		}
		ln.events = append(ln.events, e)
		if _, seen := ln.steps[e.Step]; !seen {
			ln.steps[e.Step] = e
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].key.track != order[j].key.track {
			return order[i].key.track < order[j].key.track
		}
		return order[i].first < order[j].first
	})
	for _, ln := range order {
		steps := make([]int, 0, len(ln.steps))
		for s := range ln.steps {
			steps = append(steps, s)
		}
		sort.Ints(steps)
		pitches := make([]int, len(steps))
		for i, s := range steps {
			pitches[i] = ln.steps[s].Pitches[0]
		}
		line := lineFacts(pitches)
		line.Track, line.Pattern = r.Tracks[ln.key.track].ID, ln.key.pattern
		if r.Tracks[ln.key.track].Role == TrackBass {
			rootOnDownbeat(&line, ln.events, r)
		}
		r.Lines = append(r.Lines, line)
	}
}

// lineFacts computes the measures of one line from its pitches in order.
// Track and Pattern are left for the caller.
func lineFacts(pitches []int) Line {
	n := len(pitches)
	line := Line{Notes: n, Intervals: []IntervalCount{}}
	if n == 0 {
		return line
	}
	sorted := append([]int{}, pitches...)
	sort.Ints(sorted)
	line.Lowest, line.Highest = sorted[0], sorted[n-1]
	line.Range = line.Highest - line.Lowest
	line.Median = sorted[(n-1)/2]
	half := n / 2
	if half == 0 {
		line.QuartileLow, line.QuartileHigh = line.Median, line.Median
	} else {
		lower, upper := sorted[:half], sorted[n-half:]
		line.QuartileLow = lower[(len(lower)-1)/2]
		line.QuartileHigh = upper[(len(upper)-1)/2]
	}
	if n < 2 {
		return line
	}
	intervals := make([]int, n)
	counts := map[int]int{}
	for i := range pitches {
		intervals[i] = pitches[(i+1)%n] - pitches[i]
		counts[intervals[i]]++
	}
	keys := make([]int, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	for _, k := range keys {
		line.Intervals = append(line.Intervals, IntervalCount{Semitones: k, Count: counts[k]})
	}
	steps, repeats, leaps, largest, noTurn := 0, 0, 0, 0, 0
	for i, iv := range intervals {
		size := absInt(iv)
		switch {
		case size == 0:
			repeats++
		case size < leapSemitones:
			steps++
		default:
			leaps++
			largest = max(largest, size)
			next := intervals[(i+1)%n]
			if next != 0 && (next > 0) == (iv > 0) {
				noTurn++
			}
		}
	}
	line.StepsPermille = ptr(1000 * steps / n)
	line.RepeatsPermille = ptr(1000 * repeats / n)
	line.LeapsPermille = ptr(1000 * leaps / n)
	line.LargestLeap = ptr(largest)
	line.Leaps = ptr(leaps)
	line.LeapsWithoutTurn = ptr(noTurn)
	return line
}

func ptr(n int) *int { return &n }

// rootOnDownbeat sets the bass fields of a line from the events of its track.
func rootOnDownbeat(line *Line, events []Event, r *Report) {
	downbeats, onRoot := 0, 0
	seenBar := map[int]bool{}
	for _, e := range events {
		if e.Offset != 0 || seenBar[e.Bar] {
			continue
		}
		seg := segmentAt(r.Harmony, e.Nominal)
		if seg == nil {
			continue
		}
		seenBar[e.Bar] = true
		downbeats++
		if seg.Reading != nil && ((e.Pitches[0]%12)+12)%12 == seg.Reading.Root {
			onRoot++
		}
	}
	line.Downbeats = ptr(downbeats)
	if downbeats > 0 {
		line.RootOnDownbeatPermille = ptr(1000 * onRoot / downbeats)
	}
}

// segmentAt finds the harmony segment that holds a tick. It scans the list,
// so it does not depend on the order of the segments.
func segmentAt(segments []HarmonySegment, tick int64) *HarmonySegment {
	for i := range segments {
		if segments[i].FromTick <= tick && tick < segments[i].ToTick {
			return &segments[i]
		}
	}
	return nil
}
