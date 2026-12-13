package engine

import (
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/graph"
)

func subblockGraphConfig(tracks int) Config {
	cfg := Config{SampleRate: 48000, MaxBlock: 256, Tracks: tracks, MaxVoices: max(4, tracks), BPMMilli: 120000}
	for i := 0; i < tracks; i++ {
		cfg.Track[i].Kind = VoiceGraph
		cfg.Track[i].Graph = graph.Program{Len: 1}
		cfg.Track[i].Graph.Nodes[0] = graph.Node{Op: graph.Gate}
	}
	return cfg
}

func firstNonZeroSample(samples []float32) int {
	for i, s := range samples {
		if s != 0 {
			return i
		}
	}
	return -1
}

func TestPushAtFrameExactOffsetAndParallelSegments(t *testing.T) {
	for _, parallel := range []bool{false, true} {
		tracks := 1
		if parallel {
			tracks = 8
		}
		for _, playing := range []bool{false, true} {
			e, err := New(subblockGraphConfig(tracks))
			if err != nil {
				t.Fatal(err)
			}
			if parallel {
				if err := e.EnableParallel(2); err != nil {
					t.Fatal(err)
				}
			}
			delay := e.LatencyFrames()
			if playing {
				if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
					t.Fatal("play push failed")
				}
			}
			if !e.PushAtFrame(cmd.Command{Op: cmd.OpNoteOn, Track: 0, Index: 1, Arg0: 60 | 127<<8}, 17) {
				t.Fatal("PushAtFrame NoteOn rejected")
			}
			if !e.PushAtFrame(cmd.Command{Op: cmd.OpNoteOff, Track: 0, Index: 1}, 29) {
				t.Fatal("PushAtFrame NoteOff rejected")
			}
			var left, right [256]float32
			e.Render(left[:], right[:])
			if parallel {
				e.Close()
			}
			wantStart := 17 + delay
			wantEnd := 29 + delay
			if got := firstNonZeroSample(left[:]); got != wantStart {
				t.Fatalf("parallel=%v playing=%v: first nonzero at %d, want %d (delay=%d)", parallel, playing, got, wantStart, delay)
			}
			for i := 0; i < wantStart; i++ {
				if left[i] != 0 {
					t.Fatalf("parallel=%v playing=%v: audio before frame %d at %d: %v", parallel, playing, wantStart, i, left[i])
				}
			}
			for i := wantStart; i < wantEnd; i++ {
				if left[i] == 0 {
					t.Fatalf("parallel=%v playing=%v: silent gate sample at %d", parallel, playing, i)
				}
			}
			if left[wantEnd] != 0 || e.voices[0].noteActive {
				t.Fatalf("parallel=%v playing=%v: note remained active at frame %d (sample=%v active=%v)", parallel, playing, wantEnd, left[wantEnd], e.voices[0].noteActive)
			}
		}
	}
}

func TestPushSameBlockNoteOnThenNoteOffRendersAttackAndReleases(t *testing.T) {
	e, err := New(subblockGraphConfig(1))
	if err != nil {
		t.Fatal(err)
	}
	delay := e.LatencyFrames()
	if !e.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 0, Index: 7, Arg0: 64 | 120<<8}) ||
		!e.Push(cmd.Command{Op: cmd.OpNoteOff, Track: 0, Index: 7}) {
		t.Fatal("same-block pushes rejected")
	}
	var left, right [256]float32
	e.Render(left[:], right[:])
	if left[delay] == 0 {
		t.Fatalf("same-block NoteOn+NoteOff produced zero attack at latency frame %d", delay)
	}
	if left[delay+1] != 0 || e.voices[0].noteActive {
		t.Fatalf("same-block NoteOn+NoteOff left stuck note (sample=%v active=%v)", left[delay+1], e.voices[0].noteActive)
	}
}

func TestPushAtFrameDefersPastBlockEndAndRapidDoubleTap(t *testing.T) {
	e, err := New(subblockGraphConfig(1))
	if err != nil {
		t.Fatal(err)
	}
	delay := e.LatencyFrames()
	if !e.PushAtFrame(cmd.Command{Op: cmd.OpNoteOn, Track: 0, Index: 9, Arg0: 60 | 120<<8}, 127) ||
		!e.PushAtFrame(cmd.Command{Op: cmd.OpNoteOff, Track: 0, Index: 9}, 127) {
		t.Fatal("end-of-block pushes rejected")
	}
	var out [256]float32
	var scratch [128]float32
	e.Render(out[:128], scratch[:])
	if !e.voices[0].noteActive {
		t.Fatal("NoteOn at frame 127 did not activate voice before block end")
	}
	e.Render(out[128:], scratch[:])
	if e.voices[0].noteActive {
		t.Fatal("cross-block deferred NoteOff did not release at next frame 0")
	}
	// Combined stream reflects frame 127 + delay active for 1 sample and released on 128 + delay.
	if out[127+delay] == 0 || out[128+delay] != 0 {
		t.Fatalf("cross-block PCM mismatch: onset[%d]=%v release[%d]=%v", 127+delay, out[127+delay], 128+delay, out[128+delay])
	}

	e.Reset()
	if !e.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 0, Index: 3, Arg0: 60 | 120<<8}) ||
		!e.Push(cmd.Command{Op: cmd.OpNoteOff, Track: 0, Index: 3}) ||
		!e.PushAtFrame(cmd.Command{Op: cmd.OpNoteOn, Track: 0, Index: 3, Arg0: 60 | 110<<8}, 2) {
		t.Fatal("double-tap sequence rejected")
	}
	var left, right [256]float32
	e.Render(left[:], right[:])
	if left[delay] == 0 || left[delay+1] != 0 || left[delay+2] == 0 {
		t.Fatalf("double-tap did not preserve both attacks with release in between: [%d]=%v [%d]=%v [%d]=%v", delay, left[delay], delay+1, left[delay+1], delay+2, left[delay+2])
	}
}

func TestPushAtFrameAllocatesNothing(t *testing.T) {
	e, err := New(subblockGraphConfig(1))
	if err != nil {
		t.Fatal(err)
	}
	var left, right [128]float32
	on := cmd.Command{Op: cmd.OpNoteOn, Track: 0, Index: 4, Arg0: 60 | 100<<8}
	off := cmd.Command{Op: cmd.OpNoteOff, Track: 0, Index: 4}
	allocs := testing.AllocsPerRun(50, func() {
		if !e.PushAtFrame(on, 4) || !e.PushAtFrame(off, 20) {
			t.Fatal("PushAtFrame rejected")
		}
		e.Render(left[:], right[:])
	})
	if allocs != 0 {
		t.Fatalf("PushAtFrame steady state allocated %v times", allocs)
	}
}
