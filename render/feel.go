package render

import "m31labs.dev/cicada/notation"

// scoreHasPatternFeel reports whether a pattern sets nudge, lane swing or lane
// nudge. The direct mixer has no per-pattern delay, so the engine renders it.
func scoreHasPatternFeel(score *notation.Score) bool {
	for _, pattern := range score.Patterns {
		for _, attr := range pattern.Attrs {
			if _, _, ok := notation.FeelAttr(attr.Name); ok {
				return true
			}
		}
	}
	return false
}
