package render

import "m31labs.dev/cicada/notation"

// hasChannelStrip reports whether a track writes trim, polarity, stereo mode
// or a dual pan. Only the scheduled engine plays them.
func hasChannelStrip(score *notation.Score) bool {
	resolved, _ := notation.ResolvePresets(score)
	if resolved == nil {
		resolved = score
	}
	for _, track := range resolved.Tracks {
		for _, param := range track.Params {
			switch param.Name {
			case "trim", "polarity", "stereo", "pan_left", "pan_right":
				if !notation.TrackDeclaresParam(resolved, track, param.Name) {
					return true
				}
			}
		}
	}
	return false
}
