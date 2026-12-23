package project

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/notation"
)

// PresetPairing lists local presets that can supply endpoints on one track.
type PresetPairing struct {
	Track string   `json:"track"`
	Kind  string   `json:"instrument"`
	Names []string `json:"presets"`
}

func PresetPairings(p *Project, score *notation.Score) []PresetPairing {
	out := []PresetPairing{}
	for _, t := range p.Tracks {
		row := PresetPairing{Track: t.ID, Kind: t.Kind}
		for _, preset := range score.Presets {
			if strings.TrimPrefix(preset.Target, "builtin.") == t.Kind {
				row.Names = append(row.Names, preset.Name)
			}
		}
		if len(row.Names) >= 2 {
			out = append(out, row)
		}
	}
	return out
}

type MorphPlan struct {
	Macro    string            `json:"macro"`
	Fragment string            `json:"fragment"`
	Skipped  map[string]string `json:"skipped"`
	Source   string            `json:"-"`
}

// PlanMorph captures two presets as ordinary score mappings. The declarations
// stay editable and independent of future changes to either preset.
func PlanMorph(p *Project, score *notation.Score, source, track, a, b, name string, position, smoothMS float64) (MorphPlan, error) {
	plan := MorphPlan{Macro: name, Skipped: map[string]string{}}
	if score.Version < 2 {
		return plan, fmt.Errorf("live macros require cicada 2")
	}
	if !validID(name) || strings.Contains(name, ".") || position < 0 || position > 1 || math.IsNaN(position) || smoothMS < 0 || smoothMS > 10000 || math.IsNaN(smoothMS) {
		return plan, fmt.Errorf("choose a macro identifier, a position from 0 to 1 and smoothing from 0 to 10000 ms")
	}
	macro := LiveMacro{Name: name, Default: position, SmoothMS: smoothMS}
	var live Live
	if p.Live != nil {
		live = *p.Live
	}
	if len(live.Macros) >= 16 {
		return plan, fmt.Errorf("the score already has 16 macros")
	}
	count := 0
	mapped := map[string]bool{}
	for _, m := range live.Macros {
		if m.Name == name {
			return plan, fmt.Errorf("macro %s already exists", name)
		}
		for _, r := range m.Mappings() {
			mapped[r.Target] = true
			count++
		}
	}
	if track != "" || a != "" || b != "" {
		if a == b || !slices.ContainsFunc(PresetPairings(p, score), func(pair PresetPairing) bool {
			return pair.Track == track && slices.Contains(pair.Names, a) && slices.Contains(pair.Names, b)
		}) {
			return plan, fmt.Errorf("choose two distinct local presets for track %s", track)
		}
		values := map[string][2]string{}
		for _, preset := range score.Presets {
			if preset.Name != a && preset.Name != b {
				continue
			}
			for _, param := range preset.Params {
				path := track + "." + param.Name
				if param.Target != "" {
					plan.Skipped[path+"."+param.Target] = "routing"
					continue
				}
				pair := values[path]
				if preset.Name == a {
					pair[0] = param.Value
				} else {
					pair[1] = param.Value
				}
				values[path] = pair
			}
		}
		var paths []string
		for path := range values {
			paths = append(paths, path)
		}
		slices.Sort(paths)
		for _, path := range paths {
			pair := values[path]
			r, err := ResolveParameterPath(p, path)
			switch {
			case pair[0] == "" || pair[1] == "":
				plan.Skipped[path] = "missing endpoint"
				continue
			case err != nil || !r.Descriptor.Live || r.Descriptor.Curve == "toggle" || kernel.IsInteger(r.ID):
				plan.Skipped[path] = "not a continuous live control"
				continue
			case mapped[path]:
				plan.Skipped[path] = "already mapped"
				continue
			}
			_, e1 := paramdefs.ValidateLiteral(r.Descriptor, pair[0])
			_, e2 := paramdefs.ValidateLiteral(r.Descriptor, pair[1])
			if e1 != nil || e2 != nil {
				plan.Skipped[path] = "incompatible units or range"
				continue
			}
			left, _ := projectValue(pair[0])
			right, _ := projectValue(pair[1])
			if left.Number == nil || right.Number == nil {
				plan.Skipped[path] = "not numeric"
				continue
			}
			start, end := *left.Number, *right.Number
			if float32(start) == float32(end) {
				plan.Skipped[path] = "unchanged"
				continue
			}
			dest := LiveMacroMapping{Target: path, Min: left, Max: right}
			if r.Descriptor.Curve == "log" && start > 0 && end > 0 {
				dest.Curve = "exp"
			}
			if macro.Mapping == nil {
				macro.Mapping = &dest
			} else {
				macro.AdditionalMappings = append(macro.AdditionalMappings, dest)
			}
			count++
		}
		if macro.Mapping == nil {
			return plan, fmt.Errorf("no differing continuous controls are available on %s", track)
		}
		if count > 16 {
			return plan, fmt.Errorf("the morph would exceed 16 score mappings")
		}
	}
	live.Macros = append(slices.Clone(live.Macros), macro)
	q := *p
	q.Live = &live
	if err := validateMappedMacrosProject(&q); err != nil {
		return plan, err
	}
	block := liveSource(&Live{Macros: []LiveMacro{macro}})
	plan.Fragment = strings.TrimSuffix(strings.TrimPrefix(block, "live {\n"), "}")
	if score.Live == nil {
		plan.Source = source + "\n" + block + "\n"
	} else {
		// Splice at the parser's actual declaration. Comments, formatting and
		// declarations outside this block survive byte for byte.
		pos := score.Live.Position
		lines := strings.SplitAfter(source, "\n")
		if pos.Line < 1 || pos.Line > len(lines) || pos.Column < 1 || pos.Column > len([]rune(lines[pos.Line-1])) {
			return plan, fmt.Errorf("cannot locate the live block")
		}
		start := len(strings.Join(lines[:pos.Line-1], "")) + len(string([]rune(lines[pos.Line-1])[:pos.Column-1]))
		rest := strings.TrimLeft(strings.TrimPrefix(source[start:], "live"), " \r\t\n")
		if !strings.HasPrefix(rest, "{") {
			return plan, fmt.Errorf("cannot locate the opening brace of the live block")
		}
		at := len(source) - len(rest) + 1
		plan.Source = source[:at] + "\n" + plan.Fragment + source[at:]
	}
	return plan, nil
}
