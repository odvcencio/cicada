package edit

import "m31labs.dev/cicada/internal/paramdefs"

// compKeySettingNames are the key filter settings of a compressor on a track or
// a group bus. They have no registry row. The limits are in
// kernel/fx/pro/keyfilter.go; a test in this package compares the two.
var compKeySettingNames = []string{"key_highpass", "key_lowpass"}

// compKeyDescriptor describes one key filter setting of a compressor for
// addeffect and setparam: off, or a frequency in hertz.
func compKeyDescriptor(field string) (paramdefs.Descriptor, bool) {
	d, ok := paramdefs.CompKeyDescriptor(field)
	d.Path = "" // an effect setting, written by its source name
	return d, ok
}

// CompKeyDescriptor describes one compressor key filter setting, for tests.
func CompKeyDescriptor(field string) (paramdefs.Descriptor, bool) { return compKeyDescriptor(field) }
