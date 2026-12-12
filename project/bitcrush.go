package project

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/fx/pro"
)

// BitcrushParamsFromValues compiles authored bitcrush settings. Every setting
// is optional.
func BitcrushParamsFromValues(values map[string]Value) (pro.BitcrushParams, error) {
	p := pro.DefaultBitcrushParams()
	for _, name := range sortedKeys(values) {
		v := values[name]
		switch name {
		case "bits", "rate", "mix":
		default:
			return p, fmt.Errorf("CICADA-PARAM: unknown bitcrush parameter %s", name)
		}
		unit := "unit"
		if name == "rate" {
			unit = "hz"
		}
		if v.Number == nil || v.Text != "" || v.Unit != unit || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
			switch name {
			case "rate":
				return p, fmt.Errorf("CICADA-PARAM: bitcrush rate requires hertz, such as 26040Hz")
			case "bits":
				return p, fmt.Errorf("CICADA-PARAM: bitcrush bits requires a plain number, such as 12")
			}
			return p, fmt.Errorf("CICADA-PARAM: bitcrush mix requires a plain number from 0 to 1")
		}
		n := *v.Number
		switch name {
		case "bits":
			if n != math.Trunc(n) || n < 4 || n > 16 {
				return p, bitcrushRangeError(name)
			}
			p.Bits = int(n)
		case "rate":
			if n < 2000 || n > 48000 {
				return p, bitcrushRangeError(name)
			}
			p.RateHz = n
		case "mix":
			if n < 0 || n > 1 {
				return p, bitcrushRangeError(name)
			}
			p.Mix = n
		}
	}
	return p, p.Validate()
}

func bitcrushRangeError(name string) error {
	switch name {
	case "bits":
		return fmt.Errorf("CICADA-PARAM: bitcrush bits must be a whole number from 4 to 16")
	case "rate":
		return fmt.Errorf("CICADA-PARAM: bitcrush rate must be 2000 to 48000 Hz")
	}
	return fmt.Errorf("CICADA-PARAM: bitcrush mix must be 0 to 1")
}
