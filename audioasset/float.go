package audioasset

import (
	"encoding/binary"
	"fmt"
	"math"
)

// FloatWAVHeader returns a float32 WAV header for exactly frames interleaved
// frames. Keep the original RIFF bytes (and content pins) whenever they fit.
// RF64 adds a ds64 chunk with the true sizes and per-channel sample count.
func FloatWAVHeader(rate, channels int, frames int64) ([]byte, error) {
	if rate < 8000 || rate > 384000 || (channels != 1 && channels != 2) || frames < 1 || frames > (math.MaxInt64-80)/int64(channels*4) {
		return nil, fmt.Errorf("invalid float WAV dimensions: %d Hz, %d channels, %d frames", rate, channels, frames)
	}
	stride := channels * 4
	size := frames * int64(stride)
	var header [80]byte
	copy(header[8:], "WAVE")
	le := binary.LittleEndian
	offset := 12
	if size <= math.MaxUint32-36 {
		copy(header[:], "RIFF")
		le.PutUint32(header[4:], uint32(size+36))
		le.PutUint32(header[40:], uint32(size))
	} else {
		copy(header[:], "RF64")
		le.PutUint32(header[4:], math.MaxUint32)
		copy(header[12:], "ds64")
		le.PutUint32(header[16:], 28)
		le.PutUint64(header[20:], uint64(size+72))
		le.PutUint64(header[28:], uint64(size))
		le.PutUint64(header[36:], uint64(frames))
		offset += 36
		le.PutUint32(header[76:], math.MaxUint32)
	}
	format := header[offset:]
	copy(format, "fmt ")
	le.PutUint32(format[4:], 16)
	le.PutUint16(format[8:], 3)
	le.PutUint16(format[10:], uint16(channels))
	le.PutUint32(format[12:], uint32(rate))
	le.PutUint32(format[16:], uint32(rate*stride))
	le.PutUint16(format[20:], uint16(stride))
	le.PutUint16(format[22:], 32)
	copy(format[24:], "data")
	return header[:offset+32], nil
}
