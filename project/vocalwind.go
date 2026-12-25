package project

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/voice/vocalwind"
	"m31labs.dev/cicada/notation"
)

func isBuiltinChoir(p *Project, kind string) bool {
	return kind == "choir" && !isDeclaredVoice(p, kind)
}

func isBuiltinWind(p *Project, kind string) bool {
	return kind == "wind" && !isDeclaredVoice(p, kind)
}

func choirVoiceCount(params map[string]Value) int {
	if value, ok := params["desks"]; ok && value.Number != nil && !math.IsNaN(*value.Number) && !math.IsInf(*value.Number, 0) {
		n := int(*value.Number)
		if n >= 1 && n <= 8 {
			return n
		}
	}
	return 4
}

func windVoiceCount() int {
	return 2
}

// ChoirParamsFromValues compiles built-in choir track settings into studio choir parameters.
func ChoirParamsFromValues(values map[string]Value) (vocalwind.ChoirParams, error) {
	params := vocalwind.DefaultChoirParams()
	for _, name := range sortedKeys(values) {
		value := values[name]
		switch name {
		case "section":
			if value.Unit != "enum" || value.Number != nil {
				return params, fmt.Errorf("choir section requires a section name")
			}
			sec, ok := vocalwind.ParseChoirSection(value.Text)
			if !ok {
				return params, fmt.Errorf("choir section %s is not one of mixed, soprano, alto, tenor, bass, air", value.Text)
			}
			params.Section = sec
		case "vowel":
			if value.Unit != "enum" || value.Number != nil {
				return params, fmt.Errorf("choir vowel requires a vowel name")
			}
			vow, ok := vocalwind.ParseChoirVowel(value.Text)
			if !ok {
				return params, fmt.Errorf("choir vowel %s is not one of aah, ooh, mmm, eeh, swell", value.Text)
			}
			params.Vowel = vow
		case "desks":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) ||
				math.Trunc(*value.Number) != *value.Number || *value.Number < 1 || *value.Number > 8 {
				return params, fmt.Errorf("choir desks must be an integer from 1 to 8")
			}
			params.Desks = int(*value.Number)
		case "breath":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("choir breath requires a unitless value")
			}
			params.Breath = *value.Number
		case "vibrato":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("choir vibrato requires a unitless value")
			}
			params.Vibrato = *value.Number
		case "warmth":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("choir warmth requires a unitless value")
			}
			params.Warmth = *value.Number
		case "spread":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("choir spread requires a unitless value")
			}
			params.Spread = *value.Number
		case "attack":
			if value.Unit != "ms" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("choir attack requires milliseconds")
			}
			params.AttackMs = *value.Number
		case "release":
			if value.Unit != "ms" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("choir release requires milliseconds")
			}
			params.ReleaseMs = *value.Number
		case "octave":
			if err := validateOctaveValue(value); err != nil {
				return params, err
			}
		default:
			return params, fmt.Errorf("unknown choir parameter %s", name)
		}
	}
	if err := params.Validate(); err != nil {
		return params, err
	}
	return params, nil
}

// WindParamsFromValues compiles built-in wind track settings into studio woodwind parameters.
func WindParamsFromValues(values map[string]Value) (vocalwind.WindParams, error) {
	params := vocalwind.DefaultWindParams()
	for _, name := range sortedKeys(values) {
		value := values[name]
		switch name {
		case "model":
			if value.Unit != "enum" || value.Number != nil {
				return params, fmt.Errorf("wind model requires a model name")
			}
			m, ok := vocalwind.ParseWindModel(value.Text)
			if !ok {
				return params, fmt.Errorf("wind model %s is not one of flute, clarinet, oboe, alto_sax, tenor_sax", value.Text)
			}
			params.Model = m
		case "breath":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("wind breath requires a unitless value")
			}
			params.Breath = *value.Number
		case "vibrato":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("wind vibrato requires a unitless value")
			}
			params.Vibrato = *value.Number
		case "brightness":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("wind brightness requires a unitless value")
			}
			params.Brightness = *value.Number
		case "glide":
			if value.Unit != "ms" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("wind glide requires milliseconds")
			}
			params.GlideMs = *value.Number
		case "spread":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("wind spread requires a unitless value")
			}
			params.Spread = *value.Number
		case "octave":
			if err := validateOctaveValue(value); err != nil {
				return params, err
			}
		default:
			return params, fmt.Errorf("unknown wind parameter %s", name)
		}
	}
	if err := params.Validate(); err != nil {
		return params, err
	}
	return params, nil
}

// CompileChoirParams validates a source choir track.
func CompileChoirParams(track notation.Track) (vocalwind.ChoirParams, error) {
	values := make(map[string]Value, len(track.Params))
	for _, param := range track.Params {
		if isMixerSourceParam(param.Name) {
			continue
		}
		v, err := projectValue(param.Value)
		if err != nil {
			return vocalwind.ChoirParams{}, fmt.Errorf("%s: %w", param.Name, err)
		}
		values[param.Name] = v
	}
	return ChoirParamsFromValues(values)
}

// CompileWindParams validates a source wind track.
func CompileWindParams(track notation.Track) (vocalwind.WindParams, error) {
	values := make(map[string]Value, len(track.Params))
	for _, param := range track.Params {
		if isMixerSourceParam(param.Name) {
			continue
		}
		v, err := projectValue(param.Value)
		if err != nil {
			return vocalwind.WindParams{}, fmt.Errorf("%s: %w", param.Name, err)
		}
		values[param.Name] = v
	}
	return WindParamsFromValues(values)
}
