//go:build !tinygo

package engine

import "m31labs.dev/cicada/kernel"

// paramSlots is the number of parameter rows the engine keeps state for. Native
// builds hold every registry row in kernel.Params, so the state arrays take the
// whole count.
const paramSlots = kernel.ParamCount
