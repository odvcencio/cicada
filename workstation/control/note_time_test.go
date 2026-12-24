package control

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"m31labs.dev/cicada/host/midi"
)

func TestDelayedNativeChordKeepsSourcePositionAndDuration(t *testing.T) {
	const origin = int64(time.Second)
	var clock midi.Timeline
	clock.Reset(origin)
	for i := range 20 {
		clock.Observe(origin+int64(i)*int64(40*time.Millisecond), 3840+int64(i)*77, 120000)
	}
	var take Recording
	take.Track, take.Pattern = "keys", "phrase"
	for i := range 17 {
		at := origin + int64(100*time.Millisecond)
		p := clock.PositionAt(at, true)
		on, ok := NativeNoteTime(midi.Event{HostNanos: at, TimeSource: "source", Position: &p}, clock.Epoch(), 9000+int64(i)*500)
		if !ok {
			t.Fatal("valid delayed input rejected")
		}
		n := Note{Tick: on.Tick, EndTick: on.Tick, Note: 60 + i, Velocity: 100, Input: on.Input}
		at += int64(200 * time.Millisecond)
		p = clock.PositionAt(at, true)
		off, _ := NativeNoteTime(midi.Event{HostNanos: at, TimeSource: "source", Position: &p}, clock.Epoch(), 16000+int64(i)*500)
		n.End(off)
		if i > 0 && (n.Tick != take.Notes[0].Tick || n.EndTick != take.Notes[0].EndTick) {
			t.Fatal("UI delivery spread a simultaneous chord")
		}
		if n.Input.EndHostNanos-n.Input.HostNanos != int64(200*time.Millisecond) || n.Input.Estimated {
			t.Fatalf("source duration changed: %+v", n.Input)
		}
		take.Notes = append(take.Notes, n)
	}
	data, _ := json.Marshal([]Recording{take})
	var restored []Recording
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	if err := ValidateRecordings(restored); err != nil {
		t.Fatal(err)
	}
	if restored[0].Notes[0].Input.HostNanos != origin+int64(100*time.Millisecond) {
		t.Fatal("draft lost raw input time")
	}
}

func TestNativeTimingRejectsOldEpochAndMarksForcedRelease(t *testing.T) {
	event := midi.Event{HostNanos: 1000, TimeSource: "arrival", Position: &midi.Position{Epoch: 2, Tick: 960, Valid: true, Playing: true}}
	for _, tc := range []struct {
		epoch          uint64
		stale, playing bool
	}{{3, false, true}, {2, true, true}, {2, false, false}} {
		event.Position.Stale, event.Position.Playing = tc.stale, tc.playing
		if _, ok := NativeNoteTime(event, tc.epoch, 4000); ok {
			t.Fatal("admitted input from stopped or old playback")
		}
	}
	event.Position.Stale, event.Position.Playing = false, true
	on, _ := NativeNoteTime(event, 2, 4000)
	n := Note{Tick: on.Tick, EndTick: on.Tick, Input: on.Input}
	n.End(NoteTime{Tick: 1200})
	if n.Input.EndHostNanos != 0 || !n.Input.Estimated || n.EndTick != 1200 {
		t.Fatal("forced release invented a source time")
	}
	event.Position.Valid = false
	if fallback, ok := NativeNoteTime(event, 2, 1500); !ok || fallback.Tick != 1500 || !fallback.Input.Estimated {
		t.Fatal("unmapped input silently lost source time or implied exact timing")
	}
}

func TestWebMIDINoteTimeUsesHardwareStampAndClampsDelta(t *testing.T) {
	if got := WebMIDINoteTime(math.NaN(), 1000, time.Now(), time.Now(), Playhead{}, 120, 1); got != nil {
		t.Fatal("expected nil for NaN stamp")
	}
	now := time.Unix(1700000000, 0)
	sampled := now.Add(-120 * time.Millisecond)
	p := Playhead{Tick: 1000, Tempo: 120_000, Playing: true}
	// Event fired 50 ms before delivery (nowMS=1050, stampMS=1000 -> age=50ms -> elapsed=70ms).
	got := WebMIDINoteTime(1000, 1050, sampled, now, p, 120, 4)
	wantElapsed := p.NoteTick(70*time.Millisecond, 120)
	deliveryTick := p.NoteTick(120*time.Millisecond, 120)
	if got == nil || got.Tick != wantElapsed || got.Tick >= deliveryTick {
		t.Fatalf("expected hardware timestamp earlier than delivery tick: got=%+v delivery=%d", got, deliveryTick)
	}
	if got.Input == nil || got.Input.HostNanos != 1000_000_000 || got.Input.Source != "source" || got.Input.ClockEpoch != 4 || got.Input.Estimated {
		t.Fatalf("unexpected WebMIDI NoteTiming: %+v", got.Input)
	}
	// Huge age clamps cleanly at 250ms and negative elapsed clamps to 0.
	clamped := WebMIDINoteTime(100, 900, sampled, now, p, 120, 4)
	if clamped == nil || clamped.Tick != 1000 {
		t.Fatalf("expected clamped tick 1000, got %+v", clamped)
	}
}

func TestWebMIDINoteTimingSurvivesRecordingValidation(t *testing.T) {
	now := time.Unix(1700000000, 0)
	sampled := now.Add(-time.Second)
	playhead := Playhead{Tick: 1000, Tempo: 120_000, Playing: true}
	on := WebMIDINoteTime(1000, 1000, sampled, now, playhead, 120, 4)
	off := WebMIDINoteTime(1200, 1200, sampled, now.Add(200*time.Millisecond), playhead, 120, 4)
	note := Note{Tick: on.Tick, EndTick: on.Tick, Note: 60, Velocity: 100, Input: on.Input}
	note.End(*off)
	data, err := json.Marshal([]Recording{{Track: "keys", Pattern: "phrase", Notes: []Note{note}}})
	if err != nil {
		t.Fatal(err)
	}
	var restored []Recording
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	if err := ValidateRecordings(restored); err != nil {
		t.Fatal(err)
	}
	timing := restored[0].Notes[0].Input
	if timing == nil || timing.Source != "source" || timing.EndSource != "source" || timing.EndHostNanos-timing.HostNanos != int64(200*time.Millisecond) {
		t.Fatalf("source timing did not survive the recording: %+v", timing)
	}
}
