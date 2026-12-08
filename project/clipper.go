package project

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx/pro"
)

// ClipperParamsFromValues compiles authored clipper settings. Every setting is
// optional. The ranges are in kernel/fx/pro/clipper.go (ClipperParams.Validate);
// a test in internal/controls compares the two.
func ClipperParamsFromValues(values map[string]Value) (pro.ClipperParams, error) {
	p := pro.DefaultClipperParams()
	for _, name := range sortedKeys(values) {
		v := values[name]
		switch name {
		case "shape":
			if v.Unit != "enum" || v.Number != nil || (v.Text != "hard" && v.Text != "soft") {
				return p, clipperRangeError(name)
			}
			p.Shape = pro.ClipHard
			if v.Text == "soft" {
				p.Shape = pro.ClipSoft
			}
			continue
		case "oversample":
			if v.Unit != "enum" || v.Number != nil || (v.Text != "on" && v.Text != "off") {
				return p, clipperRangeError(name)
			}
			p.Oversample = v.Text == "on"
			continue
		case "ceiling", "knee", "mix":
		default:
			return p, fmt.Errorf("CICADA-PARAM: unknown clipper parameter %s", name)
		}
		unit := "db"
		if name == "mix" {
			unit = "unit"
		}
		if v.Number == nil || v.Text != "" || v.Unit != unit || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
			switch name {
			case "ceiling":
				return p, fmt.Errorf("CICADA-PARAM: clipper ceiling requires decibels, such as -4dB")
			case "knee":
				return p, fmt.Errorf("CICADA-PARAM: clipper knee requires decibels, such as 3dB")
			}
			return p, fmt.Errorf("CICADA-PARAM: clipper mix requires a plain number from 0 to 1")
		}
		n := *v.Number
		switch name {
		case "ceiling":
			if n < pro.ClipperMinCeilingDB || n > pro.ClipperMaxCeilingDB {
				return p, clipperRangeError(name)
			}
			p.CeilingDB = n
		case "knee":
			if n < 0 || n > 12 {
				return p, clipperRangeError(name)
			}
			p.KneeDB = n
		case "mix":
			if n < 0 || n > 1 {
				return p, clipperRangeError(name)
			}
			p.Mix = n
		}
	}
	return p, p.Validate()
}

func clipperRangeError(name string) error {
	switch name {
	case "ceiling":
		return fmt.Errorf("CICADA-PARAM: clipper ceiling must be -24 to 12 dB")
	case "shape":
		return fmt.Errorf("CICADA-PARAM: clipper shape must be hard or soft")
	case "knee":
		return fmt.Errorf("CICADA-PARAM: clipper knee must be 0 to 12 dB")
	case "oversample":
		return fmt.Errorf("CICADA-PARAM: clipper oversample must be on or off")
	}
	return fmt.Errorf("CICADA-PARAM: clipper mix must be 0 to 1")
}

// prepareMasterClipper builds a master clipper stage. The clipper is its own
// stereo processor: it reports its latency, and the master chain lines its
// limiter readings up with it.
func prepareMasterClipper(effect Effect, rate int) (engine.StereoProcessor, error) {
	params, err := ClipperParamsFromValues(effect.Params)
	if err != nil {
		return nil, err
	}
	c, err := pro.NewClipper(rate, params)
	if err != nil {
		return nil, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	return c, nil
}
