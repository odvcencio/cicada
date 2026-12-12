package scoretheory

import (
	"fmt"

	"m31labs.dev/cicada/internal/musicmath"
)

// The voices profile. On each progression whose two
// chords have the same number of notes, voice i is the i-th note from the
// bottom; Progression.Voices lists what each voice does. The rules need the
// first chord to still sound when the second starts (a connected progression),
// because chords with silence between them have no voices to lead. The mapping of rule to principle is from memory of
// Huron 2001 (the manual says so).

const (
	principleParallel  = "tonal fusion and pitch co-modulation"
	principleProximity = "pitch proximity"
	principleMasking   = "minimum masking"
)

// voicesFindings fills Progression.Voices and makes the voice-leading
// findings.
func (m *pitchModel) voicesFindings() {
	r := m.r
	for pi := range r.Progressions {
		p := &r.Progressions[pi]
		u, v := p.From.Pitches, p.To.Pitches
		if len(u) != len(v) || len(u) < 2 {
			continue
		}
		p.Voices = make([]VoiceMove, len(u))
		for i := range u {
			p.Voices[i] = VoiceMove{Voice: i + 1, From: u[i], To: v[i], Move: v[i] - u[i]}
		}
		if !p.Connected {
			continue
		}
		m.parallelFindings(p)
		m.overlapFindings(p)
		m.seventhFinding(p)
		m.leadingToneFinding(p)
	}
	m.spacingFindings()
}

// progressionWhere is the location of a finding about a progression.
func (m *pitchModel) progressionWhere(p *Progression) Where {
	w := Where{Track: p.Track, Pattern: p.To.Pattern, Step: ptr(p.To.Step), Steps: []int{p.From.Step, p.To.Step}, Bar: p.FirstBar,
		Scene: m.barSceneName(p.FirstBar), Written: m.writtenOf(p.Track, p.To.Pattern, p.To.Step), Occurrences: p.Count}
	if len(p.To.Pitches) > 0 {
		w.Pitch, w.Note = ptr(p.To.Pitches[0]), NoteName(p.To.Pitches[0])
	}
	return w
}

// progressionText is "track/pattern Am to F" (with the second pattern when
// the pair crosses patterns).
func progressionText(p *Progression) string {
	if p.From.Pattern == p.To.Pattern {
		return fmt.Sprintf("%s/%s %s to %s", p.Track, p.From.Pattern, p.From.Name, p.To.Name)
	}
	return fmt.Sprintf("%s/%s %s to %s %s", p.Track, p.From.Pattern, p.From.Name, p.To.Pattern, p.To.Name)
}

func (m *pitchModel) addVoiceFinding(code, message, principle string, p *Progression) {
	f, ok := newFinding(code, m.r.Profile, message)
	if !ok {
		return
	}
	f.Where = m.progressionWhere(p)
	f.Principle = principle
	m.r.Findings = append(m.r.Findings, f)
}

func (m *pitchModel) parallelFindings(p *Progression) {
	u, v := p.From.Pitches, p.To.Pitches
	for i := range u {
		for j := i + 1; j < len(u); j++ {
			moveI, moveJ := v[i]-u[i], v[j]-u[j]
			if moveI == 0 || moveI != moveJ {
				continue
			}
			switch {
			case (u[j]-u[i])%12 == 7 && (v[j]-v[i])%12 == 7:
				m.addVoiceFinding("parallel_fifths", fmt.Sprintf("%s: voices %d and %d move in parallel fifths", progressionText(p), i+1, j+1), principleParallel, p)
			case (u[j]-u[i])%12 == 0 && (v[j]-v[i])%12 == 0:
				m.addVoiceFinding("parallel_octaves", fmt.Sprintf("%s: voices %d and %d move in parallel octaves", progressionText(p), i+1, j+1), principleParallel, p)
			}
		}
	}
}

func (m *pitchModel) overlapFindings(p *Progression) {
	u, v := p.From.Pitches, p.To.Pitches
	for i := 0; i+1 < len(u); i++ {
		if v[i] > u[i+1] {
			m.addVoiceFinding("voice_overlap", fmt.Sprintf("%s: voice %d moves past where voice %d was", progressionText(p), i+1, i+2), principleProximity, p)
		}
		if v[i+1] < u[i] {
			m.addVoiceFinding("voice_overlap", fmt.Sprintf("%s: voice %d moves past where voice %d was", progressionText(p), i+2, i+1), principleProximity, p)
		}
	}
}

// readingOf is the reading of a written chord step.
func (m *pitchModel) readingOf(track, pattern string, step int) *ChordReading {
	for _, ch := range m.r.Chords {
		if ch.Track == track && ch.Pattern == pattern && ch.Step == step {
			return ch.Reading
		}
	}
	return nil
}

// seventhOffset is the semitones above the root of a template's seventh, or
// -1 when it has none.
func seventhOffset(quality string) int {
	t, ok := templateByQuality(quality)
	if !ok {
		return -1
	}
	switch {
	case quality == "dim7":
		return 9
	case t.has(10):
		return 10
	case t.has(11):
		return 11
	}
	return -1
}

func (m *pitchModel) seventhFinding(p *Progression) {
	reading := m.readingOf(p.Track, p.From.Pattern, p.From.Step)
	if reading == nil {
		return
	}
	offset := seventhOffset(reading.Quality)
	if offset < 0 {
		return
	}
	pc := (reading.Root + offset) % 12
	u, v := p.From.Pitches, p.To.Pitches
	for i := range u {
		if ((u[i]%12)+12)%12 != pc {
			continue
		}
		if move := v[i] - u[i]; move == 0 || move == -1 || move == -2 {
			return
		}
		m.addVoiceFinding("seventh_unresolved", fmt.Sprintf("%s: the seventh (%s) does not stay or fall by step", progressionText(p), NoteName(u[i])), principleProximity, p)
		return
	}
}

func (m *pitchModel) leadingToneFinding(p *Progression) {
	key := m.c.sceneKeySpec(m.barSceneName(p.FirstBar))
	switch key.Scale {
	case "major", "harmonic", "melodic":
	default:
		return
	}
	first := m.readingOf(p.Track, p.From.Pattern, p.From.Step)
	second := m.readingOf(p.Track, p.To.Pattern, p.To.Step)
	if first == nil || second == nil || first.Root != (key.Root+7)%12 || second.Root != key.Root {
		return
	}
	leading := (key.Root + 11) % 12
	u, v := p.From.Pitches, p.To.Pitches
	for i := range u {
		if ((u[i]%12)+12)%12 != leading {
			continue
		}
		if v[i]-u[i] == 1 {
			return
		}
		m.addVoiceFinding("leading_tone_unresolved", fmt.Sprintf("%s: the leading tone (%s) does not rise to %s", progressionText(p), NoteName(u[i]), RootName(key.Root)), principleProximity, p)
		return
	}
}

// spacingFindings makes spacing_wide: two neighbouring voices of one chord,
// other than the lowest pair, more than spacingMax semitones apart.
func (m *pitchModel) spacingFindings() {
	for _, ch := range m.r.Chords {
		for k := 1; k < len(ch.Spacing); k++ {
			gap := ch.Spacing[k]
			if gap <= spacingMax {
				continue
			}
			message := fmt.Sprintf("%s/%s step %d (%s): voices %d and %d are %d semitones apart; upper voices sit within an octave",
				ch.Track, ch.Pattern, ch.Step+1, chordWritten(ch), k+1, k+2, gap)
			f, ok := newFinding("spacing_wide", m.r.Profile, message)
			if !ok {
				continue
			}
			f.Measured, f.Unit = ptr(gap), "semitones"
			f.Threshold = &Threshold{Kind: "max", Value: spacingMax}
			f.Principle = principleMasking
			f.Where = Where{Track: ch.Track, Pattern: ch.Pattern, Step: ptr(ch.Step), Written: ch.Written}
			if len(ch.Pitches) > 0 {
				f.Where.Pitch, f.Where.Note = ptr(ch.Pitches[0]), NoteName(ch.Pitches[0])
			}
			for _, e := range m.r.Events {
				if e.TrackID == ch.Track && e.Pattern == ch.Pattern && e.Step == ch.Step && e.Chord {
					if f.Where.Bar == 0 {
						f.Where.Bar, f.Where.Scene = e.Bar, e.Scene
					}
					f.Where.Occurrences++
				}
			}
			m.r.Findings = append(m.r.Findings, f)
		}
	}
}

var _ = musicmath.PCSetOf
