package scoretheory

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"m31labs.dev/cicada/internal/musicmath"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/project"
)

// rhythm facts. One Rhythm for each lane of each played drum pattern
// and one for each played pitched pattern; the cross-rhythms and polymetres
// between the patterns that sound together in a scene.
//
// What a row is. The row of a lane (drums) or of a pitched pattern is the set
// of its written onset steps over the pattern's own length:
//
//   - a step that holds a hit or a note is an onset, whatever its level,
//     slide, accent or chance; a ratchet is one onset (one `x`);
//   - a tied step is not an onset: it prolongs the note that came before;
//   - a hit written with a chance (`?50`) is an onset: the row is what is
//     written, and the hit counts in chance_hits (a chance hit fires in some
//     bars only; the events of the reading hold the bars where it fires);
//   - a chord step is one onset.
//
// A pattern whose notes a MIDI effect makes (arp, chord or strum) has no
// written rhythm that plays, so it has no entry; the reading's limits already
// say that its notes are generated (limitMIDIEffects). scale_lock changes
// pitches only, so a pattern with scale_lock alone keeps its entry. A
// performance pattern has no steps and no entry. A pattern no track plays in
// the bars read has no entry.

// defaultStepTicks is the grid of a pattern that states none.
const defaultStepTicks = int(seq.TicksPerStep)

// ghostVelocityMax lives in thresholds.go.

// maxSyncopationBars is the longest cycle, in bars, over which syncopation is
// measured. A pattern of 63 steps of 240 ticks in 4/4 realigns after 63 bars.
const maxSyncopationBars = 256

// Limits raised by the rhythm facts.
const (
	limitSyncStep  = "syncopation of pattern %s is not measured: its step of %d ticks does not divide a bar"
	limitSyncCycle = "syncopation of pattern %s is not measured: it realigns with the bar only after %d bars"
)

// playedSpan is a stretch of a track's time inside the bars read, in which one
// pattern plays.
type playedSpan struct {
	track, pattern int // pattern is an index into Project.Patterns
	from, to       int64
	scene          string
}

// playedSpans lists the spans of every track clipped to the bars read, in the
// order of track, then time. A span whose slot holds no known pattern is left
// out.
func (c *readCtx) playedSpans() []playedSpan {
	lo, hi := c.mm.BarStart(int64(c.first)), c.mm.BarStart(int64(c.last))
	var out []playedSpan
	for ti, list := range c.spans {
		for _, s := range list {
			from, to := max(s.From, lo), min(s.To, hi)
			if from >= to || s.Slot < 0 || s.Slot >= len(c.p.Tracks[ti].Slots) {
				continue
			}
			name := c.p.Tracks[ti].Slots[s.Slot]
			if name == nil {
				continue
			}
			pi, ok := c.patternIndex[*name]
			if !ok {
				continue
			}
			out = append(out, playedSpan{track: ti, pattern: pi, from: from, to: to, scene: s.Scene})
		}
	}
	return out
}

// rhythmPattern says whether a pattern has a written rhythm that plays, and
// the pattern's grid.
func (c *readCtx) rhythmPattern(pi int) (steps, stepTicks int, ok bool) {
	proj := &c.p.Patterns[pi]
	if proj.Performance != nil || proj.Steps < 1 {
		return 0, 0, false
	}
	for _, effect := range c.effectsOf(proj.ID) {
		if effect != "scale_lock" {
			return 0, 0, false
		}
	}
	stepTicks = int(proj.StepTicks)
	if stepTicks == 0 {
		stepTicks = defaultStepTicks
	}
	return int(proj.Steps), stepTicks, true
}

// rowCounts reads a written row: the onset bits and the counts of its hits
// that carry a chance, a ratchet, or a ghost velocity.
type rowCounts struct {
	bits                   uint64
	chance, ratchet, ghost int
}

func readRow(steps []*project.Step, n int) rowCounts {
	var out rowCounts
	for i := 0; i < n && i < len(steps); i++ {
		s := steps[i]
		if s == nil || s.Tie {
			continue
		}
		out.bits |= uint64(1) << uint(i)
		if s.Probability < 100 {
			out.chance++
		}
		if s.Ratchet >= 2 {
			out.ratchet++
		}
		if s.Velocity <= ghostVelocityMax {
			out.ghost++
		}
	}
	return out
}

// rhythmInput is what makeRhythm reads: one row and where it lives.
type rhythmInput struct {
	track, pattern, lane string
	steps, stepTicks     int
	rowCounts
	kit    uint64 // the union of every lane of the pattern; drum lanes only
	isDrum bool
	home   bool
}

// readRhythmFacts fills Rhythms, CrossRhythms and Polymetre.
func readRhythmFacts(c *readCtx, r *Report) {
	spans := c.playedSpans()
	if len(spans) == 0 {
		return
	}
	ticks := map[[2]int]int64{} // track, pattern -> ticks played
	first := map[int]int{}      // pattern -> first track that plays it
	for _, s := range spans {
		ticks[[2]int{s.track, s.pattern}] += s.to - s.from
		if t, seen := first[s.pattern]; !seen || s.track < t {
			first[s.pattern] = s.track
		}
	}
	// The home pattern of a track plays the most ticks on it; a tie goes to the
	// pattern declared first.
	homePattern := map[int]int{}
	for pi := range c.p.Patterns {
		for ti := range c.p.Tracks {
			t := ticks[[2]int{ti, pi}]
			if t == 0 {
				continue
			}
			if best, ok := homePattern[ti]; !ok || t > ticks[[2]int{ti, best}] {
				homePattern[ti] = pi
			}
		}
	}
	levels := map[int64][][]int64{}
	unmeasured := map[string]bool{}
	for pi := range c.p.Patterns {
		ti, played := first[pi]
		if !played {
			continue
		}
		steps, stepTicks, ok := c.rhythmPattern(pi)
		if !ok {
			continue
		}
		proj := &c.p.Patterns[pi]
		track := c.p.Tracks[ti].ID
		home := homePattern[ti] == pi
		if len(proj.Lanes) > 0 {
			var kit uint64
			rows := make([]rowCounts, drum.LaneCount)
			present := make([]bool, drum.LaneCount)
			// The project holds all 11 lanes; the lanes the score wrote are the
			// source's. A pattern with no source keeps the lanes that hold a hit.
			wrote := map[string]bool{}
			if src := c.sourcePattern(proj.ID); src != nil {
				for _, l := range src.Lanes {
					wrote[l.Name] = true
				}
			}
			for lane := 0; lane < int(drum.LaneCount); lane++ {
				if list, written := proj.Lanes[drum.Names[lane]]; written {
					if len(wrote) > 0 && !wrote[drum.Names[lane]] || len(wrote) == 0 && readRow(list, steps).bits == 0 {
						continue
					}
					present[lane] = true
					rows[lane] = readRow(list, steps)
					kit |= rows[lane].bits
				}
			}
			for lane := 0; lane < int(drum.LaneCount); lane++ {
				if !present[lane] {
					continue
				}
				in := rhythmInput{track: track, pattern: proj.ID, lane: drum.Names[lane], steps: steps, stepTicks: stepTicks, rowCounts: rows[lane], kit: kit, isDrum: true, home: home}
				r.Rhythms = append(r.Rhythms, c.makeRhythm(in, levels, unmeasured, r))
			}
			continue
		}
		in := rhythmInput{track: track, pattern: proj.ID, steps: steps, stepTicks: stepTicks, rowCounts: readRow(proj.Data, steps)}
		r.Rhythms = append(r.Rhythms, c.makeRhythm(in, levels, unmeasured, r))
	}
	c.addCrossFacts(r, spans)
}

// makeRhythm works out every fact of one row.
func (c *readCtx) makeRhythm(in rhythmInput, levels map[int64][][]int64, unmeasured map[string]bool, r *Report) Rhythm {
	row := musicmath.Rhythm{N: in.steps, Bits: in.bits}
	cell := row.Cell()
	period := row.Period()
	k := row.K()
	out := Rhythm{
		Track: in.track, Pattern: in.pattern, Lane: in.lane,
		Steps: in.steps, StepTicks: in.stepTicks,
		Row: row.String(), Onsets: row.Onsets(),
		PeriodSteps: period, Cell: cell.String(), Repeats: in.steps / period,
		Euclid:          euclidFact(row),
		IOI:             nonNil(row.IOI()),
		DensityPermille: 1000 * k / in.steps,
		Deep:            row.Deep(),
		ChanceHits:      in.chance, RatchetHits: in.ratchet, GhostHits: in.ghost,
		Home: in.isDrum && in.home,
	}
	if out.Repeats > 1 {
		e := euclidFact(cell)
		out.CellEuclid = &e
	}
	counts := row.PairDistances()
	out.PairDistances = []PairDistance{}
	for d := 1; d < len(counts); d++ {
		if counts[d] > 0 {
			out.PairDistances = append(out.PairDistances, PairDistance{Distance: d, Count: counts[d]})
		}
	}
	if has, defined := row.Oddity(); defined {
		out.Oddity = &has
	}
	if balance, evenness, ok := balanceEvenness(row.N, row.Onsets()); ok {
		out.BalancePermille, out.EvennessPermille = &balance, &evenness
	}
	out.Syncopation, out.SyncopationBars = c.syncopationOf(in, in.bits, levels, unmeasured, r)
	if in.isDrum {
		kit, _ := c.syncopationOf(in, in.kit, levels, unmeasured, r)
		out.SyncopationKit = &kit
	}

	switch {
	case k == 0:
		out.Class = "silent"
	case cell.K() == 1:
		out.Class = "pulse"
		offset := cell.Onsets()[0]
		out.Offset = &offset
	default:
		if t, rotation, ok := musicmath.MatchTimeline(cell); ok {
			out.Class = "timeline"
			out.Timeline = &RhythmTimeline{ID: t.ID, Name: t.Name, Rotation: rotation, Source: t.Basis, SourceRef: t.SourceRef, SourceURL: t.SourceURL}
		} else if out.Euclid.Is {
			out.Class = "euclidean"
		} else if c.cardHas(in, cell) {
			out.Class = "card"
		} else {
			out.Class = "free"
			out.Nearest = nearestCell(row, period)
		}
	}
	return out
}

// euclidFact says how near a row is to E(k, n): Is, with the smallest
// rotation, when the row is Euclidean; else the distance to the nearest
// rotation of E(k, n) and that rotation.
func euclidFact(row musicmath.Rhythm) EuclidFact {
	f := EuclidFact{K: row.K(), N: row.N}
	if ok, rotation := row.IsEuclidean(); ok {
		f.Is, f.Rotation = true, rotation
		return f
	}
	f.Distance, f.Rotation = row.EuclidDistance()
	return f
}

func gcd64(a, b int64) int64 {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func lcm64(a, b int64) int64 { return a / gcd64(a, b) * b }

// syncopationOf measures the syncopation of the onsets in bits over the cycle
// in which the pattern and the bar line up again. It returns the measure and
// the cycle in bars; both are 0 when the measure is not made, and a limit says
// why (once for each pattern).
func (c *readCtx) syncopationOf(in rhythmInput, bits uint64, levels map[int64][][]int64, unmeasured map[string]bool, r *Report) (sum, bars int) {
	step := int64(in.stepTicks)
	bar := c.grid.BarTicks
	own := int64(in.steps) * step
	cycle := lcm64(own, bar)
	if cycle/bar > maxSyncopationBars {
		if !unmeasured[in.pattern] {
			unmeasured[in.pattern] = true
			r.Limits = append(r.Limits, fmt.Sprintf(limitSyncCycle, in.pattern, cycle/bar))
		}
		return 0, 0
	}
	lv, cached := levels[step]
	if !cached {
		lv = c.grid.Levels(step)
		levels[step] = lv
	}
	if lv == nil {
		if !unmeasured[in.pattern] {
			unmeasured[in.pattern] = true
			r.Limits = append(r.Limits, fmt.Sprintf(limitSyncStep, in.pattern, in.stepTicks))
		}
		return 0, 0
	}
	var onsets []int64
	for rep := int64(0); rep < cycle/own; rep++ {
		for _, o := range (musicmath.Rhythm{N: in.steps, Bits: bits}).Onsets() {
			onsets = append(onsets, rep*own+int64(o)*step)
		}
	}
	sum, _ = musicmath.Syncopation(c.grid, lv, step, cycle, onsets)
	return sum, int(cycle / bar)
}

// ---- The cell nearest to a free row ----

var (
	euclidMu    sync.Mutex
	euclidCache = map[[2]int]musicmath.Rhythm{}
)

func cachedEuclid(k, n int) musicmath.Rhythm {
	euclidMu.Lock()
	defer euclidMu.Unlock()
	key := [2]int{k, n}
	if e, ok := euclidCache[key]; ok {
		return e
	}
	e := musicmath.Euclid(k, n)
	euclidCache[key] = e
	return e
}

// nearCand is one cell the row could be nearest to.
type nearCand struct {
	dist, extra int
	rank        int // 0 pulse, 1 timeline, 2 euclidean
	q, shift    int
	id          string
	class       string
	cell        musicmath.Rhythm
	j           int
}

func (a nearCand) less(b nearCand) bool {
	switch {
	case a.dist != b.dist:
		return a.dist < b.dist
	case a.extra != b.extra:
		return a.extra < b.extra
	case a.rank != b.rank:
		return a.rank < b.rank
	case a.q != b.q:
		return a.q < b.q
	case a.shift != b.shift:
		return a.shift < b.shift
	}
	return a.id < b.id
}

// repeatTo writes cell again and again over n steps, as bits.
func repeatTo(cell musicmath.Rhythm, n int) uint64 {
	var bits uint64
	for at := 0; at < n; at += cell.N {
		bits |= cell.Bits << uint(at)
	}
	if n < 64 {
		bits &= (uint64(1) << uint(n)) - 1
	}
	return bits
}

func popcount(x uint64) int {
	n := 0
	for ; x != 0; x &= x - 1 {
		n++
	}
	return n
}

// nearestCell finds, for a free row of period p, the cell it is nearest to:
// every pulse of period q dividing p at every offset; every rotation of
// Euclid(j, q) for q dividing p and j from 2 to q-1; every rotation of every
// sourced timeline whose length divides p; each repeated over the row. The
// distance is the number of steps that differ. The least distance wins; ties
// go to fewer extra steps, then pulse before timeline before euclidean, then
// the smaller q, then the smaller rotation or offset, then the id.
func nearestCell(row musicmath.Rhythm, period int) *NearestCell {
	n := row.N
	kRow := row.K()
	var best nearCand
	have := false
	try := func(cand nearCand) {
		cand.dist = popcount(row.Bits ^ repeatTo(cand.cell, n))
		cand.extra = popcount(row.Bits &^ repeatTo(cand.cell, n))
		if !have || cand.less(best) {
			best, have = cand, true
		}
	}
	// near reports whether a cell with k onsets could still beat or tie the
	// best so far: the distance is at least the difference of onset counts.
	near := func(k, q int) bool {
		if !have {
			return true
		}
		d := k*(n/q) - kRow
		if d < 0 {
			d = -d
		}
		return d <= best.dist
	}
	for q := 1; q <= period; q++ {
		if period%q != 0 {
			continue
		}
		if near(1, q) {
			for o := 0; o < q; o++ {
				try(nearCand{rank: 0, q: q, shift: o, class: "pulse", cell: musicmath.Rhythm{N: q, Bits: uint64(1) << uint(o)}})
			}
		}
		for j := 2; j <= q-1; j++ {
			if !near(j, q) {
				continue
			}
			e := cachedEuclid(j, q)
			for s := 0; s < q; s++ {
				try(nearCand{rank: 2, q: q, shift: s, class: "euclidean", j: j, cell: e.Rotate(s)})
			}
		}
	}
	for _, t := range musicmath.Timelines() {
		if t.Basis != musicmath.BasisSourced {
			continue
		}
		q := len(t.Row)
		if q > n || period%q != 0 || !near(t.Rhythm().K(), q) {
			continue
		}
		base := t.Rhythm()
		for s := 0; s < q; s++ {
			try(nearCand{rank: 1, q: q, shift: s, id: t.ID, class: "timeline", cell: base.Rotate(s)})
		}
	}
	if !have {
		return nil
	}
	rep := musicmath.Rhythm{N: n, Bits: repeatTo(best.cell, n)}
	out := &NearestCell{
		Class: best.class, Cell: best.cell.String(), Timeline: best.id, Distance: best.dist,
		Extra:   nonNil(musicmath.Rhythm{N: n, Bits: row.Bits &^ rep.Bits}.Onsets()),
		Missing: nonNil(musicmath.Rhythm{N: n, Bits: rep.Bits &^ row.Bits}.Onsets()),
	}
	if best.class == "euclidean" {
		out.Euclid = &EuclidFact{K: best.j, N: best.q, Is: true, Rotation: best.shift}
	}
	return out
}

// ---- Cross-rhythms and polymetres ----

// laneRank orders lanes: the drum lanes in the kit's order, then pitched ("").
func laneOrder(name string) int {
	if name == "" {
		return int(drum.LaneCount)
	}
	if i := laneRank(name); i >= 0 {
		return i
	}
	return int(drum.LaneCount) + 1
}

// together is two patterns, on two tracks, that sound at one time in a scene.
type together struct {
	scene          string
	trackA, patA   int
	trackB, patB   int
	sceneFirstSeen int
}

// addCrossFacts finds the pairs of patterns that sound together in a scene
// and fills CrossRhythms (pairs of pulse rows) and Polymetre (pairs of
// patterns whose lengths do not divide one another).
func (c *readCtx) addCrossFacts(r *Report, spans []playedSpan) {
	sceneOrder := map[string]int{}
	for _, s := range spans {
		if _, ok := sceneOrder[s.scene]; !ok {
			sceneOrder[s.scene] = len(sceneOrder)
		}
	}
	seen := map[together]bool{}
	var pairs []together
	for i, a := range spans {
		for _, b := range spans[i+1:] {
			if a.track == b.track || a.scene != b.scene || a.from >= b.to || b.from >= a.to {
				continue
			}
			x, y := a, b
			if x.pattern > y.pattern || x.pattern == y.pattern && x.track > y.track {
				x, y = y, x
			}
			t := together{scene: a.scene, trackA: x.track, patA: x.pattern, trackB: y.track, patB: y.pattern}
			if !seen[t] {
				seen[t] = true
				t.sceneFirstSeen = sceneOrder[a.scene]
				pairs = append(pairs, t)
			}
		}
	}
	sort.SliceStable(pairs, func(i, j int) bool {
		a, b := pairs[i], pairs[j]
		switch {
		case a.sceneFirstSeen != b.sceneFirstSeen:
			return a.sceneFirstSeen < b.sceneFirstSeen
		case a.patA != b.patA:
			return a.patA < b.patA
		case a.patB != b.patB:
			return a.patB < b.patB
		case a.trackA != b.trackA:
			return a.trackA < b.trackA
		}
		return a.trackB < b.trackB
	})

	rowsOf := map[int][]Rhythm{} // pattern index -> its pulse rows
	for _, x := range r.Rhythms {
		if x.Class != "pulse" {
			continue
		}
		if pi, ok := c.patternIndex[x.Pattern]; ok {
			rowsOf[pi] = append(rowsOf[pi], x)
		}
	}
	bar := c.grid.BarTicks
	for _, t := range pairs {
		// Polymetre: the lengths of the two patterns, in ticks.
		stepsA, stepTicksA, okA := c.rhythmPattern(t.patA)
		stepsB, stepTicksB, okB := c.rhythmPattern(t.patB)
		if !okA && !okB {
			continue
		}
		if okA && okB {
			lenA, lenB := int64(stepsA*stepTicksA), int64(stepsB*stepTicksB)
			if lenA%lenB != 0 && lenB%lenA != 0 {
				a := LaneRef{Track: c.p.Tracks[t.trackA].ID, Pattern: c.p.Patterns[t.patA].ID}
				b := LaneRef{Track: c.p.Tracks[t.trackB].ID, Pattern: c.p.Patterns[t.patB].ID}
				if lenA < lenB {
					a, b = b, a
				}
				r.Polymetre = append(r.Polymetre, Polymetre{
					Scene: t.scene, A: a, B: b,
					RealignBars: int(lcm64(lcm64(lenA, lenB), bar) / bar),
					SceneBars:   c.sceneRun(t.scene),
				})
			}
		}
		// Cross-rhythm: two pulse rows with ratio p:q, neither term 1.
		for _, ra := range rowsOf[t.patA] {
			for _, rb := range rowsOf[t.patB] {
				ticksA, ticksB := int64(ra.Steps*ra.StepTicks), int64(rb.Steps*rb.StepTicks)
				cycle := lcm64(ticksA, ticksB)
				hitsA, hitsB := int64(len(ra.Onsets))*(cycle/ticksA), int64(len(rb.Onsets))*(cycle/ticksB)
				g := gcd64(hitsA, hitsB)
				if g == 0 || hitsA/g < 2 || hitsB/g < 2 {
					continue
				}
				a := LaneRef{Track: c.p.Tracks[t.trackA].ID, Pattern: ra.Pattern, Lane: ra.Lane}
				b := LaneRef{Track: c.p.Tracks[t.trackB].ID, Pattern: rb.Pattern, Lane: rb.Lane}
				termA, termB := hitsA/g, hitsB/g
				if termA < termB {
					a, b, termA, termB = b, a, termB, termA
				}
				r.CrossRhythms = append(r.CrossRhythms, CrossRhythm{
					Scene: t.scene, A: a, B: b, Ratio: fmt.Sprintf("%d:%d", termA, termB), CycleTicks: cycle,
				})
			}
		}
	}
}

// sceneRun is the longest run of consecutive bars read in which the scene
// plays.
func (c *readCtx) sceneRun(scene string) int {
	best, run := 0, 0
	for bar := c.first; bar < c.last && bar < len(c.barScene); bar++ {
		if c.barScene[bar] == scene {
			run++
			best = max(best, run)
		} else {
			run = 0
		}
	}
	return best
}

// ---- Text ----

// rhythmSentence writes what a row is, as the text report says it.
func rhythmSentence(x Rhythm) string {
	var b strings.Builder
	euclid := func(e EuclidFact) string {
		s := fmt.Sprintf("E(%d,%d)", e.K, e.N)
		if e.Rotation != 0 {
			s += fmt.Sprintf(" delayed %d", e.Rotation)
		}
		return s
	}
	switch x.Class {
	case "silent":
		return "no hits"
	case "pulse":
		b.WriteString(euclid(x.Euclid))
		if x.PeriodSteps == 1 {
			b.WriteString("; a hit every step")
		} else {
			fmt.Fprintf(&b, "; a hit every %d steps", x.PeriodSteps)
		}
		if x.Offset != nil && *x.Offset != 0 {
			fmt.Fprintf(&b, " from step %d", *x.Offset+1)
		}
	case "timeline":
		if x.Timeline == nil {
			break
		}
		b.WriteString(timelineWords(x.Timeline.Name))
		if x.Timeline.Rotation != 0 {
			fmt.Fprintf(&b, " delayed %d", x.Timeline.Rotation)
		}
		switch {
		case x.Repeats == 2:
			b.WriteString(" twice")
		case x.Repeats > 2:
			fmt.Fprintf(&b, " %d times", x.Repeats)
		}
		fmt.Fprintf(&b, " [%s: %s]", x.Timeline.Source, shortRef(x.Timeline.SourceRef))
		if !x.Euclid.Is {
			fmt.Fprintf(&b, "; not Euclidean, %d %s from E(%d,%d)", x.Euclid.Distance, plural(x.Euclid.Distance, "step", "steps"), x.Euclid.K, x.Euclid.N)
		}
	case "euclidean":
		b.WriteString(euclid(x.Euclid))
	case "card":
		b.WriteString("the style card's row")
	case "free":
		b.WriteString("free")
		if n := x.Nearest; n != nil {
			label := n.Class
			if n.Timeline != "" {
				label = n.Timeline
			}
			fmt.Fprintf(&b, ": nearest is %s %s, %d %s away", label, n.Cell, n.Distance, plural(n.Distance, "step", "steps"))
		}
	}
	return b.String()
}

// timelineWords is a timeline's name as running text: lower case, with the
// commas of the table's names left out ("Son clave, 3-2" is "son clave 3-2").
func timelineWords(name string) string {
	return strings.ReplaceAll(strings.ToLower(name), ",", "")
}

// syncopationWords is the last words of a rhythm line.
func syncopationWords(x Rhythm) string {
	if x.SyncopationKit != nil && *x.SyncopationKit != x.Syncopation {
		return fmt.Sprintf("syncopation %d alone, %d with the kit", x.Syncopation, *x.SyncopationKit)
	}
	return fmt.Sprintf("syncopation %d", x.Syncopation)
}

// laneRefText writes a lane as "track/pattern lane", or "track/pattern" for a
// pitched pattern.
func laneRefText(l LaneRef) string {
	if l.Lane == "" {
		return l.Track + "/" + l.Pattern
	}
	return l.Track + "/" + l.Pattern + " " + l.Lane
}

// barsWords writes a length in ticks as bars: "3 bars", "1 bar", "1.5 bars".
func barsWords(ticks, bar int64) string {
	if bar < 1 {
		return fmt.Sprintf("%d ticks", ticks)
	}
	if ticks%bar == 0 {
		n := int(ticks / bar)
		return fmt.Sprintf("%d %s", n, plural(n, "bar", "bars"))
	}
	return formatMilli(int(ticks*1000/bar)) + " bars"
}

// sceneWords says where a pair sounds together: "in scene a", or "in the song"
// when the score is an arrangement, which has no scenes.
func sceneWords(scene string) string {
	if scene == "" {
		return "in the song"
	}
	return "in scene " + scene
}

// maxRowWords is the longest row the text prints in full.
const maxRowWords = 32

// rowWords is the row as the text prints it: the whole row, or, for a long row
// that repeats a cell, the cell and the number of times it repeats.
func rowWords(x Rhythm) string {
	if len(x.Row) <= maxRowWords || x.Repeats < 2 {
		return x.Row
	}
	return fmt.Sprintf("%s x%d", x.Cell, x.Repeats)
}

// shortRef cuts a source reference at its first colon: the table's derived
// entries state the reading after the colon, which the JSON keeps.
func shortRef(ref string) string {
	if i := strings.Index(ref, ": "); i > 0 {
		return ref[:i]
	}
	return ref
}
