package engine

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
)

// seekHistoryProcessor models a prepared master chain with signal history: a
// short convolution (FIR over recent inputs) behind a slowly recovering gain
// envelope. Reset must clear both, or a seek replays pre-seek audio.
type seekHistoryProcessor struct {
	histL, histR [16]float32
	envelope     float64
	resets       int
}

func (p *seekHistoryProcessor) Process(l, r float32) (float32, float32) {
	for i := len(p.histL) - 1; i > 0; i-- {
		p.histL[i], p.histR[i] = p.histL[i-1], p.histR[i-1]
	}
	p.histL[0], p.histR[0] = l, r
	peak := math.Abs(float64(l))
	if math.Abs(float64(r)) > peak {
		peak = math.Abs(float64(r))
	}
	p.envelope = math.Max(peak, p.envelope*0.999)
	gain := 1 - 0.5*p.envelope
	outL := (0.5*float64(p.histL[0]) + 0.3*float64(p.histL[1]) + 0.2*float64(p.histL[3])) * gain
	outR := (0.5*float64(p.histR[0]) + 0.3*float64(p.histR[1]) + 0.2*float64(p.histR[3])) * gain
	return float32(outL), float32(outR)
}

func (p *seekHistoryProcessor) Reset() {
	p.histL, p.histR = [16]float32{}, [16]float32{}
	p.envelope = 0
	p.resets++
}

func (p *seekHistoryProcessor) Fault() bool { return false }

func (p *seekHistoryProcessor) LatencyFrames() int { return 0 }

// A seek into silence must leave the prepared master processor exactly as a
// fresh engine has it, not replaying the loud passage before the seek.
func TestMasterProcessorRestoresLikeAFreshEngineAfterSeek(t *testing.T) {
	build := func(proc *seekHistoryProcessor) *Engine {
		cfg := testConfig()
		cfg.MasterProcessor = proc
		e, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	usedProc := &seekHistoryProcessor{}
	used := build(usedProc)
	freshProc := &seekHistoryProcessor{}
	fresh := build(freshProc)

	used.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	used.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 0, Arg0: 45 | 100<<8})
	var l, r [128]float32
	energy := 0.0
	for i := 0; i < 6; i++ {
		used.Render(l[:], r[:])
		for j := range l {
			energy += float64(l[j]*l[j] + r[j]*r[j])
		}
	}
	if energy == 0 {
		t.Fatal("master chain was never excited")
	}
	resetsBefore := usedProc.resets
	used.Push(cmd.Command{Op: cmd.OpSeek, Track: 255})
	var usedL, usedR [128]float32
	used.Render(usedL[:], usedR[:])
	if usedProc.resets <= resetsBefore {
		t.Fatalf("seek did not reset the prepared master processor (resets %d -> %d)", resetsBefore, usedProc.resets)
	}

	fresh.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	var freshL, freshR [128]float32
	fresh.Render(freshL[:], freshR[:])
	for i := range usedL {
		if math.Float32bits(usedL[i]) != math.Float32bits(freshL[i]) || math.Float32bits(usedR[i]) != math.Float32bits(freshR[i]) {
			t.Fatalf("post-seek frame %d differs from a fresh engine: used=(%g,%g) fresh=(%g,%g)", i, usedL[i], usedR[i], freshL[i], freshR[i])
		}
	}

	allocs := testing.AllocsPerRun(100, func() {
		used.Push(cmd.Command{Op: cmd.OpSeek, Track: 255})
		used.Render(l[:1], r[:1])
	})
	if allocs != 0 {
		t.Fatalf("seek plus one rendered frame allocated %v times per run, want 0", allocs)
	}
}
