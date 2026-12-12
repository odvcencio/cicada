//go:build tinygo && (keys || trackfx)

package engine

import "m31labs.dev/cicada/kernel"

// The keyboard and track-effects WebAssembly kernels hold a table row for
// every registry row, with an empty row for each one they do not play (the
// native-only controls and the insert slots), and the engine keeps state for
// every row. Both lengths must be equal. If the table grew past paramSlots, or
// paramSlots past the table, one of the two lines below has a negative array
// length and the build stops, instead of the kernel trapping at run time.
var _ [paramSlots - len(kernel.Params)]struct{}
var _ [len(kernel.Params) - paramSlots]struct{}
