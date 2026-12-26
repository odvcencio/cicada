package edit

import (
	"fmt"

	"m31labs.dev/cicada/kernel/limits"
	"m31labs.dev/cicada/notation"
)

// WarpMember is a recording selected for phase-locked editing. Placement
// is set only for an independent copy. The score owns both pointers.
type WarpMember struct {
	Clip      *notation.Clip
	Placement *notation.Placement
}

func (m WarpMember) Name() string {
	if m.Placement != nil {
		return m.Placement.Name
	}
	return m.Clip.Name
}

type warpIndex struct {
	clips      map[string]*notation.Clip
	placements map[string]*notation.Placement
	rates      map[string]int
	local      bool
}

func indexWarps(s *notation.Score, local bool) warpIndex {
	v := warpIndex{clips: make(map[string]*notation.Clip, len(s.Clips)), rates: make(map[string]int, len(s.Assets)), local: local}
	for i := range s.Clips {
		v.clips[s.Clips[i].Name] = &s.Clips[i]
	}
	for _, a := range s.Assets {
		v.rates[a.Name] = a.RateHz
	}
	if local && s.Arrange != nil {
		v.placements = make(map[string]*notation.Placement, len(s.Arrange.Placements))
		for i := range s.Arrange.Placements {
			v.placements[s.Arrange.Placements[i].Name] = &s.Arrange.Placements[i]
		}
	}
	return v
}

func (v warpIndex) lookup(name string) (WarpMember, error) {
	if !v.local {
		c := v.clips[name]
		if c == nil {
			return WarpMember{}, fmt.Errorf("unknown clip %q", name)
		}
		return WarpMember{Clip: c}, nil
	}
	p := v.placements[name]
	if p == nil {
		return WarpMember{}, fmt.Errorf("unknown placement %q", name)
	}
	c := v.clips[p.Content]
	if c == nil {
		return WarpMember{}, fmt.Errorf("placement %s does not play an audio clip", name)
	}
	return WarpMember{c, p}, nil
}

func (v warpIndex) compatible(a, b WarpMember) error {
	x, y := a.Clip, b.Clip
	switch {
	case x.WarpGuide != "" || y.WarpGuide != "":
		return fmt.Errorf("unlink the existing warp group before changing its members")
	case x.EndFrame-x.StartFrame != y.EndFrame-y.StartFrame:
		return fmt.Errorf("%s needs the same trimmed length as %s", y.Name, x.Name)
	case x.Reverse != y.Reverse:
		return fmt.Errorf("%s needs the same playback direction as %s", y.Name, x.Name)
	case v.rates[x.Asset] != v.rates[y.Asset]:
		return fmt.Errorf("%s needs the same sample rate as %s", y.Name, x.Name)
	case y.Warp != "" && y.Warp != x.Warp:
		return fmt.Errorf("%s has a different timing map, reset it before linking", y.Name)
	case v.local && (a.Placement.AtTick != b.Placement.AtTick || a.Placement.OffsetFrames != b.Placement.OffsetFrames):
		return fmt.Errorf("placements %s and %s need the same start and offset", a.Name(), b.Name())
	}
	return nil
}

// WarpCandidates lists selectable clips or aligned placements. Use the same
// admission test for the picker, agent discovery and the eventual edit.
func WarpCandidates(s *notation.Score, entity EntityID) []WarpMember {
	local := entity.Kind() == KindPlacement
	v := indexWarps(s, local)
	primary, err := v.lookup(entity.Name())
	if err != nil || primary.Clip.WarpGuide != "" {
		return nil
	}
	var out []WarpMember
	add := func(other WarpMember) {
		if other.Name() != primary.Name() && v.compatible(primary, other) == nil {
			out = append(out, other)
		}
	}
	if local {
		for i := range s.Arrange.Placements {
			p := &s.Arrange.Placements[i]
			if c := v.clips[p.Content]; c != nil {
				add(WarpMember{c, p})
			}
		}
	} else {
		for i := range s.Clips {
			add(WarpMember{Clip: &s.Clips[i]})
		}
	}
	return out
}

// ResolveWarpMembers expands an existing group or links the named peers.
// The first result guides the search, even when editing a follower.
func ResolveWarpMembers(s *notation.Score, entity EntityID, links []string) ([]WarpMember, error) {
	if _, err := ParseEntityID(string(entity)); err != nil {
		return nil, entityError(err)
	}
	local := entity.Kind() == KindPlacement
	if !local && entity.Kind() != KindClip {
		return nil, refuse("invalid_value", "entity", "warpclip needs a clip or audio placement entity")
	}
	if len(links) >= limits.NativeMaxTracks {
		return nil, refuse("invalid_value", "link", "select at most %d tracks including the guide", limits.NativeMaxTracks)
	}
	v := indexWarps(s, local)
	primary, err := v.lookup(entity.Name())
	if err != nil {
		return nil, refuse("invalid_value", "entity", "%s", err)
	}
	if guide := primary.Clip.WarpGuide; guide != "" {
		if local || len(links) > 0 {
			return nil, refuse("invalid_value", "link", "edit clip:%s for the group or unlink it first", guide)
		}
		c := v.clips[guide]
		if c == nil || c.WarpGuide != guide {
			return nil, refuse("invalid_value", "entity", "missing warp guide %s", guide)
		}
		out := []WarpMember{{Clip: c}}
		for i := range s.Clips {
			other := &s.Clips[i]
			if other.Name != guide && other.WarpGuide == guide {
				out = append(out, WarpMember{Clip: other})
			}
		}
		return out, nil
	}
	out := []WarpMember{primary}
	seen := map[string]bool{primary.Name(): true}
	for _, name := range links {
		if seen[name] {
			return nil, refuse("invalid_value", "link", "select %s only once", name)
		}
		member, err := v.lookup(name)
		if err != nil {
			return nil, refuse("invalid_value", "link", "%s", err)
		}
		if err := v.compatible(primary, member); err != nil {
			return nil, refuse("invalid_value", "link", "%s", err)
		}
		out = append(out, member)
		seen[name] = true
	}
	// A silent guide can hand the search to a tied pair of followers.
	// Match the saved score order even if the user picked the pair in
	// reverse order. Independent copies are appended in selection order.
	if !local && len(out) > 2 {
		out = out[:1]
		for i := range s.Clips {
			c := &s.Clips[i]
			if c != primary.Clip && seen[c.Name] {
				out = append(out, WarpMember{Clip: c})
			}
		}
	}
	return out, nil
}
