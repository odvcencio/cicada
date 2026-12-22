//go:build !tinygo

package clap

import (
	"context"
	"math"
	"testing"
	"time"

	"m31labs.dev/cicada/host/claphost"
)

func TestInsertOrderBypassLatencyAndLifetime(t *testing.T) {
	worker, synth, _, effect, crash := compileStreamTestBinaries(t)
	ctx := context.Background()
	head, err := OpenSlot(ctx, SlotConfig{WorkerPath: worker, PluginPath: effect})
	if err != nil {
		t.Fatal(err)
	}
	defer head.Close()
	add := func(path string, p ...ParamValue) uint64 {
		t.Helper()
		id, err := head.AddInsert(ctx, path, claphost.PluginDescriptor{}, p)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	gain := add(effect, ParamValue{ID: 0, Value: 2})
	drive := add(effect, ParamValue{ID: 1, Value: 1})
	if _, err := head.AddInsert(ctx, synth, claphost.PluginDescriptor{}, nil); err == nil {
		t.Fatal("accepted an instrument as an insert")
	}
	if _, err := head.AddInsert(ctx, effect, claphost.PluginDescriptor{}, []ParamValue{{ID: 0, Value: 10}}); err == nil {
		t.Fatal("accepted invalid control")
	}
	effects := head.Inserts()
	if len(effects) != 2 || effects[0].ID != gain || effects[1].ID != drive {
		t.Fatalf("unexpected chain: %+v", effects)
	}
	check := func(want float64, delay uint32) {
		t.Helper()
		if head.PipelineLatencyFrames(0) != delay || head.Info().LatencyFrames != delay {
			t.Fatalf("latency %d, want %d", head.Info().LatencyFrames, delay)
		}
		in := make([]float32, 256)
		in[0] = 1
		l, r := make([]float32, 256), make([]float32, 256)
		if err := head.Render(nil, in, in, l, r); err != nil {
			t.Fatal(err)
		}
		for i, v := range l {
			expected := 0.
			if i == int(delay) {
				expected = want
			}
			if math.Abs(float64(v)-expected) > 1e-6 || r[i] != v {
				t.Fatalf("frame %d: got %g, want %g", i, v, expected)
			}
		}
	}
	check(2./3, 96)
	if err := head.MoveInsert(drive, -1); err != nil {
		t.Fatal(err)
	}
	check(1, 96)
	if err := head.BypassInsert(drive, true); err != nil {
		t.Fatal(err)
	}
	check(2, 64)
	if err := head.MoveInsert(drive, -1); err == nil {
		t.Fatal("moved past first effect")
	}
	if err := head.RemoveInsert(gain); err != nil {
		t.Fatal(err)
	}
	if effects[0].Slot.State() != StateClosed || head.RemoveInsert(gain) == nil {
		t.Fatal("removed insert was still addressable")
	}
	check(1, 32)
	add(crash)
	check(.5, 32)
	check(1, 32) // the failed effect passes its input through
	if head.Inserts()[1].Slot.State() != StateCrashed || head.State() != StateReady {
		t.Fatal("crash escaped its worker")
	}
	if err := head.Close(); err != nil || effects[1].Slot.State() != StateClosed {
		t.Fatal("worker still open after chain shutdown")
	}
}

func TestInsertAsyncChainHasOnePipelineDelay(t *testing.T) {
	worker, _, _, effect, _ := compileStreamTestBinaries(t)
	ctx := context.Background()
	head, err := OpenSlot(ctx, SlotConfig{WorkerPath: worker, PluginPath: effect, Async: true, PipelineBlocks: 4, PipelineLatencyBlocks: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer head.Close()
	for _, gain := range []float64{2, 1.5} {
		if _, err := head.AddInsert(ctx, effect, claphost.PluginDescriptor{}, []ParamValue{{ID: 0, Value: gain}}); err != nil {
			t.Fatal(err)
		}
	}
	const frames = 128
	if latency := head.PipelineLatencyFrames(frames); latency != frames+3*32 {
		t.Fatalf("latency %d, want one pipeline block plus three plugins", latency)
	}
	input := make([]float32, frames)
	input[0] = .25
	l, r := make([]float32, frames), make([]float32, frames)
	for i := 0; i < 2; i++ {
		if err := head.Render(nil, input, input, l, r); err != nil {
			t.Fatal(err)
		}
		if !head.Pipeline().WaitIdle(5 * time.Second) {
			t.Fatal("chain stalled")
		}
	}
	if l[96] != .75 || r[96] != .75 {
		t.Fatalf("expected both gains on delayed impulse, got %g, %g", l[96], r[96])
	}
}
