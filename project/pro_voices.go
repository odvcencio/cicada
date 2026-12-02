package project

import (
	"fmt"
	"strconv"

	"m31labs.dev/cicada/kernel/dsp/granular"
	"m31labs.dev/cicada/kernel/dsp/wavetable"
	"m31labs.dev/cicada/notation"
)

// CompileWavetableParams validates authored wavetable track parameters before a
// score can render. Duration values are converted from milliseconds to seconds.
func CompileWavetableParams(track notation.Track) (wavetable.Params, error) {
	params := wavetable.DefaultParams()
	for _, source := range track.Params {
		if isMixerSourceParam(source.Name) {
			continue
		}
		if source.Name == "octave" {
			value, err := strconv.Atoi(source.Value)
			if err != nil || value < 0 || value > 6 {
				return params, fmt.Errorf("octave must be 0 to 6")
			}
			continue
		}
		if source.Name == "table" {
			if err := applyWavetableParam(&params, source.Name, 0, "enum", source.Value); err != nil {
				return params, err
			}
			continue
		}
		value, unit, err := parseBaseValue(source.Value)
		if err != nil {
			return params, fmt.Errorf("%s: %w", source.Name, err)
		}
		if err := applyWavetableParam(&params, source.Name, value, unit, ""); err != nil {
			return params, err
		}
	}
	return params, params.Validate()
}

func wavetableParamsFromValues(values map[string]Value) (wavetable.Params, error) {
	params := wavetable.DefaultParams()
	for _, name := range sortedKeys(values) {
		value := values[name]
		if name == "octave" {
			if value.Number == nil || value.Unit != "unit" || *value.Number < 0 || *value.Number > 6 || *value.Number != float64(int(*value.Number)) {
				return params, fmt.Errorf("octave must be an integer from 0 to 6")
			}
			continue
		}
		number := 0.0
		if value.Number != nil {
			number = *value.Number
		}
		if err := applyWavetableParam(&params, name, number, value.Unit, value.Text); err != nil {
			return params, err
		}
	}
	return params, params.Validate()
}

func applyWavetableParam(params *wavetable.Params, name string, value float64, unit, text string) error {
	wantUnit := "unit"
	switch name {
	case "table":
		wantUnit = "enum"
	case "cutoff":
		wantUnit = "hz"
	case "attack", "decay", "release":
		wantUnit = "ms"
	case "morph", "unison", "detune", "res", "env_amt", "sustain", "gain":
	default:
		return fmt.Errorf("unknown wavetable parameter %s", name)
	}
	if unit != wantUnit {
		return fmt.Errorf("%s requires %s, got %s", name, wantUnit, unit)
	}
	switch name {
	case "table":
		preset, ok := wavetable.ParseTable(text)
		if !ok {
			return fmt.Errorf("wavetable table %s is not one of basic, reese, formant, bell, vocal", text)
		}
		params.Table = preset
	case "morph":
		params.Morph = value
	case "unison":
		if value != float64(int(value)) {
			return fmt.Errorf("wavetable unison must be a whole number")
		}
		params.Unison = int(value)
	case "detune":
		params.Detune = value
	case "cutoff":
		params.Cutoff = value
	case "res":
		params.Res = value
	case "env_amt":
		params.EnvAmt = value
	case "attack":
		params.Attack = value / 1000
	case "decay":
		params.Decay = value / 1000
	case "sustain":
		params.Sustain = value
	case "release":
		params.Release = value / 1000
	case "gain":
		params.Gain = value
	}
	return nil
}

// CompileGranularParams validates authored granular track parameters before a
// score can render. Attack/decay/release durations convert from ms to seconds.
func CompileGranularParams(track notation.Track) (granular.Params, error) {
	params := granular.DefaultParams()
	for _, source := range track.Params {
		if isMixerSourceParam(source.Name) {
			continue
		}
		if source.Name == "octave" {
			value, err := strconv.Atoi(source.Value)
			if err != nil || value < 0 || value > 6 {
				return params, fmt.Errorf("octave must be 0 to 6")
			}
			continue
		}
		if source.Name == "source" {
			if err := applyGranularParam(&params, source.Name, 0, "enum", source.Value); err != nil {
				return params, err
			}
			continue
		}
		value, unit, err := parseBaseValue(source.Value)
		if err != nil {
			return params, fmt.Errorf("%s: %w", source.Name, err)
		}
		if err := applyGranularParam(&params, source.Name, value, unit, ""); err != nil {
			return params, err
		}
	}
	return params, params.Validate()
}

func granularParamsFromValues(values map[string]Value) (granular.Params, error) {
	params := granular.DefaultParams()
	for _, name := range sortedKeys(values) {
		value := values[name]
		if name == "octave" {
			if value.Number == nil || value.Unit != "unit" || *value.Number < 0 || *value.Number > 6 || *value.Number != float64(int(*value.Number)) {
				return params, fmt.Errorf("octave must be an integer from 0 to 6")
			}
			continue
		}
		number := 0.0
		if value.Number != nil {
			number = *value.Number
		}
		if err := applyGranularParam(&params, name, number, value.Unit, value.Text); err != nil {
			return params, err
		}
	}
	return params, params.Validate()
}

func applyGranularParam(params *granular.Params, name string, value float64, unit, text string) error {
	wantUnit := "unit"
	switch name {
	case "source":
		wantUnit = "enum"
	case "grain_ms", "attack", "decay", "release":
		wantUnit = "ms"
	case "density", "position", "spray", "pitch", "spread", "sustain", "gain":
	default:
		return fmt.Errorf("unknown granular parameter %s", name)
	}
	if unit != wantUnit {
		return fmt.Errorf("%s requires %s, got %s", name, wantUnit, unit)
	}
	switch name {
	case "source":
		preset, ok := granular.ParseSource(text)
		if !ok {
			return fmt.Errorf("granular source %s is not one of shimmer, choir, glass, warm, air", text)
		}
		params.Source = preset
	case "density":
		params.Density = value
	case "grain_ms":
		params.GrainMS = value
	case "position":
		params.Position = value
	case "spray":
		params.Spray = value
	case "pitch":
		params.Pitch = value
	case "spread":
		params.Spread = value
	case "attack":
		params.Attack = value / 1000
	case "decay":
		params.Decay = value / 1000
	case "sustain":
		params.Sustain = value
	case "release":
		params.Release = value / 1000
	case "gain":
		params.Gain = value
	}
	return nil
}
