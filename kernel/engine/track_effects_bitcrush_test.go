//go:build !tinygo

package engine

import (
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx/pro"
)

// bitcrushStage builds a bitcrush insert; Bitcrush is a promoted field, so a
// composite literal cannot set it.
func bitcrushStage(b *pro.BitcrushParams) TrackEffectConfig {
	p := TrackEffectConfig{Kind: TrackEffectBitcrush}
	p.Bitcrush = b
	return p
}

func TestTrackEffectBitcrush(t *testing.T) {
	if TrackEffectBitcrush != 16 {
		t.Fatalf("TrackEffectBitcrush = %d, want 16", TrackEffectBitcrush)
	}
	b := pro.BitcrushParams{Bits: 4, RateHz: 12000, Mix: 1}
	chain, err := newTrackEffectChain(48000, []TrackEffectConfig{bitcrushStage(&b)})
	if err != nil {
		t.Fatal(err)
	}
	if chain.latency != 0 {
		t.Fatalf("chain latency = %d, want 0", chain.latency)
	}
	// A quarter-rate hold gives runs of four equal samples on 4-bit values.
	var out []float32
	for i := 0; i < 64; i++ {
		l, _ := chain.Process(float32(i)/80, 0)
		out = append(out, l)
	}
	for run := 0; run < 64; run += 4 {
		for k := 1; k < 4; k++ {
			if out[run+k] != out[run] {
				t.Fatalf("frames %d..%d are not one held value: %v", run, run+3, out[run:run+4])
			}
		}
		if q := out[run] * 8; q != float32(int32(q)) {
			t.Fatalf("held value %v is not on the 4-bit grid", out[run])
		}
	}

	// Whole-engine path: the insert changes the track's audio, and a score
	// without it is unchanged.
	cfg := testConfig()
	plain, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Track[0].InsertChain = []TrackEffectConfig{bitcrushStage(&b)}
	crushed, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c := cmd.Command{Op: cmd.OpNoteOn, Track: 0, Arg0: 45 | 100<<8}
	plain.Push(c)
	crushed.Push(c)
	same := true
	var pl, pr, cl, cr [128]float32
	for block := 0; block < 8; block++ {
		plain.Render(pl[:], pr[:])
		crushed.Render(cl[:], cr[:])
		if pl != cl || pr != cr {
			same = false
		}
	}
	if same {
		t.Fatal("the bitcrush insert left the track's audio unchanged")
	}

	bad := pro.BitcrushParams{Bits: 3, RateHz: 12000, Mix: 1}
	if err := bitcrushStage(&bad).Validate(48000); err == nil {
		t.Fatal("3 bits passed validation")
	}
	if err := (TrackEffectConfig{Kind: TrackEffectBitcrush}).Validate(48000); err == nil {
		t.Fatal("a bitcrush with no parameters passed validation")
	}
}

// The chain runs once per frame, so the block size cannot change the output.
func TestBitcrushBlockSizeIndependent(t *testing.T) {
	b := pro.BitcrushParams{Bits: 12, RateHz: 26040, Mix: 1}
	var ref [2][]float32
	for n, block := range []int{32, 128, 1024} {
		cfg := testConfig()
		cfg.MaxBlock = 1024
		cfg.Track[1].InsertChain = []TrackEffectConfig{bitcrushStage(&b)}
		e, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		for _, lane := range []int{36, 38, 42} {
			e.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 1, Arg0: uint32(lane) | 110<<8 | 1<<16})
		}
		var got [2][]float32
		l, r := make([]float32, block), make([]float32, block)
		for done := 0; done < 8192; done += block {
			e.Render(l, r)
			got[0], got[1] = append(got[0], l...), append(got[1], r...)
		}
		if n == 0 {
			ref = got
			continue
		}
		for i := 0; i < 8192; i++ {
			if got[0][i] != ref[0][i] || got[1][i] != ref[1][i] {
				t.Fatalf("block %d differs from block 32 at frame %d", block, i)
			}
		}
	}
}
