package edit

import "m31labs.dev/cicada/internal/paramdefs"

// eqChannelSettingName is the eq setting that picks the channel the EQ
// filters: stereo (the default), mid or side. It is a host-only row of
// internal/paramdefs, because no scene, lane or macro can move it;
// project.EQChannelOf reads it, and a test compares the two.
const eqChannelSettingName = "channel"

// eqChannelDescriptor describes the eq channel setting for addeffect and
// setparam.
func eqChannelDescriptor() paramdefs.Descriptor {
	d, _ := paramdefs.DeviceParam("eq", eqChannelSettingName, false)
	return d
}

// EQChannelValues lists the values of the eq channel setting, for tests.
func EQChannelValues() []string { return append([]string{}, eqChannelDescriptor().Values...) }
