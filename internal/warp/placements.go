package warp

import "fmt"

// AlignedPlacements resolves one occurrence of a saved group in clip
// order. Match the selected occurrence by name. For each other microphone
// require a unique placement at the same song tick and playback offset.
// The editor and the project API have different placement representations.
func AlignedPlacements[T any](clips []string, selected string, placements []T, fields func(*T) (id, clip string, tick, offset int64)) ([]*T, error) {
	if len(clips) < 2 || selected == "" {
		return nil, fmt.Errorf("select a placement of a phase-locked group")
	}
	byClip := make(map[string]int, len(clips))
	for i, name := range clips {
		byClip[name] = i
	}
	out := make([]*T, len(clips))
	var primary string
	var start, skip int64
	for i := range placements {
		id, clip, at, offset := fields(&placements[i])
		if id != selected {
			continue
		}
		if j, ok := byClip[clip]; ok {
			primary, start, skip = clip, at, offset
			out[j] = &placements[i]
		}
		break
	}
	if primary == "" {
		return nil, fmt.Errorf("placement %q does not play a member of the warp group", selected)
	}
	for i := range placements {
		_, clip, at, offset := fields(&placements[i])
		if clip == primary || at != start || offset != skip {
			continue
		}
		j, ok := byClip[clip]
		if !ok {
			continue
		}
		if out[j] != nil {
			return nil, fmt.Errorf("more than one placement of %s aligns with %s", clip, selected)
		}
		out[j] = &placements[i]
	}
	for i, p := range out {
		if p == nil {
			return nil, fmt.Errorf("no placement of %s has the start and offset of %s", clips[i], selected)
		}
	}
	return out, nil
}
