//go:build !tinygo && !js

package liveplay

import (
	"testing"

	"m31labs.dev/cicada/kernel/seq"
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

func TestPerformanceFollowsLiveKeysAndDrums(t *testing.T) {
	p, err := New(noteScore(t), 48000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	var state Performance
	p.ObservePerformance(func(f Performance, _, _ []float32) { state = f })
	if err := p.Note("drums", 36, 90, true); err != nil {
		t.Fatal(err)
	}
	press := func(key int, on bool, want int) {
		t.Helper()
		if err := p.Note("bass", key, 100, on); err != nil {
			t.Fatal(err)
		}
		readFrames(t, p, blockFrames)
		if want == 0 {
			if state.Count != 0 {
				t.Fatal("stuck note", state)
			}
		} else if state.Count != 1 || int(state.Notes[0].Pitch) != want {
			t.Fatalf("want %d, got %+v", want, state)
		}
	}
	press(60, true, 60)
	if state.Drums[0].Strength == 0 {
		t.Fatal("missing drum strike")
	}
	press(67, true, 67)
	press(67, false, 60)
	press(60, false, 0)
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
