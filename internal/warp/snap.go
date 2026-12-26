package warp

import "fmt"

// Hit describes a detected attack and what a grid edit would do to it.
type Hit struct {
	Source  int64  `json:"source"`
	Current int64  `json:"current"`
	Target  int64  `json:"target"`
	Status  string `json:"status"`
}

// Snap preserves manual markers and duration. Work from the absolute grid
// origin to avoid accumulating rounding error on fractional frame periods.
// The nearest subdivision wins only if both adjoining intervals stay legal.
func (g Grid) Snap(m Map, hits []int64, division string, strength int) (Map, []Hit, error) {
	points, info, _, err := g.SnapWindow(m, hits, division, strength, 0, len(hits))
	return points, info, err
}

// SnapStats covers the whole take, including attacks not in the report.
type SnapStats struct{ Moved, Skipped int }

// SnapWindow proposes the same edit as Snap. Only the attack report is
// restricted to [first, end). A move outside that page still counts.
func (g Grid) SnapWindow(m Map, hits []int64, division string, strength, first, end int) (Map, []Hit, SnapStats, error) {
	if first < 0 || end < first || end > len(hits) {
		return nil, nil, SnapStats{}, fmt.Errorf("choose an attack range inside the clip")
	}
	if !m.ordered() || !g.Valid() || strength < 0 || strength > 100 {
		return nil, nil, SnapStats{}, fmt.Errorf("use a valid tempo map and strength from 0 to 100")
	}
	meter := g.meterMap()
	step, err := gridStep(meter, division)
	if err != nil {
		return nil, nil, SnapStats{}, err
	}
	result := make(Map, 1, min(MaxPoints, len(m)+len(hits)))
	info := make([]Hit, 0, end-first)
	var stats SnapStats
	until := int64(0)
	if g.EndTick != 0 {
		until = g.FrameAtTick(g.EndTick)
	}
	inside := func(frame int64) bool { return frame >= g.Offset && (g.EndTick == 0 || frame < until) }
	idx := 1
	valid := func(a, b Point) bool {
		return b.Source > a.Source && b.Target > a.Target
	}
	for i, s := range hits {
		if s < 0 || s >= m[len(m)-1].Source || i > 0 && s <= hits[i-1] {
			return nil, nil, SnapStats{}, fmt.Errorf("unordered attacks outside region")
		}
		for m[idx].Source <= s {
			result = append(result, m[idx])
			idx++
		}
		// Source frames and markers are already ordered. Interpolate in
		// the current interval rather than searching the whole map per hit.
		left, right := m[idx-1], m[idx]
		current := left.Target + scale(s-left.Source, right.Target-left.Target, right.Source-left.Source)
		h := Hit{s, current, current, "on_grid"}
		full := len(result)+len(m)-idx >= MaxPoints
		switch {
		case result[len(result)-1].Source == s:
			h.Status = "pinned"
		case !inside(current):
			h.Status = "outside"
		case full && strength != 0:
			// No further pins fit. Keep counting skipped hits without
			// calculating the nearest musical tick for each one.
			h.Status = "skipped"
			stats.Skipped++
		default:
			dest := g.nearest(meter, current, step)
			target := (current*int64(100-strength) + dest*int64(strength) + 50) / 100
			p := Point{s, target}
			switch {
			case strength == 0 && current != dest:
				h.Status = "unchanged"
			case full || !inside(target) || !valid(result[len(result)-1], p) || !valid(p, right):
				h.Status = "skipped"
				stats.Skipped++
			default:
				if target != current {
					h.Status = "moved"
					stats.Moved++
				}
				result = append(result, p)
			}
		}
		if i >= first && i < end {
			info = append(info, h)
		}
	}
	result = append(result, m[idx:]...)
	idx = 1
	for i := range info {
		s := info[i].Source
		for result[idx].Source <= s {
			idx++
		}
		left, right := result[idx-1], result[idx]
		info[i].Target = left.Target + scale(s-left.Source, right.Target-left.Target, right.Source-left.Source)
	}
	return result, info, stats, nil
}
