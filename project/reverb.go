package project

import (
	"fmt"

	"m31labs.dev/cicada/kernel/fx"
)

func ReverbParamsFromValues(values map[string]Value) (fx.ReverbParams, error) {
	params := fx.DefaultReverbParams()
	studio := fx.DefaultReverbStudioParams()
	hasStudio := false
	for _, name := range sortedKeys(values) {
		value := values[name]
		if name == "mode" {
			if value.Unit != "enum" || value.Number != nil {
				return params, fmt.Errorf("reverb mode requires a mode name")
			}
			mode, ok := fx.ParseReverbMode(value.Text)
			if !ok {
				return params, fmt.Errorf("reverb mode %s is not one of legacy, hall, plate, room, chamber, shimmer", value.Text)
			}
			studio.Mode = mode
			hasStudio = true
			continue
		}
		if value.Number == nil {
			return params, fmt.Errorf("reverb %s requires a numeric value", name)
		}
		switch name {
		case "size":
			if value.Unit != "unit" {
				return params, fmt.Errorf("reverb size requires a unitless value")
			}
			params.Size = *value.Number
		case "decay":
			if value.Unit != "ms" {
				return params, fmt.Errorf("reverb decay requires a time")
			}
			params.DecaySec = *value.Number / 1000
		case "damp":
			if value.Unit != "hz" {
				return params, fmt.Errorf("reverb damp requires Hz")
			}
			params.DampHz = *value.Number
		case "highpass":
			if value.Unit != "hz" {
				return params, fmt.Errorf("reverb highpass requires Hz")
			}
			params.HighpassHz = *value.Number
		case "predelay":
			if value.Unit != "ms" {
				return params, fmt.Errorf("reverb predelay requires a time")
			}
			params.PredelayMs = *value.Number
		case "mix":
			if value.Unit != "unit" {
				return params, fmt.Errorf("reverb mix requires a unitless value")
			}
			params.Mix = *value.Number
		case "early":
			if value.Unit != "unit" {
				return params, fmt.Errorf("reverb early requires a unitless value")
			}
			studio.Early = *value.Number
			hasStudio = true
		case "diffusion":
			if value.Unit != "unit" {
				return params, fmt.Errorf("reverb diffusion requires a unitless value")
			}
			studio.Diffusion = *value.Number
			hasStudio = true
		case "mod":
			if value.Unit != "unit" {
				return params, fmt.Errorf("reverb mod requires a unitless value")
			}
			studio.Mod = *value.Number
			hasStudio = true
		case "bass_decay":
			if value.Unit != "unit" {
				return params, fmt.Errorf("reverb bass_decay requires a unitless value")
			}
			studio.BassDecay = *value.Number
			hasStudio = true
		case "width":
			if value.Unit != "unit" {
				return params, fmt.Errorf("reverb width requires a unitless value")
			}
			studio.Width = *value.Number
			hasStudio = true
		case "shimmer":
			if value.Unit != "unit" {
				return params, fmt.Errorf("reverb shimmer requires a unitless value")
			}
			studio.Shimmer = *value.Number
			hasStudio = true
		default:
			return params, fmt.Errorf("unknown reverb parameter %s", name)
		}
	}
	if hasStudio && !studio.IsDefault() {
		params.Studio = &studio
	}
	if err := params.Validate(); err != nil {
		return params, err
	}
	return params, nil
}
