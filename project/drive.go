package project

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/fx"
)

// DriveParamsFromValues validates a built-in drive declaration in the typed
// project. Omitted fields use the versioned v1 defaults.
func DriveParamsFromValues(values map[string]Value) (fx.DriveParams, error) {
	params := fx.DefaultDriveParams()
	for _, name := range sortedKeys(values) {
		value := values[name]
		switch name {
		case "shape":
			if value.Unit != "enum" || value.Number != nil {
				return params, fmt.Errorf("drive shape requires soft, hard, fold, or diode")
			}
			switch value.Text {
			case "soft":
				params.Shape = fx.Soft
			case "hard":
				params.Shape = fx.Hard
			case "fold":
				params.Shape = fx.Fold
			case "diode":
				params.Shape = fx.Diode
			default:
				return params, fmt.Errorf("unknown drive shape %q", value.Text)
			}
		case "gain":
			if value.Unit != "db" || value.Number == nil {
				return params, fmt.Errorf("drive gain requires dB")
			}
			params.GainDB = *value.Number
		case "tone":
			if value.Unit != "hz" || value.Number == nil {
				return params, fmt.Errorf("drive tone requires Hz")
			}
			params.ToneHz = *value.Number
		case "mix":
			if value.Unit != "unit" || value.Number == nil {
				return params, fmt.Errorf("drive mix requires a unitless value")
			}
			params.Mix = *value.Number
		case "mode", "head_bump", "bias", "air":
			if _, err := DriveStudioFromValues(map[string]Value{name: value}); err != nil {
				return params, err
			}
		default:
			return params, fmt.Errorf("unknown drive parameter %s", name)
		}
	}
	if err := params.Validate(); err != nil {
		return params, err
	}
	return params, nil
}

// DriveStudioFromValues lowers optional native studio analog drive settings.
// It returns nil when all studio settings are at legacy defaults.
func DriveStudioFromValues(values map[string]Value) (*fx.DriveStudioParams, error) {
	studio := fx.DefaultDriveStudioParams()
	for _, name := range sortedKeys(values) {
		value := values[name]
		switch name {
		case "mode":
			if value.Unit != "enum" || value.Number != nil {
				return nil, fmt.Errorf("drive mode requires legacy, tape, console, tube or exciter")
			}
			mode, ok := fx.ParseDriveMode(value.Text)
			if !ok {
				return nil, fmt.Errorf("drive mode %s is not one of legacy, tape, console, tube, exciter", value.Text)
			}
			studio.Mode = mode
		case "head_bump":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return nil, fmt.Errorf("drive head_bump requires a unitless value")
			}
			studio.HeadBump = *value.Number
		case "bias":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return nil, fmt.Errorf("drive bias requires a unitless value")
			}
			studio.Bias = *value.Number
		case "air":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return nil, fmt.Errorf("drive air requires a unitless value")
			}
			studio.Air = *value.Number
		}
	}
	if err := studio.Validate(); err != nil {
		return nil, err
	}
	if studio.IsLegacy() {
		return nil, nil
	}
	return &studio, nil
}
