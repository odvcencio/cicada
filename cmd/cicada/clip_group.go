package main

import (
	"fmt"
	"slices"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/sampleasset"
	"m31labs.dev/cicada/project"
)

// Analysis and dry previews must open the same microphones, in the same
// order, as the saved score. The selected clip can be a follower.
type clipSelection struct {
	entity edits.EntityID
	names  []string
	inputs []sampleasset.WarpInput
}

func (src inspectedClip) selectGroup(placement string, independent bool, link []string) (clipSelection, error) {
	entity := edits.EntityID("clip:" + src.clip.Name)
	if independent {
		if placement == "" {
			return clipSelection{}, fmt.Errorf("independent timing needs a placement")
		}
		entity = edits.EntityID("placement:" + placement)
	}
	members, err := edits.ResolveWarpMembers(src.inspection.score, entity, link)
	if err != nil {
		return clipSelection{}, err
	}
	if independent && members[0].Clip.Name != src.clip.Name {
		return clipSelection{}, fmt.Errorf("placement %s does not play clip %s", placement, src.clip.Name)
	}
	sel := clipSelection{entity: entity}
	if len(members) == 1 {
		sel.inputs = []sampleasset.WarpInput{{Asset: src.asset, Clip: src.clip}}
		return sel, nil
	}
	assets := make(map[string]project.Asset)
	clips := make(map[string]project.Clip)
	for _, a := range src.inspection.semantic.Assets {
		assets[a.Name] = a
	}
	for _, c := range src.inspection.semantic.Clips {
		clips[c.Name] = c
	}
	for _, member := range members {
		c := clips[member.Clip.Name]
		sel.inputs = append(sel.inputs, sampleasset.WarpInput{Clip: c, Asset: assets[c.Asset]})
		sel.names = append(sel.names, member.Name())
	}
	return sel, nil
}

func (s clipSelection) solo(name string) (int, error) {
	if name == "" {
		name = s.entity.Name()
	}
	if len(s.names) == 0 && name == s.entity.Name() {
		return 0, nil
	}
	i := slices.Index(s.names, name)
	if i < 0 {
		return 0, fmt.Errorf("choose a solo recording in the warp group, got %q", name)
	}
	return i, nil
}

func (src inspectedClip) linkable(entity edits.EntityID) []string {
	var out []string
	for _, candidate := range edits.WarpCandidates(src.inspection.score, entity) {
		out = append(out, candidate.Name())
	}
	return out
}

func clipLinks(value string) []string {
	names := strings.Split(value, ",")
	for i := range names {
		names[i] = strings.TrimSpace(names[i])
	}
	return names
}
