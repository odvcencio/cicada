package edit

import (
	"fmt"
	"slices"
	"sort"

	"m31labs.dev/cicada/kernel/seq"
)

// All notes in a chord share a timing offset and velocity adjustment.
// A fixed 16-bit generator makes the seed portable across hosts.
func shapeTouch(p *seq.Performance, startVelocity, endVelocity, looseness, accent, seed int) error {
	if err := p.Validate(); err != nil {
		return fmt.Errorf("touch shaping needs a valid performance: %w; fix the performance first", err)
	}
	if startVelocity < 1 || startVelocity > 127 {
		return fmt.Errorf("start velocity must be from 1 to 127, got %d; choose a MIDI velocity in that range", startVelocity)
	}
	if endVelocity < 1 || endVelocity > 127 {
		return fmt.Errorf("end velocity must be from 1 to 127, got %d; choose a MIDI velocity in that range", endVelocity)
	}
	if looseness < 0 || looseness > 120 {
		return fmt.Errorf("looseness must be from 0 to 120 ticks, got %d; choose how far onsets may move", looseness)
	}
	if accent < 0 || accent > 100 {
		return fmt.Errorf("accent must be from 0 to 100 percent, got %d; choose how much of the original velocity to keep", accent)
	}
	if seed < 0 || seed > 65535 {
		return fmt.Errorf("seed must be from 0 to 65535, got %d; choose a 16-bit seed", seed)
	}

	// Onsets are visited in tick order, not slice order, so the result does
	// not depend on how the caller arranged the notes.
	order := make([]int, len(p.Notes))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return p.Notes[order[a]].Tick < p.Notes[order[b]].Tick
	})
	earliest := p.Notes[order[0]].Tick
	latest := p.Notes[order[len(order)-1]].Tick
	span := latest - earliest

	planned := slices.Clone(p.Notes)
	state := uint32(seed)
	for lo := 0; lo < len(order); {
		hi := lo + 1
		for hi < len(order) && p.Notes[order[hi]].Tick == p.Notes[order[lo]].Tick {
			hi++
		}
		group := order[lo:hi]
		tick := p.Notes[group[0]].Tick

		// One deterministic offset per onset, in [-looseness, looseness].
		// The generator advances before it is read, so seed 0 does not
		// stick at zero; it has full period over the 16-bit state range.
		state = (state*25173 + 13849) & 0xFFFF
		var offset int64
		if looseness > 0 {
			offset = int64(int(state%uint32(2*looseness+1)) - looseness)
		}

		// The ramp target at this onset, rounded to a whole velocity. All
		// values are small next to the span, so int64 cannot overflow.
		ramp := startVelocity
		if span > 0 {
			numerator := int64(startVelocity)*span + int64(endVelocity-startVelocity)*(tick-earliest)
			ramp = int((numerator + span/2) / span)
		}
		sum := 0
		for _, index := range group {
			sum += int(p.Notes[index].Velocity)
		}
		mean := (sum + len(group)/2) / len(group)
		blended := ((100-accent)*ramp + accent*mean + 50) / 100
		velocityOffset := blended - mean

		for _, index := range group {
			note := p.Notes[index]
			newTick := note.Tick + offset
			newEnd := note.EndTick + offset
			if newTick < 0 || newEnd > p.LengthTicks {
				return fmt.Errorf("touch shaping would move note %d (pitch %d) to ticks %d-%d, outside the %d-tick loop; reduce looseness or choose another seed", index+1, note.Note, newTick, newEnd, p.LengthTicks)
			}
			planned[index].Tick = newTick
			planned[index].EndTick = newEnd
			planned[index].Velocity = uint8(clampVelocity(int(note.Velocity) + velocityOffset))
		}
		lo = hi
	}
	trial := *p
	trial.Notes = planned
	if err := trial.Validate(); err != nil {
		return fmt.Errorf("reduce looseness or choose another seed: %w", err)
	}
	p.Notes = planned
	return nil
}
