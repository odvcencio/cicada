package render

import (
	"fmt"
	"io"
)

// WriteStereo24 writes an already mixed stereo performance using the score
// renderer's quantizer and deterministic dither.
func WriteStereo24(w io.Writer, rate int, frames [][2]float32, seed uint64) error {
	if rate < 8000 || rate > 192000 || len(frames) > (1<<32-45)/6 {
		return fmt.Errorf("invalid stereo format or length")
	}
	enc, err := newWAVEncoder(24, true, seed, 1)
	if err != nil {
		return err
	}
	if err = writeWAVHeaderTempo(w, rate, 24, uint32(len(frames)*6), 0); err != nil {
		return err
	}
	var report Report
	var buf [4096 * 6]byte
	for len(frames) > 0 {
		n := min(len(frames), 4096)
		for i, v := range frames[:n] {
			for _, x := range v {
				if !(x >= -1 && x <= 1) {
					return fmt.Errorf("stereo sample outside full scale")
				}
			}
			enc.writeFrame(buf[i*6:], v[0], v[1], 1, &report)
		}
		if written, err := w.Write(buf[:n*6]); err != nil {
			return err
		} else if written != n*6 {
			return io.ErrShortWrite
		}
		frames = frames[n:]
	}
	return nil
}
