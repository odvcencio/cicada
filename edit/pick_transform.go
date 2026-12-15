package edit

import (
	"fmt"
	"math/bits"
	"slices"
	"sort"

	"m31labs.dev/cicada/kernel/seq"
)

// Stagger attacks within a chord. Keep the common release unless muted,
// then fit each note's original gesture into its shortened gate.
func pickChords(p *seq.Performance, direction string, spacing, mute int) error {
	if err := p.Validate(); err != nil {
		return fmt.Errorf("pick chords: the performance does not validate (%w); fix the performance before picking its chords", err)
	}
	switch direction {
	case "down", "up", "alternate":
	default:
		return fmt.Errorf("pick direction must be \"down\", \"up\" or \"alternate\", not %q; choose one of those directions", direction)
	}
	if spacing < 1 || spacing > 120 {
		return fmt.Errorf("pick spacing must be from 1 to 120 ticks, not %d; choose a spacing in that range", spacing)
	}
	if mute < 0 || mute > 90 {
		return fmt.Errorf("pick mute must be from 0 to 90 percent, not %d; choose a mute percentage in that range", mute)
	}

	// Group note indexes by onset. Onset ticks are collected and sorted
	// explicitly so nothing depends on map iteration order.
	groupsByTick := make(map[int64][]int)
	onsetTicks := make([]int64, 0, len(p.Notes))
	for i, note := range p.Notes {
		if _, seen := groupsByTick[note.Tick]; !seen {
			onsetTicks = append(onsetTicks, note.Tick)
		}
		groupsByTick[note.Tick] = append(groupsByTick[note.Tick], i)
	}
	sort.Slice(onsetTicks, func(i, j int) bool { return onsetTicks[i] < onsetTicks[j] })
	positions := make([]int, len(p.Notes))
	chords := 0
	for _, tick := range onsetTicks {
		order := groupsByTick[tick]
		if len(order) < 2 {
			continue
		}
		up := direction == "up" || direction == "alternate" && chords%2 == 1
		chords++
		sort.SliceStable(order, func(i, j int) bool {
			a, b := p.Notes[order[i]].Note, p.Notes[order[j]].Note
			if up {
				return a > b
			}
			return a < b
		})
		for pos, i := range order {
			positions[i] = pos
		}
	}
	if chords == 0 && mute == 0 {
		return fmt.Errorf("no chord to pick: no onset has at least two notes; add a chord or set mute above 0 to mute single notes without picking")
	}

	// Plan every note's new start, end, velocity and expression ticks
	// before touching p, so a refusal leaves the performance unchanged.
	planned := slices.Clone(p.Notes)
	for i, original := range p.Notes {
		start := original.Tick + int64(positions[i]*spacing)
		remaining := original.EndTick - start
		if remaining <= 0 {
			return fmt.Errorf("picking the chord at tick %d would start pitch %d at tick %d, beyond its end tick %d; reduce spacing so every picked note starts before its own end", original.Tick, original.Note, start, original.EndTick)
		}
		duration := remaining
		if mute > 0 {
			duration = (remaining*int64(100-mute) + 50) / 100
			if duration < 1 {
				return fmt.Errorf("picking pitch %d at tick %d with %d%% mute would leave a gate of less than one tick; reduce mute or spacing so at least one tick remains", original.Note, original.Tick, mute)
			}
		}
		planned[i].Tick = start
		planned[i].EndTick = start + duration
		planned[i].Velocity = uint8(max(1, int(original.Velocity)-2*positions[i]))
		if duration == original.EndTick-original.Tick {
			continue
		}
		planned[i].Expressions = slices.Clone(original.Expressions)
		for j, point := range planned[i].Expressions {
			scaled := rescalePickedExpressionTick(point.Tick, duration, original.EndTick-original.Tick)
			if j > 0 && scaled <= planned[i].Expressions[j-1].Tick {
				return fmt.Errorf("expression points collide on pitch %d at tick %d, reduce mute or spacing", original.Note, original.Tick)
			}
			planned[i].Expressions[j].Tick = scaled
		}
	}
	return installPhrase(p, planned, p.LengthTicks)
}

// Durations can reach 2^40 ticks. Round to nearest without overflowing
// int64. The quotient fits because tick never exceeds oldDuration.
func rescalePickedExpressionTick(tick, duration, oldDuration int64) int64 {
	hi, lo := bits.Mul64(uint64(tick), uint64(duration))
	lo, carry := bits.Add64(lo, uint64(oldDuration/2), 0)
	q, _ := bits.Div64(hi+carry, lo, uint64(oldDuration))
	return int64(q)
}
