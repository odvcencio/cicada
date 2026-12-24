//go:build !tinygo && !js

package wingbeat

import (
	"encoding/binary"
	"fmt"
	"math"
	"regexp"
	"strings"
	"sync/atomic"

	"m31labs.dev/cicada/host/capture"
)

// InputRoute names a dry WAV track. Channels are one-based, in device
// order. A zero Right selects mono. Gain affects only the stereo movie.
type InputRoute struct {
	Track   string  `json:"track"`
	Channel int     `json:"channel"`
	Right   int     `json:"right,omitempty"`
	Gain    float32 `json:"gain"`
}

var trackName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,47}$`)

func (r InputRoute) Width() int {
	if r.Right != 0 {
		return 2
	}
	return 1
}

func (r InputRoute) Validate(channels int) error {
	if !trackName.MatchString(r.Track) {
		return fmt.Errorf("track must start with a letter or digit and use up to 48 letters, digits, underscores or hyphens")
	}
	if r.Channel < 1 || r.Channel > channels || r.Right < 0 || r.Right > channels || r.Channel == r.Right {
		return fmt.Errorf("track %s needs one input or two distinct inputs from 1 to %d", r.Track, channels)
	}
	if !(r.Gain > 0 && r.Gain <= 2) {
		return fmt.Errorf("track %s needs input_gain greater than 0 and at most 2", r.Track)
	}
	return nil
}

func ValidateRoutes(routes []InputRoute, channels int) error {
	if len(routes) == 0 {
		return fmt.Errorf("arm at least one input track")
	}
	seen := map[string]bool{}
	total := 0
	for _, r := range routes {
		if err := r.Validate(channels); err != nil {
			return err
		}
		key := strings.ToLower(r.Track)
		if seen[key] {
			return fmt.Errorf("duplicate input track %s", r.Track)
		}
		seen[key] = true
		total += r.Width()
	}
	if total > capture.MaxInputChannels {
		return fmt.Errorf("armed tracks exceed %d recorded channels", capture.MaxInputChannels)
	}
	return nil
}

func (m InputMix) width() int {
	if len(m.Routes) == 0 {
		return 2
	} // legacy stereo spool, including mono duplicated to both sides
	width := 0
	for _, r := range m.Routes {
		width += r.Width()
	}
	return width
}

func (m InputMix) movieSample(p []byte) stereo {
	sample := func(i int) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(p[4*i:])) }
	out := stereo{sample(0), sample(1)}
	if len(m.Routes) == 0 {
		return stereo{out.l + float32(sample(2)*m.Gain), out.r + float32(sample(3)*m.Gain)}
	}
	pos := 2
	for _, r := range m.Routes {
		out.l += float32(sample(pos) * r.Gain)
		out.r += float32(sample(pos+r.Width()-1) * r.Gain)
		pos += r.Width()
	}
	return out
}

// Hold transients across the 500 ms Studio poll. Pack the remaining
// sample count and the peak into one snapshot so callers never consume
// each other's readings. The live visual still gets the current block.
type trackMeter struct{ value atomic.Uint64 }

func (m *trackMeter) peak() float32 {
	return math.Float32frombits(uint32(m.value.Load()))
}

func (m *trackMeter) observe(level float32, frames, rate int) {
	last := m.value.Load()
	remaining := int(last>>32) - frames
	bits := math.Float32bits(level)
	if remaining > 0 && bits < uint32(last) {
		bits = uint32(last)
	} else {
		remaining = rate * 3 / 4
	}
	m.value.Store(uint64(remaining)<<32 | uint64(bits))
}

// The callback borrows one preallocated block and the disk worker returns
// it after copying. A stalled writer cannot force an allocation or a wait.
func newInputWriter(m InputMix, separate bool, slots int) *inputWriter {
	width := m.width()
	w := &inputWriter{mix: m, separate: separate, width: width, free: make(chan []float32, slots), peaks: make([]trackMeter, len(m.Routes))}
	samples := make([]float32, slots*256*width)
	for range slots {
		n := 256 * width
		w.free <- samples[:n:n]
		samples = samples[n:]
	}
	if len(m.Routes) == 0 {
		a, b := 0, 1
		if n := m.MonoChannel(); n > 0 {
			a, b = n-1, n-1
		}
		w.channels = []int{a, b}
	} else {
		for _, r := range m.Routes {
			w.channels = append(w.channels, r.Channel-1)
			if r.Right > 0 {
				w.channels = append(w.channels, r.Right-1)
			}
		}
	}
	return w
}

// Copy only selected channels. Period slices may be reused as soon as
// ObserveInput returns, including when a device has more channels than lanes.
func (b *block) selectInput(w *inputWriter, clock capture.Block, session uint64, in [][]float32, start int) float32 {
	if start < 0 || clock.SampleRate != b.state.Rate {
		return 0
	}
	for _, ch := range w.channels {
		if ch >= len(in) || start > len(in[ch])-b.n {
			return 0
		}
	}
	b.input.clock, b.input.session, b.input.valid = clock, session, true
	var peak, trackPeak float32
	track, next := 0, 0
	if len(w.peaks) > 0 {
		next = w.mix.Routes[0].Width()
	}
	for c, ch := range w.channels {
		for i, x := range in[ch][start : start+b.n] {
			b.input.samples[i*w.width+c] = x
			trackPeak = max(trackPeak, x, -x)
		}
		if c+1 == next {
			level := trackPeak * w.mix.Routes[track].Gain
			if !(level >= 0 && level <= math.MaxFloat32) {
				return level
			}
			w.peaks[track].observe(level, b.n, b.state.Rate)
			peak = max(peak, level)
			trackPeak = 0
			track++
			if track < len(w.peaks) {
				next += w.mix.Routes[track].Width()
			}
		}
	}
	return max(peak, trackPeak*w.mix.Gain)
}
