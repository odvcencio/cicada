//go:build tinygo && !keys && !trackfx

package engine

import "m31labs.dev/cicada/kernel"

// paramSlots is the number of parameter rows the engine keeps state for. The
// core WebAssembly kernel ends it before the live insert controls, which it does
// not have, so those rows add nothing to its state arrays or to the offsets of
// the fields after them. Its parameter table is shorter than this, so every
// index it can reach fits.
const paramSlots = int(kernel.ParamTrackCompThreshold)

// A compile-time check: the core parameter table (an array in this build) must
// fit in the state arrays. If it grew past paramSlots the length below would be
// negative and the build would stop, instead of the kernel trapping at run time.
var _ [paramSlots - len(kernel.Params)]struct{}
