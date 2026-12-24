package capture

import (
	"math"
	"sync/atomic"
)

// Drift reports changes in input age relative to playback after any rate
// conversion. Neither a constant acoustic delay nor a driver's static latency
// can be measured by this observer.
type Drift struct {
	State    string  `json:"state"`
	WindowMS int     `json:"window_ms"`
	ChangeMS float64 `json:"change_ms"`
	PPM      float64 `json:"ppm"`
}

// DriftMeter is owned by one audio callback. Status readers only touch the
// packed snapshot. Average over two seconds to suppress scheduler jitter,
// then compare window centres eight seconds apart.
type DriftMeter struct {
	published                 atomic.Uint64
	epoch                     uint64
	drops                     uint32
	rate, frames, count, next int
	sum                       float64
	history                   [4]float64
	reference                 TimestampReference
}

func (m *DriftMeter) Observe(b Block) {
	in, out := b.InputTime, b.OutputTime
	valid := in.Valid && out.Valid && in.Domain != ClockUnknown && in.Domain == out.Domain && in.Reference == ReferenceFirstFrame && out.Reference != ReferenceUnknown && b.Frames > 0 && b.SampleRate > 0
	if !valid || b.DeviceEpoch != m.epoch || b.SampleRate != m.rate || b.Flags != 0 || b.GapFrames != 0 || b.DeviceDropouts != m.drops || m.reference != out.Reference {
		m.epoch, m.rate, m.drops, m.reference = b.DeviceEpoch, b.SampleRate, b.DeviceDropouts, out.Reference
		m.frames, m.count, m.next, m.sum = 0, 0, 0, 0
		m.published.Store(0)
		if !valid || b.Flags != 0 || b.GapFrames != 0 {
			return
		}
	}
	if m.count == 0 && m.frames == 0 {
		m.published.Store(1)
	}
	m.sum += float64(float64(out.Nano-in.Nano) * float64(b.Frames))
	m.frames += b.Frames
	if m.frames < 2*m.rate {
		return
	}
	avg := m.sum / float64(m.frames)
	if m.count == len(m.history) {
		us := int32(math.Round((avg - m.history[m.next]) / 1e3))
		ms := uint64(math.Round(1000 * float64(m.frames*len(m.history)) / float64(m.rate)))
		m.published.Store(ms<<32 | uint64(uint32(us)))
	} else {
		m.count++
	}
	m.history[m.next] = avg
	m.next = (m.next + 1) % len(m.history)
	m.frames, m.sum = 0, 0
}

func (m *DriftMeter) Snapshot() Drift {
	v := m.published.Load()
	if v == 0 {
		return Drift{State: "unavailable"}
	}
	if v == 1 {
		return Drift{State: "warming"}
	}
	ms, delta := int(v>>32), float64(int32(v))/1e3
	d := Drift{State: "stable", WindowMS: ms, ChangeMS: delta, PPM: delta * 1e6 / float64(ms)}
	if math.Abs(delta) >= 2 {
		d.State = "drift"
	}
	return d
}
