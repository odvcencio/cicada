package scoreaudition

import (
	"sort"
	"sync"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
)

// loggedNote is one note start the renderer played, with its release.
type loggedNote struct {
	track int
	slot  uint8
	tick  int64
	end   int64 // release tick; equal to tick for a hit with no release
	off   bool  // a release was tapped or a later note replaced this one
	// replaced marks an end set by the next note on the track, not by a
	// release the renderer reported. Only a sustained pitched note keeps that
	// end; a drum hit or clip start lasts no time.
	replaced bool
	notes    [4]uint8
	count    uint8
	noteID   int64
	velocity uint8 // as played, after humanize
	// slide marks a note that starts as a slide from the note before it.
	slide bool
	// gateEnd is the tick of the release the renderer reported for this note,
	// even when a later note on the track replaced it (end then holds the tick
	// of the replacement). Only cicada prove reads it, so the measures that read
	// end do not change. gated is false when no release was reported.
	gateEnd int64
	gated   bool
}

// noteLog collects the render's note events (render.Options.NoteTap).
type noteLog struct {
	mu       sync.Mutex
	notes    []loggedNote
	open     map[[2]int64]int // (track, note id) -> index of a note not yet released
	cur      map[int]int      // track -> index of its latest start
	meterMap seq.MeterMap     // the song's bar lines
}

// barsFrom counts the bars from fromTick, a bar line, to the bar holding tick.
// Callers skip or override ticks before fromTick.
func (l *noteLog) barsFrom(fromTick, tick int64) int {
	from, _ := l.meterMap.BarAt(fromTick)
	bar, _ := l.meterMap.BarAt(tick)
	return int(bar - from)
}

func (l *noteLog) tap(track int, ev seq.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open == nil {
		l.open, l.cur = map[[2]int64]int{}, map[int]int{}
	}
	key := [2]int64{int64(track), ev.NoteID}
	switch ev.Kind {
	case seq.NoteOn:
		n := loggedNote{track: track, slot: ev.Slot, tick: ev.Tick, end: ev.Tick, noteID: ev.NoteID, notes: ev.Notes, count: ev.NoteCount, velocity: ev.Velocity, slide: ev.Slide}
		if n.count == 0 {
			n.notes[0], n.count = ev.Note, 1
		}
		// A new note on a track ends the one it replaces (a slide's source, or
		// a note whose release the engine did not report). The replaced note
		// stays open so that its own release, when it comes, is still read into
		// gateEnd.
		if i, ok := l.cur[track]; ok && !l.notes[i].off {
			l.notes[i].end, l.notes[i].off, l.notes[i].replaced = max(l.notes[i].end, ev.Tick), true, true
		}
		l.open[key] = len(l.notes)
		l.cur[track] = len(l.notes)
		l.notes = append(l.notes, n)
	case seq.NoteOff:
		if i, ok := l.open[key]; ok {
			if !l.notes[i].replaced {
				if ev.Tick > l.notes[i].end {
					l.notes[i].end = ev.Tick
				}
				l.notes[i].off = true
			}
			l.notes[i].gateEnd, l.notes[i].gated = max(l.notes[i].gateEnd, ev.Tick), true
			delete(l.open, key)
		}
	}
}

func pitchedKind(k engine.VoiceKind) bool {
	switch k {
	case engine.VoiceOff, engine.VoiceDrums, engine.VoiceAudio, engine.VoiceHandPerc:
		return false
	}
	return true
}

// writtenSets returns the pitch classes of the pitched tracks' note starts in
// each analyzed bar.
func (l *noteLog) writtenSets(pitched []bool, fromTick int64, bars int) [][12]bool {
	sets := make([][12]bool, bars)
	for _, n := range l.notes {
		bar := l.barsFrom(fromTick, n.tick)
		if n.tick < fromTick || bar >= bars || n.track >= len(pitched) || !pitched[n.track] {
			continue
		}
		for _, note := range n.notes[:n.count] {
			sets[bar][note%12] = true
		}
	}
	return sets
}

type trackSlot struct{ track, slot int }

// slotsUsed lists the (track, pattern slot) pairs whose notes sound in
// [t0, t1) ticks. Preroll notes that end before t0 do not count.
func (l *noteLog) slotsUsed(t0, t1 int64, sustain []bool, rangeEnd int64) []trackSlot {
	seen := map[trackSlot]bool{}
	var out []trackSlot
	for _, n := range l.notes {
		if !n.sounds(t0, t1, sustain, rangeEnd) {
			continue
		}
		k := trackSlot{n.track, int(n.slot)}
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].track != out[j].track {
			return out[i].track < out[j].track
		}
		return out[i].slot < out[j].slot
	})
	return out
}

// barActivity records, for one track, which analyzed bars its notes touch.
type barActivity struct {
	hasEvents bool
	active    []bool // a note starts in the bar or is still sounding in it
	played    []bool // a note starts in the bar
	pattern   []*seq.Pattern
	// lanes holds the drum lane patterns of the same slot, which carry each
	// lane's own nudge and swing; nil for a track with no drum lanes.
	lanes []*[drum.LaneCount]seq.Pattern
}

// hasEvents reports which tracks logged any note.
func (l *noteLog) hasEvents(tracks int) []bool {
	out := make([]bool, tracks)
	for _, n := range l.notes {
		if n.track < tracks {
			out[n.track] = true
		}
	}
	return out
}

// activity builds each track's bar activity from the logged notes. A bar is
// active when a note overlaps it, so a placement that starts mid-bar counts
// its first bar. The bar's pattern is the one that played its latest start,
// carried forward through bars of sustain.
//
// A pitched note with no tapped release (a tied chord still held when the
// render stops) lasts to the end of the analyzed range. sounding marks the
// bars where each track's stem has sound; it is merged in so a track is
// active wherever it either played or sounded.
func (l *noteLog) activity(cfg engine.Config, tracks int, fromTick int64, bars int, sustain []bool, sounding [][]bool) []barActivity {
	rangeEnd := fromTick + l.meterMap.BarsTicks(fromTick, int64(bars))
	out := make([]barActivity, tracks)
	for i := range out {
		out[i] = barActivity{active: make([]bool, bars), played: make([]bool, bars), pattern: make([]*seq.Pattern, bars), lanes: make([]*[drum.LaneCount]seq.Pattern, bars)}
	}
	for _, n := range l.notes {
		if n.track >= tracks {
			continue
		}
		a := &out[n.track]
		a.hasEvents = true
		pat := patternOf(cfg, n.track, int(n.slot))
		lanes := lanesOf(cfg, n.track, int(n.slot))
		first := l.barsFrom(fromTick, n.tick)
		if n.tick < fromTick {
			first = -1
		}
		end := n.endTick(sustain, rangeEnd)
		// A note released before the range never reaches it. Integer division
		// truncates toward zero, so without this a release less than a bar
		// before the range would mark the range's first bar active.
		if n.tick < fromTick && end <= fromTick {
			continue
		}
		lastBar := l.barsFrom(fromTick, end)
		// A release exactly on a bar line does not reach into that bar.
		if end > n.tick && l.meterMap.IsBarLine(end) {
			lastBar--
		}
		if first >= 0 && first < bars {
			a.played[first] = true
			a.pattern[first] = pat
			a.lanes[first] = lanes
		}
		for b := max(first, 0); b <= lastBar && b < bars; b++ {
			a.active[b] = true
			if a.pattern[b] == nil {
				a.pattern[b] = pat
				a.lanes[b] = lanes
			}
		}
	}
	for ti := range out {
		for b := 0; b < bars && ti < len(sounding); b++ {
			out[ti].active[b] = out[ti].active[b] || sounding[ti][b]
		}
		var carry *seq.Pattern
		var carryLanes *[drum.LaneCount]seq.Pattern
		for b := 0; b < bars; b++ {
			if out[ti].pattern[b] != nil {
				carry, carryLanes = out[ti].pattern[b], out[ti].lanes[b]
			} else if out[ti].active[b] {
				out[ti].pattern[b], out[ti].lanes[b] = carry, carryLanes
			}
		}
	}
	return out
}

// endTick is the tick where the note stops sounding. A tapped release ends
// it. The next note on the track ends a sustained pitched note, but a drum hit
// or clip start has no length: its tail comes from the stem. A pitched note
// with no release lasts to rangeEnd. sustain marks the pitched tracks.
func (n loggedNote) endTick(sustain []bool, rangeEnd int64) int64 {
	pitched := n.track < len(sustain) && sustain[n.track]
	end := max(n.end, n.tick)
	if n.replaced && !pitched {
		return n.tick
	}
	if !n.off && pitched {
		end = max(end, rangeEnd)
	}
	return end
}

// gateEndTick is the tick where the note's gate ends: the release the renderer
// reported, even for a note a later note replaced, else what endTick says. The
// notes of a polyphonic voice keep sounding after the next note starts, so
// cicada prove reads this and not endTick.
func (n loggedNote) gateEndTick(sustain []bool, rangeEnd int64) int64 {
	if n.gated {
		return max(n.gateEnd, n.tick)
	}
	return n.endTick(sustain, rangeEnd)
}

// overlaps reports whether any note of the track sounds in [t0, t1) ticks.
func (l *noteLog) overlaps(track int, t0, t1 int64, sustain []bool, rangeEnd int64) bool {
	for _, n := range l.notes {
		if n.track != track {
			continue
		}
		if n.sounds(t0, t1, sustain, rangeEnd) {
			return true
		}
	}
	return false
}

// sounds reports whether the note sounds in [t0, t1) ticks. An instant (a
// hit with no length) counts where it starts.
func (n loggedNote) sounds(t0, t1 int64, sustain []bool, rangeEnd int64) bool {
	end := n.endTick(sustain, rangeEnd)
	if end <= n.tick {
		return n.tick >= t0 && n.tick < t1
	}
	return n.tick < t1 && end > t0
}

// lanesOf returns the drum lane patterns of a slot, or nil.
func lanesOf(cfg engine.Config, track, slot int) *[drum.LaneCount]seq.Pattern {
	if track >= len(cfg.Patterns) || slot >= len(cfg.Patterns[track].Slots) || cfg.Patterns[track].Drums == nil {
		return nil
	}
	return &cfg.Patterns[track].Drums[slot]
}

func patternOf(cfg engine.Config, track, slot int) *seq.Pattern {
	if track >= len(cfg.Patterns) || slot >= len(cfg.Patterns[track].Slots) {
		return nil
	}
	pat := &cfg.Patterns[track].Slots[slot]
	if pat.Len == 0 && cfg.Patterns[track].Drums != nil {
		pat = &cfg.Patterns[track].Drums[slot][0]
	}
	return pat
}
