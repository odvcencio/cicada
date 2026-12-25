package project

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/voice/perc"
	"m31labs.dev/cicada/notation"
)

func isBuiltinOrch(p *Project, kind string) bool {
	return kind == "orch" && !isDeclaredVoice(p, kind)
}

func isBuiltinHandPerc(p *Project, kind string) bool {
	return kind == "handperc" && !isDeclaredVoice(p, kind)
}

func orchVoiceCount() int {
	return 4
}

func handPercVoiceCount() int {
	return 4
}

// OrchParamsFromValues compiles built-in orch track settings into studio
// orchestral tuned percussion and harp parameters.
func OrchParamsFromValues(values map[string]Value) (perc.OrchParams, error) {
	params := perc.DefaultOrchParams()
	for _, name := range sortedKeys(values) {
		value := values[name]
		switch name {
		case "model":
			if value.Unit != "enum" || value.Number != nil {
				return params, fmt.Errorf("orch model requires a model name")
			}
			m, ok := perc.ParseOrchModel(value.Text)
			if !ok {
				return params, fmt.Errorf("orch model %s is not one of harp, celesta, timpani, kalimba, glockenspiel", value.Text)
			}
			params.Model = m
		case "tone":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("orch tone requires a unitless value")
			}
			params.Tone = *value.Number
		case "body":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("orch body requires a unitless value")
			}
			params.Body = *value.Number
		case "decay":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("orch decay requires a unitless value")
			}
			params.Decay = *value.Number
		case "width":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("orch width requires a unitless value")
			}
			params.Width = *value.Number
		case "octave":
			if err := validateOctaveValue(value); err != nil {
				return params, err
			}
		default:
			return params, fmt.Errorf("unknown orch parameter %s", name)
		}
	}
	if err := params.Validate(); err != nil {
		return params, err
	}
	return params, nil
}

// HandPercParamsFromValues compiles built-in handperc track settings into
// studio acoustic hand percussion parameters.
func HandPercParamsFromValues(values map[string]Value) (perc.HandParams, error) {
	params := perc.DefaultHandParams()
	for _, name := range sortedKeys(values) {
		value := values[name]
		switch name {
		case "kit":
			if value.Unit != "enum" || value.Number != nil {
				return params, fmt.Errorf("handperc kit requires a kit name")
			}
			k, ok := perc.ParseHandKit(value.Text)
			if !ok {
				return params, fmt.Errorf("handperc kit %s is not one of studio, latin, acoustic, cinematic", value.Text)
			}
			params.Kit = k
		case "room":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("handperc room requires a unitless value")
			}
			params.Room = *value.Number
		case "tightness":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("handperc tightness requires a unitless value")
			}
			params.Tightness = *value.Number
		case "tone":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("handperc tone requires a unitless value")
			}
			params.Tone = *value.Number
		case "width":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return params, fmt.Errorf("handperc width requires a unitless value")
			}
			params.Width = *value.Number
		default:
			return params, fmt.Errorf("unknown handperc parameter %s", name)
		}
	}
	if err := params.Validate(); err != nil {
		return params, err
	}
	return params, nil
}

// CompileOrchParams validates a source orch track.
func CompileOrchParams(track notation.Track) (perc.OrchParams, error) {
	values := make(map[string]Value, len(track.Params))
	for _, param := range track.Params {
		if isMixerSourceParam(param.Name) {
			continue
		}
		v, err := projectValue(param.Value)
		if err != nil {
			return perc.OrchParams{}, fmt.Errorf("%s: %w", param.Name, err)
		}
		values[param.Name] = v
	}
	return OrchParamsFromValues(values)
}

// CompileHandPercParams validates a source handperc track.
func CompileHandPercParams(track notation.Track) (perc.HandParams, error) {
	values := make(map[string]Value, len(track.Params))
	for _, param := range track.Params {
		if isMixerSourceParam(param.Name) {
			continue
		}
		v, err := projectValue(param.Value)
		if err != nil {
			return perc.HandParams{}, fmt.Errorf("%s: %w", param.Name, err)
		}
		values[param.Name] = v
	}
	return HandPercParamsFromValues(values)
}
