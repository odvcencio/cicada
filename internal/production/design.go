package production

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Synth describes the signal path, independently of the four live controls
// on Patch. All graph operations come from the built-in instrument compiler.
type Synth struct {
	Mode      string       `json:"mode"`
	Sources   []Oscillator `json:"sources"`
	Filter    string       `json:"filter"`
	Resonance float64      `json:"resonance"`
	DecayMS   int          `json:"decay_ms"`
	Sustain   float64      `json:"sustain"`
	RateHz    float64      `json:"rate_hz"`
	Route     string       `json:"route"`
	Sweep     float64      `json:"sweep"`
}

type Oscillator struct {
	Wave      string  `json:"wave"`
	Semitones int     `json:"semitones"`
	Cents     int     `json:"cents"`
	Level     float64 `json:"level"`
}

// Blank is a single oscillator and an empty effects chain. Every call
// returns independent controls, including the notes used for the audition.
func Blank() Patch {
	return Patch{
		ID: "blank", Title: "Untitled", Instrument: "synth", Chain: "rack",
		Colour: 0.76, Motion: 0, AttackMS: 8, ReleaseMS: 280,
		LevelDB: -9, DelayDB: -60, PlateDB: -60,
		Synth: &Synth{Mode: "poly", Sources: []Oscillator{{Wave: "sine", Level: 1}},
			Filter: "svf", Resonance: 0.12, DecayMS: 320, Sustain: 0.76, RateHz: 4, Route: "filter"},
		Notes: []Note{{0, 6, 57, 100}, {8, 3, 64, 85}, {12, 3, 60, 96}, {16, 7, 69, 104}, {24, 5, 64, 92}},
	}
}

func (p Patch) Mono() bool {
	return p.Instrument == "current" || p.Instrument == "flash" || p.Synth != nil && p.Synth.Mode == "mono"
}

// Stage is an independent effect instance. Bypassed modules stay editable
// in the file but never consume a slot in the published track.
type Stage struct {
	Kind   string             `json:"kind"`
	Bypass bool               `json:"bypass,omitempty"`
	Values map[string]float64 `json:"values"`
}

type Dial struct {
	ID      string  `json:"id"`
	Label   string  `json:"label"`
	Unit    string  `json:"unit"`
	Min     float64 `json:"min"`
	Max     float64 `json:"max"`
	Default float64 `json:"default"`
}

type StageSpec struct {
	ID       string    `json:"id"`
	Label    string    `json:"label"`
	Kind     string    `json:"effect"`
	Hint     string    `json:"hint"`
	Fixed    []setting `json:"-"`
	Controls []Dial    `json:"controls"`
}

var StageSpecs = stageCatalog()

func stageCatalog() []StageSpec {
	mix := Dial{"mix", "Wet mix", "", 0, 1, 0.3}
	eq := func(id, label, hint string, hz float64, gain bool) StageSpec {
		controls := []Dial{{"frequency", "Frequency", "Hz", 20, 18000, hz}, {"q", "Q", "", 0.1, 12, 0.707}}
		if gain {
			controls = append(controls, Dial{"gain", "Gain", "dB", -18, 18, 1.5})
		}
		return StageSpec{id, label, "eq", hint, []setting{{"type", id}}, controls}
	}
	drive := func(id, label, shape, hint string) StageSpec {
		return StageSpec{id, label, "drive", hint, []setting{{"shape", shape}}, []Dial{
			{"gain", "Drive", "dB", 0, 30, 6}, {"tone", "Tone", "Hz", 1000, 20000, 12000}, mix}}
	}
	comp := func(id, label, detect, hint string) StageSpec {
		return StageSpec{id, label, "comp", hint, []setting{{"detect", detect}}, []Dial{
			{"threshold", "Threshold", "dB", -40, 0, -18}, {"ratio", "Ratio", "", 1, 20, 3},
			{"knee", "Knee", "dB", 0, 12, 4}, {"attack", "Attack", "ms", 0.1, 100, 12},
			{"release", "Release", "ms", 10, 1000, 90}, {"makeup", "Makeup", "dB", -12, 12, 0}, {"mix", "Wet mix", "", 0, 1, 0.85}}}
	}
	return []StageSpec{
		eq("highpass", "Low cut", "Remove rumble below the cutoff.", 80, false),
		eq("low_shelf", "Low shelf", "Lift or trim the low end.", 220, true),
		eq("peak", "Bell EQ", "Shape one frequency band. Raise Q to narrow it.", 1000, true),
		eq("high_shelf", "High shelf", "Adjust presence above the cutoff.", 6000, true),
		eq("lowpass", "High cut", "Roll off the top end.", 8500, false),
		drive("drive", "Soft drive", "soft", "Round peaks and add harmonics."),
		drive("fold", "Wavefolder", "fold", "Fold peaks back into the waveform."),
		drive("diode", "Diode drive", "diode", "Clip each half of the wave differently."),
		{"chorus", "Chorus", "chorus", "Widen the sound with three drifting voices.", []setting{{"voices", "3"}}, []Dial{
			{"rate", "Rate", "Hz", 0.05, 5, 0.45}, {"depth", "Depth", "ms", 0, 8, 3}, {"spread", "Spread", "", 0, 1, 0.8}, {"mix", "Wet mix", "", 0, 1, 0.18}}},
		{"bitcrush", "Bit crusher", "bitcrush", "Lower the resolution and sample rate.", nil, []Dial{
			{"bits", "Bits", "", 4, 16, 12}, {"rate", "Sample rate", "Hz", 2000, 48000, 24000}, mix}},
		comp("comp", "Compressor", "rms", "Even out sustained notes."),
		comp("peak_comp", "Peak compressor", "peak", "Catch short attacks."),
		{"deesser", "De-esser", "deesser", "Tame harsh upper frequencies.", nil, []Dial{
			{"frequency", "Frequency", "Hz", 2000, 12000, 6500}, {"threshold", "Threshold", "dB", -60, 0, -22}, {"ratio", "Ratio", "", 1, 20, 3},
			{"range", "Reduction", "dB", 0, 24, 4}, {"attack", "Attack", "ms", 0.1, 20, 1}, {"release", "Release", "ms", 10, 500, 70}, {"mix", "Wet mix", "", 0, 1, 1}}},
	}
}

// EditableRack expands the actual factory values, including the compressor
// detector and EQ type. Never silently replace a named insert with defaults.
func (p Patch) EditableRack() ([]Stage, error) {
	if p.Chain == "rack" {
		return p.Rack, nil
	}
	catalog, err := definitions()
	if err != nil {
		return nil, err
	}
	var rack []Stage
	for _, id := range p.Effects() {
		fx := catalog.effects[id]
		values := map[string]string{}
		for _, v := range fx.settings {
			values[v.name] = v.value
		}
		found := false
	specs:
		for _, spec := range StageSpecs {
			if spec.Kind != fx.kind || len(values) != len(spec.Controls)+len(spec.Fixed) {
				continue
			}
			for _, v := range spec.Fixed {
				if values[v.name] != v.value {
					continue specs
				}
			}
			s := NewStage(spec.ID)
			for _, dial := range spec.Controls {
				text, ok := strings.CutSuffix(values[dial.ID], dial.Unit)
				n, err := strconv.ParseFloat(text, 64)
				if !ok || err != nil {
					continue specs
				}
				s.Values[dial.ID] = n
			}
			if _, err := s.definition(); err != nil {
				return nil, err
			}
			rack = append(rack, s)
			found = true
			break
		}
		if !found {
			return nil, fmt.Errorf("no editable controls for %s", id)
		}
	}
	return rack, nil
}

func (p Patch) activeStages() ([]effectDefinition, error) {
	var stages []effectDefinition
	for i, stage := range p.Rack {
		fx, err := stage.definition()
		if err != nil {
			return nil, fmt.Errorf("effect %d: %w", i+1, err)
		}
		if !stage.Bypass {
			stages = append(stages, fx)
		}
	}
	return stages, nil
}

func LookupStage(id string) (StageSpec, bool) {
	for _, spec := range StageSpecs {
		if spec.ID == id {
			return spec, true
		}
	}
	return StageSpec{}, false
}

func NewStage(id string) Stage {
	spec, ok := LookupStage(id)
	if !ok {
		return Stage{}
	}

	values := make(map[string]float64, len(spec.Controls))
	for _, dial := range spec.Controls {
		values[dial.ID] = dial.Default
	}

	return Stage{
		Kind:   spec.ID,
		Values: values,
	}
}

func (s Stage) definition() (effectDefinition, error) {
	spec, ok := LookupStage(s.Kind)
	if !ok {
		return effectDefinition{}, fmt.Errorf("unknown stage %q", s.Kind)
	}

	if len(s.Values) != len(spec.Controls) {
		return effectDefinition{}, fmt.Errorf("%s needs exactly %d controls", spec.Label, len(spec.Controls))
	}

	settings := make([]setting, 0, len(spec.Fixed)+len(spec.Controls))
	settings = append(settings, spec.Fixed...)

	for _, dial := range spec.Controls {
		value, exists := s.Values[dial.ID]
		if !exists {
			return effectDefinition{}, fmt.Errorf("stage %q: missing dial setting %q", spec.ID, dial.ID)
		}
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return effectDefinition{}, fmt.Errorf("stage %q dial %q: value %g is not finite", spec.ID, dial.ID, value)
		}
		if value < dial.Min || value > dial.Max {
			return effectDefinition{}, fmt.Errorf(
				"stage %q dial %q: value %g is outside range [%g, %g]",
				spec.ID, dial.ID, value, dial.Min, dial.Max,
			)
		}
		if dial.ID == "bits" && math.Trunc(value) != value {
			return effectDefinition{}, fmt.Errorf("stage %q dial %q: value %g must be a whole number", spec.ID, dial.ID, value)
		}

		settings = append(settings, setting{
			name:  dial.ID,
			value: number(value) + dial.Unit,
		})
	}

	return effectDefinition{
		kind:     spec.Kind,
		settings: settings,
	}, nil
}
