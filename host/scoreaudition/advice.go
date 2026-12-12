package scoreaudition

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
)

// Advice is one finding of the audition: a stable code, the measured value,
// the threshold it crossed, where, and whether the threshold has a source.
// Measured, Unit and Threshold are absent when the advice is a category.
type Advice struct {
	Code      string           `json:"code"`
	Severity  string           `json:"severity"` // info or warn
	Message   string           `json:"message"`
	Measured  *float64         `json:"measured,omitempty"`
	Unit      string           `json:"unit,omitempty"`
	Threshold *AdviceThreshold `json:"threshold,omitempty"`
	Where     *AdviceWhere     `json:"where,omitempty"`
	// Source says how the threshold arose: "sourced" (a published number),
	// "derived" (read from published figures) or "convention" (Cicada
	// chose it; SourceRef then names a source that describes the practice).
	Source    string `json:"source"`
	SourceRef string `json:"source_ref,omitempty"`
	SourceURL string `json:"source_url,omitempty"`
	// Technique is the id of the technique card that answers the advice.
	Technique string `json:"technique,omitempty"`
}

// AdviceThreshold is the limit a measure crossed. Kind "max" means the
// measure should stay at or under Value, "min" at or over it. The advice
// fires when the measure is beyond the limit, except repeat_long_run, which
// fires at the limit itself.
type AdviceThreshold struct {
	Kind  string  `json:"kind"`
	Value float64 `json:"value"`
}

// AdviceWhere places the advice in the score; empty fields are omitted.
type AdviceWhere struct {
	Track   string `json:"track,omitempty"`
	Bar     int    `json:"bar,omitempty"` // one-based
	Section string `json:"section,omitempty"`
}

// adviceCodes lists every code in the order buildAdvice emits them.
var adviceCodes = []string{
	"true_peak_high", "short_term_hot", "density_low_crest", "density_plr",
	"range_flat", "low_end_not_mono", "width_narrow", "width_wide",
	"mud_vs_target", "repeat_long_run", "energy_step_flat", "key_relative",
	"key_different",
}

// sourceURLs maps a source tag of the research to its URL. Gauvin17 has no
// page in the research, only a Crossref query, and no advice uses its URL.
var sourceURLs = map[string]string{
	"Spotify":    "https://support.spotify.com/us/artists/article/loudness-normalization/",
	"Shepherd":   "https://productionadvice.co.uk/how-loud/",
	"iZ-master":  "https://izotope.com/community/blog/how-to-master-a-song-from-start-to-finish",
	"iZ-2024":    "https://izotope.com/community/blog/mastering-trends",
	"SOS-loud":   "https://www.soundonsound.com/techniques/end-loudness-war",
	"iZ-ms":      "https://izotope.com/community/blog/what-is-midside-processing",
	"iZ-mud":     "https://izotope.com/community/blog/how-to-avoid-a-muddy-sound",
	"Nobile22":   "https://mtosmt.org/issues/mto.22.28.3/mto.22.28.3.nobile.html",
	"Richards17": "https://mtosmt.org/issues/mto.17.23.3/mto.17.23.3.richards.html",
}

const (
	// minRepeatRun is the run of identical bars that repeat_long_run reports.
	minRepeatRun = 16
	// range_flat needs a window long enough, and enough sections, for a
	// loudness range to say anything. Both are Cicada conventions.
	minRangeFlatSeconds  = 30.0
	minRangeFlatSections = 2
	// energy_step_flat compares sections of at least this many bars. The
	// integrated loudness of a one-bar fill or a two-bar edit is not a
	// meaningful number to set against a section, and a short section would
	// otherwise be named the loudest. A Cicada convention.
	minEnergyStepBars = 4
	// The technique cards that answer an advice code.
	techMonoLowEnd     = "mono-low-end"
	techMasteringChain = "mastering-chain"
)

func finiteVal(p *float64) (float64, bool) {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return 0, false
	}
	return *p, true
}

func finiteNum(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func ptrTo(v float64) *float64 { return &v }

// belowOrAbove words a signed difference as "5.2 dB under" or "1.0 dB above".
func belowOrAbove(v float64, unit string) string {
	if v <= 0 {
		return fmt.Sprintf("%.1f %s under", -v, unit)
	}
	return fmt.Sprintf("%.1f %s above", v, unit)
}

// buildAdvice turns the measures of a finished report into advice. It runs
// last in Analyze, returns no error and skips any measure that is missing,
// NaN or infinite. The result is never nil, and is ordered by the rows of
// adviceCodes, then by track name, then by bar. target is the --target genre
// and is nil without it.
func buildAdvice(r *Report, target *GenreTarget) []Advice {
	out := []Advice{}
	if r == nil {
		return out
	}
	emit := func(a Advice, refs ...string) {
		if a.Source != "sourced" && a.Source != "derived" && a.Source != "convention" {
			return
		}
		a.SourceRef = strings.Join(refs, ", ")
		if len(refs) > 0 {
			a.SourceURL = sourceURLs[refs[len(refs)-1]]
		}
		out = append(out, a)
	}
	measure := func(v float64, unit, kind string, limit float64) (*float64, string, *AdviceThreshold) {
		return ptrTo(v), unit, &AdviceThreshold{Kind: kind, Value: limit}
	}

	if l := r.Loudness; l != nil {
		// Peak, section 7 rows 1 to 5.
		if tp := l.TruePeakDBTP; finiteNum(tp) {
			limit := -1.0
			if v, ok := finiteVal(l.IntegratedLUFS); ok && v > -14 {
				limit = -2
			}
			if tp > limit {
				a := Advice{Code: "true_peak_high", Severity: "warn", Source: "sourced", Technique: techMasteringChain,
					Message: fmt.Sprintf("true peak is %.1f dBTP; streaming asks for %.0f dBTP or lower", tp, limit)}
				a.Measured, a.Unit, a.Threshold = measure(tp, "dBTP", "max", limit)
				emit(a, "Spotify")
			}
		}
		if v, ok := finiteVal(l.MaxShortTermLUFS); ok && v > -10 {
			a := Advice{Code: "short_term_hot", Severity: "info", Source: "sourced"}
			a.Measured, a.Unit, a.Threshold = measure(v, "LUFS", "max", -10)
			if bar := loudestShortTermBar(r); bar > 0 {
				a.Where = &AdviceWhere{Bar: bar}
				a.Message = fmt.Sprintf("the loudest 3 seconds reach %.1f LUFS at bar %d; above -10 LUFS is louder than advised", v, bar)
			} else {
				a.Message = fmt.Sprintf("the loudest 3 seconds reach %.1f LUFS; above -10 LUFS is louder than advised", v)
			}
			emit(a, "Shepherd")
		}
		if v, ok := finiteVal(l.CrestFactorDB); ok && v < 6 {
			a := Advice{Code: "density_low_crest", Severity: "warn", Source: "sourced", Technique: techMasteringChain,
				Message: fmt.Sprintf("crest factor is %.1f dB; under 6 dB the mix is heavily limited", v)}
			a.Measured, a.Unit, a.Threshold = measure(v, "dB", "min", 6)
			emit(a, "iZ-master")
		}
		if v, ok := finiteVal(l.PLRDB); ok && v < 8 {
			a := Advice{Code: "density_plr", Severity: "info", Source: "derived",
				Message: fmt.Sprintf("peak-to-loudness ratio is %.1f dB; chart masters sit near 8 to 9 dB", v)}
			a.Measured, a.Unit, a.Threshold = measure(v, "dB", "min", 8)
			emit(a, "iZ-2024")
		}
		// A silent mix reports a range of 0 beside a null integrated loudness;
		// there is no loudness to call flat.
		_, sounds := finiteVal(l.IntegratedLUFS)
		long := r.windowS >= minRangeFlatSeconds && len(r.Sections) >= minRangeFlatSections
		if v, ok := finiteVal(l.LoudnessRangeLU); ok && sounds && long && v < 3 {
			a := Advice{Code: "range_flat", Severity: "warn", Source: "sourced",
				Message: fmt.Sprintf("loudness range is %.1f LU; under 3 LU the sections do not differ in level", v)}
			a.Measured, a.Unit, a.Threshold = measure(v, "LU", "min", 3)
			emit(a, "SOS-loud")
		}
	}

	if s := r.StereoMix; s != nil {
		if v, ok := finiteVal(s.LowSideVsMidDB); ok && v > -20 {
			a := Advice{Code: "low_end_not_mono", Severity: "warn", Source: "convention", Technique: techMonoLowEnd,
				Message: fmt.Sprintf("below 100 Hz the side channel is %s the mid; keep the low end in mono", belowOrAbove(v, "dB"))}
			a.Measured, a.Unit, a.Threshold = measure(v, "dB", "max", -20)
			emit(a, "iZ-ms")
		}
		if v, ok := finiteVal(s.SideVsMidLU); ok {
			msg := fmt.Sprintf("the side channel is %s the mid; chart masters sit 6 to 11 LU under", belowOrAbove(v, "LU"))
			if v < -11 {
				a := Advice{Code: "width_narrow", Severity: "info", Source: "sourced", Message: msg}
				a.Measured, a.Unit, a.Threshold = measure(v, "LU", "min", -11)
				emit(a, "iZ-2024")
			}
			if v > -6 {
				a := Advice{Code: "width_wide", Severity: "info", Source: "sourced", Message: msg}
				a.Measured, a.Unit, a.Threshold = measure(v, "LU", "max", -6)
				emit(a, "iZ-2024")
			}
		}
	}

	if target != nil && r.Reference != nil {
		for _, b := range r.Reference.Bands {
			if b.Band != "low_mid" || !finiteNum(b.TiltDeltaDB) || b.TiltDeltaDB <= 3 {
				continue
			}
			a := Advice{Code: "mud_vs_target", Severity: "info", Source: "convention",
				Message: fmt.Sprintf("160 to 400 Hz is %.1f dB above the %s target; cut there or lower reverb sends", b.TiltDeltaDB, target.Name)}
			a.Measured, a.Unit, a.Threshold = measure(b.TiltDeltaDB, "dB", "max", 3)
			emit(a, "iZ-mud")
		}
	}

	tracks := make([]TrackReport, len(r.Tracks))
	copy(tracks, r.Tracks)
	sort.SliceStable(tracks, func(i, j int) bool { return tracks[i].ID < tracks[j].ID })
	for _, t := range tracks {
		if t.LongestSameRun < minRepeatRun || t.KeyOnly { // a key only is not in the mix
			continue
		}
		bar := r.Score.FromBar + t.longestRunStart
		a := Advice{Code: "repeat_long_run", Severity: "info", Source: "convention", Where: &AdviceWhere{Track: t.ID, Bar: bar},
			Message: fmt.Sprintf("track %s repeats one bar %d times in a row from bar %d; add a variation, a fill or an automation move", t.ID, t.LongestSameRun, bar)}
		a.Measured, a.Unit, a.Threshold = measure(float64(t.LongestSameRun), "bars", "max", minRepeatRun)
		emit(a)
	}

	if r.Loudness != nil && len(r.Sections) >= 2 {
		if i, prev, ok := energyStepSections(r.Sections); ok {
			cur, _ := finiteVal(r.Sections[i].IntegratedLUFS)
			before, _ := finiteVal(r.Sections[prev].IntegratedLUFS)
			if step := round(cur-before, 1); step < 2 {
				a := Advice{Code: "energy_step_flat", Severity: "info", Source: "convention",
					Where: &AdviceWhere{Section: r.Sections[i].Name, Bar: r.Sections[i].FromBar},
					Message: fmt.Sprintf("section %s is the loudest of the sections of at least %d bars and is %.1f LU above section %s, the one before it that long",
						r.Sections[i].Name, minEnergyStepBars, step, r.Sections[prev].Name)}
				a.Measured, a.Unit, a.Threshold = measure(step, "LU", "min", 2)
				emit(a, "Gauvin17", "Nobile22")
			}
		}
	}

	if k := r.KeyReading; k != nil {
		if k.Relation == "relative" {
			emit(Advice{Code: "key_relative", Severity: "info", Source: "sourced",
				Message: fmt.Sprintf("the audio reads as %s, which shares its notes with the written key %s; a loop that avoids the tonic chord reads this way", k.Heard, k.Written)}, "Richards17")
		}
		if !k.Agrees && finiteNum(k.InScaleShare) {
			outside := round((1-k.InScaleShare)*100, 1)
			a := Advice{Code: "key_different", Severity: "warn", Source: "convention",
				Message: fmt.Sprintf("the audio reads as %s, and %.0f %% of its pitched energy falls outside the written key %s", k.Heard, outside, k.Written)}
			limit := round((1-warnInScaleShare)*100, 1)
			if k.InScaleShare >= warnInScaleShare {
				a.Severity = "info"
				a.Message += "; pitched percussion, risers and impacts can cause this"
				limit = round((1-minInScaleShare)*100, 1)
			}
			a.Measured, a.Unit, a.Threshold = measure(outside, "%", "max", limit)
			emit(a)
		}
	}
	return out
}

// sectionBars is the number of bars a section covers.
func sectionBars(s SectionReport) int { return s.ToBar - s.FromBar + 1 }

// energyStepSections picks the two sections energy_step_flat compares: the
// loudest section of at least minEnergyStepBars bars that has a loudness, and
// the nearest section before it that is also that long and has a loudness.
// The first returned index is the loudest, the second the earlier one. It
// reports false when fewer than two sections qualify or the loudest of them
// is the first.
func energyStepSections(sections []SectionReport) (loudest, previous int, ok bool) {
	loudest = -1
	best := math.Inf(-1)
	for i, section := range sections {
		if v, finite := finiteVal(section.IntegratedLUFS); finite && sectionBars(section) >= minEnergyStepBars && v > best {
			best, loudest = v, i
		}
	}
	if loudest < 0 {
		return 0, 0, false
	}
	for i := loudest - 1; i >= 0; i-- {
		if _, finite := finiteVal(sections[i].IntegratedLUFS); finite && sectionBars(sections[i]) >= minEnergyStepBars {
			return loudest, i, true
		}
	}
	return 0, 0, false
}

// loudestShortTermBar is the one-based bar whose end line gives the highest
// per-bar short-term loudness, or 0 when there is none.
func loudestShortTermBar(r *Report) int {
	best, bar := math.Inf(-1), 0
	for i, p := range r.Loudness.ShortTermPerBarLUFS {
		if v, ok := finiteVal(p); ok && v > best {
			best, bar = v, r.Score.FromBar+i
		}
	}
	return bar
}

// writeAdvice prints the advice section, the last of the text report.
func (r *Report) writeAdvice(w io.Writer) {
	if len(r.Advice) == 0 {
		fmt.Fprintf(w, "\nadvice: none\n")
		return
	}
	fmt.Fprintf(w, "\nadvice (a threshold is sourced, derived or a Cicada convention; see docs/manual/audition.md):\n")
	for _, a := range r.Advice {
		basis := a.Source
		if a.SourceRef != "" {
			basis += ": " + a.SourceRef
		}
		fmt.Fprintf(w, "  %s %s: %s [%s]\n", a.Severity, a.Code, a.Message, basis)
	}
}
