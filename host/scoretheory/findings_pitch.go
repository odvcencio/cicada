package scoretheory

import (
	"fmt"
	"sort"
	"strings"

	"m31labs.dev/cicada/internal/musicmath"
)

// reasonLine counts the reasons of the events of one pattern on one track,
// for the text report.
// A written step is counted once for each reason it has, however many bars
// play it, so the line reads as one pass of the pattern.
type reasonLine struct {
	track, pattern string
	counts         map[string]int
	seen           map[string]bool
}

// noteGroup is the events that one finding stands for: the same code on the
// same step of the same pattern and track. The first
// event gives the bar and the message; every event is kept so a repair can be
// held to all of them.
type noteGroup struct {
	code string
	recs []rec
}

// readPitchReasons gives each tested pitched event a reason, counts them, and
// makes the pitch findings: note findings, chord findings, voicing
// findings and, in the voices profile, the voice-leading findings.
func readPitchReasons(c *readCtx, r *Report) {
	m := newPitchModel(c, r)
	var groups []*noteGroup
	byKey := map[string]*noteGroup{}
	lines := map[[2]string]*reasonLine{}
	for k, e := range r.Events {
		if !m.tested(e) {
			continue
		}
		rc := m.evalAt(k)
		r.setReason(k, rc.reason)
		r.Reasons.Events++
		r.Reasons.ByReason[rc.reason]++
		if rc.reason == reasonNone {
			r.Reasons.None++
		}
		id := [2]string{e.TrackID, e.Pattern}
		rl := lines[id]
		if rl == nil {
			rl = &reasonLine{track: e.TrackID, pattern: e.Pattern, counts: map[string]int{}, seen: map[string]bool{}}
			lines[id] = rl
			c.reasonLines = append(c.reasonLines, rl)
		}
		if e.Named && e.Step >= 0 {
			stepReason := itoa(e.Step) + "|" + rc.reason
			if !rl.seen[stepReason] {
				rl.seen[stepReason] = true
				rl.counts[rc.reason]++
			}
		} else {
			rl.counts[rc.reason]++
		}
		if rc.code == "" || codeSeverity(rc.code, r.Profile) == SeverityOff {
			continue
		}
		key := rc.key()
		g := byKey[key]
		if g == nil {
			g = &noteGroup{code: rc.code}
			byKey[key] = g
			groups = append(groups, g)
		}
		g.recs = append(g.recs, rc)
	}
	for _, g := range groups {
		if f, ok := m.noteFinding(g); ok {
			r.Findings = append(r.Findings, f)
		}
	}
	m.chordFindings()
	m.voicingFindings()
	if r.Profile == ProfileVoices {
		m.voicesFindings()
	}
}

// keyName is the key in force in a scene, as "a minor".
func (m *pitchModel) keyName(scene string) string {
	if k, ok := m.c.opts.SceneKeys[scene]; ok {
		return RootName(k.Root) + " " + k.Scale
	}
	return m.r.Score.Key
}

// chordText names the chord that sounds: its name, else its pitch classes.
func (m *pitchModel) chordText(seg *HarmonySegment) string {
	if seg == nil {
		return ""
	}
	if seg.Reading != nil {
		return seg.Reading.Name
	}
	return "[" + pcNames(seg.PCs) + "]"
}

// notePlace says where a note is: "lead/tune step 7 (4#, d#5)". Steps count
// from 1 in text. An event with no step is named by its track and pattern.
func notePlace(e Event, pitch int) string {
	note := NoteName(pitch)
	inside := note
	if e.Written != "" {
		inside = e.Written + ", " + note
	}
	switch {
	case e.Named && e.Step >= 0:
		return fmt.Sprintf("%s/%s step %d (%s)", e.TrackID, e.Pattern, e.Step+1, inside)
	case e.Pattern != "":
		return fmt.Sprintf("%s/%s (%s)", e.TrackID, e.Pattern, note)
	}
	return fmt.Sprintf("%s (%s)", e.TrackID, note)
}

// noteFinding makes the finding of one group, with its repairs.
func (m *pitchModel) noteFinding(g *noteGroup) (Finding, bool) {
	first := g.recs[0]
	e := first.ev
	place := notePlace(e, first.pitch)
	var message string
	switch g.code {
	case "note_outside_key":
		if first.seg != nil {
			message = fmt.Sprintf("%s in bar %d is outside %s, is not a tone of %s and does not move by semitone between two notes of the key",
				place, e.Bar, m.keyName(e.Scene), m.chordText(first.seg))
		} else {
			message = fmt.Sprintf("%s in bar %d is outside %s and does not move by semitone between two notes of the key; no chord is written here",
				place, e.Bar, m.keyName(e.Scene))
		}
	case "note_outside_mode":
		message = fmt.Sprintf("%s in bar %d is outside %s and does not move by semitone between two notes of the mode",
			place, e.Bar, m.keyName(e.Scene))
	case "nonchord_unresolved":
		message = fmt.Sprintf("%s in bar %d is not a tone of %s and does not resolve by step to a chord tone",
			place, e.Bar, m.chordText(first.seg))
	case "bass_off_chord":
		message = fmt.Sprintf("%s in bar %d is on a strong beat, is not a tone of %s and does not resolve by step",
			place, e.Bar, m.chordText(first.seg))
	case "clash_semitone":
		message = fmt.Sprintf("%s in bar %d is held %s beats a semitone from %s, a tone of %s",
			place, e.Bar, beats(m.r, e.End-e.Tick), RootName(first.clash), m.chordText(first.seg))
	default:
		return Finding{}, false
	}
	f, ok := newFinding(g.code, m.r.Profile, message)
	if !ok {
		return Finding{}, false
	}
	pitch := first.pitch
	f.Where = Where{Track: e.TrackID, Pattern: e.Pattern, Bar: e.Bar, Scene: e.Scene, Written: e.Written, Pitch: ptr(pitch), Note: NoteName(pitch), Occurrences: len(g.recs)}
	if e.Named && e.Step >= 0 {
		f.Where.Step = ptr(e.Step)
	}
	if g.code == "clash_semitone" {
		tactus := m.c.grid.TactusTicks(m.c.unit)
		f.Measured, f.Unit = ptr(int((e.End-e.Tick)/tactus)), "tactus"
		f.Threshold = &Threshold{Kind: "min", Value: clashMinTactus}
	}
	f.Repairs = m.noteRepairs(g)
	return f, true
}

// chordFindings makes chord_outside_modes: a written chord with a note outside
// the key that no mode on the tonic holds.
func (m *pitchModel) chordFindings() {
	r := m.r
	if codeSeverity("chord_outside_modes", r.Profile) == SeverityOff {
		return
	}
	for _, ch := range r.Chords {
		if ch.InKey || len(ch.Modes) > 0 || len(ch.Outside) == 0 {
			continue
		}
		scene := m.chordScene(ch)
		tonic, _ := m.c.sceneTonicSet(scene)
		message := fmt.Sprintf("%s/%s step %d (%s) has %s outside %s and outside every mode on %s",
			ch.Track, ch.Pattern, ch.Step+1, chordWritten(ch), pcNames(ch.Outside), m.keyName(scene), RootName(tonic))
		f, ok := newFinding("chord_outside_modes", r.Profile, message)
		if !ok {
			continue
		}
		f.Where = Where{Track: ch.Track, Pattern: ch.Pattern, Step: ptr(ch.Step), Scene: scene, Written: ch.Written}
		if len(ch.Pitches) > 0 {
			f.Where.Pitch, f.Where.Note = ptr(ch.Pitches[0]), NoteName(ch.Pitches[0])
		}
		for _, e := range r.Events {
			if e.TrackID == ch.Track && e.Pattern == ch.Pattern && e.Step == ch.Step && e.Chord {
				if f.Where.Bar == 0 {
					f.Where.Bar = e.Bar
				}
				f.Where.Occurrences++
			}
		}
		r.Findings = append(r.Findings, f)
	}
}

func chordWritten(ch Chord) string {
	if ch.Written != "" {
		return ch.Written
	}
	return strings.Join(ch.Names, " ")
}

// chordScene is the scene of the first event that plays a chord step.
func (m *pitchModel) chordScene(ch Chord) string {
	for _, e := range m.r.Events {
		if e.TrackID == ch.Track && e.Pattern == ch.Pattern && e.Step == ch.Step && e.Chord {
			return e.Scene
		}
	}
	return ""
}

// voicingFindings makes voicing_low_close and voicing_jump.
func (m *pitchModel) voicingFindings() {
	r := m.r
	if codeSeverity("voicing_low_close", r.Profile) != SeverityOff {
		minTicks := int64(lowMinTactus) * m.c.grid.TactusTicks(m.c.unit)
		type group struct {
			pair  lowClose
			count int
		}
		var order []*group
		seen := map[string]*group{}
		for _, pair := range lowClosePairs(r, minTicks) {
			key := fmt.Sprintf("%s|%s|%d|%d|%s|%s|%d|%d", pair.Lower.TrackID, pair.Lower.Pattern, pair.Lower.Step, pair.LowPitch,
				pair.Upper.TrackID, pair.Upper.Pattern, pair.Upper.Step, pair.HighPitch)
			if g := seen[key]; g != nil {
				g.count++
				continue
			}
			g := &group{pair: pair, count: 1}
			seen[key] = g
			order = append(order, g)
		}
		for _, g := range order {
			p := g.pair
			limit, _ := lowIntervalLimit(p.Semitones)
			message := fmt.Sprintf("%s and %s in bar %d are %d semitones apart with the lower note at %s, below %s for that interval",
				notePlace(p.Lower, p.LowPitch), notePlace(p.Upper, p.HighPitch), p.Lower.Bar, p.Semitones, NoteName(p.LowPitch), NoteName(limit))
			f, ok := newFinding("voicing_low_close", r.Profile, message)
			if !ok {
				continue
			}
			f.Measured, f.Unit = ptr(p.LowPitch), "MIDI note"
			f.Threshold = &Threshold{Kind: "min", Value: limit}
			f.Where = Where{Track: p.Lower.TrackID, Pattern: p.Lower.Pattern, Bar: p.Lower.Bar, Scene: p.Lower.Scene, Written: p.Lower.Written,
				Pitch: ptr(p.LowPitch), Note: NoteName(p.LowPitch), Occurrences: g.count}
			if p.Lower.Named && p.Lower.Step >= 0 {
				f.Where.Step = ptr(p.Lower.Step)
			}
			f.Repairs = m.lowCloseRepairs(p)
			r.Findings = append(r.Findings, f)
		}
	}
	if codeSeverity("voicing_jump", r.Profile) != SeverityOff {
		for _, p := range r.Progressions {
			if !p.Connected || p.Planing || p.Excess < jumpExcess {
				continue
			}
			var message string
			if p.To.Pattern == p.From.Pattern {
				message = fmt.Sprintf("%s/%s %s to %s moves %d semitones where %d is enough", p.Track, p.From.Pattern, p.From.Name, p.To.Name, p.WrittenMotion, p.MinimalMotion)
			} else {
				message = fmt.Sprintf("%s/%s %s to %s %s moves %d semitones where %d is enough", p.Track, p.From.Pattern, p.From.Name, p.To.Pattern, p.To.Name, p.WrittenMotion, p.MinimalMotion)
			}
			f, ok := newFinding("voicing_jump", r.Profile, message)
			if !ok {
				continue
			}
			f.Measured, f.Unit = ptr(p.Excess), "semitones"
			f.Threshold = &Threshold{Kind: "max", Value: jumpExcess - 1}
			f.Where = Where{Track: p.Track, Pattern: p.To.Pattern, Step: ptr(p.To.Step), Steps: []int{p.From.Step, p.To.Step}, Bar: p.FirstBar,
				Scene: m.barSceneName(p.FirstBar), Written: m.writtenOf(p.Track, p.To.Pattern, p.To.Step), Occurrences: p.Count}
			if len(p.To.Pitches) > 0 {
				f.Where.Pitch, f.Where.Note = ptr(p.To.Pitches[0]), NoteName(p.To.Pitches[0])
			}
			f.Repairs = m.jumpRepairs(p)
			r.Findings = append(r.Findings, f)
		}
	}
}

// barSceneName is the scene that plays in a bar (1-based), or "".
func (m *pitchModel) barSceneName(bar int) string {
	if bar >= 1 && bar <= len(m.c.barScene) {
		return m.c.barScene[bar-1]
	}
	return ""
}

// writtenOf is the written text of a chord step.
func (m *pitchModel) writtenOf(track, pattern string, step int) string {
	for _, ch := range m.r.Chords {
		if ch.Track == track && ch.Pattern == pattern && ch.Step == step {
			return ch.Written
		}
	}
	return ""
}

// sortedPitches returns a sorted copy.
func sortedPitches(p []int) []int {
	out := append([]int(nil), p...)
	sort.Ints(out)
	return out
}

var _ = musicmath.PCSetOf
