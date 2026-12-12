package scoretheory

import (
	"fmt"
	"strings"
)

// writeMotionText prints the progressions, lines and doublings.
// The progression lines print under their own heading, right after the
// chords section. A progression whose two chords are the same
// notes is in the document but not printed: it only says a chord repeats.
func writeMotionText(t *textWriter, r *Report) {
	printed := 0
	for _, p := range r.Progressions {
		if p.From.Step == p.To.Step && p.From.Pattern == p.To.Pattern || equalInts(p.From.Pitches, p.To.Pitches) {
			continue
		}
		if printed == 0 {
			t.heading("progressions")
		}
		printed++
		where := p.Track + "/" + p.From.Pattern
		if p.To.Pattern != p.From.Pattern {
			where += " to " + p.To.Pattern
		}
		line := fmt.Sprintf("  %s  %s to %s: written motion %d %s", where, p.From.Name, p.To.Name, p.WrittenMotion, plural(p.WrittenMotion, "semitone", "semitones"))
		if p.MinimalMotion >= 0 {
			line += fmt.Sprintf(", least possible %d", p.MinimalMotion)
		}
		line += fmt.Sprintf(", %d common %s", p.CommonTones, plural(p.CommonTones, "tone", "tones"))
		line += fmt.Sprintf(", largest move %d", p.LargestMotion)
		if p.Tonnetz != nil {
			if p.Tonnetz.Path == "" {
				line += ", the same triad"
			} else {
				line += ", Tonnetz " + p.Tonnetz.Path
			}
		}
		if p.Planing {
			line += ", planing"
		}
		if !p.Connected {
			line += ", a rest or more lies between them"
		}
		if p.Count > 1 {
			line += fmt.Sprintf(", %d times", p.Count)
		}
		t.printf("%s\n", line)
	}
	if len(r.Lines) > 0 {
		t.heading("lines")
		idWidth := 0
		for _, l := range r.Lines {
			idWidth = max(idWidth, len(l.Track)+1+len(l.Pattern))
		}
		for _, l := range r.Lines {
			t.printf("  %-*s  %s\n", idWidth, l.Track+"/"+l.Pattern, lineSummary(l))
		}
	}
	if len(r.Doublings) > 0 {
		t.heading("doublings")
		for _, d := range r.Doublings {
			var parts []string
			if d.Ticks > 0 {
				parts = append(parts, fmt.Sprintf("the same pitch for %s beats", beats(r, d.Ticks)))
			}
			if d.OctaveTicks > 0 {
				parts = append(parts, fmt.Sprintf("the same note in other octaves for %s beats", beats(r, d.OctaveTicks)))
			}
			t.printf("  %s and %s: %s\n", d.Tracks[0], d.Tracks[1], strings.Join(parts, "; "))
		}
	}
}

// beats writes a tick count as beats with up to two decimals (hundredths,
// rounded down).
func beats(r *Report, ticks int64) string {
	if r.Meter.BeatTicks <= 0 {
		return fmt.Sprintf("%d ticks", ticks)
	}
	hundredths := int(100 * ticks / r.Meter.BeatTicks)
	return formatMilli(hundredths * 10)
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func lineSummary(l Line) string {
	notes := fmt.Sprintf("%d %s", l.Notes, plural(l.Notes, "note", "notes"))
	if l.Notes == 0 {
		return notes
	}
	var parts []string
	if l.StepsPermille != nil {
		parts = append(parts, fmt.Sprintf("steps %s %%", formatMilli(*l.StepsPermille*100)))
		parts = append(parts, fmt.Sprintf("repeats %s %%", formatMilli(*l.RepeatsPermille*100)))
		parts = append(parts, fmt.Sprintf("leaps %s %%", formatMilli(*l.LeapsPermille*100)))
		if *l.Leaps > 0 {
			parts = append(parts, fmt.Sprintf("largest leap %d", *l.LargestLeap))
		}
	}
	parts = append(parts, fmt.Sprintf("range %d %s (%s to %s)", l.Range, plural(l.Range, "semitone", "semitones"), NoteName(l.Lowest), NoteName(l.Highest)))
	parts = append(parts, fmt.Sprintf("median %s", NoteName(l.Median)))
	if l.LeapsWithoutTurn != nil && *l.LeapsWithoutTurn > 0 {
		parts = append(parts, fmt.Sprintf("%d %s with no turn", *l.LeapsWithoutTurn, plural(*l.LeapsWithoutTurn, "leap", "leaps")))
	}
	if l.Downbeats != nil && *l.Downbeats > 0 && l.RootOnDownbeatPermille != nil {
		parts = append(parts, fmt.Sprintf("the chord root on %s %% of %d %s", formatMilli(*l.RootOnDownbeatPermille*100), *l.Downbeats, plural(*l.Downbeats, "downbeat", "downbeats")))
	}
	return notes + ": " + strings.Join(parts, ", ")
}
