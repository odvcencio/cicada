package musicmath

import (
	"fmt"
	"sort"
)

// Grid is the bar a meter makes, in ticks. BarTicks and BeatTicks come from
// the caller's meter map. Groups lists the beats in each beat group (2+2+3
// is {2, 2, 3}); it sums to BarTicks/BeatTicks. An empty Groups means one
// group per beat; callers that want the default grouping of a meter pass
// DefaultGroups, or build the Grid with NewGrid.
type Grid struct {
	BarTicks, BeatTicks int64
	Groups              []int
}

// SyncAt is one syncopation: the onset's tick offset and its size, the
// silent weight minus the onset's weight.
type SyncAt struct {
	Onset int64
	Size  int
}

// NewGrid builds the Grid of a meter written as numerator/denominator, as
// `project.Meter` stores it (Numerator, Denominator, Groups). The package
// holds no tick resolution: the caller passes the length of a whole note in
// ticks (kernel/seq.TicksPerWhole, or four times the quarter-note resolution
// of its meter map) and the longest bar it accepts (kernel/seq.MaxBarTicks).
// A caller with a notation.Meter passes int(m.Beats), int(m.Unit) and the
// Groups converted to int. Empty groups give DefaultGroups. NewGrid refuses
// what the language refuses: a numerator outside 1 to 32, a denominator
// other than 2, 4, 8 or 16, a beat that is not a whole number of ticks, a
// bar over maxBarTicks, and groups outside 1 to 32 or that do not add up to
// the numerator.
func NewGrid(wholeTicks, maxBarTicks int64, numerator, denominator int, groups []int) (Grid, error) {
	if numerator < 1 || numerator > 32 || (denominator != 2 && denominator != 4 && denominator != 8 && denominator != 16) {
		return Grid{}, fmt.Errorf("meter %d/%d: the numerator is 1 to 32 and the denominator is 2, 4, 8 or 16", numerator, denominator)
	}
	if wholeTicks < 1 || wholeTicks%int64(denominator) != 0 {
		return Grid{}, fmt.Errorf("meter %d/%d: a whole note of %d ticks does not split into whole beats", numerator, denominator, wholeTicks)
	}
	beat := wholeTicks / int64(denominator)
	bar := int64(numerator) * beat
	if bar > maxBarTicks {
		return Grid{}, fmt.Errorf("meter %d/%d: a bar is %d ticks; the limit is %d", numerator, denominator, bar, maxBarTicks)
	}
	if len(groups) == 0 {
		groups = DefaultGroups(numerator, denominator)
	}
	g := Grid{BarTicks: bar, BeatTicks: beat, Groups: append([]int(nil), groups...)}
	if err := g.checkShape(); err != nil {
		return Grid{}, fmt.Errorf("meter %d/%d: %w", numerator, denominator, err)
	}
	for _, n := range g.Groups {
		if n > 32 {
			return Grid{}, fmt.Errorf("meter %d/%d: a beat group is 1 to 32 beats, not %d", numerator, denominator, n)
		}
	}
	return g, nil
}

// DefaultGroups is the grouping of a meter whose score writes none. When
// unit is 8 or 16 and beats is 6 or more and divides by 3, it is groups of 3;
// else when beats is 4 or more and even, groups of 2; else when beats is 6 or
// more and divides by 3, groups of 3; else one group per beat.
func DefaultGroups(beats, unit int) []int {
	if beats < 1 {
		return nil
	}
	size := 1
	switch {
	case (unit == 8 || unit == 16) && beats >= 6 && beats%3 == 0:
		size = 3
	case beats >= 4 && beats%2 == 0:
		size = 2
	case beats >= 6 && beats%3 == 0:
		size = 3
	}
	out := make([]int, beats/size)
	for i := range out {
		out[i] = size
	}
	return out
}

// checkShape checks the bar, the beat and the groups.
func (g Grid) checkShape() error {
	if g.BarTicks < 1 || g.BeatTicks < 1 || g.BarTicks%g.BeatTicks != 0 {
		return fmt.Errorf("a bar of %d ticks is not a whole number of %d-tick beats", g.BarTicks, g.BeatTicks)
	}
	if len(g.Groups) == 0 {
		return nil
	}
	sum := int64(0)
	for _, n := range g.Groups {
		if n < 1 {
			return fmt.Errorf("a beat group holds at least 1 beat, not %d", n)
		}
		sum += int64(n)
	}
	if sum != g.BarTicks/g.BeatTicks {
		return fmt.Errorf("beat groups add up to %d; the bar has %d beats", sum, g.BarTicks/g.BeatTicks)
	}
	return nil
}

// CheckStep refuses a grid that is not a bar of whole beats and a step that
// does not divide the bar evenly. Levels never guesses: it returns nil where
// CheckStep returns an error.
func (g Grid) CheckStep(stepTicks int64) error {
	if err := g.checkShape(); err != nil {
		return err
	}
	if stepTicks < 1 {
		return fmt.Errorf("a step of %d ticks is not a length", stepTicks)
	}
	if g.BarTicks%stepTicks != 0 {
		return fmt.Errorf("a step of %d ticks does not divide a bar of %d ticks evenly", stepTicks, g.BarTicks)
	}
	return nil
}

// groups is Groups, or one group per beat when none are given.
func (g Grid) groups() []int {
	if len(g.Groups) > 0 {
		return g.Groups
	}
	out := make([]int, g.BarTicks/g.BeatTicks)
	for i := range out {
		out[i] = 1
	}
	return out
}

// groupStarts is the tick offset where each beat group starts.
func (g Grid) groupStarts() []int64 {
	groups := g.groups()
	out := make([]int64, len(groups))
	var at int64
	for i, n := range groups {
		out[i] = at
		at += int64(n) * g.BeatTicks
	}
	return out
}

// tickMultiples lists 0, d, 2d, ... below limit.
func tickMultiples(d, limit int64) []int64 {
	out := make([]int64, 0, limit/d+1)
	for t := int64(0); t < limit; t += d {
		out = append(out, t)
	}
	return out
}

func tickSlicesEqual(a, b []int64) bool {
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

// Levels is the stack of metric levels of one bar for a step of stepTicks,
// level 0 first; each level is a sorted list of tick offsets in the bar, and
// each holds every offset of the level before it.
//
// 1. Level 0 is {0}.
// 2. With 4 or more beat groups, all equal and an even number of them, the
// halving levels come first: every count/2-th group start, then every
// count/4-th, and so on while the stride stays above 1 and stays whole.
// 3. The group starts follow when there are 2 or more.
// 4. Every beat start follows.
// 5. Below the beat the beat divides by the smallest of 2, 3, 5 and 7 that
// divides it and leaves a multiple of the step, until the step is reached or
// no factor fits.
// 6. A level equal to the one before it is dropped.
//
// A step that does not divide the bar gives nil; CheckStep says why.
func (g Grid) Levels(stepTicks int64) [][]int64 {
	if g.CheckStep(stepTicks) != nil {
		return nil
	}
	var out [][]int64
	add := func(level []int64) {
		if len(out) > 0 && tickSlicesEqual(out[len(out)-1], level) {
			return
		}
		out = append(out, level)
	}
	add([]int64{0})
	starts := g.groupStarts()
	count := len(starts)
	if count >= 4 && count%2 == 0 && g.allGroupsEqual() {
		for stride := count / 2; stride > 1; {
			level := make([]int64, 0, count/stride)
			for i := 0; i < count; i += stride {
				level = append(level, starts[i])
			}
			add(level)
			if stride%2 != 0 {
				break
			}
			stride /= 2
		}
	}
	if count >= 2 {
		add(append([]int64(nil), starts...))
	}
	add(tickMultiples(g.BeatTicks, g.BarTicks))
	d := g.BeatTicks
	for d > stepTicks {
		next := int64(0)
		for _, f := range [...]int64{2, 3, 5, 7} {
			if d%f == 0 && (d/f)%stepTicks == 0 {
				next = d / f
				break
			}
		}
		if next == 0 {
			break
		}
		d = next
		add(tickMultiples(d, g.BarTicks))
	}
	return out
}

func (g Grid) allGroupsEqual() bool {
	groups := g.groups()
	for _, n := range groups {
		if n != groups[0] {
			return false
		}
	}
	return true
}

func tickIndex(level []int64, offset int64) bool {
	i := sort.Search(len(level), func(i int) bool { return level[i] >= offset })
	return i < len(level) && level[i] == offset
}

// Weight is minus the index of the first level that holds the offset (taken
// inside the bar); an offset on no level gets minus the number of levels.
func (g Grid) Weight(levels [][]int64, offset int64) int {
	if g.BarTicks > 0 {
		offset %= g.BarTicks
		if offset < 0 {
			offset += g.BarTicks
		}
	}
	for i, level := range levels {
		if tickIndex(level, offset) {
			return -i
		}
	}
	return -len(levels)
}

// StrongLevel is the index of the level whose positions, and those above it,
// are strong. For a unit (the meter's denominator) of 2 or 4 it is the beats
// level; for 8 or 16 it is the group-starts level, or the beats level when
// the bar has fewer than 2 groups. A position is strong when its weight is at
// or above minus this index (see IsStrong). The downbeat is level 0.
func (g Grid) StrongLevel(levels [][]int64, unit int) int {
	if unit == 8 || unit == 16 {
		if starts := g.groupStarts(); len(starts) >= 2 {
			for i, level := range levels {
				if tickSlicesEqual(level, starts) {
					return i
				}
			}
		}
	}
	beats := tickMultiples(g.BeatTicks, g.BarTicks)
	for i, level := range levels {
		if tickSlicesEqual(level, beats) {
			return i
		}
	}
	return 0
}

// IsStrong reports whether the offset's weight is at or above minus the
// strong level.
func (g Grid) IsStrong(levels [][]int64, unit int, offset int64) bool {
	return g.Weight(levels, offset) >= -g.StrongLevel(levels, unit)
}

// TactusTicks is the felt pulse: BeatTicks when unit is 2 or 4, else
// BeatTicks times the smallest group.
func (g Grid) TactusTicks(unit int) int64 {
	if unit == 2 || unit == 4 {
		return g.BeatTicks
	}
	groups := g.groups()
	smallest := groups[0]
	for _, n := range groups {
		if n < smallest {
			smallest = n
		}
	}
	return g.BeatTicks * int64(smallest)
}

// CheckSyncopation refuses what Syncopation would turn into 0: a step that
// does not divide the bar, a cycle that is not a whole number of bars, and
// an onset outside the cycle.
func CheckSyncopation(g Grid, stepTicks, cycleTicks int64, onsets []int64) error {
	if err := g.CheckStep(stepTicks); err != nil {
		return err
	}
	if cycleTicks < g.BarTicks || cycleTicks%g.BarTicks != 0 {
		return fmt.Errorf("a cycle of %d ticks is not a whole number of %d-tick bars", cycleTicks, g.BarTicks)
	}
	for _, o := range onsets {
		if o < 0 || o >= cycleTicks {
			return fmt.Errorf("onset %d is outside the cycle of %d ticks", o, cycleTicks)
		}
	}
	return nil
}

// Syncopation is the Longuet-Higgins and Lee measure as this package defines
// it. onsets are tick offsets in a cycle of cycleTicks (a multiple of
// BarTicks). For each onset a with next onset b (round the cycle; the same
// onset one cycle later when there is one), w is the highest weight among
// the grid positions (multiples of stepTicks) strictly between a and b, each
// taken modulo BarTicks. When w is above the onset's weight, the difference
// is that onset's size and it is added to the sum. The result lists each
// syncopated onset in order. Repeated onsets count once. Input that
// CheckSyncopation refuses gives 0 and nil.
func Syncopation(g Grid, levels [][]int64, stepTicks, cycleTicks int64, onsets []int64) (sum int, at []SyncAt) {
	if CheckSyncopation(g, stepTicks, cycleTicks, onsets) != nil || len(onsets) == 0 {
		return 0, nil
	}
	sorted := append([]int64(nil), onsets...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	uniq := sorted[:0]
	for i, o := range sorted {
		if i == 0 || o != sorted[i-1] {
			uniq = append(uniq, o)
		}
	}
	for i, a := range uniq {
		b := uniq[0] + cycleTicks
		if i+1 < len(uniq) {
			b = uniq[i+1]
		}
		w, found := 0, false
		for p := (a/stepTicks + 1) * stepTicks; p < b; p += stepTicks {
			if pw := g.Weight(levels, p); !found || pw > w {
				w, found = pw, true
			}
		}
		if !found {
			continue
		}
		if own := g.Weight(levels, a); w > own {
			sum += w - own
			at = append(at, SyncAt{Onset: a, Size: w - own})
		}
	}
	return sum, at
}
