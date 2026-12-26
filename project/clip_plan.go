package project

import (
	"fmt"
	"math"
)

// MaxClipTable is the most entries the engine's clip table holds.
const MaxClipTable = 65535

// PlannedClip is one entry of the engine's clip table.
//
// Entries 0 to n-1 are the project's declared clips, in order. A placement
// whose gain or offset differs from its clip's own adds one more entry, in
// placement order, shared by every placement with the same clip, gain and
// offset. A project that uses neither has exactly its declared clips.
//
// For a clip that plays forwards, StartFrame and EndFrame are the source
// region the entry plays. For a reversed clip (Reverse true) they are the
// geometry of the reversed copy of the clip's region: StartFrame is the offset
// into that copy and EndFrame is the region length. A host that builds the
// copy (host/schedule) points Asset at it and takes the region from
// RegionStart.
type PlannedClip struct {
	Clip                      string // declared clip name
	Asset                     string // declared asset name
	StartFrame, EndFrame      int64
	FadeInFrames              int64
	FadeOutFrames             int64
	GainDB                    float64
	FadeInShape, FadeOutShape uint8 // 0 linear, 1 power, 2 smooth
	Reverse                   bool
	RegionStart               int64 // first source frame of the clip's region
	Derived                   bool  // added for a placement's gain or offset
}

// UsesClipSettings names the first clip or placement field of p that only the
// clip plan carries, or "" when p uses none of them. Hosts that build clips
// without the plan refuse a project for which it is not empty.
func UsesClipSettings(p *Project) string {
	for _, c := range p.Clips {
		switch {
		case c.Warp != "":
			return "warp of clip " + c.Name
		case c.FadeInShape != "":
			return "fade_in_shape of clip " + c.Name
		case c.FadeOutShape != "":
			return "fade_out_shape of clip " + c.Name
		case c.Reverse:
			return "reverse of clip " + c.Name
		}
	}
	for _, v := range arrangementPlacements(p) {
		switch {
		case v.GainDB != nil:
			return "gain of placement " + v.ID
		case v.OffsetFrames != 0:
			return "offset of placement " + v.ID
		}
	}
	return ""
}

func clipShapeIndex(shape string) uint8 {
	switch shape {
	case "power":
		return 1
	case "smooth":
		return 2
	}
	return 0
}

// ClipPlan returns the engine's clip table for p.
func ClipPlan(p *Project) ([]PlannedClip, error) {
	plan, _, err := clipPlan(p)
	return plan, err
}

// PlacementClips returns, for each placement of the arrangement in source
// order, the index of its entry in ClipPlan. A placement on a pattern track
// has the value 0 and no clip.
func PlacementClips(p *Project) ([]uint16, error) {
	_, byPlacement, err := clipPlan(p)
	return byPlacement, err
}

func clipPlan(p *Project) ([]PlannedClip, []uint16, error) {
	plan := make([]PlannedClip, 0, len(p.Clips))
	declared := make(map[string]int, len(p.Clips))
	for i, c := range p.Clips {
		declared[c.Name] = i
		entry := PlannedClip{
			Clip: c.Name, Asset: c.Asset,
			StartFrame: c.StartFrame, EndFrame: c.EndFrame,
			FadeInFrames: c.FadeInFrames, FadeOutFrames: c.FadeOutFrames,
			GainDB:      c.GainDB,
			FadeInShape: clipShapeIndex(c.FadeInShape), FadeOutShape: clipShapeIndex(c.FadeOutShape),
			Reverse: c.Reverse, RegionStart: c.StartFrame,
		}
		if c.Warp != "" {
			// The schedule prepares the warped region (including reversal)
			// once and shares it across derived placement offsets.
			entry.Reverse = false
			entry.StartFrame, entry.EndFrame = 0, c.PlaybackFrames()
		} else if c.Reverse {
			entry.StartFrame, entry.EndFrame = 0, c.EndFrame-c.StartFrame
		}
		plan = append(plan, entry)
	}
	placements := arrangementPlacements(p)
	byPlacement := make([]uint16, len(placements))
	type derivedKey struct {
		clip   int
		gain   uint64
		offset int64
	}
	derived := map[derivedKey]int{}
	for i, v := range placements {
		index, ok := declared[v.Content]
		if !ok {
			continue // a pattern placement
		}
		gain := 0.0
		if v.GainDB != nil {
			gain = *v.GainDB
		}
		if gain == 0 && v.OffsetFrames == 0 {
			byPlacement[i] = uint16(index)
			continue
		}
		key := derivedKey{index, math.Float64bits(gain), v.OffsetFrames}
		at, seen := derived[key]
		if !seen {
			c := p.Clips[index]
			entry := plan[index]
			entry.Derived = true
			entry.GainDB = float64(c.GainDB + gain)
			if v.OffsetFrames > 0 {
				// The placement starts after the clip's fade-in.
				entry.FadeInFrames = 0
				if c.Reverse || c.Warp != "" {
					entry.StartFrame = v.OffsetFrames
				} else {
					entry.StartFrame = c.StartFrame + v.OffsetFrames
				}
				entry.FadeOutFrames = min(entry.FadeOutFrames, entry.EndFrame-entry.StartFrame)
			}
			at = len(plan)
			if at >= MaxClipTable {
				return nil, nil, fmt.Errorf("CICADA-LIMIT: the clip table holds at most %d entries: the declared clips and each distinct clip, gain and offset of a placement; this project needs more", MaxClipTable)
			}
			plan = append(plan, entry)
			derived[key] = at
		}
		byPlacement[i] = uint16(at)
	}
	if len(plan) > MaxClipTable {
		return nil, nil, fmt.Errorf("CICADA-LIMIT: the clip table holds at most %d entries; this project declares %d clips", MaxClipTable, len(plan))
	}
	return plan, byPlacement, nil
}
