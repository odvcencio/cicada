//go:build !tinygo && !js

package liveplay

import (
	"m31labs.dev/cicada/kernel/seq"
	"testing"
)

func TestPerformanceFollowsLandedSlotAndDeliveredPCM(t *testing.T) {
	song := editScore(t)
	song.Tracks[0].Slots[1] = "live"
	var tapped int
	song.Engine.SetNoteTap(func(track uint8, n seq.Event) {
		if n.Kind == seq.NoteOn {
			tapped++
		}
	})
	p, err := New(song, 48000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	var state Performance
	var observed []float32
	p.ObservePerformance(func(f Performance, l, r []float32) { state = f; observed = append(observed, l...) })
	readFrames(t, p, 4800)
	if err = p.SelectPattern("bass", "live"); err != nil {
		t.Fatal(err)
	}
	readFrames(t, p, 96000-4800)
	if state.Count != 0 || state.Level != 0 || tapped != 0 {
		t.Fatalf("queued clip leaked before launch: %+v", state)
	}
	observed = observed[:0]
	samples := readFrames(t, p, 1024)
	if state.Count != 1 || state.Notes[0].Pitch != 45 || state.Level <= 0 || state.Bar != 2 || tapped != 1 {
		t.Fatalf("landed note or concurrent tap missing: %+v (taps %d)", state, tapped)
	}
	for i, v := range samples {
		if observed[i] != v {
			t.Fatal("post-mix observation differed at", i)
		}
	}
	readFrames(t, p, 3000)
	if state.Count != 0 {
		t.Fatalf("released note stuck: %+v", state)
	}
}

func TestPerformanceNoAudioThreadAllocations(t *testing.T) {
	p, err := New(meterScore(t, "tap", -6), 48000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	var count int
	p.ObservePerformance(func(_ Performance, l, r []float32) { count += len(l) })
	buf := make([]byte, blockFrames*8)
	if n := testing.AllocsPerRun(100, func() { _, _ = p.Read(buf) }); n != 0 {
		t.Fatalf("allocations per observed block: %v", n)
	}
	if count == 0 {
		t.Fatal("missing blocks")
	}
}
