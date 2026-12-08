package scoretheory

import (
	"fmt"
	"strings"
)

// The text of the findings list, and the reasons line of a drum pattern.

// writeFindingList prints each finding with its basis and its repairs, as the
// design's transcript does:
//
//	warn timeline_broken: clave/son lane rs is declared son clave 3-2 and differs at steps 10, 11 [sourced: Toussaint 2005]
//	     repair 1: move step 10 to step 11
func writeFindingList(t *textWriter, r *Report) {
	for _, f := range r.Findings {
		t.printf("  %s %s: %s%s\n", f.Severity, f.Code, f.Message, basisWords(f))
		for i, repair := range f.Repairs {
			t.printf("       repair %d: %s\n", i+1, repair.Label)
		}
	}
}

// basisWords is " [convention]", or " [sourced: Toussaint 2005]".
func basisWords(f Finding) string {
	switch {
	case f.Source == "":
		return ""
	case f.Source == "convention" || f.SourceRef == "":
		return " [" + f.Source + "]"
	}
	return " [" + f.Source + ": " + shortRef(f.SourceRef) + "]"
}

// drumReasonOrder lists the reasons in the order of the ladder, for the text.
var drumReasonOrder = []string{drumReasonTimeline, drumReasonCell, RoleOstinato, RolePedal, drumReasonHome, drumReasonFill, drumReasonGhost, drumReasonChance, drumReasonPickup, drumReasonFree, drumReasonNone}

// drumReasonsLine says, for one drum pattern, how many written hits have each
// reason. It is empty unless some hit has reason fill, ghost, pickup or none:
// a pattern whose every hit is a cell or a timeline has nothing to explain.
func drumReasonsLine(r *Report, track, pattern string) string {
	if r.ctx == nil || r.ctx.drums == nil {
		return ""
	}
	counts := map[string]int{}
	for _, row := range r.ctx.drums.rowsOf(track, pattern) {
		if row.Skipped {
			continue
		}
		for reason, n := range row.counts() {
			counts[reason] += n
		}
	}
	if counts[drumReasonFill]+counts[drumReasonGhost]+counts[drumReasonPickup]+counts[drumReasonNone] == 0 {
		return ""
	}
	var words []string
	for _, reason := range drumReasonOrder {
		if n := counts[reason]; n > 0 {
			words = append(words, fmt.Sprintf("%d %s", n, reason))
		}
	}
	return "reasons: " + strings.Join(words, ", ")
}
