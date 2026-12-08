//go:build !tinygo || keys || trackfx

package engine

import "m31labs.dev/cicada/kernel"

// paramSlots is the number of parameter rows the engine keeps state for. Native
// builds and the keyboard and track-effects WebAssembly kernels have a table
// that holds every registry row (the keyboard and track-effects kernels with a
// hole for each native-only one), so the state arrays take the whole count.
const paramSlots = kernel.ParamCount
