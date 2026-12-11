package scoretheory

import "strings"

// What each profile makes.
//
//	loop    current popular and electronic music: block chords are not
//	        independent voices, a melody may ignore the chords (a free scale
//	        tone is counted, not reported), and only a note outside the key
//	        with no reason warns.
//	voices  independent voices: the loop rules plus the strict test of a note
//	        of the key (nonchord_unresolved) and the voice-leading rules.
//	modal   a drone and a mode: notes are tested against the mode's tones, no
//	        chords are read.
//	none    facts only: the ladder runs for the counts and no finding is made.
//
// The severity of each code in each profile is the table of codes (codes.go).

// codeSeverity is the severity a code has in a profile: warn, info or off.
func codeSeverity(code, profile string) string {
	if profile == ProfileNone {
		return SeverityOff
	}
	for i := range codeTable {
		if codeTable[i].Code == code {
			return codeTable[i].Severity.Of(profile)
		}
	}
	return SeverityOff
}

// basis is the source of a finding's rule: sourced, derived or convention,
// with the reference tag and its address when there is one.
type basis struct{ source, ref, url string }

const (
	urlTym06    = "https://dmitri.mycpanel.princeton.edu/files/publications/science.pdf"
	urlHuron01  = "https://doi.org/10.1525/mp.2001.19.1.1"
	urlNonchord = "https://en.wikipedia.org/wiki/Nonchord_tone"
	urlIncon    = "https://raw.githubusercontent.com/pmcharrison/incon/master/R/model-huron-1994.R"
)

var findingBasis = map[string]basis{
	"note_outside_key":        {"convention", "", ""},
	"note_outside_mode":       {"convention", "", ""},
	"nonchord_unresolved":     {"derived", "Wikipedia, Nonchord tone", urlNonchord},
	"bass_off_chord":          {"convention", "", ""},
	"clash_semitone":          {"derived", "Harrison, incon package (Huron 1994 weights)", urlIncon},
	"chord_outside_modes":     {"convention", "", ""},
	"voicing_low_close":       {"convention", "", ""},
	"voicing_jump":            {"derived", "Tymoczko 2006", urlTym06},
	"parallel_fifths":         {"sourced", "Huron 2001", urlHuron01},
	"parallel_octaves":        {"sourced", "Huron 2001", urlHuron01},
	"voice_overlap":           {"sourced", "Huron 2001", urlHuron01},
	"spacing_wide":            {"convention", "", ""},
	"seventh_unresolved":      {"convention", "", ""},
	"leading_tone_unresolved": {"convention", "", ""},
}

// newFinding starts a finding with the severity of the profile and the basis
// of the code. ok is false when the code is off in the profile.
func newFinding(code, profile, message string) (Finding, bool) {
	severity := codeSeverity(code, profile)
	if severity == SeverityOff || severity == "" {
		return Finding{}, false
	}
	b := findingBasis[code]
	return Finding{Code: code, Severity: severity, Message: message, Source: b.source, SourceRef: b.ref, SourceURL: b.url, Repairs: []Repair{}}, true
}

// reasonPlural is how the text report counts a reason: its singular and plural.
var reasonWords = map[string][2]string{
	reasonChord:             {"chord", "chords"},
	reasonPedal:             {"pedal note", "pedal notes"},
	reasonOstinato:          {"ostinato note", "ostinato notes"},
	reasonChordTone:         {"chord tone", "chord tones"},
	reasonRootlessRoot:      {"root under a rootless voicing", "roots under a rootless voicing"},
	reasonPassing:           {"passing", "passing"},
	reasonNeighbour:         {"neighbour", "neighbours"},
	reasonAnticipation:      {"anticipation", "anticipations"},
	reasonChromaticPassing:  {"chromatic passing", "chromatic passing"},
	reasonChromaticNeighbor: {"chromatic neighbour", "chromatic neighbours"},
	reasonScaleTone:         {"scale tone", "scale tones"},
	reasonSuspension:        {"suspension", "suspensions"},
	reasonAppoggiatura:      {"appoggiatura", "appoggiaturas"},
	reasonEscape:            {"escape tone", "escape tones"},
	reasonFreeScaleTone:     {"free scale tone", "free scale tones"},
	reasonNone:              {"none", "none"},
}

// reasonOrder is the order the text report lists reasons in.
var reasonOrder = []string{reasonChord, reasonPedal, reasonOstinato, reasonChordTone, reasonRootlessRoot, reasonPassing, reasonNeighbour, reasonAnticipation,
	reasonChromaticPassing, reasonChromaticNeighbor, reasonScaleTone, reasonSuspension, reasonAppoggiatura, reasonEscape, reasonFreeScaleTone, reasonNone}

// toneName words a reason for a repair label: "passing tone", "escape tone".
func toneName(reason string) string {
	switch reason {
	case reasonSuspension, reasonAppoggiatura, reasonAnticipation, reasonPedal, reasonOstinato:
		return reason
	}
	name := strings.ReplaceAll(reason, "_", " ")
	if !strings.HasSuffix(name, "tone") {
		name += " tone"
	}
	return name
}
