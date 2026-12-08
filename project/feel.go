package project

import (
	"fmt"
	"strings"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

// Pattern feel places a pattern, or one drum lane, early or late and gives a
// lane its own swing. The kernel delay is never negative: an early nudge is
// written as a later start for every step pattern (feelBase), so a hit that
// lands before its step never falls before a pattern switch.

// parseFeelNudge reads a nudge value in ticks. Milliseconds convert at the
// score's tempo with the strum formula, in integer arithmetic.
func parseFeelNudge(value string, tempoMilli int64) (int64, error) {
	ticks, err := parseStrumTicks(value, tempoMilli)
	if err != nil {
		return 0, fmt.Errorf("invalid nudge %q", value)
	}
	return ticks, nil
}

// parsePatternFeel reads nudge, nudge_<lane> and swing_<lane> from a pattern.
func parsePatternFeel(score *notation.Score, source notation.Pattern) (nudge int16, lanes map[string]LaneFeel, milliseconds map[string]bool, err error) {
	tempoMilli := int64(130_000)
	if score != nil && score.TempoMilli > 0 {
		tempoMilli = score.TempoMilli
	}
	for _, attr := range source.Attrs {
		kind, lane, ok := notation.FeelAttr(attr.Name)
		if !ok {
			continue
		}
		if lane != "" && !notation.IsDrumLaneName(lane) {
			return 0, nil, nil, fmt.Errorf("%s names no drum lane", attr.Name)
		}
		switch kind {
		case "nudge":
			ticks, err := parseFeelNudge(attr.Value, tempoMilli)
			if err != nil {
				return 0, nil, nil, err
			}
			if strings.HasSuffix(attr.Value, "ms") {
				if milliseconds == nil {
					milliseconds = map[string]bool{}
				}
				milliseconds[lane] = true
			}
			if lane == "" {
				nudge = int16(ticks)
				continue
			}
			feel := lanes[lane]
			n := int16(ticks)
			feel.NudgeTicks = &n
			if lanes == nil {
				lanes = map[string]LaneFeel{}
			}
			lanes[lane] = feel
		case "swing":
			percent100, err := parsePercent100(attr.Value)
			if err != nil {
				return 0, nil, nil, fmt.Errorf("%s", strings.Replace(err.Error(), "swing", attr.Name, 1))
			}
			if percent100 < 5000 || percent100 > 7500 {
				return 0, nil, nil, fmt.Errorf("invalid %s %q", attr.Name, attr.Value)
			}
			if lanes == nil {
				lanes = map[string]LaneFeel{}
			}
			feel := lanes[lane]
			feel.SwingPercent100 = percent100
			lanes[lane] = feel
		}
	}
	return nudge, lanes, milliseconds, nil
}

// patternHasFeel reports whether a pattern carries a nudge or a lane setting.
func patternHasFeel(pattern Pattern) bool {
	return pattern.NudgeTicks != 0 || len(pattern.LaneFeel) != 0
}

// laneNudge is the nudge a lane plays with: its own, else the pattern's.
func laneNudge(pattern Pattern, lane string) int64 {
	if feel, ok := pattern.LaneFeel[lane]; ok && feel.NudgeTicks != nil {
		return int64(*feel.NudgeTicks)
	}
	return int64(pattern.NudgeTicks)
}

// authoredNudges lists the nudges a step pattern's source sets: the
// pattern's own, and each drum lane that has its own.
func authoredNudges(pattern Pattern) []feelNudge {
	nudges := []feelNudge{{pattern: pattern.ID, ticks: int64(pattern.NudgeTicks)}}
	for _, lane := range laneOrder {
		if feel, ok := pattern.LaneFeel[lane]; ok && feel.NudgeTicks != nil {
			nudges = append(nudges, feelNudge{pattern: pattern.ID, lane: lane, ticks: int64(*feel.NudgeTicks)})
		}
	}
	return nudges
}

// playedPatterns is the set of pattern IDs that a track slot or an arrange
// placement plays.
func playedPatterns(p *Project) map[string]bool {
	played := map[string]bool{}
	for _, track := range p.Tracks {
		for _, slot := range track.Slots {
			if slot != nil {
				played[*slot] = true
			}
		}
	}
	if p.Arrange != nil {
		for _, placement := range p.Arrange.Placements {
			played[placement.Content] = true
		}
	}
	return played
}

// playsFeel reports whether a pattern is a step pattern that a track plays.
func playsFeel(p *Project, pattern Pattern, played map[string]bool) bool {
	return played[pattern.ID] && pattern.Performance == nil && !pattern.hasMIDIFX
}

// playedNudges lists the nudge each sounding part of a step pattern plays
// with: the pattern's, or for a drum pattern each lane that has a hit. A drum
// pattern with no lane setting is one part named by the pattern.
func playedNudges(pattern Pattern) []feelNudge {
	if pattern.Kind != "drums" {
		return []feelNudge{{pattern: pattern.ID, ticks: int64(pattern.NudgeTicks)}}
	}
	var nudges []feelNudge
	for _, lane := range laneOrder {
		hit := false
		for _, step := range pattern.Lanes[lane] {
			hit = hit || step != nil
		}
		if !hit {
			continue
		}
		if len(pattern.LaneFeel) == 0 {
			return []feelNudge{{pattern: pattern.ID, ticks: int64(pattern.NudgeTicks)}}
		}
		nudges = append(nudges, feelNudge{pattern: pattern.ID, lane: lane, ticks: laneNudge(pattern, lane)})
	}
	return nudges
}

type feelNudge struct {
	pattern, lane string
	ticks         int64
}

func (n feelNudge) name() string {
	if n.lane == "" {
		return "pattern " + n.pattern
	}
	return "pattern " + n.pattern + " lane " + n.lane
}

// feelBase is the shift that makes every nudge non-negative: the negation of
// the most negative nudge over the step patterns and drum lanes that play, or
// 0. A pattern no track plays, and a drum lane with no hit, do not count.
func feelBase(p *Project) int64 {
	var base int64
	played := playedPatterns(p)
	for _, pattern := range p.Patterns {
		if !playsFeel(p, pattern, played) {
			continue
		}
		for _, nudge := range playedNudges(pattern) {
			if -nudge.ticks > base {
				base = -nudge.ticks
			}
		}
	}
	return base
}

// feelKernel returns the delay and lane swing the kernel pattern takes.
func feelKernel(base, nudge int64, lane LaneFeel) (delay, laneSwing uint16, err error) {
	// A part that plays has base+nudge >= 0; a lane with no hit may not.
	delay = uint16(max(base+nudge, 0))
	if lane.SwingPercent100 != 0 {
		permille, err := seq.SwingFromPercent100(lane.SwingPercent100)
		if err != nil {
			return 0, 0, err
		}
		laneSwing = permille + 1
	}
	return delay, laneSwing, nil
}

func patternStepTicks(pattern Pattern) int64 {
	if pattern.StepTicks != 0 {
		return int64(pattern.StepTicks)
	}
	return seq.TicksPerStep
}

// validatePatternFeelFields checks one pattern's own feel values.
func validatePatternFeelFields(pattern Pattern) error {
	if pattern.NudgeTicks < -240 || pattern.NudgeTicks > 240 {
		return fmt.Errorf("pattern %s nudge must be -240 to 240 ticks", pattern.ID)
	}
	if len(pattern.LaneFeel) != 0 && pattern.Kind != "drums" {
		return fmt.Errorf("pattern %s sets lane feel, and it is not a drum pattern", pattern.ID)
	}
	for lane, feel := range pattern.LaneFeel {
		if !notation.IsDrumLaneName(lane) {
			return fmt.Errorf("pattern %s lane feel names no drum lane %q", pattern.ID, lane)
		}
		if feel.SwingPercent100 != 0 && (feel.SwingPercent100 < 5000 || feel.SwingPercent100 > 7500) {
			return fmt.Errorf("pattern %s lane %s swing must be 50 to 75 percent", pattern.ID, lane)
		}
		if feel.NudgeTicks != nil && (*feel.NudgeTicks < -240 || *feel.NudgeTicks > 240) {
			return fmt.Errorf("pattern %s lane %s nudge must be -240 to 240 ticks", pattern.ID, lane)
		}
	}
	return nil
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// formatMilli prints a thousandths value with at most one decimal.
func formatMilli(milli int64) string {
	tenths := (milli + 50) / 100
	if tenths%10 == 0 {
		return fmt.Sprintf("%d", tenths/10)
	}
	return fmt.Sprintf("%d.%d", tenths/10, tenths%10)
}

// ticksAsMilliMS converts ticks to thousandths of a millisecond at a tempo.
func ticksAsMilliMS(ticks, tempoMilli int64) int64 {
	return ticks * 60_000_000_000 / (tempoMilli * seq.PPQ)
}

// midiFXPatternLabel names a pattern whose MIDI FX stage keeps it off the step grid.
func midiFXPatternLabel(pattern Pattern) string {
	if pattern.scaleLockOnly {
		return "scale_lock pattern " + pattern.ID
	}
	return "arp, chord or strum pattern " + pattern.ID
}

// validatePatternFeel refuses the feel the scheduler cannot play. It does
// nothing for a project without feel. The limits on what is played count only
// the patterns a track plays and the drum lanes that have a hit.
func validatePatternFeel(p *Project) error {
	found := false
	for _, pattern := range p.Patterns {
		if patternHasFeel(pattern) {
			found = true
			break
		}
	}
	if !found {
		return nil
	}
	for _, pattern := range p.Patterns {
		limit := patternStepTicks(pattern) / 4
		for _, nudge := range authoredNudges(pattern) {
			if abs64(nudge.ticks) > limit {
				label := "nudge"
				if nudge.lane != "" {
					label = "nudge_" + nudge.lane
				}
				detail := fmt.Sprintf("%d ticks", limit)
				if pattern.feelMS[nudge.lane] && p.TempoMilli > 0 {
					detail = fmt.Sprintf("%d ticks, %s ms at %s BPM", limit, formatMilli(ticksAsMilliMS(limit, int64(p.TempoMilli))), formatMilli(int64(p.TempoMilli)))
				}
				return fmt.Errorf("CICADA-LIMIT: pattern %s %s is %d ticks; the limit is a quarter of its step (%s)", pattern.ID, label, nudge.ticks, detail)
			}
		}
	}
	for _, pattern := range p.Patterns {
		if pattern.hasMIDIFX && patternHasFeel(pattern) {
			return fmt.Errorf("CICADA-UNSUPPORTED: pattern %s uses nudge with arp, chord, scale_lock or strum, which is not implemented", pattern.ID)
		}
	}
	for _, pattern := range p.Patterns {
		if pattern.Performance != nil && patternHasFeel(pattern) {
			return fmt.Errorf("CICADA-UNSUPPORTED: pattern %s is a performance pattern, which has no nudge", pattern.ID)
		}
	}
	played := playedPatterns(p)
	base := feelBase(p)
	var earliest feelNudge
	for _, pattern := range p.Patterns {
		if !playsFeel(p, pattern, played) {
			continue
		}
		for _, nudge := range playedNudges(pattern) {
			if nudge.ticks < earliest.ticks {
				earliest = nudge
			}
		}
	}
	if base > 0 {
		unmoved := ""
		for _, pattern := range p.Patterns {
			if !played[pattern.ID] {
				continue
			}
			if pattern.Performance != nil {
				unmoved = "performance pattern " + pattern.ID
				break
			}
			if pattern.hasMIDIFX {
				unmoved = midiFXPatternLabel(pattern)
				break
			}
		}
		if unmoved == "" && len(p.Clips) > 0 {
			unmoved = "audio clip " + p.Clips[0].Name
		}
		if unmoved != "" {
			return fmt.Errorf("CICADA-UNSUPPORTED: %s is nudged %d ticks early, which starts every other step pattern %d ticks later; %s would not move with them. Nudge the other patterns later instead", earliest.name(), base, base, unmoved)
		}
	}
	for _, pattern := range p.Patterns {
		if !playsFeel(p, pattern, played) {
			continue
		}
		grid := patternStepTicks(pattern)
		for _, nudge := range playedNudges(pattern) {
			delay := base + nudge.ticks
			if delay == 0 {
				continue
			}
			swing := int64(pattern.SwingPercent100)
			if feel, ok := pattern.LaneFeel[nudge.lane]; ok && feel.SwingPercent100 != 0 {
				swing = int64(feel.SwingPercent100)
			}
			permille := (swing - 5000 + 2) / 5
			late := delay + (grid*permille+500)/1000
			if late >= grid {
				advice := "lower its nudge or its swing"
				if base > 0 {
					advice = fmt.Sprintf("raise the earliest nudge in the score (%s, %d ticks)", earliest.name(), earliest.ticks)
				}
				return fmt.Errorf("CICADA-LIMIT: %s would play %d ticks late on a %d-tick step; %s", nudge.name(), late, grid, advice)
			}
		}
	}
	return nil
}

// ApplyPatternFeel gives the compiled form of one pattern the delay and lane
// swing the engine would play it with, so a tool that schedules it alone prints
// the engine's ticks. The delay includes the score's early-nudge shift.
func ApplyPatternFeel(p *Project, patternID string, compiled []CompiledPattern) error {
	for _, pattern := range p.Patterns {
		if pattern.ID != patternID {
			continue
		}
		base := feelBase(p)
		for i := range compiled {
			nudge, lane := int64(pattern.NudgeTicks), LaneFeel{}
			if compiled[i].Lane != "" {
				nudge = laneNudge(pattern, compiled[i].Lane)
				lane = pattern.LaneFeel[compiled[i].Lane]
			}
			delay, laneSwing, err := feelKernel(base, nudge, lane)
			if err != nil {
				return err
			}
			seq.SetFeel(&compiled[i].Pattern, delay, laneSwing)
		}
		return nil
	}
	return fmt.Errorf("unknown pattern %q", patternID)
}
