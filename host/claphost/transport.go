package claphost

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/project"
)

// Transport describes the first sample of a block. Beats are quarter notes
// even in compound meters. Frame follows seeks, unlike the worker's steady time.
type Transport struct {
	// Host-local snapshot, never serialized to the transport wire format.
	// Names are immutable for the lifetime of a score publication.
	MacroNames                   *[16]string `json:"-"`
	MacroValues                  [16]float32 `json:"-"`
	Frame                        int64
	Beat, BarStart, Tempo        float64
	Bar                          uint32
	Numerator, Denominator       uint16
	LoopStart, LoopEnd           float64
	LoopStartFrame, LoopEndFrame int64
	Playing                      bool
}

// TransportAt uses the same clock anchor as note scheduling. Keep the fraction
// of a tick between adjacent samples for tempo-locked oscillators.
func TransportAt(meter seq.MeterMap, bar int64, clock seq.Clock, sample, frame int64) Transport {
	beat := float64(clock.AnchorTick)/float64(seq.PPQ) + float64(sample-clock.AnchorSample)*float64(clock.BPMMilli)/float64(60000*clock.SampleRate)
	return Transport{
		Frame: frame, Beat: beat, BarStart: float64(meter.BarStart(bar)) / float64(seq.PPQ),
		Tempo: float64(clock.BPMMilli) / 1000, Bar: uint32(bar),
		Numerator: uint16(meter.BeatsInBar(bar)), Denominator: uint16(seq.TicksPerWhole / meter.BeatTicks(bar)), Playing: true,
	}
}

// TransportBytes is the size of a little-endian clock marker for the worker.
const TransportBytes = 76

func (t Transport) Encode(dst []byte) {
	le := binary.LittleEndian
	le.PutUint64(dst, uint64(t.Frame))
	le.PutUint64(dst[8:], math.Float64bits(t.Beat))
	le.PutUint64(dst[16:], math.Float64bits(t.BarStart))
	le.PutUint64(dst[24:], math.Float64bits(t.Tempo))
	le.PutUint32(dst[32:], t.Bar)
	le.PutUint16(dst[36:], t.Numerator)
	le.PutUint16(dst[38:], t.Denominator)
	le.PutUint64(dst[40:], math.Float64bits(t.LoopStart))
	le.PutUint64(dst[48:], math.Float64bits(t.LoopEnd))
	le.PutUint64(dst[56:], uint64(t.LoopStartFrame))
	le.PutUint64(dst[64:], uint64(t.LoopEndFrame))
	le.PutUint32(dst[72:], 0)
	if t.Playing {
		le.PutUint32(dst[72:], 1)
	}
}

// Freeze shares one map across the instrument and every effect. Include the
// maximum allowed latency so delayed processors see valid bars while draining.
func writeTransport(path string, p *project.Project, frames int64) error {
	meter := p.MeterMap()
	tempo, err := project.NewTempoMap(meter, SampleRate, int64(p.TempoMilli), project.SongTempoChanges(p))
	if err != nil {
		return err
	}
	if frames <= 0 || frames > 330*SampleRate {
		return fmt.Errorf("plugin freeze requires at most five minutes of audio and a 30-second tail")
	}
	var buf bytes.Buffer
	buf.WriteString("CICTIME1")
	var row [TransportBytes]byte
	for bar := int64(0); ; bar++ {
		tick := meter.BarStart(bar)
		clock := tempo.ClockAtTick(tick)
		frame := clock.SampleAtTick(tick)
		if frame >= frames+30*SampleRate {
			break
		}
		TransportAt(meter, bar, clock, frame, frame).Encode(row[:])
		buf.Write(row[:])
	}
	return os.WriteFile(path, buf.Bytes(), 0600)
}
