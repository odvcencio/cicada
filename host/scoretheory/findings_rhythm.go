package scoretheory

import (
	"fmt"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/musicmath"
)

// the findings of the drum reasons:
// timeline_broken, timeline_rotated and hit_outside_cell.

// severityOf is the severity of a code in the profile, or "" when the code is
// off. A code that is not in the table is off.
func severityOf(code, profile string) string {
	for i := range codeTable {
		if codeTable[i].Code == code {
			if s := codeTable[i].Severity.Of(profile); s != SeverityOff {
				return s
			}
			return ""
		}
	}
	return ""
}

// codeSource is the basis the table gives a code.
func codeSource(code string) (source, ref string) {
	for i := range codeTable {
		if codeTable[i].Code == code {
			return codeTable[i].Source, codeTable[i].SourceRef
		}
	}
	return "", ""
}

// stepList writes steps, which count from 0, as text counts them: from 1,
// separated by commas.
func stepList(steps []int) string {
	words := make([]string, len(steps))
	for i, s := range steps {
		words[i] = strconv.Itoa(s + 1)
	}
	return strings.Join(words, ", ")
}

// playOf says where a pattern plays on a track: the first bar, its scene, and
// how many times it plays through in the bars read.
func (c *readCtx) playOf(track string, pattern string, steps, stepTicks int) (bar int, scene string, times int) {
	ti, ok := c.trackIndex[track]
	pi, found := c.patternIndex[pattern]
	if !ok || !found {
		return 0, "", 0
	}
	var ticks int64
	first := int64(-1)
	for _, s := range c.playedSpans() {
		if s.track != ti || s.pattern != pi {
			continue
		}
		ticks += s.to - s.from
		if first < 0 || s.from < first {
			first, scene = s.from, s.scene
		}
	}
	if first < 0 {
		return 0, "", 0
	}
	b, _ := c.mm.BarAt(first)
	own := int64(steps) * int64(stepTicks)
	times = 1
	if own > 0 && ticks/own > 1 {
		times = int(ticks / own)
	}
	return int(b) + 1, scene, times
}

// addDrumFindings makes the findings of the rows and their repairs.
func (c *readCtx) addDrumFindings(r *Report, d *drumReading) {
	for _, row := range d.rows {
		if row.Skipped {
			continue
		}
		x := r.Rhythms[row.Rhythm]
		if row.Timeline != nil {
			switch {
			case row.Timeline.broken():
				c.timelineBroken(r, x, row)
			case row.Timeline.rotated():
				c.timelineRotated(r, x, row)
			}
			continue
		}
		c.hitOutsideCell(r, x, row)
	}
}

func (c *readCtx) whereOf(x Rhythm, track string, steps []int) Where {
	bar, scene, times := c.playOf(track, x.Pattern, x.Steps, x.StepTicks)
	return Where{Track: track, Pattern: x.Pattern, Lane: x.Lane, Steps: steps, Bar: bar, Scene: scene, Occurrences: times}
}

func (c *readCtx) timelineBroken(r *Report, x Rhythm, row drumRow) {
	sev := severityOf("timeline_broken", c.opts.Profile)
	if sev == "" {
		return
	}
	state := row.Timeline
	tl := state.Timeline
	source := tl.Basis
	if source != musicmath.BasisSourced && source != musicmath.BasisDerived {
		source = "convention"
	}
	f := Finding{
		Code: "timeline_broken", Severity: sev,
		Message: fmt.Sprintf("%s/%s lane %s is declared %s and differs at steps %s", x.Track, x.Pattern, x.Lane, timelineWords(tl.Name), stepList(state.Diff)),
		Where:   c.whereOf(x, state.Track, state.Diff),
		Source:  source, SourceRef: tl.SourceRef, SourceURL: tl.SourceURL,
		Repairs: c.timelineBrokenRepairs(x, row),
	}
	r.Findings = append(r.Findings, f)
}

func (c *readCtx) timelineRotated(r *Report, x Rhythm, row drumRow) {
	sev := severityOf("timeline_rotated", c.opts.Profile)
	if sev == "" {
		return
	}
	state := row.Timeline
	source, ref := codeSource("timeline_rotated")
	f := Finding{
		Code: "timeline_rotated", Severity: sev,
		Message: fmt.Sprintf("%s/%s lane %s is %s started %d steps late", x.Track, x.Pattern, x.Lane, timelineWords(state.Timeline.Name), state.Rotation),
		Where:   c.whereOf(x, state.Track, nil),
		Source:  source, SourceRef: ref,
		Repairs: c.timelineRotatedRepairs(x, row),
	}
	r.Findings = append(r.Findings, f)
}

func (c *readCtx) hitOutsideCell(r *Report, x Rhythm, row drumRow) {
	sev := severityOf("hit_outside_cell", c.opts.Profile)
	none := row.noneSteps()
	if sev == "" || len(none) < minHitsOutside || x.Class != "free" || !nearReach(x) {
		return
	}
	measured := len(none)
	source, ref := codeSource("hit_outside_cell")
	f := Finding{
		Code: "hit_outside_cell", Severity: sev,
		Message:  fmt.Sprintf("%s/%s lane %s has %d hits (steps %s) outside its cell (%s)", x.Track, x.Pattern, x.Lane, len(none), stepList(none), row.Cell),
		Measured: &measured, Unit: "hits", Threshold: &Threshold{Kind: "max", Value: minHitsOutside - 1},
		Where:  c.whereOf(x, x.Track, none),
		Source: source, SourceRef: ref,
		Repairs: c.hitOutsideRepairs(x, row, none),
	}
	r.Findings = append(r.Findings, f)
}
