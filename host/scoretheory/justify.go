package scoretheory

import (
	"m31labs.dev/cicada/internal/musicmath"
)

// Reasons for pitched notes.
//
// Who is tested: every event of a track whose role is line, bass or chords,
// except events of a pattern declared "free". An event the reading could not
// name is tested and gets no repair. Drum, audio and fx tracks are not
// tested here (the drum reasons read drums).
//
// The ladder. The first reason that holds is the event's reason. A step is a
// move of 1 or 2 semitones; a skip is leapSemitones or more.
//
//	#   reason                test (integers only)
//	1   chord                 the event is a chord step (several pitches)
//	2   pedal                 the pattern is declared pedal, or it has 2 or more
//	                          written single notes and they share one pitch class
//	3   ostinato              the pattern is declared ostinato
//	4   chord_tone            X's pitch class is in C(onset)
//	5   passing               C not empty; X in K; A and B chordal; A to X is a
//	                          step and X to B is a step in the same direction
//	6   neighbour             C not empty; X in K; A and B chordal; A to X is a
//	                          step and B has A's pitch
//	7   anticipation          C not empty; X in K; X's onset is weak; and B has
//	                          X's pitch and is chordal, or X still sounds when
//	                          the next harmony segment starts and its pitch class
//	                          is in that segment
//	8   chromatic_passing,    X not in K; A and B in K (and chordal when C is not
//	    chromatic_neighbour   empty); A to X and X to B are each 1 semitone, in
//	                          one direction (passing) or back to A's pitch
//	9   scale_tone            C empty; X in K
//	10  suspension            C not empty; X in K; B chordal; A has X's pitch and
//	                          was chordal; X to B is a step down; X's onset is strong
//	    appoggiatura          ... B chordal; A absent or A to X is a skip; X to B
//	                          is a step; X's onset is strong
//	    escape                ... B chordal; A chordal; A to X is a step; X to B
//	                          is a skip the other way; X's onset is weak
//	11  free_scale_tone       profile loop (and none); C not empty; X in K; and
//	                          the track is not the bass or X's onset is weak
//	12  rootless_root         (bass only) X is in K; C not empty; X's pitch class
//	                          is not in C; C holds at least two of X's third (3 or
//	                          4 semitones above), fifth (7) and seventh (10 or
//	                          11): the chord instruments leave the root out and
//	                          the bass plays it (a convention; see rootless.go)
//	13  none                  nothing above
//
// The profile modal tries rows 1, 2, 3, 8, 9 and 13 only, with the mode as K
// and C always empty (modal reads no chords).
//
// Terms. A is the single-note event before X on its track and B the one
// after it, each only when its onset is at most one bar from X's. A rest, a
// bar line and the end of a pattern make no difference: the events come from
// playback, so across the loop point B is the first note of the next pass
// when the song plays one, and absent when the song ends. K is the key's note
// set for the bar of X (the scene's own key when --scene-key names one). C(t)
// is the harmony segment that sounds at tick t. A note is chordal when its
// pitch class is in C at its own onset; so a step "to a chord tone" across a
// chord change is judged against the chord at the resolution's time. A
// position is strong when musicmath.Grid.IsStrong says so (the beats of 2/4
// and 4/4; the group starts of a /8 or /16 meter, so 2+2+3 has three).

// The reasons.
const (
	reasonChord             = "chord"
	reasonPedal             = "pedal"
	reasonOstinato          = "ostinato"
	reasonChordTone         = "chord_tone"
	reasonRootlessRoot      = "rootless_root"
	reasonPassing           = "passing"
	reasonNeighbour         = "neighbour"
	reasonAnticipation      = "anticipation"
	reasonChromaticPassing  = "chromatic_passing"
	reasonChromaticNeighbor = "chromatic_neighbour"
	reasonScaleTone         = "scale_tone"
	reasonSuspension        = "suspension"
	reasonAppoggiatura      = "appoggiatura"
	reasonEscape            = "escape"
	reasonFreeScaleTone     = "free_scale_tone"
	reasonNone              = "none"
)

// stepKey names one written step of one pattern.
type stepKey struct {
	pattern string
	step    int
}

// pitchModel holds the single-note events of each pitched track and works out
// the reason of each.
type pitchModel struct {
	c       *readCtx
	r       *Report
	profile string
	// singles lists the single-note events of each track in tick order; at
	// maps an index of r.Events to its index in singles of its track (-1 for
	// an event that is not a single note on a pitched track).
	singles [][]Event
	at      []int
	pedal   map[string]bool
	over    map[stepKey]int // pitches a repair puts in place (sounding pitches)
	// byTrack lists, for each track, the indexes of its tested events in
	// r.Events; byTick lists the pitched events that start at each tick.
	byTrack [][]int
	byTick  map[int64][]int
}

func newPitchModel(c *readCtx, r *Report) *pitchModel {
	m := &pitchModel{c: c, r: r, profile: r.Profile, singles: make([][]Event, len(r.Tracks)), at: make([]int, len(r.Events)), pedal: map[string]bool{}}
	steps := map[string]map[int]bool{}
	classes := map[string]map[int]bool{}
	m.byTrack = make([][]int, len(r.Tracks))
	for i, e := range r.Events {
		m.at[i] = -1
		if m.tested(e) {
			m.byTrack[e.Track] = append(m.byTrack[e.Track], i)
		}
		if e.Drum || e.Chord || e.Track >= len(r.Tracks) || !pitchedRole(r.Tracks[e.Track].Role) || len(e.Pitches) != 1 {
			continue
		}
		m.at[i] = len(m.singles[e.Track])
		m.singles[e.Track] = append(m.singles[e.Track], e)
		if e.Named && e.Step >= 0 && e.Origin == "" {
			if steps[e.Pattern] == nil {
				steps[e.Pattern], classes[e.Pattern] = map[int]bool{}, map[int]bool{}
			}
			steps[e.Pattern][e.Step] = true
			classes[e.Pattern][((e.Pitches[0]%12)+12)%12] = true
		}
	}
	for pattern, set := range steps {
		if len(set) >= 2 && len(classes[pattern]) == 1 {
			m.pedal[pattern] = true
		}
	}
	return m
}

// declared is the role a pattern was declared to play, or "".
func (m *pitchModel) declared(pattern string) string { return m.c.opts.Roles[pattern] }

// tested reports whether an event is one the ladder reads.
func (m *pitchModel) tested(e Event) bool {
	if e.Drum || e.Track >= len(m.r.Tracks) || !pitchedRole(m.r.Tracks[e.Track].Role) || len(e.Pitches) == 0 {
		return false
	}
	return m.declared(e.Pattern) != RoleFree
}

// pitch is the sounding pitch of a single-note event, or the pitch a repair
// puts there.
func (m *pitchModel) pitch(e Event) int {
	if len(m.over) > 0 && e.Named && e.Step >= 0 {
		if p, ok := m.over[stepKey{e.Pattern, e.Step}]; ok {
			return p
		}
	}
	return e.Pitches[0]
}

// strong reports whether the event's written position is a strong one.
func (m *pitchModel) strong(e Event) bool {
	levels := m.r.Meter.Levels
	if len(levels) == 0 {
		return m.c.grid.BeatTicks > 0 && e.Offset%m.c.grid.BeatTicks == 0
	}
	return m.c.grid.IsStrong(levels, m.c.unit, e.Offset)
}

// rec is the reading of one tested event.
type rec struct {
	ev     Event
	pitch  int // sounding pitch (single notes); the lowest for a chord
	reason string
	inKey  bool
	seg    *HarmonySegment // C(onset), nil when no chord sounds (always nil in modal)
	a, b   *Event
	role   string
	strong bool
	code   string // the finding code the reason leads to, "" for none
	clash  int    // pitch class of the chord tone a semitone away, -1 for none
}

func (rc rec) key() string {
	if rc.ev.Named && rc.ev.Step >= 0 {
		return rc.code + "|" + rc.ev.TrackID + "|" + rc.ev.Pattern + "|" + itoa(rc.ev.Step)
	}
	return rc.code + "|" + rc.ev.TrackID + "|" + rc.ev.Pattern + "|t" + itoa(int(rc.ev.Tick))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// around finds A and B for the single-note event at index i of list.
func (m *pitchModel) around(list []Event, i int) (a, b *Event) {
	bar := m.c.grid.BarTicks
	if i > 0 && list[i].Tick-list[i-1].Tick <= bar {
		a = &list[i-1]
	}
	if i+1 < len(list) && list[i+1].Tick-list[i].Tick <= bar {
		b = &list[i+1]
	}
	return a, b
}

func (m *pitchModel) chordSet(seg *HarmonySegment) musicmath.PCSet {
	if seg == nil {
		return 0
	}
	return musicmath.PCSetOf(seg.PCs...)
}

// chordal reports whether a note's pitch class is in the chord that sounds at
// the note's own onset.
func (m *pitchModel) chordal(n *Event) bool {
	if m.profile == ProfileModal {
		return false
	}
	seg := m.r.harmonyAt(n.Tick)
	return seg != nil && m.chordSet(seg).Contains(musicmath.PCSetOf(m.pitch(*n)))
}

func isStep(d int) bool { return d == 1 || d == -1 || d == 2 || d == -2 }

// sustainsIntoNext reports whether the event still sounds when the next
// harmony segment starts and its pitch class is in that segment.
func (m *pitchModel) sustainsIntoNext(e Event, seg *HarmonySegment, x int) bool {
	if seg == nil || e.End <= seg.ToTick {
		return false
	}
	next := m.r.harmonyAt(seg.ToTick)
	return next != nil && next.FromTick == seg.ToTick && m.chordSet(next).Contains(musicmath.PCSetOf(x))
}

// evalSingle runs the ladder for the single-note event at index i of track t.
func (m *pitchModel) evalSingle(t, i int) rec {
	list := m.singles[t]
	e := list[i]
	a, b := m.around(list, i)
	x := m.pitch(e)
	rc := rec{ev: e, pitch: x, a: a, b: b, role: m.r.Tracks[t].Role, strong: m.strong(e), clash: -1}
	rc.inKey = m.c.keyAt(e.Nominal).Contains(musicmath.PCSetOf(x))
	modal := m.profile == ProfileModal
	if !modal {
		rc.seg = m.r.harmonyAt(e.Tick)
	}
	rc.reason = m.ladder(&rc)
	rc.code, rc.clash = m.codeOf(&rc)
	return rc
}

// ladder returns the reason of rc (rows 2 to 12; row 1 is the caller's).
func (m *pitchModel) ladder(rc *rec) string {
	e, x := rc.ev, rc.pitch
	modal := m.profile == ProfileModal
	if m.declared(e.Pattern) == RolePedal || m.pedal[e.Pattern] {
		return reasonPedal
	}
	if m.declared(e.Pattern) == RoleOstinato {
		return reasonOstinato
	}
	hasC := rc.seg != nil
	keySet := m.c.keyAt(e.Nominal)
	inKey := rc.inKey
	a, b := rc.a, rc.b
	var pa, pb int
	if a != nil {
		pa = m.pitch(*a)
	}
	if b != nil {
		pb = m.pitch(*b)
	}
	if !modal && hasC && m.chordSet(rc.seg).Contains(musicmath.PCSetOf(x)) {
		return reasonChordTone
	}
	if !modal && hasC && inKey && a != nil && b != nil && m.chordal(a) && m.chordal(b) {
		d1, d2 := x-pa, pb-x
		if isStep(d1) && isStep(d2) && (d1 > 0) == (d2 > 0) {
			return reasonPassing
		}
		if isStep(d1) && pb == pa {
			return reasonNeighbour
		}
	}
	if !modal && hasC && inKey && !rc.strong {
		if b != nil && pb == x && m.chordal(b) {
			return reasonAnticipation
		}
		if m.sustainsIntoNext(e, rc.seg, x) {
			return reasonAnticipation
		}
	}
	if !inKey && a != nil && b != nil && keySet.Contains(musicmath.PCSetOf(pa)) && keySet.Contains(musicmath.PCSetOf(pb)) &&
		(!hasC || m.chordal(a) && m.chordal(b)) {
		d1, d2 := x-pa, pb-x
		if (d1 == 1 || d1 == -1) && d2 == d1 {
			return reasonChromaticPassing
		}
		if (d1 == 1 || d1 == -1) && pb == pa {
			return reasonChromaticNeighbor
		}
	}
	if !hasC && inKey {
		return reasonScaleTone
	}
	if !modal && hasC && inKey && b != nil && m.chordal(b) {
		d2 := pb - x
		if a != nil && pa == x && m.chordal(a) && (d2 == -1 || d2 == -2) && rc.strong {
			return reasonSuspension
		}
		if (a == nil || absInt(x-pa) >= leapSemitones) && isStep(d2) && rc.strong {
			return reasonAppoggiatura
		}
		if a != nil && m.chordal(a) && isStep(x-pa) && absInt(d2) >= leapSemitones && (x-pa > 0) != (d2 > 0) && !rc.strong {
			return reasonEscape
		}
	}
	if (m.profile == ProfileLoop || m.profile == ProfileNone) && hasC && inKey && !(rc.role == TrackBass && rc.strong) {
		return reasonFreeScaleTone
	}
	if !modal && hasC && inKey && rc.role == TrackBass && rootlessRoot(m.chordSet(rc.seg), x%12) {
		return reasonRootlessRoot
	}
	return reasonNone
}

// codeOf maps a reason to the finding code it leads to, before the profile's
// severity table says whether the code is made. clash is the pitch class of
// the chord tone a held free scale tone lies a semitone from, or -1.
func (m *pitchModel) codeOf(rc *rec) (code string, clash int) {
	clash = -1
	switch rc.reason {
	case reasonNone:
		switch {
		case !rc.inKey && m.profile == ProfileModal:
			return "note_outside_mode", -1
		case !rc.inKey:
			return "note_outside_key", -1
		case rc.role == TrackBass && rc.strong:
			return "bass_off_chord", -1
		case m.profile == ProfileVoices:
			return "nonchord_unresolved", -1
		}
	case reasonFreeScaleTone:
		held := rc.ev.End-rc.ev.Tick >= int64(clashMinTactus)*m.c.grid.TactusTicks(m.c.unit)
		if held && rc.strong && rc.seg != nil {
			pc := ((rc.pitch % 12) + 12) % 12
			for _, tone := range rc.seg.PCs {
				if d := ((tone-pc)%12 + 12) % 12; d == 1 || d == 11 {
					return "clash_semitone", tone
				}
			}
		}
	}
	return "", -1
}

// evalTrack reads every tested event of one track.
func (m *pitchModel) evalTrack(t int) []rec {
	var out []rec
	for _, k := range m.byTrack[t] {
		out = append(out, m.evalAt(k))
	}
	return out
}

// evalAt reads the tested event at index k of r.Events.
func (m *pitchModel) evalAt(k int) rec {
	e := m.r.Events[k]
	if m.at[k] < 0 {
		// A chord step (or an event with no single pitch).
		lowest := 0
		if len(e.Pitches) > 0 {
			lowest = e.Pitches[0]
		}
		return rec{ev: e, pitch: lowest, reason: reasonChord, inKey: true, role: m.r.Tracks[e.Track].Role, clash: -1}
	}
	return m.evalSingle(e.Track, m.at[k])
}
