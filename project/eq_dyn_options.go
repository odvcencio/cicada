package project

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/fx/pro"
)

// The three settings of an eq with a dynamic band that belong to the whole
// effect, not to one band: dyn_attack and dyn_release time the detector's
// envelope, and key_highpass filters the key that comes from another track.
// They are not live: a dynamic EQ has no live controls.
var eqDynOptionNames = []string{"dyn_attack", "dyn_release", "key_highpass"}

func isEQDynOption(name string) bool {
	for _, n := range eqDynOptionNames {
		if n == name {
			return true
		}
	}
	return false
}

// eqDynOptionIsOff reports whether a key_highpass value is the word off.
func eqDynOptionIsOff(v Value) bool {
	return v.Unit == "enum" && v.Number == nil && v.Text == "off"
}

// eqDynOptionValue reads one of the three settings: the attack or the release
// in milliseconds, or the key high-pass in hertz (0 for off), within its range.
// The ranges are the kernel's (pro.DynAttackMinMS and the others); both sides of
// every comparison are float64, so a bound written as 0.1ms is inside it.
func eqDynOptionValue(name string, v Value) (float64, error) {
	var lo, hi float64
	unit, unitWord := "ms", "milliseconds"
	switch name {
	case "dyn_attack":
		lo, hi = pro.DynAttackMinMS, pro.DynAttackMaxMS
	case "dyn_release":
		lo, hi = pro.DynReleaseMinMS, pro.DynReleaseMaxMS
	case "key_highpass":
		if eqDynOptionIsOff(v) {
			return 0, nil
		}
		lo, hi = pro.KeyHighpassMinHz, pro.KeyHighpassMaxHz
		unit, unitWord = "hz", "off or hertz"
	default:
		return 0, fmt.Errorf("CICADA-PARAM: unknown eq parameter %s", name)
	}
	if v.Unit != unit || v.Number == nil || v.Text != "" || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
		return 0, fmt.Errorf("CICADA-PARAM: eq %s requires %s", name, unitWord)
	}
	if *v.Number < lo || *v.Number > hi {
		if name == "key_highpass" {
			return 0, fmt.Errorf("CICADA-PARAM: eq key_highpass must be off or %g to %g Hz, not %g Hz", lo, hi, *v.Number)
		}
		return 0, fmt.Errorf("CICADA-PARAM: eq %s must be %g to %g ms, not %g ms", name, lo, hi, *v.Number)
	}
	return *v.Number, nil
}

// EQDynOptionsOf lowers the three settings of an eq. It returns nil when none
// is written, so a dynamic EQ that writes none keeps the engine's defaults
// exactly (5 ms, 80 ms, no key filter).
func EQDynOptionsOf(effect Effect) (*pro.DynamicOptions, error) {
	opts := pro.DefaultDynamicOptions()
	written := false
	for _, name := range eqDynOptionNames {
		v, ok := effect.Params[name]
		if !ok {
			continue
		}
		written = true
		n, err := eqDynOptionValue(name, v)
		if err != nil {
			return nil, err
		}
		switch name {
		case "dyn_attack":
			opts.AttackMS = n
		case "dyn_release":
			opts.ReleaseMS = n
		default:
			opts.KeyHighpassHz = n
		}
	}
	if !written {
		return nil, nil
	}
	return &opts, nil
}

// eqDynOptionIsDefault reports whether a written value is the setting's
// default, which is always accepted: 5 ms, 80 ms, or off.
func eqDynOptionIsDefault(name string, v Value) bool {
	switch name {
	case "dyn_attack":
		return v.Unit == "ms" && v.Number != nil && *v.Number == pro.DynDefaultAttackMS
	case "dyn_release":
		return v.Unit == "ms" && v.Number != nil && *v.Number == pro.DynDefaultReleaseMS
	}
	return eqDynOptionIsOff(v)
}

// EQDynOptionsError refuses what the three settings cannot do. Each sentence
// starts with its diagnostic code (CICADA-PARAM, or CICADA-UNSUPPORTED for a
// placement), names the effect, the setting and the value, and says what to do.
// Writing a setting's default (5 ms, 80 ms, off) is always accepted.
//   - a value out of range or of the wrong unit;
//   - a setting on an eq with no dynamic band (set dyn_range on a band);
//   - key_highpass with no sidechain track, or on an eq that has none to give
//     (the master EQ listens to its own input).
func EQDynOptionsError(p *Project, effect Effect) error {
	if semanticEffectKind(effect) != "eq" {
		return nil
	}
	var first string
	for _, name := range eqDynOptionNames {
		v, ok := effect.Params[name]
		if !ok {
			continue
		}
		if _, err := eqDynOptionValue(name, v); err != nil {
			return fmt.Errorf("CICADA-PARAM: effect %s: %s", effect.ID, trimCode(err.Error()))
		}
		if first == "" && !eqDynOptionIsDefault(name, v) {
			first = name
		}
	}
	if first == "" {
		return nil
	}
	bands, sidechain, _, err := eqSpecFromValues(effect.Params)
	if err != nil {
		return nil // the band settings' own sentence comes first
	}
	// A band that moves has a dyn_range other than 0. A band with only a
	// dyn_thresh is static (EffectHasDynamicEQ counts it, which is a different
	// question), and the timing and the key filter would do nothing for it.
	hasDyn := false
	for i := range bands {
		hasDyn = hasDyn || bands[i].Enabled && bands[i].DynRangeDB != 0
	}
	if !hasDyn {
		return fmt.Errorf("CICADA-PARAM: effect %s: %s needs a dynamic band: set dyn_range to a value other than 0 on a band", effect.ID, first)
	}
	if v, ok := effect.Params["key_highpass"]; ok && !eqDynOptionIsDefault("key_highpass", v) {
		if p != nil && MasterHasInsert(p, effect.ID) {
			return fmt.Errorf("CICADA-UNSUPPORTED: effect %s: key_highpass is for an eq on a track or a group bus; a master eq listens to its own input", effect.ID)
		}
		if sidechain == "" {
			return fmt.Errorf("CICADA-PARAM: effect %s: key_highpass needs a sidechain track: add sidechain = <track>", effect.ID)
		}
	}
	return nil
}

// trimCode drops a leading "CICADA-XXX: " so a sentence can be given the
// effect's name and one code of its own.
func trimCode(s string) string {
	const prefix = "CICADA-PARAM: "
	if len(s) > len(prefix) && s[:len(prefix)] == prefix {
		return s[len(prefix):]
	}
	return s
}

// newMasterDynamicEQ builds the master stage of an eq with a dynamic band, with
// the attack, release and key filter the effect writes (the defaults for those
// it does not). The master listens to its own input, so a key filter, which
// needs a sidechain, is refused before this is reached.
func newMasterDynamicEQ(effect Effect, rate int, bands [4]pro.DynamicBand) (*pro.DynamicEQ, error) {
	opts := pro.DefaultDynamicOptions()
	written, err := EQDynOptionsOf(effect)
	if err != nil {
		return nil, err
	}
	if written != nil {
		opts = *written
	}
	if opts.KeyHighpassHz != 0 {
		return nil, fmt.Errorf("CICADA-UNSUPPORTED: effect %s: key_highpass is for an eq on a track or a group bus; a master eq listens to its own input", effect.ID)
	}
	stage, err := pro.NewDynamicEQWith(rate, bands, opts)
	if err != nil {
		return nil, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	return stage, nil
}
