package project

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/fx/pro"
)

// GateParamsFromValues compiles authored gate and expander settings. The
// string is the side-chain track ID, empty when the gate keys from its own
// input. Every setting is optional.
func GateParamsFromValues(values map[string]Value) (pro.GateParams, string, error) {
	p := pro.DefaultGateParams()
	var sidechain string
	for _, name := range sortedKeys(values) {
		v := values[name]
		switch name {
		case "sidechain":
			if v.Unit != "enum" || v.Number != nil || !validID(v.Text) {
				return p, "", fmt.Errorf("CICADA-PARAM: gate sidechain requires a track ID")
			}
			sidechain = v.Text
			continue
		case "key_highpass", "key_lowpass":
			dst, lo, hi := &p.KeyHighpassHz, 20.0, 2000.0
			if name == "key_lowpass" {
				dst, lo, hi = &p.KeyLowpassHz, 200, 20000
			}
			if v.Unit == "enum" && v.Number == nil && v.Text == "off" {
				*dst = 0
				continue
			}
			if v.Unit != "hz" || v.Number == nil || v.Text != "" || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
				return p, "", fmt.Errorf("CICADA-PARAM: gate %s requires off or hertz", name)
			}
			if *v.Number < lo || *v.Number > hi {
				return p, "", fmt.Errorf("CICADA-PARAM: gate %s must be off or %g to %g Hz", name, lo, hi)
			}
			*dst = *v.Number
			continue
		}
		var dst *float64
		unit := "unit"
		switch name {
		case "threshold":
			dst, unit = &p.ThresholdDB, "db"
		case "range":
			dst, unit = &p.RangeDB, "db"
		case "ratio":
			dst = &p.Ratio
		case "hysteresis":
			dst, unit = &p.HysteresisDB, "db"
		case "attack":
			dst, unit = &p.AttackMS, "ms"
		case "hold":
			dst, unit = &p.HoldMS, "ms"
		case "release":
			dst, unit = &p.ReleaseMS, "ms"
		case "lookahead":
			dst, unit = &p.LookaheadMS, "ms"
		default:
			return p, "", fmt.Errorf("CICADA-PARAM: unknown gate parameter %s", name)
		}
		if v.Number == nil || v.Text != "" || v.Unit != unit || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
			return p, "", fmt.Errorf("CICADA-PARAM: gate %s requires %s", name, unit)
		}
		*dst = *v.Number
	}
	if err := gateRangeCheck(p); err != nil {
		return p, "", err
	}
	return p, sidechain, nil
}

// gateRangeCheck names the setting that is out of range.
func gateRangeCheck(p pro.GateParams) error {
	for _, c := range []struct {
		name      string
		v, lo, hi float64
		unit      string
	}{
		{"threshold", p.ThresholdDB, -80, 0, " dB"},
		{"range", p.RangeDB, 0, 90, " dB"},
		{"ratio", p.Ratio, 1, 100, ""},
		{"hysteresis", p.HysteresisDB, 0, 12, " dB"},
		{"attack", p.AttackMS, .05, 250, " ms"},
		{"hold", p.HoldMS, 0, 2000, " ms"},
		{"release", p.ReleaseMS, 5, 4000, " ms"},
		{"lookahead", p.LookaheadMS, 0, 10, " ms"},
	} {
		if c.v < c.lo || c.v > c.hi {
			return fmt.Errorf("CICADA-PARAM: gate %s must be %g to %g%s", c.name, c.lo, c.hi, c.unit)
		}
	}
	return p.Validate()
}
