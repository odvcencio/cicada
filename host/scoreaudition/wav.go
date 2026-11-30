package scoreaudition

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
)

// stereo is a pair of channels of equal length. Analysis keeps the channels
// apart: averaging them first would cancel opposite-polarity material.
type stereo struct{ L, R []float32 }

func (s stereo) Len() int { return len(s.L) }

func (s stereo) Slice(lo, hi int) stereo { return stereo{s.L[lo:hi], s.R[lo:hi]} }

// readFloatWAV reads a float32 WAV. A mono file reads as two equal channels;
// more than two channels keep the first two.
func readFloatWAV(path string) (sig stereo, rate int, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return sig, 0, err
	}
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return sig, 0, fmt.Errorf("%s: not a WAV file", path)
	}
	var tag, channels, bits uint16
	var raw []byte
	for pos := 12; pos+8 <= len(data); {
		id, size := string(data[pos:pos+4]), int(binary.LittleEndian.Uint32(data[pos+4:pos+8]))
		body := data[pos+8 : min(len(data), pos+8+size)]
		switch id {
		case "fmt ":
			if len(body) < 16 {
				return sig, 0, fmt.Errorf("%s: short fmt chunk", path)
			}
			tag = binary.LittleEndian.Uint16(body[0:2])
			channels = binary.LittleEndian.Uint16(body[2:4])
			rate = int(binary.LittleEndian.Uint32(body[4:8]))
			bits = binary.LittleEndian.Uint16(body[14:16])
		case "data":
			raw = body
		}
		pos += 8 + size + size&1
	}
	if tag != 3 || bits != 32 || channels < 1 || rate <= 0 {
		return sig, 0, fmt.Errorf("%s: expected float32 WAV", path)
	}
	n := int(channels)
	frames := len(raw) / (4 * n)
	sig = stereo{L: make([]float32, frames), R: make([]float32, frames)}
	for i := 0; i < frames; i++ {
		sig.L[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*n*4:]))
		if n > 1 {
			sig.R[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[(i*n+1)*4:]))
		} else {
			sig.R[i] = sig.L[i]
		}
	}
	return sig, rate, nil
}

// readFloatWAVFrames reads a float32 WAV's samples at a few frames without
// loading the file: [frame][channel], zero past the end. A mono file gives
// both channels the same sample.
func readFloatWAVFrames(path string, frames []int) ([][2]float64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var head [12]byte
	if _, err := io.ReadFull(f, head[:]); err != nil || string(head[:4]) != "RIFF" || string(head[8:12]) != "WAVE" {
		return nil, fmt.Errorf("%s: not a WAV file", path)
	}
	var tag, channels, bits uint16
	var dataAt, dataSize int64
	for pos := int64(12); dataAt == 0; {
		var chunk [8]byte
		if _, err := f.ReadAt(chunk[:], pos); err != nil {
			return nil, fmt.Errorf("%s: no data chunk", path)
		}
		id, size := string(chunk[:4]), int64(binary.LittleEndian.Uint32(chunk[4:8]))
		switch id {
		case "fmt ":
			var body [16]byte
			if size < 16 {
				return nil, fmt.Errorf("%s: short fmt chunk", path)
			}
			if _, err := f.ReadAt(body[:], pos+8); err != nil {
				return nil, err
			}
			tag, channels, bits = binary.LittleEndian.Uint16(body[0:2]), binary.LittleEndian.Uint16(body[2:4]), binary.LittleEndian.Uint16(body[14:16])
		case "data":
			dataAt, dataSize = pos+8, size
		}
		pos += 8 + size + size&1
	}
	if tag != 3 || bits != 32 || channels < 1 {
		return nil, fmt.Errorf("%s: expected float32 WAV", path)
	}
	stride := int64(channels) * 4
	out := make([][2]float64, len(frames))
	buf := make([]byte, stride)
	for i, frame := range frames {
		at := int64(frame) * stride
		if frame < 0 || at+stride > dataSize {
			continue
		}
		if _, err := f.ReadAt(buf, dataAt+at); err != nil {
			return nil, err
		}
		out[i][0] = float64(math.Float32frombits(binary.LittleEndian.Uint32(buf[0:4])))
		out[i][1] = out[i][0]
		if channels > 1 {
			out[i][1] = float64(math.Float32frombits(binary.LittleEndian.Uint32(buf[4:8])))
		}
	}
	return out, nil
}

const maxReferenceWAVBytes = 256 << 20

// readAnyWAV reads PCM (16, 24, or 32-bit signed LE) or float32 WAV files into
// stereo float32 samples in [-1, 1]. Mono files duplicate into L and R.
func readAnyWAV(path string) (sig stereo, rate int, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return sig, 0, err
	}
	if info.Size() > maxReferenceWAVBytes {
		return sig, 0, fmt.Errorf("%s: reference WAV exceeds %d MiB limit", path, maxReferenceWAVBytes>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return sig, 0, err
	}
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return sig, 0, fmt.Errorf("%s: not a WAV file", path)
	}
	var tag, channels, bits uint16
	var subTag uint16
	var raw []byte
	for pos := 12; pos+8 <= len(data); {
		id := string(data[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		end := pos + 8 + size
		if end < pos+8 || end > len(data) {
			end = len(data)
		}
		body := data[pos+8 : end]
		switch id {
		case "fmt ":
			if len(body) < 16 {
				return sig, 0, fmt.Errorf("%s: short fmt chunk", path)
			}
			tag = binary.LittleEndian.Uint16(body[0:2])
			channels = binary.LittleEndian.Uint16(body[2:4])
			rate = int(binary.LittleEndian.Uint32(body[4:8]))
			bits = binary.LittleEndian.Uint16(body[14:16])
			if tag == 0xFFFE && len(body) >= 26 {
				subTag = binary.LittleEndian.Uint16(body[24:26])
			}
		case "data":
			raw = body
		}
		next := pos + 8 + size + (size & 1)
		if next <= pos {
			break
		}
		pos = next
	}
	if tag == 0xFFFE {
		tag = subTag
	}
	if channels < 1 || rate <= 0 || raw == nil {
		return sig, 0, fmt.Errorf("%s: incomplete WAV header or missing data chunk", path)
	}
	bytesPerSample := int(bits) / 8
	if (tag != 1 && tag != 3) || (tag == 3 && bits != 32) || (tag == 1 && bits != 16 && bits != 24 && bits != 32) {
		return sig, 0, fmt.Errorf("%s: unsupported WAV format (tag=%d bits=%d); expected 16/24/32-bit PCM or 32-bit float", path, tag, bits)
	}
	ch := int(channels)
	stride := ch * bytesPerSample
	if stride <= 0 {
		return sig, 0, fmt.Errorf("%s: invalid sample stride", path)
	}
	frames := len(raw) / stride
	sig = stereo{L: make([]float32, frames), R: make([]float32, frames)}
	decode := func(b []byte) float32 {
		if tag == 3 {
			return math.Float32frombits(binary.LittleEndian.Uint32(b[:4]))
		}
		switch bits {
		case 16:
			v := int16(binary.LittleEndian.Uint16(b[:2]))
			return float32(float64(v) / 32768.0)
		case 24:
			u := uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16
			if u&0x800000 != 0 {
				u |= 0xFF000000
			}
			return float32(float64(int32(u)) / 8388608.0)
		case 32:
			v := int32(binary.LittleEndian.Uint32(b[:4]))
			return float32(float64(v) / 2147483648.0)
		}
		return 0
	}
	for i := 0; i < frames; i++ {
		off := i * stride
		sig.L[i] = decode(raw[off : off+bytesPerSample])
		if ch > 1 {
			sig.R[i] = decode(raw[off+bytesPerSample : off+2*bytesPerSample])
		} else {
			sig.R[i] = sig.L[i]
		}
	}
	return sig, rate, nil
}
