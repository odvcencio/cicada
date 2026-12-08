package scoretheory

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/musicmath"
)

// Repairs. A repair is a list of edit intents.
// It is offered only when it can be written as an existing intent and when it
// has been checked against the reading itself:
//
//   - A note repair is a setpitch to a nearby pitch. It is kept when, with the
//     pitch in place, every event of the finding has a reason that is neither
//     none nor free_scale_tone, no finding of the tracks that play the pattern
//     appears that was not there before, and the pitch forms no close low
//     interval with a note that starts at the same tick.
//   - A voicing_jump repair is a setchord (one chord) or a revoicechords (the
//     pattern). It is kept when the finding's own pair is no longer flagged and
//     no pair of chords is flagged that was not flagged before.
//   - A voicing_low_close repair inside one chord is a setchord that raises the
//     upper note an octave, kept under the same two checks.
//
// Findings with no repair: parallel_fifths, parallel_octaves, voice_overlap,
// spacing_wide, seventh_unresolved, leading_tone_unresolved and
// chord_outside_modes (a repair would have to choose another chord); a
// voicing_low_close between two tracks (two patterns would change); and any
// note or chord the reading could not name.

type setPitchIntent struct {
	Kind   string `json:"kind"`
	Entity string `json:"entity"`
	Pitch  int    `json:"pitch"`
	Shared string `json:"shared,omitempty"`
}

type setChordIntent struct {
	Kind   string `json:"kind"`
	Entity string `json:"entity"`
	Notes  []int  `json:"notes"`
	Hold   int    `json:"hold"`
	Shared string `json:"shared,omitempty"`
}

type revoiceIntent struct {
	Kind    string `json:"kind"`
	Entity  string `json:"entity"`
	Low     int    `json:"low"`
	High    int    `json:"high"`
	Spacing int    `json:"spacing"`
	Keep    string `json:"keep"`
	Shared  string `json:"shared,omitempty"`
}

func rawIntent(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return data
}

// hasIntent reports whether the edit package registers an intent kind.
func hasIntent(kind string) bool {
	for _, k := range edit.Kinds() {
		if k == kind {
			return true
		}
	}
	return false
}

// sharedStep reports whether a step comes from a phrase use, as the edit
// package decides it (edit/shared.go stepUse): such a step needs "shared".
func (m *pitchModel) sharedStep(pattern string, index int) bool {
	phrases := map[string]int{}
	for _, ph := range m.c.score.Phrases {
		phrases[ph.Name] = len(ph.Steps)
	}
	for _, p := range m.c.score.Patterns {
		if p.Name != pattern || p.Kind == "drums" {
			continue
		}
		offset := 0
		for _, part := range p.Parts {
			if part.Step != nil {
				if index == offset {
					return false
				}
				offset++
				continue
			}
			if part.Use == nil {
				continue
			}
			count := part.Use.Repeat * phrases[part.Use.Name]
			if index >= offset && index < offset+count {
				return true
			}
			offset += count
		}
	}
	return false
}

func (m *pitchModel) sharedPolicy(pattern string, step int) string {
	if m.sharedStep(pattern, step) {
		return "detach"
	}
	return ""
}

// transposeOf is the pattern's own transposition, which the pitches of events
// include and the pitches of intents do not.
func (m *pitchModel) transposeOf(pattern string) int {
	if p := m.c.pattern(pattern); p != nil {
		return int(p.Transpose)
	}
	return 0
}

// tracksPlaying lists the tracks that play a pattern.
func (m *pitchModel) tracksPlaying(pattern string) []int {
	seen := map[int]bool{}
	var out []int
	for _, e := range m.r.Events {
		if e.Pattern == pattern && !e.Drum && !seen[e.Track] && m.tested(e) {
			seen[e.Track] = true
			out = append(out, e.Track)
		}
	}
	sort.Ints(out)
	return out
}

// findingSet is the set of finding keys the ladder makes on some tracks.
func (m *pitchModel) findingSet(tracks []int) map[string]bool {
	set := map[string]bool{}
	for _, t := range tracks {
		for _, rc := range m.evalTrack(t) {
			if rc.code != "" && codeSeverity(rc.code, m.r.Profile) != SeverityOff {
				set[rc.key()] = true
			}
		}
	}
	return set
}

// notesAt lists the pitched notes of events that start at one tick.
type noteEnd struct {
	pitch int
	end   int64
	owner int // index of the event in r.Events
}

func (m *pitchModel) notesAt(tick int64) []noteEnd {
	if m.byTick == nil {
		m.byTick = map[int64][]int{}
		for k, e := range m.r.Events {
			if e.Drum || e.Track >= len(m.r.Tracks) || !pitchedRole(m.r.Tracks[e.Track].Role) {
				continue
			}
			m.byTick[e.Tick] = append(m.byTick[e.Tick], k)
		}
	}
	var out []noteEnd
	for _, k := range m.byTick[tick] {
		e := m.r.Events[k]
		for _, p := range e.Pitches {
			out = append(out, noteEnd{p, e.End, k})
		}
	}
	return out
}

// closePairs lists the (lower, upper) pitches of the close low pairs among
// notes that start together and sound together for minTicks or more.
func closePairs(notes []noteEnd, tick, minTicks int64) map[[2]int]bool {
	out := map[[2]int]bool{}
	for i := range notes {
		for j := range notes {
			lo, hi := notes[i], notes[j]
			limit, ok := lowIntervalLimit(hi.pitch - lo.pitch)
			if !ok || lo.pitch >= limit || i == j {
				continue
			}
			if min(lo.end, hi.end)-tick >= minTicks {
				out[[2]int{lo.pitch, hi.pitch}] = true
			}
		}
	}
	return out
}

// noteRepairs finds up to repairKeep setpitch repairs for a note finding.
func (m *pitchModel) noteRepairs(g *noteGroup) []Repair {
	repairs := []Repair{}
	first := g.recs[0]
	e := first.ev
	if !e.Named || e.Step < 0 || e.Origin != "" || e.Chord {
		return repairs
	}
	proj := m.c.pattern(e.Pattern)
	if proj == nil || proj.Performance != nil || e.Step >= len(proj.Data) {
		return repairs
	}
	transpose := int(proj.Transpose)
	target := stepKey{e.Pattern, e.Step}
	tracks := m.tracksPlaying(e.Pattern)
	before := m.findingSet(tracks)
	ticks := map[int64]bool{}
	for _, rc := range g.recs {
		ticks[rc.ev.Tick] = true
	}
	for d := 1; d <= repairReach && len(repairs) < repairKeep; d++ {
		cands := []int{first.pitch + d, first.pitch - d}
		if first.seg != nil && !m.chordSet(first.seg).Contains(musicmath.PCSetOf(cands[0])) && m.chordSet(first.seg).Contains(musicmath.PCSetOf(cands[1])) {
			cands[0], cands[1] = cands[1], cands[0]
		}
		for _, cand := range cands {
			if len(repairs) >= repairKeep {
				break
			}
			if cand < 0 || cand > 127 || cand-transpose < 0 || cand-transpose > 127 {
				continue
			}
			reason, ok := m.tryCandidate(target, cand, first.ev.TrackID, ticks, tracks, before)
			if !ok {
				continue
			}
			var seg *HarmonySegment
			if reason.reason == reasonChordTone {
				seg = reason.seg
			}
			dir := "up"
			if cand < first.pitch {
				dir = "down"
			}
			what := toneName(reason.reason)
			if seg != nil {
				what = "chord tone of " + m.chordText(seg)
			}
			label := fmt.Sprintf("move it to %s (%s, %d %s %s)", NoteName(cand), what, d, plural(d, "semitone", "semitones"), dir)
			repairs = append(repairs, Repair{Label: label, Intents: []json.RawMessage{rawIntent(setPitchIntent{
				Kind: "setpitch", Entity: fmt.Sprintf("step:%s/%d", e.Pattern, e.Step), Pitch: cand - transpose, Shared: m.sharedPolicy(e.Pattern, e.Step),
			})}})
		}
	}
	return repairs
}

// tryCandidate puts a pitch on a step and reads the tracks that play its
// pattern again. It returns the reading of the group's first event.
func (m *pitchModel) tryCandidate(target stepKey, cand int, track string, ticks map[int64]bool, tracks []int, before map[string]bool) (rec, bool) {
	m.over = map[stepKey]int{target: cand}
	defer func() { m.over = nil }()
	var firstRec rec
	have := false
	for _, t := range tracks {
		for _, rc := range m.evalTrack(t) {
			if rc.code != "" && codeSeverity(rc.code, m.r.Profile) != SeverityOff && !before[rc.key()] {
				return rec{}, false
			}
			if rc.ev.TrackID == track && rc.ev.Pattern == target.pattern && rc.ev.Step == target.step && ticks[rc.ev.Tick] {
				if rc.reason == reasonNone || rc.reason == reasonFreeScaleTone {
					return rec{}, false
				}
				if rc.code != "" {
					return rec{}, false
				}
				if !have {
					firstRec, have = rc, true
				}
			}
		}
	}
	if !have {
		return rec{}, false
	}
	// A close low interval with a note that starts at the same tick.
	e := firstRec.ev
	minTicks := int64(lowMinTactus) * m.c.grid.TactusTicks(m.c.unit)
	notes := []noteEnd{{cand, e.End, -1}}
	for _, n := range m.notesAt(e.Tick) {
		if m.r.Events[n.owner].Track != e.Track {
			notes = append(notes, n)
		}
	}
	if len(closePairs(notes, e.Tick, minTicks)) > 0 {
		return rec{}, false
	}
	return firstRec, true
}

// patternHold is the number of steps a chord step sounds in its pattern: the
// step and the tied steps after it.
func (m *pitchModel) patternHold(pattern string, step int) int {
	proj := m.c.pattern(pattern)
	if proj == nil {
		return 1
	}
	hold := 1
	for j := step + 1; j < len(proj.Data) && proj.Data[j] != nil && proj.Data[j].Tie; j++ {
		hold++
	}
	return hold
}

// chordStepInfo is a written chord step of a pattern, with its sounding
// pitches sorted.
type chordStepInfo struct {
	step    int
	pitches []int
}

// chordSteps lists the chord steps of a notes pattern in step order.
func (m *pitchModel) chordSteps(pattern string) []chordStepInfo {
	proj := m.c.pattern(pattern)
	if proj == nil || proj.Performance != nil {
		return nil
	}
	var out []chordStepInfo
	for i, st := range proj.Data {
		if st == nil || st.Tie || len(st.Notes) == 0 {
			continue
		}
		pitches := make([]int, len(st.Notes))
		for k, n := range st.Notes {
			pitches[k] = n + int(proj.Transpose)
		}
		sort.Ints(pitches)
		out = append(out, chordStepInfo{i, pitches})
	}
	return out
}

// revoiceLimits is the range a revoicing may use: the lowest written pitch of
// the pattern's chords minus 5 to the highest plus 5.
func revoiceLimits(steps []chordStepInfo) (low, high int) {
	low, high = 127, 0
	for _, s := range steps {
		for _, p := range s.pitches {
			low, high = min(low, p), max(high, p)
		}
	}
	return max(0, low-5), min(127, high+5)
}

func noteNames(pitches []int) string {
	names := make([]string, len(pitches))
	for i, p := range pitches {
		names[i] = NoteName(p)
	}
	return strings.Join(names, " ")
}

// jumpAcceptable checks a revoicing against every pair of chords: the pair of
// the finding must stop being flagged, and no other pair may become flagged.
func (m *pitchModel) jumpAcceptable(target Progression, ov map[stepKey][]int) bool {
	// A new voicing must not put two low notes close together that were not
	// close in the written chord (that would be a voicing_low_close finding).
	for key, pitches := range ov {
		var old []int
		for _, s := range m.chordSteps(key.pattern) {
			if s.step == key.step {
				old = s.pitches
			}
		}
		was := lowCloseIn(old)
		for pair := range lowCloseIn(pitches) {
			if !was[pair] {
				return false
			}
		}
	}
	for _, q := range m.r.Progressions {
		u, v := q.From.Pitches, q.To.Pitches
		if o, ok := ov[stepKey{q.From.Pattern, q.From.Step}]; ok {
			u = o
		}
		if o, ok := ov[stepKey{q.To.Pattern, q.To.Step}]; ok {
			v = o
		}
		after := q.Connected && q.MinimalMotion >= 0 && !isPlaning(u, v) && musicmath.Motion(u, v)-q.MinimalMotion >= jumpExcess
		before := q.Connected && !q.Planing && q.Excess >= jumpExcess
		same := q.Track == target.Track && q.From.Pattern == target.From.Pattern && q.From.Step == target.From.Step &&
			q.To.Pattern == target.To.Pattern && q.To.Step == target.To.Step
		if same && after || !same && after && !before {
			return false
		}
	}
	return true
}

// jumpRepairs offers the setchord and the revoicechords repairs of a
// voicing_jump finding.
func (m *pitchModel) jumpRepairs(p Progression) []Repair {
	repairs := []Repair{}
	steps := m.chordSteps(p.To.Pattern)
	if len(steps) == 0 || len(p.From.Pitches) == 0 || len(p.To.Pitches) == 0 {
		return repairs
	}
	low, high := revoiceLimits(steps)
	opts := musicmath.RevoiceOptions{Low: low, High: high, Spacing: 12, Keep: "first"}
	transpose := m.transposeOf(p.To.Pattern)
	shared := m.sharedPolicy(p.To.Pattern, p.To.Step)
	if out, _, _, err := musicmath.RevoiceSequence([][]int{sortedPitches(p.From.Pitches), sortedPitches(p.To.Pitches)}, opts); err == nil && len(out) == 2 &&
		!equalInts(out[1], sortedPitches(p.To.Pitches)) &&
		m.jumpAcceptable(p, map[stepKey][]int{{p.To.Pattern, p.To.Step}: out[1]}) {
		notes := make([]int, len(out[1]))
		valid := true
		for i, n := range out[1] {
			notes[i] = n - transpose
			valid = valid && notes[i] >= 0 && notes[i] <= 127
		}
		if valid {
			repairs = append(repairs, Repair{
				Label: fmt.Sprintf("voice %s as %s", p.To.Name, noteNames(out[1])),
				Intents: []json.RawMessage{rawIntent(setChordIntent{Kind: "setchord", Entity: fmt.Sprintf("step:%s/%d", p.To.Pattern, p.To.Step),
					Notes: notes, Hold: m.patternHold(p.To.Pattern, p.To.Step), Shared: shared})},
			})
		}
	}
	if len(steps) >= 2 && hasIntent("revoicechords") {
		chords := make([][]int, len(steps))
		for i, s := range steps {
			chords[i] = s.pitches
		}
		if out, written, after, err := musicmath.RevoiceSequence(chords, opts); err == nil && after < written {
			ov := map[stepKey][]int{}
			for i, s := range steps {
				ov[stepKey{p.To.Pattern, s.step}] = out[i]
			}
			if m.jumpAcceptable(p, ov) {
				repairs = append(repairs, Repair{
					Label: fmt.Sprintf("revoice pattern %s: motion %d to %d semitones", p.To.Pattern, written, after),
					Intents: []json.RawMessage{rawIntent(revoiceIntent{Kind: "revoicechords", Entity: "pattern:" + p.To.Pattern,
						Low: low, High: high, Spacing: 12, Keep: "first", Shared: m.sharedPolicy(p.To.Pattern, p.To.Step)})},
				})
			}
		}
	}
	return repairs
}

// lowCloseRepairs offers, for a close low pair inside one chord, a setchord
// that raises the upper note an octave.
func (m *pitchModel) lowCloseRepairs(p lowClose) []Repair {
	repairs := []Repair{}
	lo, hi := p.Lower, p.Upper
	if !lo.Chord || !lo.Named || lo.Step < 0 || lo.Origin != "" || lo.Track != hi.Track || lo.Pattern != hi.Pattern || lo.Step != hi.Step || lo.Tick != hi.Tick {
		return repairs
	}
	raised := p.HighPitch + 12
	if raised > 127 {
		return repairs
	}
	for _, n := range lo.Pitches {
		if n == raised {
			return repairs
		}
	}
	transpose := m.transposeOf(lo.Pattern)
	pitches := make([]int, 0, len(lo.Pitches))
	for _, n := range lo.Pitches {
		if n == p.HighPitch {
			n = raised
		}
		pitches = append(pitches, n)
	}
	sort.Ints(pitches)
	notes := make([]int, len(pitches))
	for i, n := range pitches {
		notes[i] = n - transpose
		if notes[i] < 0 || notes[i] > 127 {
			return repairs
		}
	}
	// The raised chord must hold fewer close pairs than the written one, and
	// no pair that was not there.
	minTicks := int64(lowMinTactus) * m.c.grid.TactusTicks(m.c.unit)
	var before, after []noteEnd
	for _, n := range m.notesAt(lo.Tick) {
		before = append(before, n)
		if m.r.Events[n.owner].Track == lo.Track && m.r.Events[n.owner].Pattern == lo.Pattern && m.r.Events[n.owner].Step == lo.Step && n.pitch == p.HighPitch {
			n.pitch = raised
		}
		after = append(after, n)
	}
	was, now := closePairs(before, lo.Tick, minTicks), closePairs(after, lo.Tick, minTicks)
	for pair := range now {
		if !was[pair] {
			return repairs
		}
	}
	if now[[2]int{p.LowPitch, p.HighPitch}] || len(now) >= len(was) {
		return repairs
	}
	return append(repairs, Repair{
		Label: fmt.Sprintf("raise %s an octave", NoteName(p.HighPitch)),
		Intents: []json.RawMessage{rawIntent(setChordIntent{Kind: "setchord", Entity: fmt.Sprintf("step:%s/%d", lo.Pattern, lo.Step),
			Notes: notes, Hold: m.patternHold(lo.Pattern, lo.Step), Shared: m.sharedPolicy(lo.Pattern, lo.Step)})},
	})
}

// lowCloseIn lists the close low pairs of one chord, whatever its length.
func lowCloseIn(pitches []int) map[[2]int]bool {
	out := map[[2]int]bool{}
	for _, lo := range pitches {
		for _, hi := range pitches {
			if limit, ok := lowIntervalLimit(hi - lo); ok && lo < limit {
				out[[2]int{lo, hi}] = true
			}
		}
	}
	return out
}
