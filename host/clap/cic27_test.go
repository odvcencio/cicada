//go:build !tinygo

package clap

import (
	"context"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"
)

func cic27WaitIdle(t *testing.T, p *Pipeline) {
	t.Helper()
	if !p.WaitIdle(5 * time.Second) {
		t.Fatal("pipeline worker did not drain in time")
	}
}

func cic27Fill(dstL, dstR []float32, value float32) {
	for i := range dstL {
		dstL[i] = value
		dstR[i] = value
	}
}

func cic27Block(frames int, marker float32) PipelineBlock {
	inL := make([]float32, frames)
	inR := make([]float32, frames)
	cic27Fill(inL, inR, marker)
	return PipelineBlock{InL: inL, InR: inR}
}

// Fixed latency: with LatencyBlocks=1 the block submitted in call N is the
// audio returned in call N+1, for each live block size. Effect fallback for
// the priming block is silence (no due block exists yet, and playing the
// current dry would hear block 0 twice); the delayed dry reported at
// call N+1 is the dry input of the due block, so a mixer can subtract it
// from the (delayed) wet output exactly once.
func TestCIC27PipelineFixedLatencyAtLiveBlockSizes(t *testing.T) {
	for _, frames := range []int{64, 128, 256} {
		t.Run("", func(t *testing.T) {
			p, err := NewPipeline(PipelineConfig{
				MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 16,
				Mode: PipelineEffect,
				Render: func(events []Event, inL, inR, outL, outR []float32) error {
					copy(outL, inL)
					copy(outR, inR)
					return nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := p.Start(); err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			if got := p.LatencyFrames(frames); got != frames {
				t.Fatalf("LatencyFrames(%d) = %d, want %d (one block)", frames, got, frames)
			}
			outL := make([]float32, frames)
			outR := make([]float32, frames)
			dryL := make([]float32, frames)
			dryR := make([]float32, frames)
			submit := func(seq int, marker float32) PipelineSubmitResult {
				b := cic27Block(frames, marker)
				b.OutL, b.OutR = outL, outR
				b.DueDryL, b.DueDryR = dryL, dryR
				b.FramePos = int64(seq * frames)
				b.Generation = 1
				return p.Submit(b)
			}
			// Priming block: silence in both mix contracts.
			if r := submit(0, 0.25); r.Delivered || outL[0] != 0 || dryL[0] != 0 {
				t.Fatalf("priming block: %+v out=%v dry=%v, want silent priming 0/0", r, outL[0], dryL[0])
			}
			cic27WaitIdle(t, p)
			// Due block 0 wet identity, delayed dry is block 0's input.
			if r := submit(1, 0.5); !r.Delivered || outL[0] != 0.25 || dryL[0] != 0.25 {
				t.Fatalf("block 1: %+v out=%v dry=%v, want delivered 0.25/0.25", r, outL[0], dryL[0])
			}
			cic27WaitIdle(t, p)
			if r := submit(2, 0.75); !r.Delivered || outL[0] != 0.5 || dryL[0] != 0.5 {
				t.Fatalf("block 2: %+v out=%v dry=%v, want delivered 0.5/0.5", r, outL[0], dryL[0])
			}
			if st := p.Stats(); st.Delivered != 2 || st.StaleReplies != 0 {
				t.Fatalf("stats %+v, want delivered=2 stale=0", st)
			}
		})
	}
}

// A stalled worker must never block the callback, never replay stale audio,
// and underruns fall back to the aligned dry input (effects). Once the
// worker recovers, only audio whose frame position is due is delivered.
func TestCIC27PipelineStallFallbackAndNoStaleAudio(t *testing.T) {
	const frames = 128
	gate := make(chan struct{})
	var calls atomic.Bool
	p, err := NewPipeline(PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 16,
		Mode: PipelineEffect,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			if calls.Swap(true) == false {
				<-gate
			}
			copy(outL, inL)
			copy(outR, inR)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	outL := make([]float32, frames)
	outR := make([]float32, frames)
	dryL := make([]float32, frames)
	dryR := make([]float32, frames)
	submit := func(seq int) PipelineSubmitResult {
		marker := float32(10 + seq)
		b := cic27Block(frames, marker)
		b.OutL, b.OutR = outL, outR
		b.DueDryL, b.DueDryR = dryL, dryR
		b.FramePos = int64(seq * frames)
		b.Generation = 1
		return p.Submit(b)
	}
	start := time.Now()
	for seq := 0; seq < 8; seq++ {
		r := submit(seq)
		if seq == 0 {
			if outL[0] != 0 || dryL[0] != 0 {
				t.Fatalf("priming out=%v dry=%v, want silent 0/0", outL[0], dryL[0])
			}
			continue
		}
		if r.Delivered {
			t.Fatalf("seq %d delivered while worker stalled", seq)
		}
		// Aligned dry fallback: dry input of the due block (seq-1).
		want := float32(10 + seq - 1)
		if outL[0] != want || dryL[0] != want {
			t.Fatalf("seq %d fallback out=%v dry=%v, want aligned %v", seq, outL[0], dryL[0], want)
		}
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("callback blocked on stalled worker for %v", elapsed)
	}
	close(gate)
	cic27WaitIdle(t, p)
	// Keep submitting: replies for already-passed frame positions must be
	// discarded as stale, and the first delivered block must be the block
	// that is actually due (marker 10+seq-1), never an older one.
	delivered := false
	for seq := 8; seq < 24 && !delivered; seq++ {
		cic27WaitIdle(t, p)
		r := submit(seq)
		if r.Delivered {
			want := float32(10 + seq - 1)
			if outL[0] != want {
				t.Fatalf("delivered stale audio out=%v at seq %d, want due marker %v", outL[0], seq, want)
			}
			delivered = true
		}
	}
	if !delivered {
		t.Fatal("pipeline never delivered after worker recovered")
	}
	st := p.Stats()
	if st.Underruns == 0 || st.DroppedBlocks == 0 {
		t.Fatalf("stats %+v, want underruns and dropped blocks counted", st)
	}
	if st.StaleReplies == 0 {
		t.Fatalf("stats %+v, want stale replies discarded", st)
	}
}

// Instruments fall back to silence (there is no dry input), and replies from
// an older score generation are discarded rather than played.
func TestCIC27PipelineInstrumentSilenceAndGenerationDiscard(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	p, err := NewPipeline(PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 16,
		Mode: PipelineInstrument,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			<-gate
			for i := range outL {
				outL[i], outR[i] = 0.9, 0.9
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	outL := make([]float32, frames)
	outR := make([]float32, frames)
	submit := func(seq int, gen uint64) PipelineSubmitResult {
		return p.Submit(PipelineBlock{
			OutL: outL, OutR: outR, FramePos: int64(seq * frames), Generation: gen,
		})
	}
	submit(0, 1)
	r := submit(1, 1)
	if r.Delivered || outL[0] != 0 {
		t.Fatalf("stalled instrument: %+v out=%v, want silence fallback", r, outL[0])
	}
	close(gate)
	cic27WaitIdle(t, p)
	// Older-generation replies (0.9) are in flight; a generation bump must
	// discard them instead of sounding stale audio.
	r = submit(2, 2)
	if r.Delivered || outL[0] != 0 {
		t.Fatalf("generation bump replayed stale audio: %+v out=%v", r, outL[0])
	}
	if st := p.Stats(); st.StaleReplies == 0 {
		t.Fatalf("stats %+v, want stale generation replies counted", st)
	}
}

// A crashing fake worker yields fallback, counted worker errors, and a
// restarted (swapped) worker delivers again — all without the callback
// ever blocking on the failed RPC.
func TestCIC27PipelineCrashAndRestartFakeWorker(t *testing.T) {
	const frames = 128
	var fail atomic.Bool
	fail.Store(true)
	p, err := NewPipeline(PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 16,
		Mode: PipelineEffect,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			if fail.Load() {
				return ErrWorkerCrashed
			}
			copy(outL, inL)
			copy(outR, inR)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	outL := make([]float32, frames)
	outR := make([]float32, frames)
	dryL := make([]float32, frames)
	dryR := make([]float32, frames)
	submit := func(seq int, marker float32) PipelineSubmitResult {
		b := cic27Block(frames, marker)
		b.OutL, b.OutR = outL, outR
		b.DueDryL, b.DueDryR = dryL, dryR
		b.FramePos = int64(seq * frames)
		b.Generation = 1
		return p.Submit(b)
	}
	submit(0, 0.4)
	cic27WaitIdle(t, p)
	// Restart seam: swap the render func before block 1 is enqueued, so
	// block 1 cannot race the still-failing func.
	p.SetRenderFunc(func(events []Event, inL, inR, outL, outR []float32) error {
		copy(outL, inL)
		copy(outR, inR)
		return nil
	})
	if r := submit(1, 0.6); r.Delivered || outL[0] != 0.4 {
		t.Fatalf("crashed block: %+v out=%v, want aligned dry fallback 0.4", r, outL[0])
	}
	if st := p.Stats(); st.WorkerErrors == 0 {
		t.Fatalf("stats %+v, want worker error counted", st)
	}
	cic27WaitIdle(t, p)
	if r := submit(2, 0.8); !r.Delivered || outL[0] != 0.6 {
		t.Fatalf("after restart: %+v out=%v, want delivered 0.6", r, outL[0])
	}
}

// Steady-state callback submissions must not allocate.
func TestCIC27PipelineCallbackZeroAllocations(t *testing.T) {
	const frames = 256
	p, err := NewPipeline(PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 16,
		Mode: PipelineEffect,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			copy(outL, inL)
			copy(outR, inR)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	outL := make([]float32, frames)
	outR := make([]float32, frames)
	inL := make([]float32, frames)
	inR := make([]float32, frames)
	var seq int64
	block := PipelineBlock{OutL: outL, OutR: outR, InL: inL, InR: inR, Generation: 1}
	run := func() {
		block.FramePos = seq * frames
		seq++
		p.Submit(block)
	}
	for i := 0; i < 8; i++ {
		run()
		cic27WaitIdle(t, p)
	}
	allocs := testing.AllocsPerRun(16, run)
	cic27WaitIdle(t, p)
	if allocs != 0 {
		t.Fatalf("steady-state Submit allocations = %v, want 0", allocs)
	}
}

// Ring capacity is the bound: a stalled worker fills the rings, excess
// blocks are dropped (and counted), and the callback stays O(block).
func TestCIC27PipelineBoundedWhenWorkerStalled(t *testing.T) {
	const frames = 64
	release := make(chan struct{})
	var once sync.Once
	p, err := NewPipeline(PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 16,
		Mode: PipelineInstrument,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			once.Do(func() { <-release })
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	outL := make([]float32, frames)
	outR := make([]float32, frames)
	start := time.Now()
	for seq := 0; seq < 200; seq++ {
		p.Submit(PipelineBlock{OutL: outL, OutR: outR, FramePos: int64(seq * frames), Generation: 1})
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("200 bounded submits against stalled worker took %v", elapsed)
	}
	if st := p.Stats(); st.DroppedBlocks == 0 {
		t.Fatalf("stats %+v, want dropped blocks counted when rings fill", st)
	}
	close(release)
	cic27WaitIdle(t, p)
}

// A real worker behind an asynchronous slot: Render returns dry fallback
// for the priming block silence and (one block later) the delayed wet signal, and
// the reported pipeline latency includes the plugin latency. The same
// slot in synchronous mode still renders in the same block (offline path).
func TestCIC27SlotAsyncPipelineMatchesPluginLatency(t *testing.T) {
	workerPath, _, _, effectCLAP, _ := compileStreamTestBinaries(t)
	slot, err := OpenSlot(context.Background(), SlotConfig{
		WorkerPath: workerPath, PluginPath: effectCLAP, SampleRate: 48000,
		MaxFrames: 512, Async: true, PipelineBlocks: 4, PipelineLatencyBlocks: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer slot.Close()
	const frames = 128
	// CIC-27e4 (mutant y8): OpenSlot must fetch the plugin parameter
	// catalog and publish it to the carry before any SetParam can
	// insert param 0 at runtime and mask a missing fetch.
	if len(slot.carryParamIDs) == 0 {
		t.Fatal("OpenSlot fetched no parameter catalog into slot.carryParamIDs")
	}
	if slot.carry == nil || slot.carry.paramLookup(0) < 0 {
		t.Fatal("slot carry has no catalog cell for param 0 after OpenSlot")
	}
	inL, inR := make([]float32, frames), make([]float32, frames)
	outL, outR := make([]float32, frames), make([]float32, frames)
	cic27Fill(inL, inR, 0.25)
	if err := slot.SetParam(0, 2.0); err != nil {
		t.Fatal(err)
	}
	if slot.Pipeline() == nil {
		t.Fatal("async slot has no pipeline")
	}
	if err := slot.Render(nil, inL, inR, outL, outR); err != nil {
		t.Fatal(err)
	}
	if outL[0] != 0 {
		t.Fatalf("priming async block out=%v, want silent priming 0", outL[0])
	}
	if !slot.Pipeline().WaitIdle(5 * time.Second) {
		t.Fatal("async slot worker did not drain")
	}
	cic27Fill(inL, inR, 0.5)
	if err := slot.Render(nil, inL, inR, outL, outR); err != nil {
		t.Fatal(err)
	}
	// Effect fixture has 32 frames of plugin latency; the wet block for
	// frame position 0 therefore still holds its first 32 frames silent
	// and then the doubled input. At minimum the tail must be wet.
	if outL[frames-1] < 0.49 {
		t.Fatalf("delayed wet tail=%v, want ~0.5 (0.25 doubled)", outL[frames-1])
	}
	wantLatency := slot.Info().LatencyFrames + uint32(frames)
	if got := slot.PipelineLatencyFrames(frames); got != wantLatency {
		t.Fatalf("PipelineLatencyFrames = %d, want plugin %d + block %d", got, slot.Info().LatencyFrames, frames)
	}
}

func cic27bIdentityPipeline(t *testing.T, cfg PipelineConfig) *Pipeline {
	t.Helper()
	if cfg.Render == nil {
		cfg.Render = func(events []Event, inL, inR, outL, outR []float32) error {
			copy(outL, inL)
			copy(outR, inR)
			return nil
		}
	}
	p, err := NewPipeline(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestCIC27bPipelineLatency2GenerationBumpDeliversLaterBlocks(t *testing.T) {
	const frames = 64
	p := cic27bIdentityPipeline(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 2, MaxEvents: 16, Mode: PipelineEffect,
	})
	outL, outR := make([]float32, frames), make([]float32, frames)
	submit := func(seq int, gen uint64) PipelineSubmitResult {
		b := cic27Block(frames, float32(10+seq))
		b.OutL, b.OutR = outL, outR
		b.FramePos = int64(seq * frames)
		b.Generation = gen
		r := p.Submit(b)
		cic27WaitIdle(t, p)
		return r
	}
	submit(0, 1)
	submit(1, 1)
	r := submit(2, 2)
	if r.Delivered {
		t.Fatalf("seq2 delivered old-generation audio out=%v", outL[0])
	}
	submit(3, 2)
	r = submit(4, 2)
	if !r.Delivered || outL[0] != 12 {
		t.Fatalf("seq4: %+v out=%v, want delivered seq2 marker 12", r, outL[0])
	}
	r = submit(5, 2)
	if !r.Delivered || outL[0] != 13 {
		t.Fatalf("seq5: %+v out=%v, want delivered seq3 marker 13", r, outL[0])
	}
}

func TestCIC27bPipelineLatency2DroppedBlockDeliversLaterBlocks(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	var first atomic.Bool
	p := cic27bIdentityPipeline(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 2, MaxEvents: 16, Mode: PipelineEffect,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			if first.CompareAndSwap(false, true) {
				<-gate
			}
			copy(outL, inL)
			copy(outR, inR)
			return nil
		},
	})
	outL, outR := make([]float32, frames), make([]float32, frames)
	submit := func(seq int) PipelineSubmitResult {
		b := cic27Block(frames, float32(10+seq))
		b.OutL, b.OutR = outL, outR
		b.FramePos = int64(seq * frames)
		b.Generation = 1
		return p.Submit(b)
	}
	for seq := 0; seq <= 4; seq++ {
		submit(seq)
	}
	if st := p.Stats(); st.DroppedBlocks == 0 {
		t.Fatalf("stats %+v, want seq4 dropped while worker stalled", st)
	}
	close(gate)
	cic27WaitIdle(t, p)
	submit(5)
	cic27WaitIdle(t, p)
	r := submit(6)
	if r.Delivered {
		t.Fatalf("seq6 delivered out=%v, want fallback (seq4 missing)", outL[0])
	}
	cic27WaitIdle(t, p)
	r = submit(7)
	if !r.Delivered || outL[0] != 15 {
		t.Fatalf("seq7: %+v out=%v, want delivered seq5 marker 15", r, outL[0])
	}
	cic27WaitIdle(t, p)
	r = submit(8)
	if !r.Delivered || outL[0] != 16 {
		t.Fatalf("seq8: %+v out=%v, want delivered seq6 marker 16", r, outL[0])
	}
}

func TestCIC27bPipelineBlockSizeChangeInsideOnePipeline(t *testing.T) {
	t.Run("delivered", func(t *testing.T) {
		p := cic27bIdentityPipeline(t, PipelineConfig{
			MaxFrames: 256, Blocks: 4, LatencyBlocks: 1, MaxEvents: 16, Mode: PipelineEffect,
		})
		submit := func(frames int, marker float32) (outL, dryL []float32, r PipelineSubmitResult) {
			outL = make([]float32, frames)
			dryL = make([]float32, frames)
			b := cic27Block(frames, marker)
			b.OutL, b.OutR = outL, make([]float32, frames)
			b.DueDryL, b.DueDryR = dryL, make([]float32, frames)
			b.Generation = 1
			r = p.Submit(b)
			cic27WaitIdle(t, p)
			return outL, dryL, r
		}
		for seq := 0; seq < 8; seq++ {
			submit(256, 9)
		}
		submit(144, 1)
		out, dry, r := submit(256, 9)
		if !r.Delivered {
			t.Fatalf("after size change: %+v, want delivered", r)
		}
		if out[0] != 1 || out[100] != 1 || out[144] != 0 || out[200] != 0 {
			t.Fatalf("wet out=%v/%v/%v/%v want 1/1/0/0", out[0], out[100], out[144], out[200])
		}
		if dry[0] != 1 || dry[100] != 1 || dry[144] != 0 || dry[200] != 0 {
			t.Fatalf("due dry=%v/%v/%v/%v want 1/1/0/0 (no stale)", dry[0], dry[100], dry[144], dry[200])
		}
	})
	t.Run("fallback", func(t *testing.T) {
		gate := make(chan struct{})
		var first atomic.Bool
		p := cic27bIdentityPipeline(t, PipelineConfig{
			MaxFrames: 256, Blocks: 4, LatencyBlocks: 1, MaxEvents: 16, Mode: PipelineEffect,
			Render: func(events []Event, inL, inR, outL, outR []float32) error {
				if first.CompareAndSwap(false, true) {
					<-gate
				}
				copy(outL, inL)
				copy(outR, inR)
				return nil
			},
		})
		defer close(gate)
		submit := func(frames int, marker float32) (outL, dryL []float32) {
			outL = make([]float32, frames)
			dryL = make([]float32, frames)
			b := cic27Block(frames, marker)
			b.OutL, b.OutR = outL, make([]float32, frames)
			b.DueDryL, b.DueDryR = dryL, make([]float32, frames)
			b.Generation = 1
			p.Submit(b)
			return outL, dryL
		}
		for seq := 0; seq < 8; seq++ {
			submit(256, 9)
		}
		submit(144, 1)
		out, dry := submit(256, 2)
		if out[0] != 1 || out[200] != 0 || dry[0] != 1 || dry[200] != 0 {
			t.Fatalf("fallback out=%v/%v dry=%v/%v want 1/0/1/0", out[0], out[200], dry[0], dry[200])
		}
	})
}

func TestCIC27bPipelineSubmitOversizeWritesFallback(t *testing.T) {
	p := cic27bIdentityPipeline(t, PipelineConfig{
		MaxFrames: 128, Blocks: 4, LatencyBlocks: 1, MaxEvents: 16, Mode: PipelineEffect,
	})
	outL, outR := make([]float32, 256), make([]float32, 256)
	cic27Fill(outL, outR, 7)
	inL, inR := make([]float32, 256), make([]float32, 256)
	cic27Fill(inL, inR, 3)
	r := p.Submit(PipelineBlock{InL: inL, InR: inR, OutL: outL, OutR: outR, Generation: 1})
	if r.Delivered || r.Enqueued {
		t.Fatalf("oversize %+v want neither", r)
	}
	if outL[0] != 3 || outL[255] != 3 || outR[128] != 3 {
		t.Fatalf("oversize out=%v/%v/%v want dry fallback 3 not stale 7", outL[0], outL[255], outR[128])
	}
}

func TestCIC27bSlotAsyncRenderOversizeReturnsSyncError(t *testing.T) {
	pipe := cic27bIdentityPipeline(t, PipelineConfig{
		MaxFrames: 128, Blocks: 4, LatencyBlocks: 1, MaxEvents: 16, Mode: PipelineEffect,
	})
	s := &Slot{cfg: SlotConfig{MaxFrames: 128}, info: SlotInfo{MaxFrames: 128}, pipeline: pipe}
	s.pipelineGen.Store(1)
	outL, outR := make([]float32, 256), make([]float32, 256)
	cic27Fill(outL, outR, 7)
	err := s.Render(nil, nil, nil, outL, outR)
	if err == nil || !strings.Contains(err.Error(), "frame count 256 exceeds configured max_frames 128") {
		t.Fatalf("async oversize err=%v want sync frame-count error", err)
	}
}

type cic27bRecordingSlot struct {
	mu      sync.Mutex
	batches [][]Event
	pipe    *Pipeline
	slot    *Slot
}

func cic27bNewManualSlot(t *testing.T, cfg PipelineConfig) *cic27bRecordingSlot {
	t.Helper()
	rec := &cic27bRecordingSlot{}
	render := cfg.Render
	cfg.Render = func(events []Event, inL, inR, outL, outR []float32) error {
		rec.mu.Lock()
		cp := make([]Event, len(events))
		copy(cp, events)
		rec.batches = append(rec.batches, cp)
		rec.mu.Unlock()
		if render != nil {
			return render(events, inL, inR, outL, outR)
		}
		for i := range outL {
			outL[i], outR[i] = 0.5, 0.5
		}
		return nil
	}
	pipe, err := NewPipeline(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := pipe.Start(); err != nil {
		t.Fatal(err)
	}
	s := &Slot{
		cfg:          SlotConfig{MaxFrames: cfg.MaxFrames},
		info:         SlotInfo{MaxFrames: cfg.MaxFrames},
		cachedParams: map[uint32]float64{},
		stderr:       &boundedStderr{max: 8192},
		pipeline:     pipe,
	}
	s.pipelineGen.Store(1)
	s.initAsyncCarry()
	rec.pipe = pipe
	rec.slot = s
	t.Cleanup(func() { _ = s.Close() })
	return rec
}

func (r *cic27bRecordingSlot) sawParam(id uint32) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range r.batches {
		for _, ev := range b {
			if ev.Kind == EventParam && ev.ID == id {
				return true
			}
		}
	}
	return false
}

func (r *cic27bRecordingSlot) sawMIDI(status byte, note byte, id uint32) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range r.batches {
		for _, ev := range b {
			if ev.Kind == EventMIDI && ev.MIDI[0] == status && ev.MIDI[1] == note && ev.ID == id {
				return true
			}
		}
	}
	return false
}

func TestCIC27bSlotAsyncDroppedBlockKeepsEvents(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	var first atomic.Bool
	rec := cic27bNewManualSlot(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64, Mode: PipelineInstrument,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			if first.CompareAndSwap(false, true) {
				<-gate
			}
			for i := range outL {
				outL[i], outR[i] = 0.5, 0.5
			}
			return nil
		},
	})
	outL, outR := make([]float32, frames), make([]float32, frames)
	attack := []Event{{Kind: EventMIDI, ID: 62, MIDI: [3]byte{0x90, 62, 100}}}
	if err := rec.slot.Render(attack, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := rec.slot.Render(nil, nil, nil, outL, outR); err != nil {
			t.Fatal(err)
		}
	}
	if !rec.slot.QueueMIDI(0, 0x80, 62, 0, 62) || !rec.slot.QueueParam(7, 0.75) {
		t.Fatal("queueing note-off/param failed")
	}
	if err := rec.slot.Render(nil, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	if st := rec.pipe.Stats(); st.DroppedBlocks == 0 {
		t.Fatalf("stats %+v want full-ring block dropped", st)
	}
	close(gate)
	if !rec.pipe.WaitIdle(5 * time.Second) {
		t.Fatal("pipeline did not drain after recovery")
	}
	for i := 0; i < 4 && !(rec.sawMIDI(0x80, 62, 62) && rec.sawParam(7)); i++ {
		if err := rec.slot.Render(nil, nil, nil, outL, outR); err != nil {
			t.Fatal(err)
		}
		if !rec.pipe.WaitIdle(5 * time.Second) {
			t.Fatal("pipeline did not drain")
		}
	}
	if !rec.sawMIDI(0x90, 62, 62) {
		t.Fatal("attack never reached worker")
	}
	if !rec.sawMIDI(0x80, 62, 62) {
		t.Fatal("note-off in dropped block lost")
	}
	if !rec.sawParam(7) {
		t.Fatal("parameter change in dropped block lost")
	}
}

func TestCIC27bSlotAsyncRenderDoesNotBlockOnStageMu(t *testing.T) {
	const frames = 64
	rec := cic27bNewManualSlot(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64, Mode: PipelineInstrument,
	})
	outL, outR := make([]float32, frames), make([]float32, frames)
	if !rec.slot.QueueMIDI(0, 0x80, 63, 0, 63) {
		t.Fatal("queueing staged note failed")
	}
	// Hold the producer lock: the callback must snapshot the ring
	// without locking and must not block behind it.
	rec.slot.stageMu.Lock()
	done := make(chan error, 1)
	go func() {
		done <- rec.slot.Render([]Event{{Kind: EventParam, ID: 9, Value: 1}}, nil, nil, outL, outR)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		rec.slot.stageMu.Unlock()
		<-done
		t.Fatal("async Render blocked on stageMu")
	}
	rec.slot.stageMu.Unlock()
	if !rec.pipe.WaitIdle(5 * time.Second) {
		t.Fatal("pipeline did not drain")
	}
	if err := rec.slot.Render(nil, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	if !rec.pipe.WaitIdle(5 * time.Second) {
		t.Fatal("pipeline did not drain")
	}
	if !rec.sawMIDI(0x80, 63, 63) {
		t.Fatal("event staged while stageMu busy lost")
	}
	if !rec.sawParam(9) {
		t.Fatal("caller event lost")
	}
}

func TestCIC27bSlotCloseRacesAsyncRender(t *testing.T) {
	const frames = 64
	rec := cic27bNewManualSlot(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64, Mode: PipelineInstrument,
	})
	var stop atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		outL, outR := make([]float32, frames), make([]float32, frames)
		for !stop.Load() {
			_ = rec.slot.Render(nil, nil, nil, outL, outR)
		}
	}()
	time.Sleep(20 * time.Millisecond)
	closed := make(chan error, 1)
	go func() { closed <- rec.slot.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		stop.Store(true)
		<-done
		t.Fatal("Slot.Close did not return")
	}
	stop.Store(true)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("async Render loop did not stop after Close")
	}
}

func TestCIC27bSlotCloseHungWorkerReturns(t *testing.T) {
	slotInR, slotInW := io.Pipe()
	slotOutR, slotOutW := io.Pipe()
	defer slotOutW.Close()
	go func() { _, _ = io.Copy(io.Discard, slotInR) }()
	s := &Slot{
		cfg:          SlotConfig{MaxFrames: 128},
		state:        StateReady,
		stdin:        slotInW,
		stdout:       slotOutR,
		stderr:       &boundedStderr{max: 8192},
		cachedParams: map[uint32]float64{},
		info:         SlotInfo{MaxFrames: 128},
	}
	pipe, err := NewPipeline(PipelineConfig{
		MaxFrames: 128, Blocks: 4, LatencyBlocks: 1, MaxEvents: 16, Mode: PipelineInstrument,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.renderBlockLocked(events, inL, inR, outL, outR)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.pipeline = pipe
	s.pipelineGen.Store(1)
	s.initAsyncCarry()
	if err := pipe.Start(); err != nil {
		t.Fatal(err)
	}
	const frames = 64
	outL, outR := make([]float32, frames), make([]float32, frames)
	if err := s.Render(nil, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		_ = slotInW.Close()
		_ = slotOutR.Close()
		<-closed
		t.Fatal("Slot.Close blocked behind hung worker over 2s")
	}
}

func TestCIC27bPipelineGainContractsBothFormulas(t *testing.T) {
	const frames = 64
	gainRender := func(events []Event, inL, inR, outL, outR []float32) error {
		for i := range outL {
			outL[i] = inL[i] * 0.5
			outR[i] = inR[i] * 0.5
		}
		return nil
	}
	p := cic27bIdentityPipeline(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 16, Mode: PipelineEffect, Render: gainRender,
	})
	// Simulate each mix contract explicitly over time, including priming
	// seq 0. Expected track output is 0 at seq 0 and 0.5*dry(seq-1) after.
	markers := []float32{1, 0, 1, 0, 1}
	for seq, marker := range markers {
		outL, outR := make([]float32, frames), make([]float32, frames)
		dryL, dryR := make([]float32, frames), make([]float32, frames)
		b := cic27Block(frames, marker)
		b.OutL, b.OutR, b.DueDryL, b.DueDryR = outL, outR, dryL, dryR
		b.Generation = 1
		b.FramePos = int64(seq * frames)
		r := p.Submit(b)
		cic27WaitIdle(t, p)
		wet := outL[0]
		var want, wantDry float32
		if seq > 0 {
			want = 0.5 * markers[seq-1]
			wantDry = markers[seq-1]
		}
		if seq == 0 && r.Delivered {
			t.Fatalf("seq0 delivered priming audio wet=%v", wet)
		}
		if seq > 0 && !r.Delivered {
			t.Fatalf("seq%d not delivered", seq)
		}
		// Undelayed: mix already holds current dry; out = dry(seq)+wet-dry(seq).
		undelayed := marker + wet - marker
		// Delayed: mix holds dry(seq-L); out = dry(seq-L)+wet-dueDry.
		var delayedDry float32
		if seq > 0 {
			delayedDry = markers[seq-1]
		}
		delayed := delayedDry + wet - dryL[0]
		if wet != want || dryL[0] != wantDry || undelayed != want || delayed != want {
			t.Fatalf("seq%d wet=%v dry=%v undelayed=%v delayed=%v want %v", seq, wet, dryL[0], undelayed, delayed, want)
		}
	}
	gate := make(chan struct{})
	var first atomic.Bool
	p2 := cic27bIdentityPipeline(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 16, Mode: PipelineEffect,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			if first.CompareAndSwap(false, true) {
				<-gate
			}
			return gainRender(events, inL, inR, outL, outR)
		},
	})
	defer close(gate)
	submit2 := func(marker float32) (PipelineSubmitResult, float32, float32) {
		outL, outR := make([]float32, frames), make([]float32, frames)
		dryL, dryR := make([]float32, frames), make([]float32, frames)
		b := cic27Block(frames, marker)
		b.OutL, b.OutR, b.DueDryL, b.DueDryR = outL, outR, dryL, dryR
		b.Generation = 1
		return p2.Submit(b), outL[0], dryL[0]
	}
	submit2(1)
	r, out, dry := submit2(0)
	if r.Delivered || out != 1 || dry != 1 {
		t.Fatalf("missing fallback out=%v dry=%v %+v want due dry 1", out, dry, r)
	}
	_, out, _ = submit2(1)
	if out != 0 {
		t.Fatalf("next fallback out=%v want 0 (block0 not replayed)", out)
	}
}

// CIC-27c: a note-off at offset 40 in a dropped block must arrive at offset 0
// of the next enqueued block, ahead of that block's own events, so the
// worker's (offset, arrival) sort cannot apply it before an earlier attack.
func TestCIC27cSlotCarriedEventOffsetZero(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	var first atomic.Bool
	rec := cic27bNewManualSlot(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64, Mode: PipelineInstrument,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			if first.CompareAndSwap(false, true) {
				<-gate
			}
			for i := range outL {
				outL[i], outR[i] = 0.5, 0.5
			}
			return nil
		},
	})
	outL, outR := make([]float32, frames), make([]float32, frames)
	for i := 0; i < 4; i++ {
		if err := rec.slot.Render(nil, nil, nil, outL, outR); err != nil {
			t.Fatal(err)
		}
	}
	off := []Event{{Kind: EventMIDI, FrameOffset: 40, ID: 62, MIDI: [3]byte{0x80, 62, 0}}}
	if err := rec.slot.Render(off, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	if st := rec.pipe.Stats(); st.DroppedBlocks == 0 {
		t.Fatalf("stats %+v, want the offset-40 block dropped", st)
	}
	close(gate)
	if !rec.pipe.WaitIdle(5 * time.Second) {
		t.Fatal("pipeline did not drain")
	}
	own := []Event{{Kind: EventParam, ID: 9, Value: 1}}
	if err := rec.slot.Render(own, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	if !rec.pipe.WaitIdle(5 * time.Second) {
		t.Fatal("pipeline did not drain")
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for _, b := range rec.batches {
		offIdx, paramIdx := -1, -1
		for i, ev := range b {
			if ev.Kind == EventMIDI && ev.MIDI[0] == 0x80 && ev.MIDI[1] == 62 {
				offIdx = i
				if ev.FrameOffset != 0 {
					t.Fatalf("carried note-off offset=%d, want 0", ev.FrameOffset)
				}
			}
			if ev.Kind == EventParam && ev.ID == 9 {
				paramIdx = i
			}
		}
		if offIdx >= 0 && paramIdx >= 0 {
			if offIdx > paramIdx {
				t.Fatalf("carried note-off index %d after own param index %d (want ahead)", offIdx, paramIdx)
			}
			return
		}
	}
	t.Fatal("carried note-off never arrived in the block with the next block's own events")
}

// CIC-27c: holding the ring full for 5,000 blocks of one parameter event
// each must neither allocate on the callback nor exceed the carry FIFO
// capacity; the release for the real pre-stall attack must still arrive.
func TestCIC27cSlotDeferredBoundedZeroAlloc(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	var first atomic.Bool
	rec := cic27bNewManualSlot(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64, Mode: PipelineInstrument,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			if first.CompareAndSwap(false, true) {
				<-gate
			}
			for i := range outL {
				outL[i], outR[i] = 0.5, 0.5
			}
			return nil
		},
	})
	outL, outR := make([]float32, frames), make([]float32, frames)
	// Real pre-stall attack so the release has a reserved record.
	on := []Event{{Kind: EventMIDI, ID: 63, MIDI: [3]byte{0x90, 63, 100}}}
	if err := rec.slot.Render(on, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	renderParam := func(v float64) {
		ev := []Event{{Kind: EventParam, ID: 7, Value: v}}
		_ = rec.slot.Render(ev, nil, nil, outL, outR)
	}
	for i := 0; i < 5000; i++ {
		renderParam(float64(i))
	}
	if got := rec.slot.carry.fifoCount; got > len(rec.slot.carry.fifo) {
		t.Fatalf("carry fifo len=%d exceeds bound %d", got, len(rec.slot.carry.fifo))
	}
	if allocs := testing.AllocsPerRun(10, func() { renderParam(1) }); allocs != 0 {
		t.Fatalf("Render allocations with full ring = %v, want 0", allocs)
	}
	off := []Event{{Kind: EventMIDI, ID: 63, MIDI: [3]byte{0x80, 63, 0}}}
	if err := rec.slot.Render(off, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	close(gate)
	for i := 0; i < 40 && !rec.sawMIDI(0x80, 63, 63); i++ {
		if err := rec.slot.Render(nil, nil, nil, outL, outR); err != nil {
			t.Fatal(err)
		}
		if !rec.pipe.WaitIdle(5 * time.Second) {
			t.Fatal("pipeline did not drain")
		}
	}
	if !rec.sawMIDI(0x80, 63, 63) {
		t.Fatal("release for pre-stall attack after 5,000 stalled blocks never arrived")
	}
}

// CIC-27c (-race): a synchronous Render must not read Slot info outside s.mu
// while Restart rewrites it under s.mu. The writer goroutine performs the
// same locked info rewrite Restart performs (openAndConfigureLocked).
func TestCIC27cSyncRenderDoesNotRaceInfoRewrite(t *testing.T) {
	s := &Slot{
		cfg:          SlotConfig{MaxFrames: 64},
		info:         SlotInfo{MaxFrames: 64},
		cachedParams: map[uint32]float64{},
		stderr:       &boundedStderr{max: 8192},
	}
	inL, inR := make([]float32, 64), make([]float32, 64)
	outL, outR := make([]float32, 64), make([]float32, 64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 300; i++ {
			s.mu.Lock()
			s.info.MaxFrames = s.cfg.MaxFrames
			s.mu.Unlock()
		}
	}()
	for i := 0; i < 300; i++ {
		_ = s.Render(nil, inL, inR, outL, outR) // no worker: RPC fails, frame check still runs
	}
	<-done
}

// CIC-27c: caller events must not overtake events staged earlier through
// the staging ring (the callback snapshots the ring before caller input).
func TestCIC27cSlotTryLockDoesNotOvertakeStaged(t *testing.T) {
	const frames = 64
	rec := cic27bNewManualSlot(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64, Mode: PipelineInstrument,
	})
	outL, outR := make([]float32, frames), make([]float32, frames)
	if !rec.slot.QueueMIDI(0, 0x90, 60, 100, 60) {
		t.Fatal("queueing staged note-on failed")
	}
	if err := rec.slot.Render([]Event{{Kind: EventMIDI, ID: 60, MIDI: [3]byte{0x80, 60, 0}}}, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	if !rec.pipe.WaitIdle(5 * time.Second) {
		t.Fatal("pipeline did not drain")
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	onIdx, offIdx := -1, -1
	seq := 0
	for _, b := range rec.batches {
		for _, ev := range b {
			if ev.Kind == EventMIDI && ev.MIDI[1] == 60 {
				if ev.MIDI[0] == 0x90 && onIdx < 0 {
					onIdx = seq
				}
				if ev.MIDI[0] == 0x80 && offIdx < 0 {
					offIdx = seq
				}
			}
			seq++
		}
	}
	if onIdx < 0 || offIdx < 0 {
		t.Fatalf("plugin never saw on/off (on=%d off=%d)", onIdx, offIdx)
	}
	if onIdx > offIdx {
		t.Fatalf("caller note-off (seq %d) overtook staged note-on (seq %d): note would stick", offIdx, onIdx)
	}
}

// CIC-27c: a block enqueued after Close's idle sample, on a worker that then
// hangs, must not hang Close.
func TestCIC27cSlotCloseHungWorkerAfterIdleSample(t *testing.T) {
	gate := make(chan struct{})
	pipe, err := NewPipeline(PipelineConfig{
		MaxFrames: 64, Blocks: 4, LatencyBlocks: 1, MaxEvents: 16, Mode: PipelineInstrument,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			<-gate
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Slot{
		cfg:          SlotConfig{MaxFrames: 64},
		info:         SlotInfo{MaxFrames: 64},
		cachedParams: map[uint32]float64{},
		stderr:       &boundedStderr{max: 8192},
		state:        StateReady,
		pipeline:     pipe,
	}
	s.pipelineGen.Store(1)
	s.initAsyncCarry()
	if err := pipe.Start(); err != nil {
		t.Fatal(err)
	}
	const frames = 64
	outL, outR := make([]float32, frames), make([]float32, frames)
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	// Enqueue after Close's idle sample; the worker hangs on this block.
	if err := s.Render(nil, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		close(gate)
		<-closed
		t.Fatal("Slot.Close did not return within 2s with hung worker")
	}
	close(gate)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

// CIC-27d finding 4: a block that is enqueued sends its events as given:
// several values for one parameter at different offsets and a note between
// them reach the worker unchanged (no collapse, no reordering).
func TestCIC27dSlotEnqueuedBlockUnchanged(t *testing.T) {
	const frames = 64
	rec := cic27bNewManualSlot(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64, Mode: PipelineInstrument,
	})
	outL, outR := make([]float32, frames), make([]float32, frames)
	want := []Event{
		{Kind: EventParam, FrameOffset: 0, ID: 7, Value: 0.1},
		{Kind: EventMIDI, FrameOffset: 0, ID: 60, MIDI: [3]byte{0x90, 60, 100}},
		{Kind: EventParam, FrameOffset: 16, ID: 7, Value: 0.5},
		{Kind: EventParam, FrameOffset: 48, ID: 7, Value: 0.9},
	}
	if err := rec.slot.Render(want, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	if !rec.pipe.WaitIdle(5 * time.Second) {
		t.Fatal("pipeline did not drain")
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for _, b := range rec.batches {
		if len(b) != len(want) {
			continue
		}
		same := true
		for i := range want {
			if b[i] != want[i] {
				same = false
				break
			}
		}
		if same {
			return
		}
	}
	t.Fatalf("enqueued block changed (no batch equals %+v): batches=%+v", want, rec.batches)
}

// CIC-27d finding 3: controller MIDI during a stall must not starve the
// release reserve; a note-off for a note enqueued before the stall arrives.
func TestCIC27dSlotControllerStreamReleaseArrives(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	var first atomic.Bool
	rec := cic27bNewManualSlot(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64, Mode: PipelineInstrument,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			if first.CompareAndSwap(false, true) {
				<-gate
			}
			for i := range outL {
				outL[i], outR[i] = 0.5, 0.5
			}
			return nil
		},
	})
	outL, outR := make([]float32, frames), make([]float32, frames)
	on := []Event{{Kind: EventMIDI, ID: 1, MIDI: [3]byte{0x90, 1, 100}}}
	if err := rec.slot.Render(on, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		_ = rec.slot.Render(nil, nil, nil, outL, outR)
	}
	for i := 0; i < 4100; i++ {
		bend := []Event{{Kind: EventMIDI, MIDI: [3]byte{0xE0, byte(i & 0x7f), byte((i >> 7) & 0x7f)}}}
		_ = rec.slot.Render(bend, nil, nil, outL, outR)
	}
	off := []Event{{Kind: EventMIDI, ID: 1, MIDI: [3]byte{0x80, 1, 0}}}
	_ = rec.slot.Render(off, nil, nil, outL, outR)
	close(gate)
	for i := 0; i < 10 && !rec.sawMIDI(0x80, 1, 1); i++ {
		_ = rec.slot.Render(nil, nil, nil, outL, outR)
		if !rec.pipe.WaitIdle(5 * time.Second) {
			t.Fatal("pipeline did not drain")
		}
	}
	if !rec.sawMIDI(0x90, 1, 1) {
		t.Fatal("pre-stall attack never reached worker")
	}
	if !rec.sawMIDI(0x80, 1, 1) {
		t.Fatal("note-off for pre-stall note starved by controller stream: note sticks")
	}
}

// CIC-27d finding 3: 6,000 short notes during a stall leave no (orphan)
// release for an attack that never reached the worker, and the pre-stall
// note-off still arrives.
func TestCIC27dSlotShortNotesNoOrphanRelease(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	var first atomic.Bool
	rec := cic27bNewManualSlot(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64, Mode: PipelineInstrument,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			if first.CompareAndSwap(false, true) {
				<-gate
			}
			for i := range outL {
				outL[i], outR[i] = 0.5, 0.5
			}
			return nil
		},
	})
	outL, outR := make([]float32, frames), make([]float32, frames)
	on := []Event{{Kind: EventMIDI, ID: 1, MIDI: [3]byte{0x90, 1, 100}}}
	if err := rec.slot.Render(on, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		_ = rec.slot.Render(nil, nil, nil, outL, outR)
	}
	seq := uint32(0)
	for blk := 0; blk < 600; blk++ {
		var evs []Event
		for j := 0; j < 10; j++ {
			id := uint32(10000) + seq
			note := byte(10 + seq%80)
			evs = append(evs,
				Event{Kind: EventMIDI, ID: id, MIDI: [3]byte{0x90, note, 100}},
				Event{Kind: EventMIDI, ID: id, MIDI: [3]byte{0x80, note, 0}},
			)
			seq++
		}
		_ = rec.slot.Render(evs, nil, nil, outL, outR)
	}
	off := []Event{{Kind: EventMIDI, ID: 1, MIDI: [3]byte{0x80, 1, 0}}}
	_ = rec.slot.Render(off, nil, nil, outL, outR)
	close(gate)
	for i := 0; i < 20 && !rec.sawMIDI(0x80, 1, 1); i++ {
		_ = rec.slot.Render(nil, nil, nil, outL, outR)
		if !rec.pipe.WaitIdle(5 * time.Second) {
			t.Fatal("pipeline did not drain")
		}
	}
	if !rec.sawMIDI(0x80, 1, 1) {
		t.Fatal("pre-stall note-off starved by short-note stream: note sticks")
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	seenOn := map[uint32]bool{}
	for _, b := range rec.batches {
		for _, ev := range b {
			if ev.Kind != EventMIDI || ev.ID < 10000 {
				continue
			}
			if ev.MIDI[0] == 0x90 {
				seenOn[ev.ID] = true
			}
			if ev.MIDI[0] == 0x80 && !seenOn[ev.ID] {
				t.Fatalf("orphan release for dropped attack id=%d reached worker", ev.ID)
			}
		}
	}
}

// CIC-27d finding 6: carrying 4,000 distinct parameter IDs costs O(n) in
// one Render, not O(n^2); asserted via the carry's whole-callback work
// counter (not a per-pass counter) plus a loose wall bound.
func TestCIC27dSlotCarryDistinctParamsCost(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	var first atomic.Bool
	rec := cic27bNewManualSlot(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 4096, Mode: PipelineInstrument,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			if first.CompareAndSwap(false, true) {
				<-gate
			}
			for i := range outL {
				outL[i], outR[i] = 0.5, 0.5
			}
			return nil
		},
	})
	defer close(gate)
	outL, outR := make([]float32, frames), make([]float32, frames)
	for i := 0; i < 4; i++ {
		_ = rec.slot.Render(nil, nil, nil, outL, outR)
	}
	evs := make([]Event, 4000)
	for i := range evs {
		evs[i] = Event{Kind: EventParam, ID: uint32(i + 1), Value: float64(i)}
	}
	before := rec.slot.carry.Work()
	start := time.Now()
	_ = rec.slot.Render(evs, nil, nil, outL, outR)
	elapsed := time.Since(start)
	work := rec.slot.carry.Work() - before
	// Wall time is reported but asserted loosely: this test also runs
	// under -race, where a tight bound flakes (a quadratic scan is
	// multi-ms even without race); the work counter is deterministic.
	t.Logf("Render with 4000 distinct carried params took %v (%d carry work steps)", elapsed, work)
	if work >= 20000 {
		t.Fatalf("carry of 4000 distinct params used %d work steps, want O(n) (<20000)", work)
	}
	if elapsed >= 10*time.Millisecond {
		t.Fatalf("Render with 4000 distinct carried params took %v, want O(n) carry", elapsed)
	}
	if got := rec.slot.carry.fifoCount; got > len(rec.slot.carry.fifo) {
		t.Fatalf("carry fifo len=%d exceeds bound %d", got, len(rec.slot.carry.fifo))
	}
}

// CIC-27d finding 5 (reworked for the staging ring): a staged attack
// queued for the next block and a caller note-off in that block arrive
// in musical (offset) order with their offsets preserved, because the
// ring snapshot precedes caller input and no flattening is needed when
// the block is published immediately.
func TestCIC27dSlotHeldZeroesStagedOffset(t *testing.T) {
	const frames = 64
	rec := cic27bNewManualSlot(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64, Mode: PipelineInstrument,
	})
	outL, outR := make([]float32, frames), make([]float32, frames)
	if !rec.slot.QueueMIDI(50, 0x90, 60, 100, 60) {
		t.Fatal("queueing staged note-on failed")
	}
	ev := []Event{{Kind: EventMIDI, FrameOffset: 60, ID: 60, MIDI: [3]byte{0x80, 60, 0}}}
	if err := rec.slot.Render(ev, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	if !rec.pipe.WaitIdle(5 * time.Second) {
		t.Fatal("pipeline did not drain")
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	found := false
	for _, b := range rec.batches {
		onIdx, offIdx := -1, -1
		var onOff, offOff uint32
		for i, e := range b {
			if e.Kind == EventMIDI && e.MIDI[1] == 60 && e.ID == 60 {
				if e.MIDI[0] == 0x90 {
					onIdx, onOff = i, e.FrameOffset
				}
				if e.MIDI[0] == 0x80 {
					offIdx, offOff = i, e.FrameOffset
				}
			}
		}
		if onIdx >= 0 && offIdx >= 0 {
			found = true
			if onOff != 50 || offOff != 60 {
				t.Fatalf("offsets on=%d off=%d, want preserved 50/60 (no held flattening)", onOff, offOff)
			}
			if onIdx > offIdx {
				t.Fatalf("staged on (idx %d) after caller off (idx %d)", onIdx, offIdx)
			}
		}
	}
	if !found {
		t.Fatal("staged on / caller off never arrived together")
	}
}

func cic27dSlotGatedStall(t *testing.T) (*cic27bRecordingSlot, chan struct{}, []float32, []float32) {
	t.Helper()
	const frames = 64
	gate := make(chan struct{})
	var first atomic.Bool
	rec := cic27bNewManualSlot(t, PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64, Mode: PipelineInstrument,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			if first.CompareAndSwap(false, true) {
				<-gate
			}
			for i := range outL {
				outL[i], outR[i] = 0.5, 0.5
			}
			return nil
		},
	})
	outL, outR := make([]float32, frames), make([]float32, frames)
	on70 := []Event{{Kind: EventMIDI, ID: 70, MIDI: [3]byte{0x90, 70, 100}}}
	_ = rec.slot.Render(on70, nil, nil, outL, outR)
	for i := 0; i < 3; i++ {
		_ = rec.slot.Render(nil, nil, nil, outL, outR)
	}
	on71 := []Event{{Kind: EventMIDI, ID: 71, MIDI: [3]byte{0x90, 71, 100}}}
	_ = rec.slot.Render(on71, nil, nil, outL, outR)
	if !rec.slot.QueueMIDI(0, 0x90, 72, 100, 72) {
		t.Fatal("queueing staged attack 72 failed")
	}
	return rec, gate, outL, outR
}

func cic27dSlotDrainAfterGate(t *testing.T, rec *cic27bRecordingSlot, gate chan struct{}, outL, outR []float32) {
	t.Helper()
	close(gate)
	for i := 0; i < 12; i++ {
		_ = rec.slot.Render(nil, nil, nil, outL, outR)
		if !rec.pipe.WaitIdle(5 * time.Second) {
			t.Fatal("pipeline did not drain")
		}
	}
}

// CIC-27d finding 7: Slot.Reset drops attacks carried in the carry FIFO and staging ring
// (releases stay); a carried attack must not sound after the reset.
func TestCIC27dSlotResetDropsCarriedAttacks(t *testing.T) {
	rec, gate, outL, outR := cic27dSlotGatedStall(t)
	_ = rec.slot.Reset()
	cic27dSlotDrainAfterGate(t, rec, gate, outL, outR)
	if !rec.sawMIDI(0x90, 70, 70) {
		t.Fatal("pre-reset enqueued attack never reached worker")
	}
	if rec.sawMIDI(0x90, 71, 71) {
		t.Fatal("carried attack sounded after Slot.Reset")
	}
	if rec.sawMIDI(0x90, 72, 72) {
		t.Fatal("staged attack sounded after Slot.Reset")
	}
}

// CIC-27d finding 7: Slot.Restart drops carried attacks the same way.
func TestCIC27dSlotRestartDropsCarriedAttacks(t *testing.T) {
	rec, gate, outL, outR := cic27dSlotGatedStall(t)
	_ = rec.slot.Restart(context.Background())
	cic27dSlotDrainAfterGate(t, rec, gate, outL, outR)
	if rec.sawMIDI(0x90, 71, 71) {
		t.Fatal("carried attack sounded after Slot.Restart")
	}
	if rec.sawMIDI(0x90, 72, 72) {
		t.Fatal("staged attack sounded after Slot.Restart")
	}
}

// ---- CIC-27e3: admission budget installed late must never release ----
// budget it never took. ----

type cic27e3Budget struct {
	mu       sync.Mutex
	capacity int
	inUse    int
	admitted int
	released int
	negative bool
}

func (b *cic27e3Budget) TryAdmit(n int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.inUse+n > b.capacity {
		return false
	}
	b.inUse += n
	b.admitted += n
	return true
}

func (b *cic27e3Budget) Release(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inUse -= n
	b.released += n
	if b.inUse < 0 {
		b.negative = true
	}
}

func TestCIC27e3SlotAdmissionInstalledLate(t *testing.T) {
	rec := cic27bNewManualSlot(t, PipelineConfig{MaxFrames: 64, Blocks: 4, LatencyBlocks: 1, MaxEvents: 8, Mode: PipelineInstrument,
		Render: func(events []Event, inL, inR, outL, outR []float32) error {
			time.Sleep(50 * time.Microsecond)
			return nil
		}})
	budget := &cic27e3Budget{capacity: 1 << 20}
	outL, outR := make([]float32, 64), make([]float32, 64)
	for b := 0; b < 300; b++ {
		if b == 150 {
			rec.pipe.SetAdmissionBudget(budget)
		}
		key := byte(60 + b%4)
		var evs []Event
		switch b % 5 {
		case 0, 1:
			evs = []Event{{Kind: EventMIDI, FrameOffset: uint32(b % 64), MIDI: [3]byte{0x90, key, 100}}}
		case 2, 3:
			evs = []Event{{Kind: EventMIDI, FrameOffset: uint32(b % 64), MIDI: [3]byte{0x80, key, 0}}}
		case 4:
			evs = []Event{{Kind: EventParam, FrameOffset: uint32(b % 64), ID: 3, Value: float64(b)}}
		}
		if err := rec.slot.Render(evs, nil, nil, outL, outR); err != nil {
			t.Fatal(err)
		}
		if b%4 == 0 {
			rec.pipe.WaitIdle(time.Second)
		}
	}
	rec.slot.carry.ReleaseAll()
	for i := 0; i < 400 && !rec.slot.carry.idle(); i++ {
		_ = rec.slot.Render(nil, nil, nil, outL, outR)
		rec.pipe.WaitIdle(time.Second)
	}
	rec.pipe.WaitIdle(time.Second)
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if budget.inUse != 0 || budget.negative || budget.admitted != budget.released {
		t.Fatalf("admission imbalance admitted=%d released=%d inUse=%d negative=%v", budget.admitted, budget.released, budget.inUse, budget.negative)
	}
}

// ---- CIC-27e4 -----------------------------------------------------------

func cic27e4Catalog(n int) []uint32 {
	cat := make([]uint32, n)
	for i := range cat {
		cat[i] = uint32(i + 1)
	}
	return cat
}

func cic27e4SlotCarry(cat []uint32) *Slot {
	s := &Slot{carryParamIDs: cat}
	s.initAsyncCarry()
	return s
}

// The Slot carry's parameter table is sized from the fetched catalog:
// max(default, 2*len(catalog)), capped at 16384, so a catalog at or
// beyond the old default capacity cannot fill every cell at open and
// starve runtime inserts (CIC-27e3 Finding 1).
func TestCIC27e4SlotCarrySizedFromCatalog(t *testing.T) {
	for _, tc := range []struct {
		catalog int
		wantCap int
	}{
		{0, defaultCarryParams},
		{3, defaultCarryParams},
		{2048, defaultCarryParams},
		{2049, 4098},
		{4096, 8192},
		{5000, 10000},
		{8192, 16384},
		{9000, 16384}, // capped
	} {
		s := cic27e4SlotCarry(cic27e4Catalog(tc.catalog))
		if got := s.carry.cfg.ParamCapacity; got != tc.wantCap {
			t.Errorf("catalog %d: ParamCapacity=%d want %d", tc.catalog, got, tc.wantCap)
		}
		if tc.catalog <= tc.wantCap && s.carry.paramCount != tc.catalog {
			t.Errorf("catalog %d: paramCount=%d want %d (whole catalog registered)", tc.catalog, s.carry.paramCount, tc.catalog)
		}
		if refused := s.carry.Stats().RefusedParams; refused != 0 {
			t.Errorf("catalog %d: RefusedParams=%d at open, want 0", tc.catalog, refused)
		}
	}
	// Memory added for a 4096-parameter plugin: capacity doubles
	// 4096 -> 8192, so paramCells +4096 cells, paramBuckets
	// 8192 -> 16384 int32, dirtyBits +4096, dirtyQ +4096 uint32.
	cell := unsafe.Sizeof(paramCell{})
	extra := 4096*cell + 8192*4 + 4096 + 4096*4
	t.Logf("4096-param plugin: ParamCapacity 4096->8192 adds %d bytes (paramCell=%dB: cells=%d buckets=%d dirtyBits=%d dirtyQ=%d)",
		extra, cell, 4096*cell, 8192*4, 4096, 4096*4)
}

// Converted probe TestZZE3LargeCatalogDropsRecoveryValue: after a stall
// overflows the FIFO, a parameter's latest recovery value must still be
// published when the catalog was large enough to fill the old table.
func TestCIC27e4LargeCatalogRecoveryValueKept(t *testing.T) {
	recoveryValue := func(t *testing.T, cat []uint32, auto uint32) (last float64, seen bool, refusedAtOpen uint64) {
		t.Helper()
		s := cic27e4SlotCarry(cat)
		c := s.carry
		refusedAtOpen = c.Stats().RefusedParams
		sink := make([]Event, 4096)
		c.BeginBlock()
		c.Ingest(make([]Event, 3969), 64) // stall: overflow the FIFO
		c.BeginBlock()
		c.Ingest([]Event{{Kind: EventParam, ID: auto, Value: 0.75}}, 64)
		for i := 0; i < 20 && !c.idle(); i++ {
			n := c.DrainInto(sink)
			for _, ev := range sink[:n] {
				if ev.Kind == EventParam && ev.ID == auto {
					last, seen = ev.Value, true
				}
			}
			c.BeginBlock()
		}
		return last, seen, refusedAtOpen
	}
	// 4096-entry catalog fills the old table; a parameter outside the
	// catalog must keep its recovery value (room left by 2x sizing).
	last, seen, refused := recoveryValue(t, cic27e4Catalog(4096), 9999)
	if refused != 0 {
		t.Fatalf("4096 catalog: RefusedParams=%d at open, want 0", refused)
	}
	if !seen || last != 0.75 {
		t.Fatalf("4096 catalog: outside param 9999 recovery value seen=%v last=%v, want 0.75 published", seen, last)
	}
	// The original 5000-ID probe: parameter 4501 (index 4500) is in the
	// catalog beyond the old 4096 capacity and must be published.
	last, seen, refused = recoveryValue(t, cic27e4Catalog(5000), 4501)
	if refused != 0 {
		t.Fatalf("5000 catalog: RefusedParams=%d at open, want 0", refused)
	}
	if !seen || last != 0.75 {
		t.Fatalf("5000 catalog: param 4501 recovery value seen=%v last=%v, want 0.75 published", seen, last)
	}
}

// CIC-27e4 (mutant y6): newCarryForSlot must fall back to no catalog
// (hashSeed 0, paramCount 0, no panic) for a catalog whose chains
// exceed the limit under both seeds, instead of re-panicking.
func TestCIC27e4SlotCarryFallbackOnAdversarialCatalog(t *testing.T) {
	probe := NewCarry(CarryConfig{ParamCapacity: 64})
	mask := uint64(len(probe.paramBuckets) - 1)
	var bad []uint32
	for x := uint64(1); len(bad) < 33; x++ {
		if hash64Seed(x, 0)&mask == 0 && hash64Seed(x, carryHashSeedAlt)&mask == 0 {
			bad = append(bad, uint32(x))
		}
	}
	c := newCarryForSlot(CarryConfig{ParamCapacity: 64, ParamIDs: bad}) // must not panic
	if c.hashSeed != 0 {
		t.Fatalf("hashSeed=%x want 0 (fallback to default seed, no catalog)", c.hashSeed)
	}
	if c.paramCount != 0 {
		t.Fatalf("paramCount=%d want 0 (fallback drops the adversarial catalog)", c.paramCount)
	}
	if got := c.paramLookup(bad[0]); got >= 0 {
		t.Fatalf("paramLookup(bad[0])=%d want -1 after fallback", got)
	}
}
