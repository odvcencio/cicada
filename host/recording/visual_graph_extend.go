package recording

import (
	"context"
	"fmt"
	"slices"

	"m31labs.dev/cicada/host/instrumentpack"
)

type GraphExpansion struct {
	KeyLow     *int  `json:"key_low,omitempty"`
	KeyHigh    *int  `json:"key_high,omitempty"`
	Velocities []int `json:"velocities,omitempty"`
}

type GraphExpansionPlan struct {
	Recordings int                 `json:"recordings"`
	Kept       int                 `json:"kept"`
	Added      []Zone              `json:"added,omitempty"`
	Splits     []GraphBandSplit    `json:"splits,omitempty"`
	LockedKeys []int               `json:"locked_keys,omitempty"`
	Skipped    []GraphSkippedLayer `json:"skipped_layers,omitempty"`
}

type GraphBandSplit struct {
	Zone   int    `json:"zone"`
	Keys   [2]int `json:"keys"`
	Before [2]int `json:"before"`
	After  [2]int `json:"after"`
}

type GraphSkippedLayer struct {
	Velocity int `json:"velocity"`
	Keys     int `json:"keys"`
}

// PlanVisualGraphExpansion calculates the changes without reading or writing PCM.
func PlanVisualGraphExpansion(dir string, source []byte, request GraphExpansion) (GraphExpansionPlan, error) {
	_, plan, err := planGraphExpansion(dir, source, request)
	return plan, err
}

// ExpandVisualGraphPack renders only the new, uniquely identified recordings.
// The returned draft can be auditioned and saved with the ordinary map actions.
func ExpandVisualGraphPack(ctx context.Context, dir string, source []byte, request GraphExpansion, render GraphSampleRenderer) ([]byte, GraphExpansionPlan, error) {
	m, plan, err := planGraphExpansion(dir, source, request)
	if err != nil || plan.Recordings == 0 {
		return source, plan, err
	}
	var split []int
	for _, s := range plan.Splits {
		if !slices.Contains(split, s.Zone) {
			split = append(split, s.Zone)
		}
	}
	next, _, err := renderGraphMap(ctx, dir, m, source, graphAssetIndexes(plan.Kept, len(m.Assets)), split, render)
	return next, plan, err
}

type graphExpansion struct {
	m             Manifest
	plan          GraphExpansionPlan
	originalZones int
	assets        map[string]Asset
	groups        [256]bool
	layers        map[[2]int]bool
}

func planGraphExpansion(dir string, source []byte, request GraphExpansion) (Manifest, GraphExpansionPlan, error) {
	pack, err := OpenVisualMap(dir, source)
	if err != nil {
		return Manifest{}, GraphExpansionPlan{}, err
	}
	m := pack.Manifest()
	if m.Recipe == nil {
		return Manifest{}, GraphExpansionPlan{}, fmt.Errorf("this soundpack has no graph recipe")
	}
	recipe := *m.Recipe
	from, to := recipe.KeyRange()
	low, high := from, to
	if request.KeyLow != nil {
		low = *request.KeyLow
	}
	if request.KeyHigh != nil {
		high = *request.KeyHigh
	}
	if low < 0 || low > from || high < to || high > 127 {
		return Manifest{}, GraphExpansionPlan{}, fmt.Errorf("choose MIDI bounds from 0 to 127 that contain the current range")
	}
	velocities := recipe.RecordedVelocities()
	var newVelocities []int
	if len(request.Velocities) > 8 {
		return Manifest{}, GraphExpansionPlan{}, fmt.Errorf("choose up to eight MIDI velocities")
	}
	for _, v := range request.Velocities {
		if v < 1 || v > 127 {
			return Manifest{}, GraphExpansionPlan{}, fmt.Errorf("choose MIDI velocities from 1 to 127")
		}
		if !slices.Contains(velocities, v) {
			velocities = append(velocities, v)
			newVelocities = append(newVelocities, v)
		}
	}
	if len(velocities) > 8 {
		return Manifest{}, GraphExpansionPlan{}, fmt.Errorf("a graph soundpack can have at most eight recorded velocities")
	}
	slices.Sort(velocities)
	slices.Sort(newVelocities)
	x := &instrumentpack.GraphExtension{KeyLow: low, KeyHigh: high}
	if recipe.Extension != nil {
		x.Roots = slices.Clone(recipe.Extension.Roots)
		x.Velocities = slices.Clone(recipe.Extension.Velocities)
	}
	recipe.Extension = x
	m.Recipe = &recipe
	p := graphExpansion{m: m, plan: GraphExpansionPlan{Kept: len(m.Assets)}, originalZones: len(m.Zones), assets: make(map[string]Asset), layers: make(map[[2]int]bool)}
	for _, a := range m.Assets {
		p.assets[a.ID] = a
	}
	var occupied [128]bool
	gain := 0.0
	for _, z := range m.Zones {
		p.groups[z.Group] = true
		if !z.Release {
			p.layers[[2]int{z.Group, z.Layer}] = true
		}
		for key := z.KeyLow; key <= z.KeyHigh; key++ {
			occupied[key] = true
		}
		if gain == 0 && z.Gain > 0 {
			gain = z.Gain
		}
	}
	if gain == 0 {
		gain = 1
	}
	for _, v := range newVelocities {
		covered, err := p.insertVelocity(v)
		if err != nil {
			return Manifest{}, GraphExpansionPlan{}, err
		}
		missed := 0
		for key := from; key <= to; key++ {
			if !covered[key] {
				missed++
			}
		}
		if missed > 0 {
			p.plan.Skipped = append(p.plan.Skipped, GraphSkippedLayer{Velocity: v, Keys: missed})
		}
	}
	// Anchor each extension on the adjacent saved endpoint. Keep a root at
	// an off-grid new endpoint, even if the user expands it again later.
	// Very wide original spacing needs closer roots on these one-sided edges.
	lowerStep, upperStep := min(recipe.KeyStep, graphPitchUp+1), min(recipe.KeyStep, graphPitchDown+1)
	var lower, upper []int
	for key := from - lowerStep; low < from; key -= lowerStep {
		lower = append(lower, max(low, key))
		if key <= low {
			break
		}
	}
	slices.Reverse(lower)
	for key := to + upperStep; high > to; key += upperStep {
		upper = append(upper, min(high, key))
		if key >= high {
			break
		}
	}
	if err := p.addKeys(lower, low, from-1, occupied, velocities, gain); err != nil {
		return Manifest{}, GraphExpansionPlan{}, err
	}
	if err := p.addKeys(upper, to+1, high, occupied, velocities, gain); err != nil {
		return Manifest{}, GraphExpansionPlan{}, err
	}
	p.plan.Recordings = len(p.m.Assets) - p.plan.Kept
	p.plan.Added = p.m.Zones[p.originalZones:]
	slices.Sort(x.Roots)
	slices.Sort(x.Velocities)
	if err := p.checkBounds(); err != nil {
		return Manifest{}, GraphExpansionPlan{}, err
	}
	return p.m, p.plan, nil
}

func (p *graphExpansion) addKeys(roots []int, low, high int, occupied [128]bool, velocities []int, gain float64) error {
	for i, root := range roots {
		from, to := graphBand(roots, i, low, high)
		for key := from; key <= to; {
			if occupied[key] {
				p.plan.LockedKeys = append(p.plan.LockedKeys, key)
				key++
				continue
			}
			end := key
			for end < to && !occupied[end+1] {
				end++
			}
			if root-key > graphPitchDown || end-root > graphPitchUp {
				return fmt.Errorf("root %s covers too many new keys at supported sample rates; extend over a shorter span", NoteName(root))
			}
			group, err := p.freeGroup()
			if err != nil {
				return err
			}
			for j, v := range velocities {
				bottom, top := graphBand(velocities, j, 1, 127)
				if err := p.addZone(Zone{Root: root, KeyLow: key, KeyHigh: end, Layer: v, VelocityLow: bottom,
					VelocityHigh: top, Count: 1, Group: group, Gain: gain, End: p.m.Recipe.Frames()}); err != nil {
					return err
				}
			}
			key = end + 1
		}
	}
	return nil
}

func (p *graphExpansion) insertVelocity(velocity int) ([128]bool, error) {
	var covered [128]bool
	for i, z := range p.m.Zones {
		if velocity < z.VelocityLow || velocity > z.VelocityHigh || velocity == z.Layer || !p.automatic(z) {
			continue
		}
		before := [2]int{z.VelocityLow, z.VelocityHigh}
		added := Zone{Root: z.Root, KeyLow: z.KeyLow, KeyHigh: z.KeyHigh, Layer: velocity, VelocityLow: z.VelocityLow,
			VelocityHigh: z.VelocityHigh, Count: 1, Gain: z.Gain, Group: z.Group, TuneCents: z.TuneCents, End: p.m.Recipe.Frames()}
		cut := (velocity + z.Layer) / 2
		if velocity < z.Layer {
			added.VelocityHigh, z.VelocityLow = cut, cut+1
		} else {
			z.VelocityHigh, added.VelocityLow = cut, cut+1
		}
		if p.layers[[2]int{added.Group, added.Layer}] {
			group, err := p.freeGroup()
			if err != nil {
				return covered, err
			}
			added.Group = group
		}
		z.GraphBounds = graphBounds(z)
		p.m.Zones[i] = z
		if i < p.originalZones {
			p.plan.Splits = append(p.plan.Splits, GraphBandSplit{i, [2]int{z.KeyLow, z.KeyHigh}, before, [2]int{z.VelocityLow, z.VelocityHigh}})
		}
		if err := p.addZone(added); err != nil {
			return covered, err
		}
		for key := z.KeyLow; key <= z.KeyHigh; key++ {
			covered[key] = true
		}
	}
	return covered, nil
}

func (p *graphExpansion) automatic(z Zone) bool {
	g := p.assets[z.Asset].Generated
	if g == nil || z.Root != g.Note || z.Layer != g.Velocity || z.Count != 1 || z.Release || z.OneShot || z.ChokeGroup != 0 || z.Gain <= 0 {
		return false
	}
	if z.GraphBounds != nil {
		return *z.GraphBounds == *graphBounds(z)
	}
	r := p.m.Recipe
	roots := r.Roots()
	key, velocity := slices.Index(roots, z.Root), slices.Index(r.Velocities, z.Layer)
	if key < 0 || velocity < 0 {
		return false
	}
	low, high := graphBand(roots, key, r.KeyLow, r.KeyHigh)
	bottom, top := graphBand(r.Velocities, velocity, 1, 127)
	return z.KeyLow == low && z.KeyHigh == high && z.VelocityLow == bottom && z.VelocityHigh == top
}

func graphBounds(z Zone) *instrumentpack.GraphBounds {
	return &instrumentpack.GraphBounds{KeyLow: z.KeyLow, KeyHigh: z.KeyHigh, VelocityLow: z.VelocityLow, VelocityHigh: z.VelocityHigh}
}

func (p *graphExpansion) freeGroup() (int, error) {
	for i, used := range p.groups {
		if !used {
			p.groups[i] = true
			return i, nil
		}
	}
	return 0, fmt.Errorf("all 256 zone groups are in use")
}

func (p *graphExpansion) addZone(z Zone) error {
	z.Asset = graphSlotID(z.Root, z.Layer)
	z.GraphBounds = graphBounds(z)
	if old, found := p.assets[z.Asset]; found {
		if old.Generated == nil || old.Generated.Note != z.Root || old.Generated.Velocity != z.Layer {
			return fmt.Errorf("sample ID %q is already in use by a different recording", z.Asset)
		}
	} else {
		a := Asset{ID: z.Asset, Frames: p.m.Recipe.Frames(), Rate: instrumentpack.GraphSampleRate, Channels: 2,
			Generated: &instrumentpack.GraphSample{Note: z.Root, Velocity: z.Layer}}
		p.assets[a.ID] = a
		p.m.Assets = append(p.m.Assets, a)
	}
	p.layers[[2]int{z.Group, z.Layer}] = true
	p.m.Zones = append(p.m.Zones, z)
	r, x := p.m.Recipe, p.m.Recipe.Extension
	if (z.Root < r.KeyLow || z.Root > r.KeyHigh) && !slices.Contains(x.Roots, z.Root) {
		x.Roots = append(x.Roots, z.Root)
	}
	if !slices.Contains(r.Velocities, z.Layer) && !slices.Contains(x.Velocities, z.Layer) {
		x.Velocities = append(x.Velocities, z.Layer)
	}
	return nil
}

func (p *graphExpansion) checkBounds() error {
	if len(p.m.Assets) > 4096 || len(p.m.Zones) > 4096 {
		return fmt.Errorf("the expanded map exceeds 4096 recordings or zones")
	}
	var pcm int64
	var generated int
	for _, a := range p.m.Assets {
		pcm += int64(a.Frames) * int64(a.Channels) * 4
		if a.Generated != nil {
			generated++
		}
	}
	if generated > instrumentpack.GraphRenderSlots || pcm > instrumentpack.MaxPCMBytes {
		return fmt.Errorf("the expanded soundpack would exceed %d generated recordings or 256 MiB decoded PCM; choose fewer keys or velocities", instrumentpack.GraphRenderSlots)
	}
	return p.m.Recipe.Validate()
}
