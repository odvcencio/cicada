package sampleasset

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/kernel/stream"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// WAVSource retains a verified file, never resident PCM for the full asset.
// One worker owns ReadFrames and Close. The file must remain immutable while
// open, as with pinned sample regions. Hashing/admission happen before playback.
type WAVSource struct {
	file      *os.File
	reader    io.ReaderAt
	temporary bool
	header    audioasset.WAVHeader
	buffer    [1024 * 8]byte
}

func OpenStream(dir string, asset project.Asset) (*WAVSource, error) {
	return openStream(context.Background(), dir, asset)
}

func openStream(ctx context.Context, dir string, asset project.Asset) (*WAVSource, error) {
	return openWAV(ctx, dir, asset, nil)
}

func openWAV(ctx context.Context, dir string, asset project.Asset, pins *audioasset.PreviewPins) (*WAVSource, error) {
	if !notation.ValidAssetPath(asset.Path) || asset.Format != "wav" {
		return nil, fmt.Errorf("invalid streamed asset path or format")
	}
	root, err := os.OpenRoot(asset.Directory(dir))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(asset.Path)
	if err != nil {
		return nil, err
	}
	valid := false
	defer func() {
		if !valid {
			f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("streamed asset must be a regular file")
	}
	wav, err := pins.Inspect(ctx, f, info, asset.SHA256)
	if wav.SHA256 != "" && wav.SHA256 != asset.SHA256 {
		return nil, fmt.Errorf("streamed asset hash: expected %s; actual %s", asset.SHA256, wav.SHA256)
	}
	h := wav.Header
	if err != nil {
		return nil, err
	}
	if h.Frames != asset.Frames || h.RateHz != asset.RateHz || h.Channels != asset.Channels || h.RateHz > 192000 {
		return nil, fmt.Errorf("streamed asset dimensions differ or source rate is unsupported")
	}
	valid = true
	return &WAVSource{file: f, reader: wav.Reader, header: h}, nil
}

func (s *WAVSource) Asset(id uint32) stream.Asset {
	return stream.Asset{ID: id, Frames: s.header.Frames, RateHz: s.header.RateHz, Channels: s.header.Channels}
}
func (s *WAVSource) Close() error {
	err := s.file.Close()
	if s.temporary {
		if removeErr := os.Remove(s.file.Name()); err == nil {
			err = removeErr
		}
	}
	return err
}

// ReadFrames decodes bounded chunks with cancellation checks between reads.
// OS reads cannot always be interrupted; the render owner never waits on them.
func (s *WAVSource) ReadFrames(ctx context.Context, first int64, left, right []float32) error {
	return s.readFrames(ctx, first, left, right, s.buffer[:])
}

func (s *WAVSource) readFrames(ctx context.Context, first int64, left, right []float32, buffer []byte) error {
	if len(left) != len(right) || first < 0 || first > s.header.Frames || int64(len(left)) > s.header.Frames-first {
		return fmt.Errorf("invalid streamed PCM bounds")
	}
	reader := s.reader
	if reader == nil {
		reader = s.file // private prepared warp files
	}
	bytesPerSample := s.header.BitDepth / 8
	stride := bytesPerSample * s.header.Channels
	if stride <= 0 || stride > len(buffer) {
		return fmt.Errorf("invalid streamed PCM format")
	}
	blockFrames := len(buffer) / stride
	for base := 0; base < len(left); {
		if err := ctx.Err(); err != nil {
			return err
		}
		count := min(blockFrames, len(left)-base)
		data := buffer[:count*stride]
		if _, err := reader.ReadAt(data, s.header.DataOffset+(first+int64(base))*int64(stride)); err != nil {
			return err
		}
		l, r := left[base:base+count], right[base:base+count]
		valid := decodePlane(l, data, stride, bytesPerSample, s.header.Encoding == "float")
		if s.header.Channels == 1 {
			copy(r[:valid], l)
		} else {
			valid = decodePlane(r[:valid], data[bytesPerSample:], stride, bytesPerSample, s.header.Encoding == "float")
		}
		if valid < count {
			return fmt.Errorf("non-finite streamed PCM at frame %d", first+int64(base+valid))
		}
		base += count
	}
	return ctx.Err()
}

// Select the decoder once for a whole plane of interleaved PCM. Integer
// formats are always finite. Float files stop before the first bad sample.
func decodePlane(dst []float32, data []byte, stride, width int, floating bool) int {
	switch {
	case floating:
		for i := range dst {
			raw := binary.LittleEndian.Uint32(data[i*stride:])
			if raw&0x7f800000 == 0x7f800000 {
				return i
			}
			dst[i] = math.Float32frombits(raw)
		}
	case width == 2:
		for i := range dst {
			dst[i] = float32(int16(binary.LittleEndian.Uint16(data[i*stride:]))) / 32768
		}
	case width == 3:
		for i := range dst {
			b := data[i*stride:]
			v := int32(int8(b[2]))<<16 | int32(b[1])<<8 | int32(b[0])
			dst[i] = float32(v) / 8388608
		}
	default:
		for i := range dst {
			dst[i] = float32(int32(binary.LittleEndian.Uint32(data[i*stride:]))) / 2147483648
		}
	}
	return len(dst)
}
