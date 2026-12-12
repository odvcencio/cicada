package fx

// The compressor's limits in the portable kernel, which the core WebAssembly
// build compiles: a threshold of -40 dB to 0 dB, a ratio of 1 to 20 and an
// attack of 0.1 ms to 100 ms. Native builds take wider limits
// (comp_limits_native.go); a portable image refuses a compressor outside these.
const (
	CompPortableThresholdMinDB = -40.0
	CompPortableRatioMax       = 20.0
	CompPortableAttackMinMs    = .1
)
