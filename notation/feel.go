package notation

import (
	"strconv"
	"strings"
)

// FeelAttr classifies a pattern setting that places one part early or late.
// kind is "nudge" for nudge and nudge_<lane>, and "swing" for swing_<lane>.
// lane is empty for the pattern's own nudge, and otherwise the text after the
// underscore, which may name no drum lane (the validator says so). The plain
// swing setting is not a feel attribute.
func FeelAttr(name string) (kind, lane string, ok bool) {
	if name == "nudge" {
		return "nudge", "", true
	}
	if rest, found := strings.CutPrefix(name, "nudge_"); found && rest != "" {
		return "nudge", rest, true
	}
	if rest, found := strings.CutPrefix(name, "swing_"); found && rest != "" {
		return "swing", rest, true
	}
	return "", "", false
}

// IsDrumLaneName reports whether name is one of the drum lanes.
func IsDrumLaneName(name string) bool {
	for _, lane := range DrumLaneNames {
		if lane == name {
			return true
		}
	}
	return false
}

// validNudge accepts -120ms to 120ms or -240ticks to 240ticks, the range a
// strum takes.
func validNudge(value string) bool {
	return isValidStrum(value)
}

// nudgeInForm reports whether value is a number with an ms or ticks unit, so
// that a refusal of it is about the range.
func nudgeInForm(value string) bool {
	for _, unit := range []string{"ms", "ticks"} {
		if number, ok := strings.CutSuffix(value, unit); ok {
			_, err := strconv.ParseFloat(number, 64)
			return err == nil
		}
	}
	return false
}

// validateFeelAttr checks one feel attribute of a pattern and reports each
// problem through add.
func validateFeelAttr(p Pattern, a Param, kind, lane string, add func(string, string, string, Position)) {
	if lane != "" {
		if !IsDrumLaneName(lane) {
			add("CICADA-PARAM", a.Name+" names no drum lane; lanes are bd sd ch oh cp rs lt mt ht cb cy", "error", a.Position)
			return
		}
		if p.Kind != "drums" {
			add("CICADA-PARAM", a.Name+" is a drum-lane setting, and pattern "+p.Name+" is not a drum pattern", "error", a.Position)
			return
		}
	}
	switch kind {
	case "nudge":
		if !validNudge(a.Value) {
			if nudgeInForm(a.Value) {
				add("CICADA-PARAM", "nudge must be -120ms to 120ms or -240ticks to 240ticks", "error", a.ValuePosition)
			} else {
				add("CICADA-PARAM", "nudge must be milliseconds or ticks, like -8ms or 12ticks", "error", a.ValuePosition)
			}
		}
	case "swing":
		n := parseMilli(strings.TrimSuffix(a.Value, "%"))
		if n < 50_000 || n > 75_000 {
			add("CICADA-PARAM", a.Name+" must be 50 to 75 percent", "error", a.ValuePosition)
		}
	}
}
