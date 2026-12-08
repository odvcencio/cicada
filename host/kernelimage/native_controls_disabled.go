//go:build tinygo

package kernelimage

import "m31labs.dev/cicada/kernel"

// The WebAssembly kernels decode images and never encode one, so they carry no
// refusals for native-only controls.
func nativeOnlyControlRefusal(id kernel.ParamID) string { return "" }
