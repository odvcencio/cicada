package project

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/voice/analog"
	"m31labs.dev/cicada/notation"
)

func isBuiltinAnalog(p *Project, kind string) bool {
	return kind == "analog" && !isDeclaredVoice(p, kind)
}

func analogVoiceCount() int {
	return 6
}

// AnalogParamsFromValues compiles built-in analog track settings into studio
// analog polysynth and classic electric keys parameters.
func AnalogParamsFromValues(values map[string]Value) (analog.Params, error) {
	params := analog.DefaultParams()
	for _, name := range sortedKeys(values) {
		value := values[name]
		switch name {
		case "model":
			if value.Unit != "enum" || value.Number != nil {
				return params, fmt.Errorf("analog model requires a model name")
			}
			m, ok := analog.ParseModel(value.Text)
			if !ok {
				return params, fmt.Errorf("analog model %s is not one of prophet, juno, moog, rhodes, wurli, b3", value.Text)
			}
			params.Model = m
		case "tone":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("analog tone requires a unitless value")
			}
			params.Tone = *value.Number
		case "res":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("analog res requires a unitless value")
			}
			params.Res = *value.Number
		case "warmth":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("analog warmth requires a unitless value")
			}
			params.Warmth = *value.Number
		case "chorus":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("analog chorus requires a unitless value")
			}
			params.Chorus = *value.Number
		case "attack":
			if value.Unit != "ms" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("analog attack requires milliseconds")
			}
			params.AttackMs = *value.Number
		case "release":
			if value.Unit != "ms" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("analog release requires milliseconds")
			}
			params.ReleaseMs = *value.Number
		case "width":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("analog width requires a unitless value")
			}
			params.Width = *value.Number
		case "glide":
			if value.Unit != "ms" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("analog glide requires milliseconds")
			}
			params.GlideMs = *value.Number
		case "octave":
			if err := validateOctaveValue(value); err != nil {
				return params, err
			}
		default:
			return params, fmt.Errorf("unknown analog parameter %s", name)
		}
	}
	if err := params.Validate(); err != nil {
		return params, err
	}
	return params, nil
}

// CompileAnalogParams validates a source analog track.
func CompileAnalogParams(track notation.Track) (analog.Params, error) {
	values := make(map[string]Value, len(track.Params))
	for _, param := range track.Params {
		if isMixerSourceParam(param.Name) {
			continue
		}
		v, err := projectValue(param.Value)
		if err != nil {
			return analog.Params{}, fmt.Errorf("%s: %w", param.Name, err)
		}
		values[param.Name] = v
	}
	return AnalogParamsFromValues(values)
}
