package edit

import "m31labs.dev/cicada/internal/paramdefs"

// bitcrushSettingNames are the settings of a bitcrush, in the order the manual
// lists them. The ranges are in kernel/fx/pro/bitcrush.go
// (BitcrushParams.Validate); a test in this package compares the two.
var bitcrushSettingNames = []string{"bits", "rate", "mix"}

// bitcrushDescriptor describes one bitcrush setting for addeffect and setparam.
func bitcrushDescriptor(field string) (paramdefs.Descriptor, bool) {
	d := paramdefs.Descriptor{ID: "fx.bitcrush." + field, Source: field, Scope: "global", Curve: "linear", DisplayStep: 0.01}
	switch field {
	case "bits":
		d.Min, d.Max, d.DisplayStep = 4, 16, 1
	case "rate":
		d.Unit, d.Min, d.Max, d.DisplayStep = "Hz", 2000, 48000, 1
	case "mix":
		d.Min, d.Max = 0, 1
	default:
		return paramdefs.Descriptor{}, false
	}
	return d, true
}

// BitcrushSettingNames lists the bitcrush's settings, for tests.
func BitcrushSettingNames() []string { return append([]string{}, bitcrushSettingNames...) }

// BitcrushSettingDescriptor describes one bitcrush setting, for tests.
func BitcrushSettingDescriptor(field string) (paramdefs.Descriptor, bool) {
	return bitcrushDescriptor(field)
}
