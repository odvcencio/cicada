package gosxhost

import (
	"encoding/binary"
	"errors"
)

// CIC1Info is what a host needs from a kernel image's 32-byte header: its
// opening tempo and the capability mask the image requires. It lives in
// this small package (no compiler, notation or host imports) so a game's
// js/wasm build, the score-pack reader and Studio all read the header the
// same way.
type CIC1Info struct {
	TempoMilli           uint32
	RequiredCapabilities uint32
}

// cic1MeterFlag is bit 7 of the CIC1 flags word (bytes 8:12). It mirrors
// kernelimage.MeterFlag in the host compiler package, which this package
// must not import: the flag means an appended meter table follows the
// image, so the score's bars are not 4/4 bars.
const cic1MeterFlag uint32 = 1 << 7

const cic1HeaderBytes = 32

// ParseCIC1Info validates an image's magic and header length, then derives
// its required capabilities: the 16 bits at bytes 30:32, the bits image
// versions 15 to 18 imply (16, 18, 19 and 21), and CapabilityMeters when
// the flags word carries cic1MeterFlag. A plain 4/4 image gains no bit, so
// its existing masks and pack bytes stay unchanged.
func ParseCIC1Info(image []byte) (CIC1Info, error) {
	if len(image) < cic1HeaderBytes || string(image[:4]) != "CIC1" {
		return CIC1Info{}, errors.New("gosxhost: image has no CIC1 header")
	}
	mask := uint32(binary.LittleEndian.Uint16(image[30:32]))
	version := int(binary.LittleEndian.Uint16(image[4:6]))
	for i, bit := range []uint{16, 18, 19, 21} {
		if version >= 15+i {
			mask |= 1 << bit
		}
	}
	if binary.LittleEndian.Uint32(image[8:12])&cic1MeterFlag != 0 {
		mask |= CapabilityMeters
	}
	return CIC1Info{
		TempoMilli:           binary.LittleEndian.Uint32(image[12:16]),
		RequiredCapabilities: mask,
	}, nil
}
