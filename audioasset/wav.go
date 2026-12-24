// Package audioasset verifies immutable audio files without decoding samples.
package audioasset

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"math"
)

type WAVHeader struct {
	RateHz, Channels, BitDepth int // BitDepth is the sample container width.
	Frames                     int64
	DataOffset                 int64  // first PCM byte, validated against RIFF size
	DataBytes                  int64  // PCM payload size, excluding the data chunk header and pad
	Encoding                   string // pcm or float
}

// Chunk is one validated RIFF chunk: where its header starts and how large
// its payload is (the header and any pad byte are not counted in Size).
type Chunk struct {
	ID     string
	Offset int64
	Size   int64
}

// Layout is a WAVHeader plus every chunk the bounded RIFF scan validated,
// in file order, so a caller can locate chunks by their checked offsets
// instead of assuming a fixed header layout.
type Layout struct {
	Header   WAVHeader
	Chunks   []Chunk
	FileSize int64
}

// SHA256 hashes exact file bytes, including headers and ancillary chunks.
func SHA256(r io.Reader) (string, error) {
	hash := sha256.New()
	if _, err := io.Copy(hash, r); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

// ReadWAVHeader scans bounded RIFF chunks and validates their dimensions. It
// never reads or allocates the audio payload. RF64 files must use a leading
// ds64 chunk and a single large data chunk without a size table.
func ReadWAVHeader(r io.ReadSeeker) (WAVHeader, error) {
	header, _, _, err := readWAV(r)
	return header, err
}

// ReadWAVLayout is ReadWAVHeader plus the validated chunk list and file
// size, for callers that must find a chunk (such as a trailing metadata
// chunk) at its actual offset in a tagged file.
func ReadWAVLayout(r io.ReadSeeker) (Layout, error) {
	header, chunks, size, err := readWAV(r)
	return Layout{Header: header, Chunks: chunks, FileSize: size}, err
}

func readWAV(r io.ReadSeeker) (WAVHeader, []Chunk, int64, error) {
	var h WAVHeader
	var chunks []Chunk
	var fileSize int64
	invalid := func(reason string) (WAVHeader, []Chunk, int64, error) {
		return h, chunks, fileSize, fmt.Errorf("expected valid PCM 16/24/32 or float32 mono/stereo RIFF WAV; actual %s", reason)
	}
	size, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return h, chunks, fileSize, err
	}
	fileSize = size
	if _, err = r.Seek(0, io.SeekStart); err != nil {
		return h, chunks, fileSize, err
	}
	var riff [12]byte
	if _, err = io.ReadFull(r, riff[:]); err != nil {
		return invalid("truncated RIFF header")
	}
	rf64 := string(riff[:4]) == "RF64"
	if (!rf64 && string(riff[:4]) != "RIFF") || string(riff[8:]) != "WAVE" {
		return invalid("non-WAV header")
	}
	limit := int64(binary.LittleEndian.Uint32(riff[4:8])) + 8
	var largeData, sampleCount int64
	if rf64 {
		if limit != math.MaxUint32+8 || size < 48 {
			return invalid("missing RF64 sentinel or ds64")
		}
		limit = size
	}
	if limit != size || limit < 12 {
		return invalid(fmt.Sprintf("RIFF size %d, file size %d", limit, size))
	}
	fmtSeen, dataSeen := false, false
	var dataBytes int64
	var alignment int
	for offset := int64(12); offset < limit; {
		if limit-offset < 8 {
			return invalid("truncated chunk header")
		}
		if _, err = r.Seek(offset, io.SeekStart); err != nil {
			return h, chunks, fileSize, err
		}
		var chunk [8]byte
		if _, err = io.ReadFull(r, chunk[:]); err != nil {
			return h, chunks, fileSize, err
		}
		length := int64(binary.LittleEndian.Uint32(chunk[4:]))
		start := offset + 8
		if rf64 {
			switch string(chunk[:4]) {
			case "ds64":
				if offset != 12 || length != 28 {
					return invalid("expected leading 28-byte ds64")
				}
				var ds [28]byte
				if _, err := io.ReadFull(r, ds[:]); err != nil || binary.LittleEndian.Uint64(ds[:]) != uint64(size-8) || binary.LittleEndian.Uint32(ds[24:]) != 0 {
					return invalid("inconsistent RF64 size or unsupported size table")
				}
				largeData = int64(binary.LittleEndian.Uint64(ds[8:]))
				sampleCount = int64(binary.LittleEndian.Uint64(ds[16:]))
				if largeData <= 0 || sampleCount <= 0 {
					return invalid("invalid RF64 dimensions")
				}
			case "data":
				if length != math.MaxUint32 {
					return invalid("expected RF64 data sentinel")
				}
				length = largeData
			}
			if offset == 12 && largeData == 0 {
				return invalid("missing leading ds64")
			}
		}
		if length > limit-start {
			return invalid("chunk exceeds RIFF size")
		}
		chunks = append(chunks, Chunk{ID: string(chunk[:4]), Offset: offset, Size: length})
		switch string(chunk[:4]) {
		case "fmt ":
			if fmtSeen || length < 16 {
				return invalid("duplicate or short fmt chunk")
			}
			fmtSeen = true
			var format [16]byte
			if _, err = io.ReadFull(r, format[:]); err != nil {
				return h, chunks, fileSize, err
			}
			code := binary.LittleEndian.Uint16(format[:2])
			h.Channels = int(binary.LittleEndian.Uint16(format[2:4]))
			h.RateHz = int(binary.LittleEndian.Uint32(format[4:8]))
			alignment = int(binary.LittleEndian.Uint16(format[12:14]))
			h.BitDepth = int(binary.LittleEndian.Uint16(format[14:]))
			if code == 0xfffe {
				// WAVEFORMATEXTENSIBLE adds cbSize, valid bits, a channel mask,
				// and a full subtype GUID. Read only this fixed-size extension;
				// any further format bytes remain bounded by the RIFF chunk.
				if length < 40 {
					return invalid("short extensible fmt chunk")
				}
				var extension [24]byte
				if _, err = io.ReadFull(r, extension[:]); err != nil {
					return invalid("truncated extensible fmt chunk")
				}
				extra := int64(binary.LittleEndian.Uint16(extension[:2]))
				if extra < 22 || extra > length-18 {
					return invalid("inconsistent extensible fmt size")
				}
				validBits := int(binary.LittleEndian.Uint16(extension[2:4]))
				if validBits < 1 || validBits > h.BitDepth {
					return invalid("invalid extensible valid-bit count")
				}
				mask := binary.LittleEndian.Uint32(extension[4:8])
				if mask != 0 && !(h.Channels == 1 && mask == 4) && !(h.Channels == 2 && mask == 3) {
					return invalid("unsupported extensible channel layout")
				}
				switch [16]byte(extension[8:]) {
				case [16]byte{1, 0, 0, 0, 0, 0, 0x10, 0, 0x80, 0, 0, 0xaa, 0, 0x38, 0x9b, 0x71}:
					// PCM with fewer valid bits is left-aligned, so decoding
					// the full signed container preserves its amplitude.
					code = 1
				case [16]byte{3, 0, 0, 0, 0, 0, 0x10, 0, 0x80, 0, 0, 0xaa, 0, 0x38, 0x9b, 0x71}:
					if validBits != 32 {
						return invalid("float extensible valid-bit count must be 32")
					}
					code = 3
				default:
					return invalid("unsupported extensible subtype GUID")
				}
			}
			if code == 1 && (h.BitDepth == 16 || h.BitDepth == 24 || h.BitDepth == 32) {
				h.Encoding = "pcm"
			} else if code == 3 && h.BitDepth == 32 {
				h.Encoding = "float"
			} else {
				return invalid(fmt.Sprintf("encoding %d, %d bits", code, h.BitDepth))
			}
			if h.Channels < 1 || h.Channels > 2 || h.RateHz < 8000 || h.RateHz > 384000 || alignment != h.Channels*h.BitDepth/8 || int64(binary.LittleEndian.Uint32(format[8:12])) != int64(h.RateHz)*int64(alignment) {
				return invalid("inconsistent rate, channels, or block alignment")
			}
		case "data":
			if dataSeen {
				return invalid("duplicate data chunk")
			}
			dataSeen = true
			dataBytes = length
			h.DataOffset = start
			h.DataBytes = length
		}
		offset = start + length
		if length&1 != 0 {
			if offset == limit {
				return invalid("missing chunk padding")
			}
			offset++
		}
	}
	if !fmtSeen || !dataSeen || dataBytes == 0 || alignment == 0 || dataBytes%int64(alignment) != 0 {
		return invalid("missing fmt/data or incomplete source frame")
	}
	h.Frames = dataBytes / int64(alignment)
	if rf64 && h.Frames != sampleCount {
		return invalid("inconsistent RF64 sample count")
	}
	return h, chunks, fileSize, nil
}
