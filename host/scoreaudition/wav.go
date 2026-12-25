package scoreaudition

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

// stereo is a pair of channels of equal length. Analysis keeps the channels
// apart: averaging them first would cancel opposite-polarity material.
type stereo struct{ L, R []float32 }

func (s stereo) Len() int { return len(s.L) }

func (s stereo) Slice(lo, hi int) stereo { return stereo{s.L[lo:hi], s.R[lo:hi]} }

// readFloatWAV reads a float32 WAV. A mono file reads as two equal channels;
// more than two channels keep the first two.
func readFloatWAV(path string) (stereo, int, error) {
	var r stemReader
	s, err := r.read(path)
	return s, r.rate, err
}

// stemReader reuses one stereo buffer across tracks. A returned signal is
// valid until the next read. The WAV is read in chunks so the encoded file
// never occupies a second song-sized buffer.
type stemReader struct {
	dir  string
	rate int
	sig  stereo
	buf  []byte
}

func (r *stemReader) track(index int, id string) (stereo, error) {
	return r.read(filepath.Join(r.dir, fmt.Sprintf("%02d-%s.wav", index+1, id)))
}

func (r *stemReader) read(path string) (stereo, error) {
	f, err := os.Open(path)
	if err != nil {
		return stereo{}, err
	}
	defer f.Close()
	w, err := floatWAVHeader(f, path)
	if err != nil {
		return stereo{}, err
	}
	r.rate = int(w.rate)
	stride, frames := w.stride(), w.frames()
	if cap(r.sig.L) < frames {
		r.sig.L = make([]float32, frames)
	} else {
		r.sig.L = r.sig.L[:frames]
	}
	if cap(r.sig.R) < frames {
		r.sig.R = make([]float32, frames)
	} else {
		r.sig.R = r.sig.R[:frames]
	}
	chunkFrames := min(8192, max(1, 65536/stride))
	if cap(r.buf) < chunkFrames*stride {
		r.buf = make([]byte, chunkFrames*stride)
	}
	for at := 0; at < frames; {
		count := min(chunkFrames, frames-at)
		buf := r.buf[:count*stride]
		if _, err := f.ReadAt(buf, w.dataAt+int64(at)*int64(stride)); err != nil {
			return stereo{}, err
		}
		for j := 0; j < count; j++ {
			l := math.Float32frombits(binary.LittleEndian.Uint32(buf[j*stride:]))
			r.sig.L[at+j], r.sig.R[at+j] = l, l
			if w.channels > 1 {
				r.sig.R[at+j] = math.Float32frombits(binary.LittleEndian.Uint32(buf[j*stride+4:]))
			}
		}
		at += count
	}
	return r.sig, nil
}

type floatWAVInfo struct {
	channels     uint16
	rate         uint32
	dataAt, size int64
}

func (w floatWAVInfo) stride() int { return int(w.channels) * 4 }
func (w floatWAVInfo) frames() int { return int(w.size / int64(w.stride())) }

// floatWAVHeader validates the same header for size inspection and reading.
func floatWAVHeader(f *os.File, path string) (floatWAVInfo, error) {
	var w floatWAVInfo
	var head [12]byte
	if _, err := io.ReadFull(f, head[:]); err != nil || string(head[:4]) != "RIFF" || string(head[8:]) != "WAVE" {
		return w, fmt.Errorf("%s: not a WAV file", path)
	}
	var tag, channels, bits uint16
	var rate uint32
	var dataAt, size int64
	for pos := int64(12); dataAt == 0; {
		var chunk [8]byte
		if _, err := f.ReadAt(chunk[:], pos); err != nil {
			return w, fmt.Errorf("%s: no data chunk", path)
		}
		n := int64(binary.LittleEndian.Uint32(chunk[4:]))
		switch string(chunk[:4]) {
		case "fmt ":
			var body [16]byte
			if n < 16 {
				return w, fmt.Errorf("%s: short fmt chunk", path)
			}
			if _, err := f.ReadAt(body[:], pos+8); err != nil {
				return w, err
			}
			tag, channels = binary.LittleEndian.Uint16(body[:2]), binary.LittleEndian.Uint16(body[2:4])
			rate, bits = binary.LittleEndian.Uint32(body[4:8]), binary.LittleEndian.Uint16(body[14:16])
		case "data":
			dataAt, size = pos+8, n
		}
		pos += 8 + n + n&1
	}
	if tag != 3 || bits != 32 || channels == 0 || rate == 0 {
		return w, fmt.Errorf("%s: expected float32 WAV", path)
	}
	info, err := f.Stat()
	if err != nil {
		return w, err
	}
	if dataAt+size > info.Size() {
		return w, fmt.Errorf("%s: truncated data chunk", path)
	}
	return floatWAVInfo{channels: channels, rate: rate, dataAt: dataAt, size: size}, nil
}

func inspectFloatWAV(path string) (floatWAVInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return floatWAVInfo{}, err
	}
	defer f.Close()
	return floatWAVHeader(f, path)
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
	if len(frames) == 0 {
		return out, nil
	}
	// Peak frames tend to be close together. Read a bounded block around each
	// requested frame and reuse it while the subsequent requests stay nearby,
	// reducing ReadAt calls without retaining audio-sized data.
	const readBlockBytes = 64 << 10
	blockFrames := int64(max(1, readBlockBytes/int(stride)))
	buf := make([]byte, max(readBlockBytes, int(stride)))
	var blockStart int64 = -1
	var blockN int
	var blockErr error
	frameCount := dataSize / stride
	for i, frame := range frames {
		if frame < 0 {
			continue
		}
		frame64 := int64(frame)
		if frame64 >= frameCount {
			continue
		}
		at := frame64 * stride
		startFrame := frame64 / blockFrames * blockFrames
		if startFrame != blockStart {
			blockStart = startFrame
			blockAt := startFrame * stride
			blockSize := min(int64(len(buf)), dataSize-blockAt)
			blockN, blockErr = f.ReadAt(buf[:int(blockSize)], dataAt+blockAt)
		}
		off := int(at - blockStart*stride)
		if off+int(stride) > blockN {
			if blockErr != nil {
				return nil, blockErr
			}
			return nil, io.ErrUnexpectedEOF
		}
		sample := buf[off : off+int(stride)]
		out[i][0] = float64(math.Float32frombits(binary.LittleEndian.Uint32(sample[0:4])))
		out[i][1] = out[i][0]
		if channels > 1 {
			out[i][1] = float64(math.Float32frombits(binary.LittleEndian.Uint32(sample[4:8])))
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
