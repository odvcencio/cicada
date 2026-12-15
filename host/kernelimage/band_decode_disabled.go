//go:build tinygo && !band

package kernelimage

import (
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/voice/sample"
)

// bandDecodeEnabled marks this build as a non-band decoder: the header mask
// omits BandSubstrateFlag, so a band image is refused as incompatible
// before any band record is read, and every band reader below refuses by
// name. Together they keep the core kernel's decode path free of band code.
const bandDecodeEnabled = false

const bandImageFlags uint32 = 0
const bandSamplerFlags uint32 = 0

func readPackTaps(_ *reader, voices byte, err error) (byte, int, error) {
	if err == nil && voices&packTapsFlag != 0 {
		return 0, 0, imageError("band kernel required")
	}
	return voices, 0, err
}

func readExternalPackPCM(*reader, *sample.Region, uint32, uint32, byte) error {
	return imageError("band kernel required")
}

func readKitSamplerLane(*reader, uint16, uint16, *[]*engine.PackFactory, *engine.KitLaneBinding) error {
	return imageError("band kernel required")
}

func readBandKitLane(*reader, uint16, *engine.KitLaneBinding) error {
	return imageError("band kernel required")
}

func readBandBrassTrack(*reader, uint16, *engine.TrackConfig) error {
	return imageError("band kernel required")
}

func readBandChimeTrack(*reader, uint16, *engine.TrackConfig) error {
	return imageError("band kernel required")
}

func readBandStage(*reader, *engine.Config) error {
	return imageError("band kernel required")
}
