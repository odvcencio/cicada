package main

import (
	"math"
	"time"

	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/host/midi"
	"m31labs.dev/cicada/musictime"
)

func (t *studioTransport) resetMIDIClockLocked() {
	t.midiTimeline.Reset(midi.HostTimeNanos())
	t.midiFrameWall = 0
}

func (t *studioTransport) observeMIDIClockLocked() {
	if !t.playing || t.stream == nil {
		return
	}
	f, next, ok := t.telemetry.TransportClock()
	if !ok {
		return
	}
	t.observeMIDIFrameLocked(f, next, time.Now().UnixNano(), midi.HostTimeNanos())
}

func (t *studioTransport) midiOutputLatencyNanosLocked() int64 {
	var total int64
	if t.audio != nil {
		snap := t.audio.Snapshot()
		if snap.OutputLatencyKnown && snap.OutputLatencyMS > 0 {
			total += int64(math.Round(snap.OutputLatencyMS * float64(time.Millisecond)))
		}
	}
	if t.stream != nil {
		rate := t.sampleRate
		if rate <= 0 {
			rate = liveSampleRate
		}
		if frames := t.stream.LatencyFrames(); frames > 0 && rate > 0 {
			total += int64(frames) * int64(time.Second) / int64(rate)
		}
	}
	if total < 0 {
		return 0
	}
	const maxLatency = int64(500 * time.Millisecond)
	if total > maxLatency {
		return maxLatency
	}
	return total
}

func (t *studioTransport) observeMIDIFrameLocked(f liveplay.TransportFrame, next musictime.ObservedTempoStep, wallNow, hostNow int64) {
	meterMap := t.meterMap()
	if !t.playing || !f.Playing || f.WallNanos == t.midiFrameWall || f.Bar < 1 || f.Beat < 1 || int64(f.Beat) > meterMap.BeatsInBar(int64(f.Bar)-1) || f.Tick < 0 || int64(f.Tick) >= meterMap.BeatTicks(int64(f.Bar)-1) || f.TempoMilli < 20000 || f.TempoMilli > 300000 {
		return
	}
	at, valid := midi.ObservationHostTime(f.WallNanos, wallNow, hostNow)
	if !valid {
		return
	}
	t.midiFrameWall = f.WallNanos
	heardAt := at + t.midiOutputLatencyNanosLocked()
	tick := transportFrameTick(meterMap, int64(f.Bar), int64(f.Beat), int64(f.Tick))
	if !t.midiTimeline.ObserveClock(heardAt, tick, int64(f.TempoMilli), next) {
		t.midiTimeline.Reset(heardAt)
		t.midiFrameWall = f.WallNanos
		t.midiTimeline.ObserveClock(heardAt, tick, int64(f.TempoMilli), next)
	}
}

func (t *studioTransport) midiPosition(event midi.Event) *midi.Position {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.observeMIDIClockLocked()
	position := t.midiTimeline.PositionAt(event.HostNanos, t.playing)
	return &position
}
