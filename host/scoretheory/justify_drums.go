package scoretheory

import (
	"fmt"
	"sort"
	"strings"

	"m31labs.dev/cicada/internal/musicmath"
	"m31labs.dev/cicada/project"
)

// the reason of every written drum hit.
//
// A reason belongs to one written hit (pattern, lane, step). Each played event
// of that hit carries it, so Reasons counts events, as the pitch reasons do for
// pitched notes. The ladder, in order; the first rung that holds is the reason:
//
//  1. timeline   the lane has a declared timeline and the hit is one of its
//     strokes, or the lane has none declared and its class is
//     timeline (the lane is a named rhythm), or the pattern's
//     role is timeline, or the lane is the declared timeline's
//     necklace at another rotation (timeline_rotated says so).
//  2. cell       the lane is a pulse, a Euclidean rhythm or a card's row; or
//     its row is a shorter figure repeated (period rule below); or
//     it is free, a cell lies within reach, and the hit is in it.
//     A pattern declared ostinato or pedal gives those names.
//  3. home       the pattern is not the track's home pattern and the same
//     step of the home pattern's lane row (repeated to this
//     pattern's length) holds a hit.
//  4. fill       the pattern is declared fill, or its name says fill, or it
//     only ever plays the last bars of a scene (see closingPatterns); or
//     the pattern is not the home pattern and the hit lies in the
//     bar's last beat group.
//  5. ghost      the velocity is ghostVelocityMax or less.
//  5b. chance    the hit is written with a probability under 100: the writer
//     stated that it may not fire, so it is deliberate by
//     construction and never a finding by itself.
//  6. pickup     a hit of reason 1 to 3 starts 1 to pickupSteps steps after
//     this one, round the loop.
//  7. none       nothing above; or free, when the lane is free and no cell lies
//     within reach: the lane is a fact, not a finding.
//
// A pattern declared free is skipped. Hits that playback cannot name (a
// performance pattern) are not tested.
//
// What "the lane's cell" is. In order, the tests are all whole numbers:
//
//  1. an exact named timeline: the lane's repeating figure (its cell) is the
//     table's row at rotation 0, or the necklace of a sourced row (rhythm class
//     timeline; the declared id, when there is one, is compared at the stated
//     rotation);
//  2. the same necklace as a named timeline, rotated (class timeline, with
//     Timeline.Rotation);
//  3. a Euclidean rhythm: the row is a rotation of E(k, n) (class euclidean,
//     or class pulse for k = 1);
//  4. a periodic figure: the row is a shorter row of Period() steps repeated
//     (Period is the least p dividing n with the row equal to itself rotated
//     by p), and it repeats at least twice;
//  5. the nearest cell of the rhythm facts for a free row (every pulse, Euclid rotation and
//     sourced timeline rotation that repeats over the row): a hit in it is
//     justified, a hit outside it is not, when the row is within reach, that
//     is when its distance d from the cell satisfies drumReachTwice*d <= k.
//
// A fill is the last of these: a variation of the home figure at the end of a
// section.

// Reasons of a drum hit, by name.
const (
	drumReasonTimeline = "timeline"
	drumReasonCell     = "cell"
	drumReasonHome     = "home"
	drumReasonFill     = "fill"
	drumReasonGhost    = "ghost"
	drumReasonChance   = "chance"
	drumReasonPickup   = "pickup"
	drumReasonNone     = "none"
	drumReasonFree     = "free"
)

// drumRow is the reading of one lane of one pattern: the reason of each step
// (the empty string for a rest) and the words for its cell.
type drumRow struct {
	Track, Pattern, Lane string
	Rhythm               int // index in Report.Rhythms
	Reasons              []string
	Cell                 string // the lane's cell in words, for a finding
	Skipped              bool   // the pattern is declared free
	Timeline             *drumTimelineState
}

// drumTimelineState is the comparison of a lane with its declared timeline.
type drumTimelineState struct {
	Timeline musicmath.Timeline
	Decl     TimelineDecl
	Track    string // the track whose declaration it is
	Exact    bool
	Rotation int   // delay in steps when the lane is the necklace at another rotation
	Diff     []int // the steps that differ, from 0, when it is neither
}

func (s *drumTimelineState) rotated() bool { return s != nil && !s.Exact && s.Rotation > 0 }
func (s *drumTimelineState) broken() bool  { return s != nil && !s.Exact && s.Rotation == 0 }

// drumReading is what the drum reasons keep for the text and the tests.
type drumReading struct {
	rows []drumRow
}

func (d *drumReading) rowsOf(track, pattern string) []drumRow {
	var out []drumRow
	for _, row := range d.rows {
		if row.Track == track && row.Pattern == pattern {
			out = append(out, row)
		}
	}
	return out
}

// Limit raised by the timeline declarations.
const (
	limitTimelineAbsent = "timeline %s is declared for %s/%s, which this score does not have"
	limitTimelineSteps  = "timeline %s has %d steps, which does not divide the %d steps of pattern %s: lane %s is not compared with it"
)

// playersOf lists, for each pattern index, the tracks that play it in the bars
// read, in track order.
func playersOf(spans []playedSpan) map[int][]int {
	out := map[int][]int{}
	for _, s := range spans {
		list := out[s.pattern]
		found := false
		for _, t := range list {
			found = found || t == s.track
		}
		if !found {
			out[s.pattern] = append(list, s.track)
			sort.Ints(out[s.pattern])
		}
	}
	return out
}

// closingPatterns finds the patterns that only ever play the end of a scene:
// every span of the pattern on a track ends on the last bar of the scene's
// run of bars and starts after the run's first bar. A pattern that plays a
// whole scene, or that plays anywhere else, does not close it. An arrangement
// has no scenes, so it has no closing patterns.
func (c *readCtx) closingPatterns(spans []playedSpan) map[[2]int]bool {
	closes := map[[2]int]bool{}
	broken := map[[2]int]bool{}
	for _, s := range spans {
		key := [2]int{s.track, s.pattern}
		first, _ := c.mm.BarAt(s.from)
		last, _ := c.mm.BarAt(s.to - 1)
		ok := false
		if s.scene != "" && int(last) < len(c.barScene) && int(first) >= 0 {
			start, end := int(first), int(last)+1
			for start > 0 && c.barScene[start-1] == s.scene {
				start--
			}
			runStart := start
			end = int(last) + 1
			for end < len(c.barScene) && c.barScene[end] == s.scene {
				end++
			}
			// The run ends where the scene stops, or where the bars read stop.
			ok = int(last)+1 == end && int(first) > runStart
		}
		if ok {
			closes[key] = true
		} else {
			broken[key] = true
		}
	}
	for key := range broken {
		delete(closes, key)
	}
	return closes
}

// fillZoneStart is the tick offset in the bar from which a hit lies in the
// last beat group: the second half of 4/4 with the default groups. A meter of
// one group has the last beat for its zone.
func (c *readCtx) fillZoneStart() int64 {
	groups := c.grid.Groups
	if len(groups) == 0 {
		return c.grid.BarTicks - c.grid.BeatTicks
	}
	if len(groups) == 1 {
		return c.grid.BarTicks - c.grid.BeatTicks
	}
	beats := 0
	for _, g := range groups[:len(groups)-1] {
		beats += g
	}
	return int64(beats) * c.grid.BeatTicks
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// bitsOf is the row of a Rhythm fact as bits.
func bitsOf(x Rhythm) uint64 {
	var bits uint64
	for _, o := range x.Onsets {
		bits |= uint64(1) << uint(o)
	}
	return bits
}

// declaredTimeline finds the timeline declared for a lane of a pattern: the
// first declaration, in the order given, whose track plays the pattern (or
// names no track, for a style card's) and whose lane it is.
func (c *readCtx) declaredTimeline(pattern int, lane string, players map[int][]int) (TimelineDecl, string, bool) {
	for _, d := range c.opts.Timelines {
		if d.Lane != lane {
			continue
		}
		for _, ti := range players[pattern] {
			id := c.p.Tracks[ti].ID
			if d.Track == "" || d.Track == id {
				return d, id, true
			}
		}
	}
	return TimelineDecl{}, "", false
}

// compareTimeline compares a lane row with a declared timeline repeated over
// the row's length. fits is false when the timeline's length does not divide
// the row's.
func compareTimeline(x Rhythm, tl musicmath.Timeline) (state drumTimelineState, fits bool) {
	state.Timeline = tl
	length := len(tl.Row)
	if length < 1 || x.Steps%length != 0 {
		return state, false
	}
	base := tl.Rhythm()
	bits := bitsOf(x)
	target := repeatTo(base, x.Steps)
	if bits == target {
		state.Exact = true
		return state, true
	}
	for s := 1; s < length; s++ {
		if repeatTo(base.Rotate(s), x.Steps) == bits {
			state.Rotation = s
			return state, true
		}
	}
	diff := musicmath.Rhythm{N: x.Steps, Bits: bits ^ target}
	state.Diff = diff.Onsets()
	return state, true
}

// within reports whether a free row has a cell within reach.
func nearReach(x Rhythm) bool {
	return x.Nearest != nil && drumReachTwice*x.Nearest.Distance <= len(x.Onsets)
}

// cellWords says what a lane's cell is, for the text of a finding.
func cellWords(x Rhythm) string {
	euclid := func(e EuclidFact) string {
		s := fmt.Sprintf("E(%d,%d)", e.K, e.N)
		if e.Rotation != 0 {
			s += fmt.Sprintf(" delayed %d", e.Rotation)
		}
		return s
	}
	switch x.Class {
	case "pulse":
		return euclid(x.Euclid)
	case "euclidean":
		return euclid(x.Euclid)
	case "timeline":
		if x.Timeline != nil {
			return timelineWords(x.Timeline.Name)
		}
	case "card":
		return "the style card's row"
	}
	if x.Repeats >= 2 && x.Class != "silent" {
		return fmt.Sprintf("the figure %s repeated %d times", x.Cell, x.Repeats)
	}
	if n := x.Nearest; n != nil {
		switch {
		case n.Timeline != "":
			if t, ok := musicmath.TimelineByID(n.Timeline); ok {
				return timelineWords(t.Name) + " " + n.Cell
			}
		case n.Euclid != nil:
			return euclid(*n.Euclid)
		case n.Class == "pulse":
			return fmt.Sprintf("a hit every %d steps", len(n.Cell))
		}
		return n.Cell
	}
	return x.Row
}

// readDrumReasons runs the ladder over every drum row of the reading.
func readDrumReasons(c *readCtx, r *Report) *drumReading {
	d := &drumReading{}
	spans := c.playedSpans()
	players := playersOf(spans)
	closers := c.closingPatterns(spans)
	zone := c.fillZoneStart()
	bar := c.grid.BarTicks

	// The home rows of each track, by lane.
	homeRow := map[[2]string]int{}
	for i, x := range r.Rhythms {
		if x.Lane != "" && x.Home {
			homeRow[[2]string{x.Track, x.Lane}] = i
		}
	}
	// A declaration the score cannot hold is dropped with a limit, once.
	for _, decl := range c.opts.Timelines {
		held := false
		for _, x := range r.Rhythms {
			if x.Lane != decl.Lane {
				continue
			}
			pi, ok := c.patternIndex[x.Pattern]
			if !ok {
				continue
			}
			for _, ti := range players[pi] {
				if decl.Track == "" || decl.Track == c.p.Tracks[ti].ID {
					held = true
				}
			}
		}
		if !held && decl.Track != "" {
			r.Limits = append(r.Limits, fmt.Sprintf(limitTimelineAbsent, decl.Timeline, decl.Track, decl.Lane))
		}
	}
	steps := map[string]bool{} // limitTimelineSteps, once for each pattern and lane

	for i := range r.Rhythms {
		x := r.Rhythms[i]
		if x.Lane == "" {
			continue
		}
		pi, ok := c.patternIndex[x.Pattern]
		if !ok {
			continue
		}
		proj := &c.p.Patterns[pi]
		row := drumRow{Track: x.Track, Pattern: x.Pattern, Lane: x.Lane, Rhythm: i, Reasons: make([]string, x.Steps), Cell: cellWords(x)}
		role := c.opts.Roles[x.Pattern]
		if role == RoleFree {
			row.Skipped = true
			d.rows = append(d.rows, row)
			continue
		}
		if x.Class == "silent" {
			d.rows = append(d.rows, row)
			continue
		}

		// The declared timeline of the lane.
		var declared *musicmath.Timeline
		if decl, track, found := c.declaredTimeline(pi, x.Lane, players); found {
			if tl, known := musicmath.TimelineByID(decl.Timeline); known {
				state, fits := compareTimeline(x, tl)
				if fits {
					state.Decl, state.Track = decl, track
					row.Timeline = &state
					declared = &tl
				} else if key := x.Pattern + "/" + x.Lane + "/" + tl.ID; !steps[key] {
					steps[key] = true
					r.Limits = append(r.Limits, fmt.Sprintf(limitTimelineSteps, tl.ID, len(tl.Row), x.Steps, x.Pattern, x.Lane))
				}
			}
		}
		var stroke uint64
		if declared != nil {
			stroke = repeatTo(declared.Rhythm(), x.Steps)
		}

		lane := proj.Lanes[x.Lane]
		var homeX Rhythm
		var homeBits uint64
		if hi, has := homeRow[[2]string{x.Track, x.Lane}]; has && !x.Home {
			homeX = r.Rhythms[hi]
			homeBits = bitsOf(homeX)
		}
		closes := closers[[2]int{c.trackIndex[x.Track], pi}]
		fillByName := role == RoleFill || strings.Contains(strings.ToLower(x.Pattern), "fill")
		hasHome := homeX.Steps > 0
		periodic := x.Repeats >= 2

		// Pass one: every rung but the pickup.
		for s := 0; s < x.Steps; s++ {
			if s >= len(lane) || lane[s] == nil || lane[s].Tie {
				continue
			}
			st := lane[s]
			in := x.Class
			reason := ""
			switch {
			case declared != nil && (row.Timeline.rotated() || stroke>>uint(s)&1 == 1):
				reason = drumReasonTimeline
			case declared == nil && (in == "timeline" || role == RoleTimeline):
				reason = drumReasonTimeline
			case in == "pulse" || in == "euclidean" || in == "card":
				reason = drumReasonCell
			case role == RoleOstinato || role == RolePedal:
				reason = role
			case periodic:
				reason = drumReasonCell
			case in == "free" && nearReach(x) && !containsInt(x.Nearest.Extra, s):
				reason = drumReasonCell
			}
			if reason == "" && hasHome && s < 64 && homeBits>>uint(s%homeX.Steps)&1 == 1 {
				reason = drumReasonHome
			}
			if reason == "" {
				offset := int64(s) * int64(x.StepTicks) % max(bar, 1)
				if fillByName || !x.Home && (closes || offset >= zone) {
					reason = drumReasonFill
				}
			}
			if reason == "" && int(st.Velocity) <= ghostVelocityMax {
				reason = drumReasonGhost
			}
			if reason == "" && st.Probability < 100 {
				reason = drumReasonChance
			}
			row.Reasons[s] = reason
		}
		// Pass two: a pickup leads into a hit of reason 1 to 3.
		for s := 0; s < x.Steps; s++ {
			if s >= len(lane) || lane[s] == nil || lane[s].Tie || row.Reasons[s] != "" {
				continue
			}
			for k := 1; k <= pickupSteps; k++ {
				switch row.Reasons[(s+k)%x.Steps] {
				case drumReasonTimeline, drumReasonCell, drumReasonHome, RoleOstinato, RolePedal:
					row.Reasons[s] = drumReasonPickup
				}
				if row.Reasons[s] != "" {
					break
				}
			}
			if row.Reasons[s] == "" {
				if x.Class == "free" && !nearReach(x) && x.Repeats < 2 {
					row.Reasons[s] = drumReasonFree
				} else {
					row.Reasons[s] = drumReasonNone
				}
			}
		}
		d.rows = append(d.rows, row)
	}
	return d
}

// reasonCounts counts the hits of a row by reason.
func (row drumRow) counts() map[string]int {
	out := map[string]int{}
	for _, reason := range row.Reasons {
		if reason != "" {
			out[reason]++
		}
	}
	return out
}

// none lists the steps of a row with reason none.
func (row drumRow) noneSteps() []int {
	var out []int
	for s, reason := range row.Reasons {
		if reason == drumReasonNone {
			out = append(out, s)
		}
	}
	return out
}

// reasonKey finds the row of a played event.
type drumKey struct {
	pattern, lane string
}

// countDrumEvents counts the played drum events by reason in Reasons.
func (c *readCtx) countDrumEvents(r *Report, d *drumReading) {
	byKey := map[drumKey]drumRow{}
	for _, row := range d.rows {
		byKey[drumKey{row.Pattern, row.Lane}] = row
	}
	for i, e := range r.Events {
		if !e.Drum || !e.Named || e.Step < 0 {
			continue
		}
		row, ok := byKey[drumKey{e.Pattern, e.Lane}]
		if !ok || row.Skipped || e.Step >= len(row.Reasons) || row.Reasons[e.Step] == "" {
			continue
		}
		reason := row.Reasons[e.Step]
		r.setReason(i, reason)
		r.Reasons.Events++
		r.Reasons.ByReason[reason]++
		if reason == drumReasonNone {
			r.Reasons.None++
		}
	}
}

// writtenVelocity spells the velocity of a written hit for a setstep intent:
// X, a level from 1 to 9, or x.
func writtenVelocity(text string, st *project.Step) string {
	switch {
	case strings.HasPrefix(text, "X"):
		return "X"
	case len(text) >= 2 && text[0] == 'x' && text[1] >= '1' && text[1] <= '9':
		return text[1:2]
	case text == "" && st != nil && st.Accent:
		return "X"
	}
	return "x"
}
