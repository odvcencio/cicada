package project

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/voice/piano"
	"m31labs.dev/cicada/notation"
)

func isModeledPiano(p *Project, kind string) bool {
	if kind != "piano" {
		return false
	}
	for _, instrument := range p.Instruments {
		if instrument.ID == kind {
			return false
		}
	}
	for _, kit := range p.Kits {
		if kit.ID == kind {
			return false
		}
	}
	for _, sampler := range p.Samplers {
		if sampler.Name == kind {
			return false
		}
	}
	return true
}

// PianoParamsFromValues validates the modeled piano's authored controls.
// It returns a nil *piano.Params when all studio voicing controls are at their
// legacy defaults, preserving bit-identical output and equality checks.
func PianoParamsFromValues(values map[string]Value) (float32, *piano.Params, error) {
	var sustain float32
	params := piano.DefaultParams()
	hasStudio := false
	for _, name := range sortedKeys(values) {
		value := values[name]
		switch name {
		case "sustain":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) || *value.Number < 0 || *value.Number > 1 {
				return 0, nil, fmt.Errorf("piano sustain must be a unitless value from 0 to 1")
			}
			sustain = float32(*value.Number)
		case "octave":
			if err := validateOctaveValue(value); err != nil {
				return 0, nil, err
			}
		case "voicing":
			if value.Unit != "enum" || value.Number != nil {
				return 0, nil, fmt.Errorf("piano voicing requires a voicing name")
			}
			v, ok := piano.ParseVoicing(value.Text)
			if !ok {
				return 0, nil, fmt.Errorf("piano voicing %s is not one of legacy, concert, felt, bright, upright", value.Text)
			}
			params.Voicing = v
			hasStudio = true
		case "brightness", "felt", "body", "width":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) || *value.Number < 0 || *value.Number > 1 {
				return 0, nil, fmt.Errorf("piano %s must be a unitless value from 0 to 1", name)
			}
			switch name {
			case "brightness":
				params.Brightness = *value.Number
			case "felt":
				params.Felt = *value.Number
			case "body":
				params.Body = *value.Number
			case "width":
				params.Width = *value.Number
			}
			hasStudio = true
		case "voices":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) ||
				math.Trunc(*value.Number) != *value.Number || *value.Number < piano.MaxVoices || *value.Number > piano.MaxStudioVoices {
				return 0, nil, fmt.Errorf("piano voices must be an integer from %d to %d", piano.MaxVoices, piano.MaxStudioVoices)
			}
			params.Voices = int(*value.Number)
			hasStudio = true
		default:
			return 0, nil, fmt.Errorf("unknown piano parameter %s", name)
		}
	}
	if !hasStudio || params.IsLegacy() {
		return sustain, nil, nil
	}
	if err := params.Validate(); err != nil {
		return 0, nil, err
	}
	return sustain, &params, nil
}

// PianoSustainFromValues validates the modeled piano's authored controls and
// returns its sustain pedal setting.
func PianoSustainFromValues(values map[string]Value) (float32, error) {
	sustain, _, err := PianoParamsFromValues(values)
	return sustain, err
}

// CompilePianoParams compiles the modeled piano's authored settings for live
// and offline rendering.
func CompilePianoParams(track notation.Track) (float32, *piano.Params, error) {
	values := make(map[string]Value)
	for _, parameter := range track.Params {
		if IsMixerSourceParam(parameter.Name) {
			continue
		}
		value, err := projectValue(parameter.Value)
		if err != nil {
			return 0, nil, err
		}
		values[parameter.Name] = value
	}
	return PianoParamsFromValues(values)
}

// CompilePianoSustain compiles the same source control used by live playback.
func CompilePianoSustain(track notation.Track) (float32, error) {
	sustain, _, err := CompilePianoParams(track)
	return sustain, err
}

func pianoVoiceCount(values map[string]Value) int {
	if _, params, err := PianoParamsFromValues(values); err == nil && params != nil && params.Voices > piano.MaxVoices {
		return params.Voices
	}
	return piano.MaxVoices
}
