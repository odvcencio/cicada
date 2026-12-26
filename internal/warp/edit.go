package warp

import (
	"cmp"
	"fmt"
	"slices"
)

// Pin inserts or moves an interior point. A drag stops at the closest legal
// position between its neighbors. Release removes only that marker.
func (m Map) Pin(source, target int64, release bool) (Map, error) {
	if len(m) < 2 || source <= 0 || source >= m[len(m)-1].Source {
		return nil, fmt.Errorf("choose a frame inside the clip")
	}
	i, found := slices.BinarySearchFunc(m, source, func(p Point, n int64) int {
		return cmp.Compare(p.Source, n)
	})
	out := slices.Clone(m)
	if found {
		out = slices.Delete(out, i, i+1)
	}
	if release {
		return out, nil
	}
	if len(out) == MaxPoints {
		return nil, fmt.Errorf("release a pin before adding another")
	}
	a, b := out[i-1], out[i]
	lo, hi := a.Target+1, b.Target-1
	if lo > hi {
		return nil, fmt.Errorf("no room between adjacent pins")
	}
	return slices.Insert(out, i, Point{source, max(lo, min(hi, target))}), nil
}

// Fit changes the duration of a map proportionally, preserving source anchors.
// Reject an impossible stretch before changing any point.
func (m Map) Fit(frames int64) (Map, error) {
	if !m.ordered() || frames <= 0 || frames > MaxFrames {
		return nil, fmt.Errorf("choose a length between 1 and %d playback frames", MaxFrames)
	}
	out := slices.Clone(m)
	for i, p := range m {
		out[i].Target = scale(p.Target, frames, m.Duration())
		if i > 0 && out[i].Target <= out[i-1].Target {
			return nil, fmt.Errorf("warp marker %d needs increasing source:target frames inside the clip", i)
		}
	}
	return out, nil
}
