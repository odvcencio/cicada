package project

import (
	"math"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/notation"
)

// Live is the edition-2 host control contract. A nil Live preserves the
// interchange representation and command stream of existing scores.
type Live struct {
	Land        string           `cicada:"Default launch landing" json:"land,omitempty" introduced:"cicada.project/2"`
	PhraseBars  int              `cicada:"Phrase length in bars" json:"phrase_bars,omitempty" introduced:"cicada.project/2"`
	CountInBars *int             `cicada:"Recording count-in bars" default:"1" range:"0..8" unit:"bars" json:"count_in_bars,omitempty" introduced:"cicada.project/2"`
	Record      string           `cicada:"Recorded note onset quantization" default:"1/16" unit:"note division" json:"record,omitempty" introduced:"cicada.project/2"`
	Macros      []LiveMacro      `cicada:"Macros in host ID order" json:"macros" introduced:"cicada.project/2"`
	States      []LiveState      `cicada:"Game state to scene map" json:"states,omitempty" introduced:"cicada.project/2"`
	Stingers    []LiveStinger    `cicada:"One-shot game cues" json:"stingers,omitempty" introduced:"cicada.project/2"`
	Transitions []LiveTransition `cicada:"State transition timing" json:"transitions,omitempty" introduced:"cicada.project/2"`
	Layers      []LiveLayers     `cicada:"Macro-controlled track layers" json:"layers" introduced:"cicada.project/2"`
}

type LiveMacro struct {
	Name               string             `cicada:"Host control name" json:"name" introduced:"cicada.project/2"`
	Default            float64            `cicada:"Initial macro value" json:"default" introduced:"cicada.project/2"`
	SmoothMS           float64            `cicada:"Default smoothing duration in milliseconds" json:"smooth_ms" introduced:"cicada.project/2"`
	Mapping            *LiveMacroMapping  `cicada:"Parameter range controlled by this macro" json:"mapping,omitempty" introduced:"cicada.project/2"`
	AdditionalMappings []LiveMacroMapping `cicada:"Other destinations sharing the same control and smoothing" json:"additional_mappings,omitempty" introduced:"cicada.project/2"`
}

// Mappings preserves declaration order and the original single-mapping JSON.
func (m LiveMacro) Mappings() []LiveMacroMapping {
	if m.Mapping == nil {
		return nil
	}
	return append([]LiveMacroMapping{*m.Mapping}, m.AdditionalMappings...)
}

type LiveMacroMapping struct {
	Target string `cicada:"Registered parameter path" json:"target" introduced:"cicada.project/2"`
	Min    Value  `cicada:"Parameter value at macro position 0" json:"min" introduced:"cicada.project/2"`
	Max    Value  `cicada:"Parameter value at macro position 1" json:"max" introduced:"cicada.project/2"`
	Curve  string `cicada:"Mapping curve" json:"curve,omitempty" introduced:"cicada.project/2"`
}

// Endpoints returns the two score literals in knob order, including units.
func (m LiveMacroMapping) Endpoints() (start, end string) {
	start, _ = valueSource(m.Min)
	end, _ = valueSource(m.Max)
	return
}

type LiveLayers struct {
	Macro       string      `cicada:"Controlling macro name" json:"macro" introduced:"cicada.project/2"`
	Rules       []LiveLayer `cicada:"Track activation thresholds" json:"rules" introduced:"cicada.project/2"`
	AttackBars  int         `cicada:"Bars per rising level" json:"attack_bars" introduced:"cicada.project/2"`
	ReleaseBars int         `cicada:"Quiet bars per falling level" json:"release_bars" introduced:"cicada.project/2"`
}

type LiveLayer struct {
	Track     string  `cicada:"Controlled track identifier" json:"track" introduced:"cicada.project/2"`
	Threshold float64 `cicada:"Activation threshold" json:"threshold" introduced:"cicada.project/2"`
}

type LiveState struct {
	Name  string `cicada:"Game state name" json:"name" introduced:"cicada.project/2"`
	Scene string `cicada:"Scene identifier" json:"scene" introduced:"cicada.project/2"`
}
type LiveStinger struct {
	Name        string  `cicada:"Game cue name" json:"name" introduced:"cicada.project/2"`
	Track       string  `cicada:"Dedicated cue track" json:"track" introduced:"cicada.project/2"`
	Pattern     string  `cicada:"One-shot pattern" json:"pattern" introduced:"cicada.project/2"`
	Quantize    string  `cicada:"Landing boundary" json:"quantize" introduced:"cicada.project/2"`
	CrossfadeMS float64 `cicada:"Fade length in milliseconds" json:"crossfade_ms" introduced:"cicada.project/2"`
}
type LiveTransition struct {
	From        string  `cicada:"Source game state" json:"from" introduced:"cicada.project/2"`
	To          string  `cicada:"Destination game state" json:"to" introduced:"cicada.project/2"`
	Quantize    string  `cicada:"Landing boundary" json:"quantize" introduced:"cicada.project/2"`
	CrossfadeMS float64 `cicada:"Track crossfade length in milliseconds" json:"crossfade_ms" introduced:"cicada.project/2"`
}

func liveFromScore(source *notation.Live) *Live {
	if source == nil {
		return nil
	}
	live := &Live{Land: source.Land, PhraseBars: source.PhraseBars, Record: source.Record, Macros: []LiveMacro{}, Layers: []LiveLayers{}}
	if source.CountInBars != nil {
		bars := *source.CountInBars
		live.CountInBars = &bars
	}
	ids := map[string]int{}
	for _, m := range source.Macros {
		id, exists := ids[m.Name]
		if !exists {
			id = len(live.Macros)
			ids[m.Name] = id
			live.Macros = append(live.Macros, LiveMacro{Name: m.Name, Default: m.Value, SmoothMS: m.SmoothMS})
		}
		if m.Target != "" {
			macro := &live.Macros[id]
			min, _ := projectValue(m.Min)
			max, _ := projectValue(m.Max)
			mapping := LiveMacroMapping{Target: m.Target, Min: min, Max: max, Curve: m.Curve}
			if macro.Mapping == nil {
				macro.Mapping = &mapping
			} else {
				macro.AdditionalMappings = append(macro.AdditionalMappings, mapping)
			}
		}
	}
	for _, l := range source.Layers {
		layers := LiveLayers{Macro: l.Macro, AttackBars: l.AttackBars, ReleaseBars: l.ReleaseBars, Rules: []LiveLayer{}}
		for _, r := range l.Rules {
			layers.Rules = append(layers.Rules, LiveLayer{Track: r.Track, Threshold: r.Value})
		}
		live.Layers = append(live.Layers, layers)
	}
	for _, v := range source.States {
		live.States = append(live.States, LiveState{Name: v.Name, Scene: v.Scene})
	}
	for _, v := range source.Stingers {
		live.Stingers = append(live.Stingers, LiveStinger{Name: v.Name, Track: v.Track, Pattern: v.Pattern, Quantize: v.Quantize, CrossfadeMS: v.CrossfadeMS})
	}
	for _, v := range source.Transitions {
		live.Transitions = append(live.Transitions, LiveTransition{From: v.From, To: v.To, Quantize: v.Quantize, CrossfadeMS: v.CrossfadeMS})
	}
	return live
}

func liveToScore(source *Live) *notation.Live {
	if source == nil {
		return nil
	}
	live := &notation.Live{Land: source.Land, PhraseBars: source.PhraseBars, Record: source.Record}
	if source.CountInBars != nil {
		bars := *source.CountInBars
		live.CountInBars = &bars
	}
	live.Macros = macroDeclarations(source.Macros)
	for _, l := range source.Layers {
		layers := notation.LiveLayers{Macro: l.Macro, AttackBars: l.AttackBars, ReleaseBars: l.ReleaseBars}
		for _, r := range l.Rules {
			layers.Rules = append(layers.Rules, notation.LiveLayer{Track: r.Track, Value: r.Threshold})
		}
		live.Layers = append(live.Layers, layers)
	}
	for _, v := range source.States {
		live.States = append(live.States, notation.LiveState{Name: v.Name, Scene: v.Scene})
	}
	for _, v := range source.Stingers {
		live.Stingers = append(live.Stingers, notation.LiveStinger{Name: v.Name, Track: v.Track, Pattern: v.Pattern, Quantize: v.Quantize, CrossfadeMS: v.CrossfadeMS})
	}
	for _, v := range source.Transitions {
		live.Transitions = append(live.Transitions, notation.LiveTransition{From: v.From, To: v.To, Quantize: v.Quantize, CrossfadeMS: v.CrossfadeMS})
	}
	return live
}

// LiveCommands lowers a validated project's live declarations to kernel setup
// commands. It defines initial values without starting smoothing ramps.
// Thresholds use the kernel's rounded 8-bit values; equal packed values share
// a level and packed zero joins the base mask (zero is the unused sentinel).
func LiveCommands(p *Project) []cmd.Command {
	if p == nil || p.Live == nil {
		return nil
	}
	var commands []cmd.Command
	ids := map[string]uint16{}
	for i, macro := range p.Live.Macros {
		ids[macro.Name] = uint16(i)
		commands = append(commands, cmd.Command{Op: cmd.OpDefineMacro, Track: 255, Index: uint16(i), Arg0: math.Float32bits(float32(macro.Default))})
	}
	for _, layers := range p.Live.Layers {
		byTrack := map[string]uint8{}
		distinct := map[uint8]bool{}
		var thresholds []int
		for _, rule := range layers.Rules {
			threshold := uint8(math.Round(rule.Threshold * 255))
			byTrack[rule.Track] = threshold
			if threshold != 0 && !distinct[threshold] {
				thresholds = append(thresholds, int(threshold))
				distinct[threshold] = true
			}
		}
		sort.Ints(thresholds)
		var packed uint32
		for i, threshold := range thresholds {
			packed |= uint32(threshold) << (8 * i)
		}
		var masks [4]uint64
		for i, track := range p.Tracks {
			threshold, hasRule := byTrack[track.ID]
			for level := range 4 {
				if !hasRule || threshold == 0 || level > 0 && len(thresholds) > 0 && int(threshold) <= thresholds[min(level, len(thresholds))-1] {
					masks[level] |= uint64(1) << i
				}
			}
		}
		id := ids[layers.Macro]
		commands = append(commands, cmd.Command{Op: cmd.OpSetLayers, Track: 255, Index: id, Arg0: packed, Arg1: uint32(layers.ReleaseBars)})
		// A command retains the portable four-by-sixteen-bit mask layout.
		// Native projects add one indexed chunk per sixteen tracks.
		for chunk := 0; chunk < (len(p.Tracks)+15)/16; chunk++ {
			shift := uint(chunk * 16)
			commands = append(commands, cmd.Command{Op: cmd.OpSetLayerMasks, Track: 255, Index: id | uint16(chunk)<<4,
				Arg0: uint32(uint16(masks[0]>>shift)) | uint32(uint16(masks[1]>>shift))<<16,
				Arg1: uint32(uint16(masks[2]>>shift)) | uint32(uint16(masks[3]>>shift))<<16})
		}
	}
	if p.Live.PhraseBars != 0 {
		commands = append(commands, cmd.Command{Op: cmd.OpSetPhraseBars, Track: 255, Arg0: uint32(p.Live.PhraseBars)})
	}
	return commands
}

// LiveSurface is the ordered name-to-ID table for a host. Macro slice indexes
// are kernel IDs. Land is the score's default launch preference.
type LiveSurface struct {
	Land        string
	PhraseBars  int
	CountInBars *int
	Record      string
	Macros      []LiveMacro
}

// LiveSurfaceOf returns an independent copy of the host control defaults.
func LiveSurfaceOf(p *Project) LiveSurface {
	if p == nil || p.Live == nil {
		return LiveSurface{}
	}
	surface := LiveSurface{Land: p.Live.Land, PhraseBars: p.Live.PhraseBars, Record: p.Live.Record, Macros: append([]LiveMacro{}, p.Live.Macros...)}
	for i, macro := range surface.Macros {
		mappings := macro.Mappings()
		for j := range mappings {
			for _, endpoint := range []*Value{&mappings[j].Min, &mappings[j].Max} {
				if endpoint.Number != nil {
					value := *endpoint.Number
					endpoint.Number = &value
				}
			}
		}
		if len(mappings) > 0 {
			surface.Macros[i].Mapping = &mappings[0]
		}
		if len(mappings) > 1 {
			surface.Macros[i].AdditionalMappings = mappings[1:]
		}
	}
	if p.Live.CountInBars != nil {
		bars := *p.Live.CountInBars
		surface.CountInBars = &bars
	}
	return surface
}

// SmoothingFrames converts the default duration at the host's sample rate,
// rounded to the nearest frame and capped to the kernel's uint32 payload.
func (m LiveMacro) SmoothingFrames(sampleRate int) uint32 {
	if sampleRate <= 0 || m.SmoothMS <= 0 || math.IsNaN(m.SmoothMS) {
		return 0
	}
	frames := math.Round(m.SmoothMS * float64(sampleRate) / 1000)
	if frames >= math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(frames)
}

func macroDeclarations(macros []LiveMacro) []notation.LiveMacro {
	var lines []notation.LiveMacro
	for _, m := range macros {
		smooth := m.SmoothMS
		if m.Mapping == nil || m.Default != 0 {
			lines = append(lines, notation.LiveMacro{Name: m.Name, Value: m.Default, SmoothMS: smooth})
			smooth = 0
		}
		for _, mapping := range m.Mappings() {
			start, end := mapping.Endpoints()
			lines = append(lines, notation.LiveMacro{Name: m.Name, Target: mapping.Target, Curve: mapping.Curve, Min: start, Max: end, SmoothMS: smooth})
			smooth = 0
		}
	}
	return lines
}

func liveSource(live *Live) string {
	var out strings.Builder
	out.WriteString("live {\n")
	if live.Land != "" {
		out.WriteString("  land = " + live.Land + "\n")
	}
	if live.PhraseBars != 0 {
		out.WriteString("  phrase = " + strconv.Itoa(live.PhraseBars) + "bars\n")
	}
	if live.CountInBars != nil {
		out.WriteString("  count_in = " + strconv.Itoa(*live.CountInBars) + "bars\n")
	}
	if live.Record != "" {
		out.WriteString("  record = " + live.Record + "\n")
	}
	for _, m := range macroDeclarations(live.Macros) {
		out.WriteString("  macro " + m.Name)
		if m.Target == "" {
			out.WriteString(" = " + decimal(m.Value))
		} else {
			out.WriteString(" -> " + m.Target + " " + m.Min + ".." + m.Max)
			if m.Curve != "" {
				out.WriteString(" curve " + m.Curve)
			}
		}
		if m.SmoothMS > 0 {
			out.WriteString(" smooth " + decimal(m.SmoothMS) + "ms")
		}
		out.WriteByte('\n')
	}
	for _, l := range live.Layers {
		out.WriteString("  layers " + l.Macro + " {\n")
		for _, r := range l.Rules {
			out.WriteString("    " + r.Track + " >= " + decimal(r.Threshold) + "\n")
		}
		out.WriteString("    attack 1bar\n    release " + strconv.Itoa(l.ReleaseBars) + "bars\n  }\n")
	}
	for _, v := range live.States {
		out.WriteString("  state " + v.Name + " = " + v.Scene + "\n")
	}
	for _, v := range live.Stingers {
		out.WriteString("  stinger " + v.Name + " = " + v.Track + "." + v.Pattern + " quantize " + v.Quantize + " crossfade " + decimal(v.CrossfadeMS) + "ms\n")
	}
	for _, v := range live.Transitions {
		out.WriteString("  transition " + v.From + " -> " + v.To + " quantize " + v.Quantize + " crossfade " + decimal(v.CrossfadeMS) + "ms\n")
	}
	out.WriteByte('}')
	return out.String()
}
