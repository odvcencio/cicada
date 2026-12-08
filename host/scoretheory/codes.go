package scoretheory

import "sort"

// CodesSchema is the schema name of the list of finding codes.
const CodesSchema = "cicada.theory.codes.v1"

// Severities of a code in each profile. "off" means the code is not made.
const SeverityOff = "off"

// ProfileSeverity is the severity of one code in each profile. In "none"
// every code is off.
type ProfileSeverity struct {
	Loop   string `json:"loop"`
	Voices string `json:"voices"`
	Modal  string `json:"modal"`
	None   string `json:"none"`
}

// Of returns the severity in the named profile.
func (s ProfileSeverity) Of(profile string) string {
	switch profile {
	case ProfileLoop:
		return s.Loop
	case ProfileVoices:
		return s.Voices
	case ProfileModal:
		return s.Modal
	}
	return SeverityOff
}

// CodeInfo is one row of the table of finding codes: what the code tests, how loud it is in each profile,
// the limit it is held to, and the basis of that limit.
type CodeInfo struct {
	Code      string          `json:"code"`
	Tests     string          `json:"tests"`
	Severity  ProfileSeverity `json:"severity"`
	Threshold string          `json:"threshold"`
	Unit      string          `json:"unit"`
	Source    string          `json:"source"` // sourced, derived or convention
	SourceRef string          `json:"source_ref"`
}

func severity(loop, voices, modal string) ProfileSeverity {
	return ProfileSeverity{Loop: loop, Voices: voices, Modal: modal, None: SeverityOff}
}

// codeTable is the table of finding codes, in the order findings are listed.
// Each row stays in step with the code that makes the finding. A finding's
// code must be a row of this table.
var codeTable = []CodeInfo{
	{"note_outside_key", "a note outside the key with reason none", severity("warn", "warn", SeverityOff), "none", "", "convention", "Cicada's convention: a note outside the key needs a stated reason"},
	{"note_outside_mode", "a note outside the mode with reason none", severity(SeverityOff, SeverityOff, "warn"), "none", "", "convention", "Cicada's convention: a note outside the mode needs a stated reason"},
	{"nonchord_unresolved", "a note of the key, not a chord tone, with reason none", severity(SeverityOff, "warn", SeverityOff), "none", "", "derived", "the six types of non-chord tone (Wikipedia, Nonchord tone)"},
	{"bass_off_chord", "a bass note on a strong position with reason none", severity("info", "warn", SeverityOff), "strong position", "", "convention", "practice: the bass takes the chord's root, third or fifth"},
	{"clash_semitone", "a free scale tone held on a strong position 1 semitone from a chord tone", severity("info", "info", SeverityOff), "held 1 tactus or more", "tactus", "derived", "interval class 1 has the lowest weight, -1.428 (Harrison's incon package, after Huron 1994); the length is a convention"},
	{"chord_outside_modes", "a chord with a note outside the key and outside every mode on the tonic", severity("info", "info", SeverityOff), "none", "", "convention", "a chord that belongs to no key or mode on the tonic needs a stated reason"},
	{"voicing_low_close", "two notes close together and low", severity("info", "warn", "info"), "held 1 tactus or more; the lower note under the limit for its interval", "tactus", "convention", "arranging practice, no published origin found; the direction is derived (Wikipedia, Consonance and dissonance)"},
	{"voicing_jump", "connected chords that move more than they need (not reported: see the basis; the excess stays a fact in progressions[])", severity(SeverityOff, SeverityOff, SeverityOff), "excess at or above 12 semitones; connected; not planing", "semitones", "derived", "not reported: it fired on more than 15 % of the repository's own scores at every threshold tried (6, 8, 10 and 12 semitones); the excess comes from Tymoczko 2006 and stays a fact in progressions[]"},
	{"parallel_fifths", "two voices a fifth apart move alike", severity(SeverityOff, "warn", SeverityOff), "none", "", "sourced", "Huron 2001 for the principle; the rule is textbook practice"},
	{"parallel_octaves", "two voices an octave or unison apart move alike", severity(SeverityOff, "warn", SeverityOff), "none", "", "sourced", "Huron 2001 for the principle; the rule is textbook practice"},
	{"voice_overlap", "a voice passes where its neighbour was", severity(SeverityOff, "info", SeverityOff), "none", "", "sourced", "Huron 2001 for the principle; the rule is textbook practice"},
	{"spacing_wide", "upper voices more than an octave apart", severity(SeverityOff, "info", SeverityOff), "12 semitones", "semitones", "convention", "textbook"},
	{"seventh_unresolved", "a chordal seventh that neither stays nor falls by step", severity(SeverityOff, "info", SeverityOff), "none", "", "convention", "textbook"},
	{"leading_tone_unresolved", "the leading tone of V does not rise to the tonic of I", severity(SeverityOff, "info", SeverityOff), "none", "", "convention", "textbook"},
	{"timeline_broken", "a lane declared as a timeline differs from it", severity("warn", "warn", "warn"), "none", "", "sourced", "the timeline's own row (cicada theory --timelines lists them with their sources); a timeline keeps its row bar after bar"},
	{"timeline_rotated", "a lane declared as a timeline has its necklace at another rotation", severity("info", "info", "info"), "none", "", "derived", "necklace arithmetic"},
	{"hit_outside_cell", "hits with reason none in one lane row", severity("info", "info", "info"), "2 hits", "hits", "convention", "a hit with no stated reason in a lane that has a cell"},
}

// Codes returns the table of finding codes.
func Codes() []CodeInfo { return append([]CodeInfo(nil), codeTable...) }

// codeRank is the position of a code in the table; unknown codes sort last.
func codeRank(code string) int {
	for i := range codeTable {
		if codeTable[i].Code == code {
			return i
		}
	}
	return len(codeTable)
}

// sortFindings puts findings in the order of the table, then track, then
// pattern, then step.
func sortFindings(findings []Finding) {
	sort.SliceStable(findings, func(i, j int) bool {
		a, b := findings[i], findings[j]
		if ra, rb := codeRank(a.Code), codeRank(b.Code); ra != rb {
			return ra < rb
		}
		if a.Where.Track != b.Where.Track {
			return a.Where.Track < b.Where.Track
		}
		if a.Where.Pattern != b.Where.Pattern {
			return a.Where.Pattern < b.Where.Pattern
		}
		return stepOf(a.Where) < stepOf(b.Where)
	})
}

func stepOf(w Where) int {
	if w.Step != nil {
		return *w.Step
	}
	if len(w.Steps) > 0 {
		return w.Steps[0]
	}
	return -1
}
