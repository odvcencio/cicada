//go:build linux || windows || darwin

package audiobackend

import (
	"errors"
	"fmt"
	"math"
	"sync/atomic"
	"time"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/tymbal"
)

// WASAPI shared endpoints run at their own mix rates. When these differ,
// the input producer and output consumer share only a bounded SPSC ring.
// The output clock still determines all Studio sample and movie positions.
const (
	filterTaps   = 64
	filterPhases = 512
)

type rateBridge struct {
	ring          [][]float32
	nanos         []int64
	mask          int64
	written, free atomic.Int64
	lost          atomic.Uint64
	inputDrops    atomic.Uint32
	discontinuity atomic.Bool

	// Written only by the output callback after initialization.
	samples                             [][]float32
	table                               [filterPhases][filterTaps]float32
	inRate, outRate                     int
	nominal, target, position, filtered float64
	primed                              bool
}

func newRateBridge(input, output tymbal.Actual) *rateBridge {
	ratio := float64(input.SampleRate) / float64(output.SampleRate)
	period := max(input.Period, (output.Period*input.SampleRate+output.SampleRate-1)/output.SampleRate)
	target := 3*period + filterTaps
	size := 1
	for size < 4*target {
		size *= 2
	}
	b := &rateBridge{inRate: input.SampleRate, outRate: output.SampleRate, nominal: ratio, target: float64(target), ring: make([][]float32, input.InChannels), nanos: make([]int64, size), mask: int64(size - 1)}
	b.samples = make([][]float32, input.InChannels)
	for i := range b.samples {
		b.samples[i] = make([]float32, output.Period)
		b.ring[i] = make([]float32, size)
	}
	// Blackman-windowed sinc, normalized per phase for unity DC gain.
	cutoff := float64(.92 * min(1, 1/ratio))
	for phase := range b.table {
		var sum float64
		for k := range b.table[phase] {
			x := float64(k-filterTaps/2+1) - float64(float64(phase)/filterPhases)
			a := float64(2 * math.Pi * x / filterTaps)
			h := cutoff
			if x != 0 {
				h = float64(detmath.Sin(math.Pi*x*cutoff) / (math.Pi * x))
			}
			h = float64(h * (.42 + float64(.5*detmath.Cos(a)) + float64(.08*detmath.Cos(float64(2*a)))))
			b.table[phase][k] = float32(h)
			sum += h
		}
		for k := range b.table[phase] {
			b.table[phase][k] /= float32(sum)
		}
	}
	return b
}

func (b *rateBridge) capture(t tymbal.Time, in, _ [][]float32) {
	w := b.written.Load()
	if len(in) != len(b.ring) || len(in) == 0 {
		b.discontinuity.Store(true)
		b.lost.Add(1)
		return
	}
	n := len(in[0])
	b.inputDrops.Store(t.Dropouts)
	if t.Discontinuity {
		b.discontinuity.Store(true)
	}
	if w+int64(n)-b.free.Load() > int64(len(b.nanos)) {
		b.discontinuity.Store(true)
		b.lost.Add(1)
		return
	}
	// Publish all channels together. Every channel uses exactly the same
	// fractional cursor, drift adjustment and timestamp.
	start := int(w & b.mask)
	for ch, src := range in {
		if len(src) != n {
			b.discontinuity.Store(true)
			b.lost.Add(1)
			return
		}
		count := copy(b.ring[ch][start:], src)
		copy(b.ring[ch], src[count:])
	}
	for i := range n {
		nano := t.InputNano
		if nano != 0 {
			nano += int64(i) * 1e9 / int64(b.inRate)
		}
		b.nanos[(w+int64(i))&b.mask] = nano
	}
	b.written.Store(w + int64(n))
}

func (b *rateBridge) read(t *tymbal.Time) {
	w := b.written.Load()
	if b.discontinuity.Swap(false) {
		t.Discontinuity = true
		b.primed = false
	}
	n := len(b.samples[0])
	if !b.primed && w-b.free.Load() >= int64(b.target) {
		b.position = float64(w) - b.target + filterTaps/2
		b.filtered = 0
		b.primed = true
	}
	// Smooth the queue error to reject callback jitter. Correct independent
	// hardware clocks gradually, without dropping or repeating whole periods.
	fill := float64(w) - b.position + filterTaps/2
	seconds := float64(n) / float64(b.outRate)
	b.filtered += float64((fill - b.target - b.filtered) * min(1, seconds))
	adjust := max(-.002, min(.002, b.filtered/(float64(b.inRate)*5)))
	step := float64(b.nominal * (1 + adjust))
	if !b.primed || int64(b.position+float64(float64(n-1)*step))+filterTaps/2 >= w {
		for _, ch := range b.samples {
			clear(ch)
		}
		b.lost.Add(1)
		t.Discontinuity = true
		b.primed = false
	} else {
		t.InputNano = b.nanos[int64(b.position)&b.mask]
		for i := 0; i < n; i++ {
			center := int64(b.position)
			kernel := &b.table[int((b.position-float64(center))*filterPhases)]
			for ch, src := range b.ring {
				var value float32
				for k, h := range kernel {
					value += float32(h * src[(center-filterTaps/2+1+int64(k))&b.mask])
				}
				b.samples[ch][i] = value
			}
			b.position += step
		}
		b.free.Store(int64(b.position) - filterTaps/2)
	}
	t.Dropouts = uint32(min(uint64(math.MaxUint32), uint64(t.Dropouts)+uint64(b.inputDrops.Load())+b.lost.Load()))
}

type convertedStream struct {
	*tymbalStream
	input  *tymbal.Stream
	bridge *rateBridge
}

func (s *convertedStream) Start() error {
	if err := s.input.Start(); err != nil {
		return err
	}
	deadline := time.Now().Add(2 * time.Second)
	for s.bridge.written.Load() < int64(s.bridge.target) {
		if err := s.input.Err(); err != nil {
			_ = s.input.Stop()
			return err
		}
		if time.Now().After(deadline) {
			_ = s.input.Stop()
			return fmt.Errorf("WASAPI input did not deliver a complete period")
		}
		time.Sleep(time.Millisecond)
	}
	if err := s.tymbalStream.Start(); err != nil {
		_ = s.input.Stop()
		return err
	}
	return nil
}
func (s *convertedStream) Pause()       { s.tymbalStream.Pause(); _ = s.input.Stop() }
func (s *convertedStream) Close() error { return errors.Join(s.tymbalStream.Close(), s.input.Close()) }
func (s *convertedStream) Err() error {
	if err := s.input.Err(); err != nil {
		return err
	}
	return s.tymbalStream.Err()
}
func (s *convertedStream) Stats() Stats {
	stats := s.tymbalStream.Stats()
	stats.Dropouts += uint64(s.bridge.inputDrops.Load()) + s.bridge.lost.Load()
	return stats
}

func (b tymbalBackend) openConverted(config Config, render Callback, output, input tymbal.Device, inRate int) (Stream, error) {
	var converter *rateBridge
	var reader *tymbal.Stream
	var err error
	for _, n := range tymbalPeriodCandidates(config.FramesPerPeriod, input, nil) {
		cfg := tymbal.Config{Input: &input, InChannels: min(input.Inputs, config.CaptureChannels), SampleRate: inRate, Period: n, Periods: 2}
		reader, err = tymbal.Open(b.host, cfg, func(t tymbal.Time, in, out [][]float32) { converter.capture(t, in, out) })
		if err == nil {
			break
		}
		if !errors.Is(err, tymbal.ErrFormat) {
			return nil, err
		}
	}
	if reader == nil {
		return nil, fmt.Errorf("WASAPI cannot open input %q at %d Hz with the requested buffer", input.Name, inRate)
	}
	// Output runs alone on its native clock, with converted input injected
	// before the usual capture and monitor callbacks.
	tap := config.Capture
	config.CaptureChannels = 0
	config.CaptureDevice = ""
	config.Device = output.ID
	var stamp capture.Block
	config.Capture = func(block capture.Block, _ [][]float32) { stamp = block }
	out, err := b.Open(config, func(_, out [][]float32) error {
		t := tymbal.Time{Dropouts: stamp.DeviceDropouts}
		converter.read(&t)
		if tap != nil {
			stamp.Layout = capture.ChannelLayout(len(converter.samples))
			stamp.DeviceDropouts = t.Dropouts
			if t.Discontinuity {
				stamp.Flags |= capture.DeviceDiscontinuity
			}
			stamp.InputTime = capture.Timestamp{Nano: t.InputNano, Valid: t.InputNano != 0, Domain: capture.ClockHostMonotonic, Reference: capture.ReferenceFirstFrame}
			if stamp.OutputTime.Valid && stamp.OutputTime.Reference == capture.ReferenceClockObservation && !stamp.OutputLatencyValid {
				// The observed WASAPI clock precedes the queued render frame.
				// Count the queued periods as an estimate, never an exact DAC stamp.
				stamp.OutputTime.Reference = capture.ReferenceEstimatedFirstFrame
				stamp.OutputTime.Nano += int64(stamp.Period) * 1e9 / int64(stamp.SampleRate)
			}
			tap(stamp, converter.samples)
		}
		return render(converter.samples, out)
	})
	if err != nil {
		_ = reader.Close()
		return nil, err
	}
	hw := out.(*tymbalStream)
	actual := reader.Actual()
	converter = newRateBridge(actual, hw.stream.Actual())
	hw.format.CaptureDevice = input.Name
	hw.format.CaptureID = input.ID
	hw.format.CaptureChannels = actual.InChannels
	hw.format.CaptureRate = actual.SampleRate
	hw.format.CaptureLatency = actual.LatencyIn
	return &convertedStream{hw, reader, converter}, nil
}
