//go:build !tinygo

package kernelimage

import "m31labs.dev/cicada/kernel"

// nativeOnlyControlRefusal is the refusal text for a live control that only a
// native engine has, or "" for any other. The core WebAssembly kernel compiles
// this package to decode images, and has no use for the refusals the encoder
// raises; native_controls_disabled.go leaves them out of it.
// PortableControlRefusal is the text with which the image encoder refuses a
// live control that portable images do not play, or "" for a control they do.
// Hosts that send commands to a portable kernel use it to leave out the same
// controls, so the encoder and the host cannot disagree.
func PortableControlRefusal(id kernel.ParamID) string { return portableControlRefusal(id) }

func nativeOnlyControlRefusal(id kernel.ParamID) string {
	if id >= kernel.ParamTrackCompThreshold && id <= kernel.ParamTrackCompGain {
		return "portable images do not support live track compressor controls; play and render the score natively"
	}
	if id >= kernel.ParamInsertTrackS0C0 && id <= kernel.ParamInsertBusS7C5 {
		return "portable images do not support live insert controls; play and render the score natively"
	}
	if id >= kernel.ParamGranularShimmer && id <= kernel.ParamSoloWidth {
		return "portable images do not support live studio voice controls; play and render the score natively"
	}
	return ""
}
