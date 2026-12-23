package render

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// LiveOptionError reports an invalid --macro or --state selection against a
// score's live block.
type LiveOptionError struct {
	Code    string
	Message string
	Valid   []string
}

func (e *LiveOptionError) Error() string { return e.Message }

// A grouped mapping or a nonzero mapped default defines a sound even
// without a performance override. Preserve the direct mix of older scores
// with just one arrow per name, including after a project round trip.
func hasMacroSound(score *notation.Score) bool {
	if score == nil || score.Live == nil {
		return false
	}
	for _, lane := range score.Automation {
		for _, m := range score.Live.Macros {
			if lane.Path == project.MacroPath(m.Name) {
				return true
			}
		}
	}
	seen := map[string]bool{}
	for _, m := range score.Live.Macros {
		if m.Target != "" && seen[m.Name] {
			return true
		}
		if m.Target != "" || m.Value != 0 {
			seen[m.Name] = true
		}
	}
	return false
}

// ResolveLiveProject validates macro and state overrides against p.Live,
// pins any selected state onto p.Song so it holds steady from bar 1, and
// returns the kernel setup commands that settle macros and macro layer masks at
// frame 0 with no ramp-in. Without overrides only mapped sound parameters
// need their initial values. The full arrangement stays audible.
func ResolveLiveProject(p *project.Project, macros map[string]float64, state string) ([]cmd.Command, error) {
	if len(macros) == 0 && state == "" {
		var defaults []cmd.Command
		if p != nil && p.Live != nil {
			for i, m := range p.Live.Macros {
				if m.Mapping != nil && m.Default != 0 {
					defaults = append(defaults, cmd.Command{Op: cmd.OpDefineMacro, Track: 255, Index: uint16(i), Arg0: math.Float32bits(float32(m.Default))})
				}
			}
		}
		return defaults, nil
	}
	if p == nil || p.Live == nil {
		return nil, &LiveOptionError{
			Code:    "no_live_block",
			Message: "score has no live block",
		}
	}
	if state != "" {
		if p.Arrange != nil {
			return nil, &LiveOptionError{
				Code:    "state_requires_scenes",
				Message: "--state requires a scene-based song (this score uses an arrangement)",
			}
		}
		var targetScene string
		validStates := make([]string, 0, len(p.Live.States))
		for _, item := range p.Live.States {
			validStates = append(validStates, item.Name)
			if item.Name == state {
				targetScene = item.Scene
			}
		}
		if targetScene == "" {
			sort.Strings(validStates)
			msg := fmt.Sprintf("unknown live state %q", state)
			if len(validStates) > 0 {
				msg += fmt.Sprintf(" (valid states: %s)", strings.Join(validStates, ", "))
			} else {
				msg += " (score declares no live states)"
			}
			return nil, &LiveOptionError{Code: "unknown_state", Message: msg, Valid: validStates}
		}
		totalBars := 0
		for _, entry := range p.Song {
			totalBars += int(entry.Bars)
		}
		if totalBars < 1 {
			totalBars = 1
		}
		p.Song = []project.SongEntry{{Scene: targetScene, Bars: uint16(min(totalBars, 65535))}}
	}

	settled := make(map[string]float64, len(p.Live.Macros))
	validMacros := make([]string, 0, len(p.Live.Macros))
	for _, macro := range p.Live.Macros {
		settled[macro.Name] = macro.Default
		validMacros = append(validMacros, macro.Name)
	}
	sort.Strings(validMacros)

	overrideKeys := make([]string, 0, len(macros))
	for name := range macros {
		overrideKeys = append(overrideKeys, name)
	}
	sort.Strings(overrideKeys)
	for _, name := range overrideKeys {
		val := macros[name]
		if _, ok := settled[name]; !ok {
			msg := fmt.Sprintf("unknown live macro %q", name)
			if len(validMacros) > 0 {
				msg += fmt.Sprintf(" (valid macros: %s)", strings.Join(validMacros, ", "))
			} else {
				msg += " (score declares no live macros)"
			}
			return nil, &LiveOptionError{Code: "unknown_macro", Message: msg, Valid: validMacros}
		}
		if math.IsNaN(val) || math.IsInf(val, 0) || val < 0 || val > 1 {
			return nil, &LiveOptionError{
				Code:    "macro_out_of_range",
				Message: fmt.Sprintf("macro %q value %v must be between 0 and 1", name, val),
			}
		}
		settled[name] = val
	}

	var commands []cmd.Command
	for i, macro := range p.Live.Macros {
		commands = append(commands, cmd.Command{
			Op:    cmd.OpDefineMacro,
			Track: 255,
			Index: uint16(i),
			Arg0:  math.Float32bits(float32(settled[macro.Name])),
		})
	}
	if len(p.Live.Layers) > 0 {
		trackIndex := make(map[string]int, len(p.Tracks))
		for i, track := range p.Tracks {
			trackIndex[track.ID] = i
		}
		var mask uint64
		if len(p.Tracks) >= 64 {
			mask = ^uint64(0)
		} else {
			mask = (uint64(1) << len(p.Tracks)) - 1
		}
		for _, layers := range p.Live.Layers {
			val := uint8(math.Round(settled[layers.Macro] * 255))
			for _, rule := range layers.Rules {
				thresh := uint8(math.Round(rule.Threshold * 255))
				if thresh > val {
					if ti, ok := trackIndex[rule.Track]; ok && ti < 64 {
						mask &^= uint64(1) << ti
					}
				}
			}
		}
		// Arg0 = 0 (zero thresholds) holds level 0 steady across all bars so
		// conductor.processBarBoundary applies the settled mask from frame 0
		// without ramping across bars.
		commands = append(commands, cmd.Command{Op: cmd.OpSetLayers, Track: 255, Index: 0, Arg0: 0, Arg1: 1})
		for chunk := 0; chunk < (len(p.Tracks)+15)/16; chunk++ {
			part := uint16(mask >> uint(chunk*16))
			packed := uint32(part) | uint32(part)<<16
			commands = append(commands, cmd.Command{
				Op:    cmd.OpSetLayerMasks,
				Track: 255,
				Index: uint16(chunk) << 4,
				Arg0:  packed,
				Arg1:  packed,
			})
		}
	}
	return commands, nil
}

func canonicalMacrosKey(macros map[string]float64) string {
	if len(macros) == 0 {
		return ""
	}
	keys := make([]string, 0, len(macros))
	for k := range macros {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%s=%g", k, macros[k])
	}
	return b.String()
}
