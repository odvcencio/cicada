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
	if len(m) < 2 || !g.Valid() || strength < 0 || strength > 100 {
		return nil, nil, fmt.Errorf("use a valid tempo map and strength from 0 to 100")
	}
	meter := g.meterMap()
	step, err := gridStep(meter, division)
	if err != nil {
		return nil, nil, err
	}
	result := Map{{}}
	info := make([]Hit, 0, len(hits))
	idx := 1
	valid := func(a, b Point) bool {
		s, t := b.Source-a.Source, b.Target-a.Target
		return s > 0 && 2*t >= s && t <= 2*s
	}
	for i, s := range hits {
		if s < 0 || s >= m[len(m)-1].Source || i > 0 && s <= hits[i-1] {
			return nil, nil, fmt.Errorf("unordered attacks outside region")
		}
		for m[idx].Source <= s {
			result = append(result, m[idx])
			idx++
		}
		current := m.Frame(s)
		h := Hit{s, current, current, "on_grid"}
		dest := g.nearest(meter, current, step)
		target := (current*int64(100-strength) + dest*int64(strength) + 50) / 100
		point := Point{s, target}
		switch {
		case result[len(result)-1].Source == s:
			h.Status = "pinned"
		case !g.contains(current):
			h.Status = "outside"
		case strength == 0 && current != dest:
			h.Status = "unchanged"
		case !g.contains(target) || !valid(result[len(result)-1], point) || !valid(point, m[idx]) || len(result)+len(m)-idx >= MaxPoints:
			h.Status = "skipped"
		default:
			if target != current {
				h.Status = "moved"
			}
			result = append(result, point)
		}
		info = append(info, h)
	}
	result = append(result, m[idx:]...)
	for i := range info {
		info[i].Target = result.Frame(info[i].Source)
	}
	return result, info, nil
}
