//go:build !tinygo && !js

package wingbeat

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"sync/atomic"

	"m31labs.dev/cicada/host/capture"
)

// Punch selects the audible part of a pass. The raw recording retains
// the handles on both sides, including through recovery.
type Punch struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// InputMix is opt-in. Gain applies only to the dry input in the movie.
// Positive offset advances late input after device timing compensation.
type InputMix struct {
	Clock    string       `json:"clock,omitempty"`
	Punch    *Punch       `json:"punch,omitempty"`
	Routes   []InputRoute `json:"routes,omitempty"`
	Source   string       `json:"source"`
	Gain     float32      `json:"gain"`
	OffsetMS float64      `json:"offset_ms"`
}

// MonoChannel returns the one-based device input or zero for other selections.
func (m InputMix) MonoChannel() int {
	raw, ok := strings.CutPrefix(m.Source, "mono")
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > capture.MaxInputChannels || strconv.Itoa(n) != raw {
		return 0
	}
	return n
}

func (m InputMix) Validate() error {
	if p := m.Punch; p != nil && (p.From < 0 || p.To <= p.From || p.To > 1<<40) {
		return fmt.Errorf("invalid punch range")
	}
	if m.Source == "routed" {
		if m.Gain != 1 {
			return fmt.Errorf("use the gain on each routed track")
		}
		if err := ValidateRoutes(m.Routes, capture.MaxInputChannels); err != nil {
			return err
		}
	} else if len(m.Routes) != 0 || m.MonoChannel() == 0 && m.Source != "stereo" {
		return fmt.Errorf("choose a mono input such as mono3, or stereo for inputs 1 and 2")
	}
	if !(m.Gain > 0 && m.Gain <= 2) {
		return fmt.Errorf("input_gain must be greater than 0 and at most 2")
	}
	if !(m.OffsetMS >= -500 && m.OffsetMS <= 500) {
		return fmt.Errorf("recording offset must be between -500 and 500 ms")
	}
	return nil
}

type InputStatus struct {
	TrackPeaks []float32 `json:"track_peaks,omitempty"`
	InputMix
	Timing   string  `json:"timing"`
	Advance  int     `json:"advance_frames"`
	Peak     float32 `json:"peak"`
	Dropouts uint64  `json:"dropouts"`
}

type stereo struct{ l, r float32 }
type inputBlock struct {
	samples []float32
	clock   capture.Block
	session uint64
	valid   bool
}

// The spool worker delays only the earlier stream. No callback waits for
// alignment. Only explicit multitrack sessions retain dry input. Reset
// the delay on resume so input from a later passage cannot bleed across a pause.
type inputWriter struct {
	width           int
	free            chan []float32
	channels        []int
	peaks           []trackMeter
	inputDelay      []float32
	separate        bool
	mix             InputMix
	session, device uint64
	started         bool
	advance         int
	ring            []stereo
	cursor, filled  int
	lastDrops       uint32
	drops           atomic.Uint64
	peak            atomic.Uint32
	timing          atomic.Pointer[InputStatus]
}

func (t *Take) InputStatus() *InputStatus {
	if t == nil || t.input == nil {
		return nil
	}
	w := t.input
	out := InputStatus{InputMix: w.mix, Timing: "waiting"}
	if v := w.timing.Load(); v != nil {
		out = *v
	}
	for i := range w.peaks {
		out.TrackPeaks = append(out.TrackPeaks, w.peaks[i].peak())
	}
	out.Dropouts = w.drops.Load()
	out.Peak = math.Float32frombits(w.peak.Load())
	for _, v := range out.TrackPeaks {
		out.Peak = max(out.Peak, v)
	}
	return &out
}

func (s *Stage) RecordingInput() bool {
	t := s.take.Load()
	return t != nil && t.input != nil
}

func (w *inputWriter) start(in *inputBlock) error {
	b := in.clock
	p := capture.Place(b)
	label := "period"
	switch p.Confidence {
	case capture.TimingTimestamps:
		label = "timestamps"
	case capture.TimingReportedLatency:
		label = "reported"
	}
	shift := p.RawEngineFrame - p.MappedEngineFrame + int64(math.Round(w.mix.OffsetMS*float64(b.SampleRate)/1000))
	if shift < -int64(b.SampleRate) || shift > int64(b.SampleRate) {
		return fmt.Errorf("Wingbeat input clock differs by more than a second")
	}
	w.advance = int(shift)
	w.session, w.device, w.started = in.session, b.DeviceEpoch, true
	w.cursor, w.filled, w.lastDrops = 0, 0, b.DeviceDropouts
	w.ring = make([]stereo, max(0, w.advance))
	w.inputDelay = make([]float32, max(0, -w.advance)*w.width)
	w.timing.Store(&InputStatus{InputMix: w.mix, Timing: label, Advance: w.advance})
	return nil
}

func writeSample(p []byte, x stereo) error {
	l, r := math.Float32bits(x.l), math.Float32bits(x.r)
	if l&0x7fffffff >= 0x7f800000 || r&0x7fffffff >= 0x7f800000 {
		return fmt.Errorf("Wingbeat received non-finite audio")
	}
	binary.LittleEndian.PutUint32(p, l)
	binary.LittleEndian.PutUint32(p[4:], r)
	return nil
}

func (w *inputWriter) stride() int {
	if w.separate {
		return 8 + 4*w.width
	}
	return 8
}
func (w *inputWriter) sample(buf []byte, program stereo, mic []float32) error {
	if !w.separate {
		if mic == nil {
			return writeSample(buf, program)
		}
		return writeSample(buf, stereo{program.l + float32(mic[0]*w.mix.Gain), program.r + float32(mic[1]*w.mix.Gain)})
	}
	if err := writeSample(buf, program); err != nil {
		return err
	}
	if mic == nil {
		clear(buf[8:w.stride()])
		return nil
	}
	for c, x := range mic {
		bits := math.Float32bits(x)
		if bits&0x7fffffff >= 0x7f800000 {
			return fmt.Errorf("Wingbeat received non-finite input")
		}
		binary.LittleEndian.PutUint32(buf[8+c*4:], bits)
	}
	return nil
}

func (w *inputWriter) write(dst io.Writer, b *block, buf []byte) error {
	in := &b.input
	if !in.valid {
		return fmt.Errorf("Wingbeat lost the selected input channel or sample rate, check Studio audio settings")
	}
	if !w.started || w.session != in.session || w.device != in.clock.DeviceEpoch {
		if err := w.flush(dst, buf); err != nil {
			return err
		}
		if err := w.start(in); err != nil {
			return err
		}
	}
	if in.clock.DeviceDropouts > w.lastDrops {
		w.drops.Add(uint64(in.clock.DeviceDropouts - w.lastDrops))
	}
	w.lastDrops = in.clock.DeviceDropouts
	if in.clock.GapFrames != 0 || in.clock.Flags != 0 {
		w.drops.Add(1)
	}
	n := 0
	for i := 0; i < b.n; i++ {
		program := stereo{b.left[i], b.right[i]}
		mic := in.samples[i*w.width : (i+1)*w.width]
		if w.advance < 0 {
			delayed := w.inputDelay[w.cursor*w.width:]
			for c := range mic {
				mic[c], delayed[c] = delayed[c], mic[c]
			}
			w.cursor = (w.cursor + 1) % (-w.advance)
		} else if w.advance > 0 {
			program, w.ring[w.cursor] = w.ring[w.cursor], program
			w.cursor = (w.cursor + 1) % len(w.ring)
			if w.filled < len(w.ring) {
				w.filled++
				continue
			}
		}
		if err := w.sample(buf[n:], program, mic); err != nil {
			return err
		}
		n += w.stride()
	}
	if n == 0 {
		return nil
	}
	_, err := dst.Write(buf[:n])
	return err
}

// Preserve the exact transport duration even if capture ends inside a
// device period. Never append or replay input beyond the take boundary.
func (w *inputWriter) flush(dst io.Writer, buf []byte) error {
	if w.advance <= 0 {
		return nil
	}
	i := (w.cursor + len(w.ring) - w.filled) % len(w.ring)
	for w.filled > 0 {
		n := min(w.filled, len(buf)/w.stride())
		for j := 0; j < n; j++ {
			if err := w.sample(buf[j*w.stride():], w.ring[i], nil); err != nil {
				return err
			}
			i = (i + 1) % len(w.ring)
		}
		if _, err := dst.Write(buf[:n*w.stride()]); err != nil {
			return err
		}
		w.filled -= n
	}
	return nil
}
