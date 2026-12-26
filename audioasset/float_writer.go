package audioasset

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
)

// FloatWriter packs mono or stereo planes as little-endian float32 PCM.
// It batches small grains into fixed-size writes, independent of duration.
// Write a FloatWAVHeader separately for a WAV file. For mono, pass nil
// for the right plane. Call Flush after the final block.
type FloatWriter struct {
	dst    io.Writer
	buffer [32768]byte
	used   int
}

func NewFloatWriter(dst io.Writer) *FloatWriter { return &FloatWriter{dst: dst} }

func (p *FloatWriter) WriteFrames(left, right []float32) error {
	stride := 4
	if right != nil {
		if len(left) != len(right) {
			return fmt.Errorf("unequal stereo PCM lengths")
		}
		stride = 8
	}
	for len(left) > 0 {
		n := min((len(p.buffer)-p.used)/stride, len(left))
		data := p.buffer[p.used : p.used+n*stride]
		for i, v := range left[:n] {
			bits := math.Float32bits(v)
			if bits&0x7f800000 == 0x7f800000 {
				return fmt.Errorf("nonfinite output PCM")
			}
			binary.LittleEndian.PutUint32(data[i*stride:], bits)
			if right != nil {
				bits = math.Float32bits(right[i])
				if bits&0x7f800000 == 0x7f800000 {
					return fmt.Errorf("nonfinite output PCM")
				}
				binary.LittleEndian.PutUint32(data[i*stride+4:], bits)
			}
		}
		p.used += len(data)
		if p.used+stride > len(p.buffer) {
			if err := p.Flush(); err != nil {
				return err
			}
		}
		left = left[n:]
		if right != nil {
			right = right[n:]
		}
	}
	return nil
}

func (p *FloatWriter) Flush() error {
	if p.used == 0 {
		return nil
	}
	n, err := p.dst.Write(p.buffer[:p.used])
	if err != nil {
		return err
	}
	if n != p.used {
		return io.ErrShortWrite
	}
	p.used = 0
	return nil
}
