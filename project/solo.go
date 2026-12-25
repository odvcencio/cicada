package project

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/voice/solo"
	"m31labs.dev/cicada/notation"
)

func isBuiltinSolo(p *Project, kind string) bool {
	return kind == "solo" && !isDeclaredVoice(p, kind)
}

func soloVoiceCount() int {
	return 4
}

// SoloParamsFromValues compiles built-in solo track settings into studio
// expressive solo strings and world plucked/bowed instrument parameters.
func SoloParamsFromValues(values map[string]Value) (solo.Params, error) {
	params := solo.DefaultParams()
	for _, name := range sortedKeys(values) {
		value := values[name]
		switch name {
		case "model":
			if value.Unit != "enum" || value.Number != nil {
				return params, fmt.Errorf("solo model requires a model name")
			}
			m, ok := solo.ParseModel(value.Text)
			if !ok {
				return params, fmt.Errorf("solo model %s is not one of violin, cello, erhu, mandolin, koto, oud, sitar", value.Text)
			}
			params.Model = m
		case "tone":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("solo tone requires a unitless value")
			}
			params.Tone = *value.Number
		case "body":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("solo body requires a unitless value")
			}
			params.Body = *value.Number
		case "vibrato":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("solo vibrato requires a unitless value")
			}
			params.Vibrato = *value.Number
		case "expression":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("solo expression requires a unitless value")
			}
			params.Expression = *value.Number
		case "width":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("solo width requires a unitless value")
			}
			params.Width = *value.Number
		case "pitch_bend":
			if value.Unit != "unit" || value.Number == nil {
				return params, fmt.Errorf("solo pitch_bend requires a number of semitones")
			}
			params.PitchBend = *value.Number
		case "glide":
			if value.Unit != "ms" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("solo glide requires milliseconds")
			}
			params.GlideMs = *value.Number
		case "octave":
			if err := validateOctaveValue(value); err != nil {
				return params, err
			}
		default:
			return params, fmt.Errorf("unknown solo parameter %s", name)
		}
	}
	if err := params.Validate(); err != nil {
		return params, err
	}
	return params, nil
}

// CompileSoloParams validates a source solo track.
func CompileSoloParams(track notation.Track) (solo.Params, error) {
	values := make(map[string]Value, len(track.Params))
	for _, param := range track.Params {
		if isMixerSourceParam(param.Name) {
			continue
		}
		v, err := projectValue(param.Value)
		if err != nil {
			return solo.Params{}, fmt.Errorf("%s: %w", param.Name, err)
		}
		values[param.Name] = v
	}
	return SoloParamsFromValues(values)
}
