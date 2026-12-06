package edit

import "m31labs.dev/cicada/internal/paramdefs"

// gateSettingNames are the settings of a gate, in the order the manual lists
// them. The kernel limits are in kernel/fx/pro/gate.go (GateParams.Validate);
// a test in this package compares the two.
var gateSettingNames = []string{"threshold", "range", "ratio", "hysteresis", "attack", "hold", "release", "lookahead", "key_highpass", "key_lowpass", "sidechain"}

// gateDescriptor describes one gate setting for addeffect and setparam.
func gateDescriptor(field string) (paramdefs.Descriptor, bool) {
	d := paramdefs.Descriptor{ID: "fx.gate." + field, Source: field, Scope: "global", Curve: "linear", DisplayStep: 0.1}
	switch field {
	case "threshold":
		d.Unit, d.Min, d.Max = "dB", -80, 0
	case "range":
		d.Unit, d.Min, d.Max = "dB", 0, 90
	case "ratio":
		d.Min, d.Max = 1, 100
	case "hysteresis":
		d.Unit, d.Min, d.Max = "dB", 0, 12
	case "attack":
		d.Unit, d.Min, d.Max, d.DisplayStep = "ms", .05, 250, .01
	case "hold":
		d.Unit, d.Min, d.Max = "ms", 0, 2000
	case "release":
		d.Unit, d.Min, d.Max = "ms", 5, 4000
	case "lookahead":
		d.Unit, d.Min, d.Max = "ms", 0, 10
	case "key_highpass":
		d.Unit, d.Min, d.Max, d.Off, d.DisplayStep = "Hz", 20, 2000, true, 1
	case "key_lowpass":
		d.Unit, d.Min, d.Max, d.Off, d.DisplayStep = "Hz", 200, 20000, true, 1
	case "sidechain":
		d.Curve, d.Values = "enum", []string{"none"}
	default:
		return paramdefs.Descriptor{}, false
	}
	return d, true
}

// GateSettingNames lists the gate's settings, for tests.
func GateSettingNames() []string { return append([]string{}, gateSettingNames...) }

// GateSettingDescriptor describes one gate setting, for tests.
func GateSettingDescriptor(field string) (paramdefs.Descriptor, bool) { return gateDescriptor(field) }
