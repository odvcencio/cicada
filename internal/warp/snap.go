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
func (m Map) Snap(hits []int64, rate, tempoMilli, division, strength int) (Map, []Hit, error) {
	if len(m) < 2 || rate < 8000 || rate > 192000 || tempoMilli < 1000 || tempoMilli > 1000000 || strength < 0 || strength > 100 || division < 1 || division > 32 || division&(division-1) != 0 {
		return nil, nil, fmt.Errorf("choose a grid from 1/1 to 1/32 and strength from 0 to 100")
	}
	num, den := int64(rate)*240000, int64(tempoMilli)*int64(division)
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
		beat := (current*den + num/2) / num
		dest := (beat*num + den/2) / den
		target := (current*int64(100-strength) + dest*int64(strength) + 50) / 100
		point := Point{s, target}
		switch {
		case result[len(result)-1].Source == s:
			h.Status = "pinned"
		case !valid(result[len(result)-1], point) || !valid(point, m[idx]) || len(result)+len(m)-idx >= MaxPoints:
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
