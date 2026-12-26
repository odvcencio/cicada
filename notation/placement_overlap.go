package notation

import (
	"cmp"
	"slices"
)

// placementOverlaps marks both sides of an overlap, in source order.
// Every placement participates, even one with an invalid pattern reference.
// Validation decides which placements should report the conflict.
func placementOverlaps(placements []Placement) []bool {
	// Recorded takes and repeated patterns are usually in time order per
	// track. Disjoint tracks in that order need no sort or per-clip storage.
	ends := make(map[string]int64)
	for i := range placements {
		p := &placements[i]
		end, ok := ends[p.Track]
		if ok && end > p.AtTick {
			return sweepOverlaps(placements)
		}
		if next := p.AtTick + p.LengthTicks; !ok || next > end {
			ends[p.Track] = next
		}
	}
	return nil
}

func sweepOverlaps(placements []Placement) []bool {
	type boundary struct {
		tick  int64
		index int
		start bool
	}
	bounds := make([]boundary, 0, 2*len(placements))
	for i := range placements {
		p := &placements[i]
		bounds = append(bounds, boundary{p.AtTick, i, true}, boundary{p.AtTick + p.LengthTicks, i, false})
	}
	slices.SortFunc(bounds, func(a, b boundary) int {
		if order := cmp.Compare(a.tick, b.tick); order != 0 {
			return order
		}
		// Half-open ranges that only touch share no samples.
		if a.start == b.start {
			return 0
		}
		if a.start {
			return 1
		}
		return -1
	})
	// At an end boundary, all candidates started strictly before that end.
	// The farthest end tells us whether one crosses this placement's start.
	// Keep the runner-up with a different name because duplicate names get
	// their own diagnostic and must never be counted against one another.
	type pair struct{ first, second *Placement }
	end := func(p *Placement) int64 { return p.AtTick + p.LengthTicks }
	longest := make(map[string]pair)
	conflict := make([]bool, len(placements))
	for _, b := range bounds {
		p := &placements[b.index]
		best := longest[p.Track]
		if b.start {
			if best.first == nil || end(p) > end(best.first) {
				if best.first != nil && best.first.Name != p.Name {
					best.second = best.first
				}
				best.first = p
			} else if p.Name != best.first.Name && (best.second == nil || end(p) > end(best.second)) {
				best.second = p
			}
			longest[p.Track] = best
			continue
		}
		other := best.first
		if other != nil && other.Name == p.Name {
			other = best.second
		}
		conflict[b.index] = other != nil && end(other) > p.AtTick
	}
	return conflict
}
