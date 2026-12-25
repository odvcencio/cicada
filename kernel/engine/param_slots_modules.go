//go:build tinygo && (keys || trackfx)

package engine

import "m31labs.dev/cicada/kernel"

// The keyboard and track-effects WebAssembly kernels size their parameter state
// arrays to their own table (stopping before native-only studio voice controls),
// keeping both lengths equal and zero-byte growth on portable WASM bundles.
const paramSlots = len(kernel.Params)

var _ [paramSlots - len(kernel.Params)]struct{}
var _ [len(kernel.Params) - paramSlots]struct{}
