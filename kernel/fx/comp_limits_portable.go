//go:build tinygo

package fx

// Limits of the compressor in the portable kernel: the values it has always
// had, so the core kernel's bytes do not change.
const (
	compThresholdMin = CompPortableThresholdMinDB
	compRatioMax     = CompPortableRatioMax
	compAttackMinMs  = CompPortableAttackMinMs
)

// capAutoMakeup is the identity: the portable ranges give at most 19 dB of
// automatic makeup.
func capAutoMakeup(db float64) float64 { return db }
