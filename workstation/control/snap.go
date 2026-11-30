package control

import "slices"

const offSnapValue = "1"

// StepSnap steps along enabled grid divisions relative to current (delta > 0
// moves narrower, delta < 0 moves wider), ignoring the snap-off sentinel "1".
func StepSnap(current string, enabled []string, delta int) string {
	grids := activeGridOptions(enabled)
	if len(grids) == 0 {
		return current
	}
	idx := slices.Index(grids, current)
	if idx < 0 {
		if delta == 0 {
			return current
		}
		return grids[len(grids)-1]
	}
	next := max(0, min(len(grids)-1, idx+delta))
	return grids[next]
}

// ToggleTripletSnap switches between straight and triplet subdivisions
// (1/8 <-> 1/8T, 1/16 <-> 1/16T) when the paired value exists in enabled.
func ToggleTripletSnap(current string, enabled []string) string {
	pairs := map[string]string{
		"480": "320",
		"320": "480",
		"240": "160",
		"160": "240",
	}
	if target, ok := pairs[current]; ok && slices.Contains(enabled, target) {
		return target
	}
	fallback := []string{"320", "160"}
	if current == "120" || current == offSnapValue {
		fallback = []string{"160", "320"}
	}
	for _, candidate := range fallback {
		if slices.Contains(enabled, candidate) {
			return candidate
		}
	}
	return current
}

// ToggleSnapEnabled switches snap between enabled divisions and Off ("1"),
// preserving the previous active grid division to restore when re-enabled.
func ToggleSnapEnabled(current, remembered string, enabled []string) (next, nextRemembered string) {
	if !slices.Contains(enabled, offSnapValue) {
		return current, remembered
	}
	if current != offSnapValue {
		return offSnapValue, current
	}
	if remembered != "" && remembered != offSnapValue && slices.Contains(enabled, remembered) {
		return remembered, ""
	}
	for _, fallback := range []string{"240", "480"} {
		if slices.Contains(enabled, fallback) {
			return fallback, ""
		}
	}
	if grids := activeGridOptions(enabled); len(grids) > 0 {
		return grids[len(grids)-1], ""
	}
	return current, ""
}

func activeGridOptions(enabled []string) []string {
	grids := make([]string, 0, len(enabled))
	for _, option := range enabled {
		if option == "" || option == offSnapValue {
			continue
		}
		grids = append(grids, option)
	}
	return grids
}
