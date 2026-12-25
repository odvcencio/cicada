package project

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/voice/plucked"
	"m31labs.dev/cicada/notation"
)

func isBuiltinBass(p *Project, kind string) bool {
	return kind == "bass" && !isDeclaredVoice(p, kind)
}

func isBuiltinPluck(p *Project, kind string) bool {
	return kind == "pluck" && !isDeclaredVoice(p, kind)
}

func pluckedVoiceCount(kind string) int {
	if kind == "bass" {
		return 4
	}
	return 6
}

func compilePluckedValues(kind string, values map[string]Value) (plucked.Params, error) {
	var params plucked.Params
	if kind == "bass" {
		params = plucked.DefaultBassParams()
		params.Width = 0.25
	} else {
		params = plucked.DefaultGuitarParams()
		params.Width = 0.45
	}
	for _, name := range sortedKeys(values) {
		value := values[name]
		switch name {
		case "model":
			if value.Unit != "enum" || value.Number != nil {
				return params, fmt.Errorf("%s model requires a model name", kind)
			}
			prof, ok := plucked.ParseProfile(value.Text)
			if !ok || (kind == "bass" && !prof.IsBass()) || (kind == "pluck" && prof.IsBass()) {
				if kind == "bass" {
					return params, fmt.Errorf("bass model %s is not one of pbass, jbass, upright, fretless, pick_bass", value.Text)
				}
				return params, fmt.Errorf("pluck model %s is not one of steel, nylon, clean, jazz, muted", value.Text)
			}
			params.Profile = prof
		case "tone":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("%s tone requires a unitless value", kind)
			}
			params.Tone = *value.Number
		case "body":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("%s body requires a unitless value", kind)
			}
			params.Body = *value.Number
		case "pluck":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("%s pluck requires a unitless value", kind)
			}
			params.Pluck = *value.Number
		case "damping":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("%s damping requires a unitless value", kind)
			}
			params.Damping = *value.Number
		case "fret_noise":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("%s fret_noise requires a unitless value", kind)
			}
			params.FretNoise = *value.Number
		case "width":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("%s width requires a unitless value", kind)
			}
			params.Width = *value.Number
		case "glide":
			if value.Unit != "ms" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("%s glide requires milliseconds", kind)
			}
			params.GlideMs = *value.Number
		case "octave":
			if err := validateOctaveValue(value); err != nil {
				return params, err
			}
		default:
			return params, fmt.Errorf("unknown %s parameter %s", kind, name)
		}
	}
	if err := params.Validate(); err != nil {
		return params, err
	}
	return params, nil
}

// BassParamsFromValues compiles built-in bass track settings into plucked engine parameters.
func BassParamsFromValues(values map[string]Value) (plucked.Params, error) {
	return compilePluckedValues("bass", values)
}

// PluckParamsFromValues compiles built-in pluck track settings into plucked engine parameters.
func PluckParamsFromValues(values map[string]Value) (plucked.Params, error) {
	return compilePluckedValues("pluck", values)
}

// CompilePluckedParams validates a source bass or pluck track.
func CompilePluckedParams(track notation.Track) (plucked.Params, error) {
	values := make(map[string]Value, len(track.Params))
	for _, param := range track.Params {
		if isMixerSourceParam(param.Name) {
			continue
		}
		v, err := projectValue(param.Value)
		if err != nil {
			return plucked.Params{}, fmt.Errorf("%s: %w", param.Name, err)
		}
		values[param.Name] = v
	}
	return compilePluckedValues(track.Kind, values)
}
