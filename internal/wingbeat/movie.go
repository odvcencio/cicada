package wingbeat

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image/jpeg"
	"io"
	"math"
	"os"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/render"
)

// The movie, audio and video tracks all use the same sample clock. A video
// frame normally lasts 1600 samples. The last one ends exactly with the PCM.
const (
	Width        = 1280
	FPS          = 30
	frameSamples = Rate / FPS
)

type Progress struct {
	Frames  int   `json:"frames"`
	Total   int   `json:"total"`
	Samples int64 `json:"samples"`
}

// Look can hold a mix or sweep continuously to a second position.
type Look struct {
	Mix
	To *float64 `json:"to,omitempty"`
}

func (l Look) at(sample, total int64) Mix {
	m := l.Mix
	if l.To != nil {
		last := ((total - 1) / frameSamples) * frameSamples
		if last > 0 {
			m.Position = lerp(m.Position, *l.To, float64(sample)/float64(last))
		}
	}
	return m
}

// Movie writes a self-contained QuickTime file. The caller owns the output
// and publishes it only on success. The audio spool keeps memory independent
// of song length except for the sample tables, one entry per frame.
func (s *Score) Movie(ctx context.Context, dst io.WriteSeeker, song *notation.Score, root string, m Look, update func(Progress)) error {
	if err := m.Validate(); err != nil {
		return err
	}
	if m.To != nil && !(*m.To >= 0 && *m.To <= 1) {
		return fmt.Errorf("Wingbeat end position must be between 0 and 1")
	}
	audio, err := os.CreateTemp("", "cicada-wingbeat-*.wav")
	if err != nil {
		return err
	}
	defer os.Remove(audio.Name())
	defer audio.Close()
	opts := render.Options{SampleRate: Rate, Bits: 16, AssetDir: root, AssetRoot: root, Jobs: 1, TailSec: 3}
	report, err := render.WAV(song, opts, contextWriter{ctx, audio})
	if err != nil {
		return err
	}
	// Read only the data chunk of render.WAV, excluding tempo/meter metadata.
	var header [44]byte
	if _, err = audio.ReadAt(header[:], 0); err != nil {
		return err
	}
	if report.Frames <= 0 || string(header[36:40]) != "data" || int64(binary.LittleEndian.Uint32(header[40:])) != report.Frames*4 {
		return fmt.Errorf("Wingbeat expected stereo 16-bit PCM from the renderer")
	}
	return s.mux(ctx, dst, io.NewSectionReader(audio, 44, 4*report.Frames), report.Frames, m, update)
}

type contextWriter struct {
	ctx context.Context
	w   io.Writer
}

func (w contextWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.w.Write(p)
}

func (s *Score) mux(ctx context.Context, dst io.WriteSeeker, pcm io.Reader, samples int64, m Look, update func(Progress)) error {
	return muxMovie(ctx, dst, pcm, samples, Rate, false, func(start int64) (Frame, Mix) {
		return s.Frame(s.tempo.TickAtSample(start), nil), m.at(start, samples)
	}, update)
}

func muxMovie(ctx context.Context, dst io.WriteSeeker, pcm io.Reader, samples, rate int64, live bool, at func(int64) (Frame, Mix), update func(Progress)) error {
	if samples <= 0 || samples > math.MaxUint32 || rate < FPS || rate%FPS != 0 {
		return fmt.Errorf("unsupported Wingbeat duration or sample rate (%d samples at %d Hz)", samples, rate)
	}
	frameSamples, stride := rate/FPS, int64(4)
	if live {
		stride = 8
	}
	progress := Progress{Samples: samples, Total: int((samples + frameSamples - 1) / frameSamples)}
	video, audio := media{kind: "vide"}, media{kind: "soun"}
	ftyp := atom("ftyp", []byte("qt  "), words(0), []byte("qt  "))
	if _, err := dst.Write(ftyp); err != nil {
		return err
	}
	// Extended mdat and co64 offsets also cover movies over 4 GiB.
	if _, err := dst.Write(join(words(1), []byte("mdat"), make([]byte, 8))); err != nil {
		return err
	}
	pos := len64(ftyp) + 16
	c := NewCanvas(Width)
	var frame bytes.Buffer
	sound := make([]byte, stride*frameSamples)
	for start := int64(0); start < samples; start += frameSamples {
		if err := ctx.Err(); err != nil {
			return err
		}
		if update != nil && progress.Frames%5 == 0 {
			update(progress)
		}
		duration := min(samples-start, frameSamples)
		data := sound[:stride*duration]
		if _, err := io.ReadFull(pcm, data); err != nil {
			return err
		}
		frame.Reset()
		picture, mix := at(start)
		if picture.input {
			// Derive the pulse from the aligned audio actually in this picture.
			var peak float32
			for i := 0; i < len(data); i += 4 {
				v := math.Float32frombits(binary.LittleEndian.Uint32(data[i:]))
				peak = max(peak, v, -v)
			}
			picture.Level = max(picture.Level, min(1, 2*peak))
			picture.bass = max(picture.bass, float64(picture.Level)*.48)
		}
		if err := jpeg.Encode(&frame, c.Draw(picture, mix), &jpeg.Options{Quality: 90}); err != nil {
			return err
		}
		video.offsets = binary.BigEndian.AppendUint64(video.offsets, pos)
		video.sizes = binary.BigEndian.AppendUint32(video.sizes, uint32(frame.Len()))
		pos += uint64(frame.Len())
		audio.offsets = binary.BigEndian.AppendUint64(audio.offsets, pos)
		pos += len64(data)
		if _, err := dst.Write(frame.Bytes()); err != nil {
			return err
		}
		if _, err := dst.Write(data); err != nil {
			return err
		}
		progress.Frames++
	}
	if _, err := dst.Seek(int64(len(ftyp)+8), io.SeekStart); err != nil {
		return err
	}
	if _, err := dst.Write(binary.BigEndian.AppendUint64(nil, pos-len64(ftyp))); err != nil {
		return err
	}
	if _, err := dst.Seek(int64(pos), io.SeekStart); err != nil {
		return err
	}
	n := uint32(samples)
	mvhd := atom("mvhd", words(0, 0, 0, uint32(rate), n, 1<<16, 1<<24, 0, 0), identity, make([]byte, 24), words(3))
	if _, err := dst.Write(atom("moov", mvhd, video.track(1, n, uint32(rate), live), audio.track(2, n, uint32(rate), live))); err != nil {
		return err
	}
	if update != nil {
		update(progress)
	}
	return nil
}

func len64(b []byte) uint64       { return uint64(len(b)) }
func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
func words(v ...uint32) []byte {
	b := make([]byte, 0, len(v)*4)
	for _, x := range v {
		b = binary.BigEndian.AppendUint32(b, x)
	}
	return b
}
func atom(name string, parts ...[]byte) []byte {
	body := join(parts...)
	return join(words(uint32(8+len(body))), []byte(name), body)
}

var identity = words(1<<16, 0, 0, 0, 1<<16, 0, 0, 0, 1<<30)

type media struct {
	kind           string
	offsets, sizes []byte
}

// One video sample and one chunk of stereo sound per frame. stts maps
// samples to time, stsc samples to chunks, stsz and co64 locate the bytes.
func (m media) track(id, duration, rate uint32, live bool) []byte {
	frameSamples := rate / FPS
	count := uint32(len(m.offsets) / 8)
	last := duration - (count-1)*frameSamples
	w, h, vol := uint32(0), uint32(0), uint32(0)
	var info, entry, stts, stsc, stsz []byte
	if m.kind == "vide" {
		w, h = Width, Width*9/16
		info = atom("vmhd", words(1, 0, 0))
		entry = atom("jpeg", words(0, 1, 0, 0, 0, 0, w<<16|h, 72<<16, 72<<16, 0), []byte{0, 1}, make([]byte, 32), words(24<<16|0xffff))
		stts = words(0, 1, count, frameSamples)
		if count == 1 {
			stts = words(0, 1, 1, last)
		} else if last != frameSamples {
			stts = words(0, 2, count-1, frameSamples, 1, last)
		}
		stsc = words(0, 1, 1, 1, 1)
		stsz = join(words(0, 0, count), m.sizes)
	} else {
		vol = 1 << 24
		info = atom("smhd", words(0, 0))
		if live {
			// QuickTime sound description v2. Packed little-endian float32
			// preserves the player bits and rates above 65535 Hz.
			entry = atom("lpcm", words(0, 1, 2<<16, 0, 3<<16|16, 0xfffe0000, 1<<16, 72),
				binary.BigEndian.AppendUint64(nil, math.Float64bits(float64(rate))),
				words(2, 0x7f000000, 32, 9, 8, 1))
			stsz = words(0, 8, duration)
		} else {
			entry = atom("sowt", words(0, 1, 0, 0, 2<<16|16, 0, rate<<16))
			stsz = words(0, 4, duration)
		}
		stts = words(0, 1, duration, 1)
		stsc = words(0, 1, 1, frameSamples, 1)
		if count == 1 {
			stsc = words(0, 1, 1, last, 1)
		} else if last != frameSamples {
			stsc = words(0, 2, 1, frameSamples, 1, count, last, 1)
		}
	}
	tkhd := atom("tkhd", words(7, 0, 0, id, 0, duration, 0, 0, 0, vol), identity, words(w<<16, h<<16))
	mdhd := atom("mdhd", words(0, 0, 0, rate, duration, 0))
	hdlr := atom("hdlr", words(0), []byte("mhlr"+m.kind), make([]byte, 13))
	dinf := atom("dinf", atom("dref", words(0, 1), atom("url ", words(1))))
	table := atom("stbl", atom("stsd", words(0, 1), entry), atom("stts", stts), atom("stsc", stsc), atom("stsz", stsz), atom("co64", words(0, count), m.offsets))
	return atom("trak", tkhd, atom("mdia", mdhd, hdlr, atom("minf", info, dinf, table)))
}
