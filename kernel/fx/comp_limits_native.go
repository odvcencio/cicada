//go:build !tinygo

package fx

// Limits of the compressor in native builds. A score may set a threshold
// down to -60 dB (the sourced sidechain pump is -45 dB), a ratio up to 100
// (a ratio at infinity has a slope of 0.99) and an attack as short as 0.01 ms.
// The portable kernel keeps the narrower limits in comp_limits_portable.go.
const (
	compThresholdMin = -60.0
	compRatioMax     = 100.0
	// The attack minimum is 0.01 ms, written as the float32 nearest to it:
	// a live control carries a float32, and float32(0.01) is a little under
	// 0.01 as a float64, so a bound of exactly 0.01 would refuse the
	// registry row's own minimum. The threshold (-60) and the ratio (100) are
	// exact in float32. The documented limit is still 0.01 ms: the project
	// range check compares the written value against 0.01.
	compAttackMinMs = 0.00999999977648258209228515625
)

// CompLimits returns the compressor's native limits: the lowest threshold in
// dB, the highest ratio and the shortest attack in milliseconds. The catalog
// of controls reads them so that it states what the compressor accepts.
func CompLimits() (thresholdMinDB, ratioMax, attackMinMs float64) {
	return compThresholdMin, compRatioMax, .01
}

// capAutoMakeup limits automatic makeup gain to 24 dB, the limit of a written
// makeup. At -60 dB and 100:1 the formula gives 29.7 dB; the portable ranges
// reach 19 dB at most, so no portable render changes.
func capAutoMakeup(db float64) float64 {
	if db > 24 {
		return 24
	}
	return db
}
