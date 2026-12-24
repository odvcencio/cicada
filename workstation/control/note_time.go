package control

import (
	"math"
	"time"

	"m31labs.dev/cicada/host/midi"
)

// NoteTime keeps a native input's position separate from UI delivery time.
type NoteTime struct {
	Tick  int64
	Input *midi.NoteTiming
}

func NativeNoteTime(event midi.Event, epoch uint64, fallbackTick int64) (NoteTime, bool) {
	p := event.Position
	if p != nil && (p.Stale || p.Epoch != epoch || !p.Playing) {
		return NoteTime{}, false
	}
	t := NoteTime{Tick: fallbackTick}
	if p != nil && p.Valid {
		t.Tick = p.Tick
	}
	if event.HostNanos > 0 {
		t.Input = &midi.NoteTiming{HostNanos: event.HostNanos, Source: event.TimeSource, Estimated: p == nil || !p.Valid}
		if p != nil {
			t.Input.ClockEpoch = p.Epoch
		}
	}
	return t, true
}

// WebMIDINoteTime converts a WebMIDI hardware timestamp and monotonic browser
// clock reading into a NoteTime without invoking browser globals from pure Go.
func WebMIDINoteTime(stampMS, nowMS float64, sampled, now time.Time, playhead Playhead, fallbackBPM float64, epoch uint64) *NoteTime {
	if math.IsNaN(stampMS) || math.IsInf(stampMS, 0) || math.IsNaN(nowMS) || math.IsInf(nowMS, 0) {
		return nil
	}
	age := time.Duration(math.Round((nowMS - stampMS) * float64(time.Millisecond)))
	if age < 0 {
		age = 0
	} else if age > 250*time.Millisecond {
		age = 250 * time.Millisecond
	}
	elapsed := now.Sub(sampled) - age
	if elapsed < 0 {
		elapsed = 0
	}
	t := &NoteTime{Tick: playhead.NoteTick(elapsed, fallbackBPM)}
	if stampMS > 0 {
		t.Input = &midi.NoteTiming{
			HostNanos: int64(math.Round(stampMS * 1e6)),
			// The browser supplies the event timestamp, using the same source
			// timestamp contract as native MIDI packets.
			Source:     "source",
			ClockEpoch: epoch,
			Estimated:  !playhead.Playing || playhead.Tempo == 0,
		}
	}
	return t
}

// End closes a captured note. Forced releases keep the original onset and
// explicitly mark their missing native release time instead of inventing one.
func (n *Note) End(at NoteTime) {
	n.EndTick = max(n.Tick, at.Tick)
	if len(n.Expressions) > 0 {
		n.EndTick = max(n.EndTick, n.Expressions[len(n.Expressions)-1].Tick)
	}
	if n.Input == nil {
		return
	}
	if at.Input != nil && at.Input.ClockEpoch == n.Input.ClockEpoch && at.Input.HostNanos >= n.Input.HostNanos {
		n.Input.EndHostNanos, n.Input.EndSource = at.Input.HostNanos, at.Input.Source
		n.Input.Estimated = n.Input.Estimated || at.Input.Estimated
	} else {
		n.Input.Estimated = true
	}
}
