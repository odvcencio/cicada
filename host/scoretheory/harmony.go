package scoretheory

import (
	"sort"

	"m31labs.dev/cicada/internal/musicmath"
)

// Harmony segments. The rule, in whole ticks:
//
//  1. Each written chord event (isWrittenChord) holds from its onset (Event.Tick)
//     until the next written chord event on the same track, or until the end of
//     the track's span (the stretch in which one pattern plays), or until the
//     end of the last bar read, whichever is first. The chord's own gate length
//     does not matter: a short stab states the harmony until the next chord.
//     The smallest duration that counts is 1 tick; a hold of 0 ticks (two chord
//     events at one tick of one track) is dropped.
//  2. At any tick the sounding chord is the union of the chords held on all
//     tracks. Where no chord is held there is no segment.
//  3. A segment ends when the union of pitch classes changes, or the scene
//     changes, or the chords stop. The track list of a segment holds every
//     track that held a chord during it. The reading of a segment is made from
//     its first tick: the bass track's note then, else the lowest pitch of the
//     union then.

type hold struct {
	from, to int64
	pitches  []int
	scene    string
	track    int
}

// holds lists, for each track, the stretches in which a written chord is held.
func (c *readCtx) holds(events []Event) [][]hold {
	out := make([][]hold, len(c.p.Tracks))
	perTrack := make([][]Event, len(c.p.Tracks))
	for _, e := range events {
		if c.isWrittenChord(e) {
			perTrack[e.Track] = append(perTrack[e.Track], e)
		}
	}
	end := c.mm.BarStart(int64(c.last))
	for ti, list := range perTrack {
		for i, e := range list {
			to := end
			for _, s := range c.spans[ti] {
				if s.From <= e.Nominal && e.Nominal < s.To && s.Slot == e.Slot {
					to = min(to, s.To)
				}
			}
			for _, next := range list[i+1:] {
				if next.Tick > e.Tick {
					to = min(to, next.Tick)
					break
				}
			}
			if to <= e.Tick {
				continue
			}
			out[ti] = append(out[ti], hold{from: e.Tick, to: to, pitches: e.Pitches, scene: e.Scene, track: ti})
		}
	}
	return out
}

// harmonySegments builds the segments and the number of bars read that no
// segment touches.
func (c *readCtx) harmonySegments(events []Event, bass []bassNote) (segments []HarmonySegment, barsWithout int) {
	holds := c.holds(events)
	pointSet := map[int64]bool{}
	for _, list := range holds {
		for _, h := range list {
			pointSet[h.from], pointSet[h.to] = true, true
		}
	}
	points := make([]int64, 0, len(pointSet))
	for p := range pointSet {
		points = append(points, p)
	}
	sort.Slice(points, func(i, j int) bool { return points[i] < points[j] })

	next := make([]int, len(holds))
	type piece struct {
		from, to int64
		set      musicmath.PCSet
		pitches  []int
		tracks   []string
		scene    string
	}
	var pieces []piece
	for pi := 0; pi+1 < len(points); pi++ {
		a, b := points[pi], points[pi+1]
		var p piece
		p.from, p.to = a, b
		first := true
		for ti := range holds {
			for next[ti] < len(holds[ti]) && holds[ti][next[ti]].to <= a {
				next[ti]++
			}
			if next[ti] >= len(holds[ti]) || holds[ti][next[ti]].from > a {
				continue
			}
			h := holds[ti][next[ti]]
			p.set |= musicmath.PCSetOf(h.pitches...)
			p.pitches = append(p.pitches, h.pitches...)
			p.tracks = append(p.tracks, c.p.Tracks[ti].ID)
			if first {
				p.scene, first = h.scene, false
			}
		}
		if first {
			continue
		}
		sort.Ints(p.pitches)
		pieces = append(pieces, p)
	}
	// Join neighbouring pieces with the same pitch classes and scene.
	var merged []piece
	for _, p := range pieces {
		if n := len(merged); n > 0 {
			last := &merged[n-1]
			if last.to == p.from && last.set == p.set && last.scene == p.scene {
				last.to = p.to
				for _, id := range p.tracks {
					if !contains(last.tracks, id) {
						last.tracks = append(last.tracks, id)
					}
				}
				continue
			}
		}
		merged = append(merged, p)
	}
	segments = []HarmonySegment{}
	for _, p := range merged {
		bar, offset := c.mm.BarAt(p.from)
		tonic, _ := c.sceneTonicSet(p.scene)
		tracks := append([]string{}, p.tracks...)
		sort.Strings(tracks)
		segments = append(segments, HarmonySegment{
			FromTick: p.from, ToTick: p.to, Bar: int(bar) + 1, Offset: offset, Scene: p.scene,
			PCs: nonNil(p.set.Members()), Reading: readChord(p.pitches, bassAt(bass, p.from), tonic, usesFlats(c.sceneKeySpec(p.scene))), Tracks: tracks,
			WithBass: withBassName(p.set, bassAt(bass, p.from), tonic, usesFlats(c.sceneKeySpec(p.scene))),
		})
	}
	for bar := c.first; bar < c.last; bar++ {
		start, end := c.mm.BarStart(int64(bar)), c.mm.BarStart(int64(bar+1))
		i := sort.Search(len(segments), func(i int) bool { return segments[i].ToTick > start })
		if i >= len(segments) || segments[i].FromTick >= end {
			barsWithout++
		}
	}
	return segments, barsWithout
}

// harmonyAt returns the segment that sounds at a tick, or nil. The pitch reasons use it
// to find the chord a note is played over.
func (r *Report) harmonyAt(tick int64) *HarmonySegment {
	i := sort.Search(len(r.Harmony), func(i int) bool { return r.Harmony[i].ToTick > tick })
	if i < len(r.Harmony) && r.Harmony[i].FromTick <= tick {
		return &r.Harmony[i]
	}
	return nil
}
