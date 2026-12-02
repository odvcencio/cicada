package control

import (
	"slices"
	"strconv"

	"m31labs.dev/cicada/kernel/seq"
)

const offSnapValue = "1"

// SnapOption is one entry in the timeline snap selector.
type SnapOption struct {
	Value string
	Label string
}

// SnapOptionsForMeter returns the snap choices for a meter with barTicks and
// beatTicks (in ticks). In 4/4 it returns the classic Bar/Beat/1/8..Off list;
// in compound meters (e.g. 6/8 where barTicks == 2880 and beatTicks == 480,
// or 9/8, 12/8) it includes the dotted-quarter compound beat (1440) alongside
// the eighth-note beat without duplicating option values.
func SnapOptionsForMeter(barTicks, beatTicks int64) []SnapOption {
	if barTicks <= 0 || beatTicks <= 0 {
		fallback := FourFourMeterMap()
		barTicks, beatTicks = fallback.BarTicks(0), fallback.BeatTicks(0)
	}
	barValue := strconv.FormatInt(barTicks, 10)
	beatValue := strconv.FormatInt(beatTicks, 10)
	options := []SnapOption{{barValue, "Bar"}}

	// Compound meters with an eighth-note denominator divisible by 3 beats
	// (6/8, 9/8, 12/8, ...) pulse on dotted-quarter notes (1440 ticks) as well
	// as eighth-note beats (480 ticks).
	compound := beatTicks == seq.PPQ/2 && barTicks >= 6*beatTicks && barTicks%(3*beatTicks) == 0
	if compound {
		if barTicks != 1440 {
			options = append(options, SnapOption{"1440", "1/4."})
		}
		options = append(options, SnapOption{beatValue, "Beat (1/8)"})
	} else if beatTicks != barTicks {
		beatLabel := "Beat"
		switch beatTicks {
		case 480:
			beatLabel = "Beat (1/8)"
		case 240:
			beatLabel = "Beat (1/16)"
		}
		options = append(options, SnapOption{beatValue, beatLabel})
	}

	subdivisions := []SnapOption{
		{"960", "1/4"},
		{"480", "1/8"},
		{"320", "1/8T"},
		{"240", "1/16"},
		{"160", "1/16T"},
		{"120", "1/32"},
		{offSnapValue, "Off"},
	}
	for _, sub := range subdivisions {
		if sub.Value == "960" && beatTicks != 1920 {
			// Keep the classic 4/4 list (no extra 1/4) unless beat is 1/2 note.
			continue
		}
		if sub.Value == barValue || sub.Value == beatValue {
			continue
		}
		options = append(options, sub)
	}
	return options
}

// NormalizeSnapForMeter returns value if it is an available snap division for
// the meter, otherwise "240" (1/16).
func NormalizeSnapForMeter(value string, barTicks, beatTicks int64) string {
	for _, opt := range SnapOptionsForMeter(barTicks, beatTicks) {
		if opt.Value == value {
			return value
		}
	}
	return "240"
}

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
