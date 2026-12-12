//go:build !tinygo

package engine

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx/pro"
)

// clipperStage builds a clipper insert; Clipper is a promoted field, so a
// composite literal cannot set it.
func clipperStage(c pro.ClipperParams) TrackEffectConfig {
	p := TrackEffectConfig{Kind: TrackEffectClipper}
	p.Clipper = &c
	return p
}

func TestTrackEffectClipper(t *testing.T) {
	if TrackEffectClipper != 17 {
		t.Fatalf("TrackEffectClipper = %d, want 17", TrackEffectClipper)
	}
	for _, c := range []struct {
		over bool
		want int
	}{{true, pro.ClipperLatencyFrames}, {false, 0}} {
		p := pro.ClipperParams{CeilingDB: -12, Shape: pro.ClipSoft, KneeDB: 3, Oversample: c.over, Mix: 1}
		chain, err := newTrackEffectChain(48000, []TrackEffectConfig{clipperStage(p)})
		if err != nil {
			t.Fatal(err)
		}
		if chain.latency != c.want || InsertLatencyFrames(clipperStage(p), 48000) != c.want {
			t.Fatalf("oversample=%v: chain latency %d, insert latency %d, want %d", c.over, chain.latency, InsertLatencyFrames(clipperStage(p), 48000), c.want)
		}
		// A loud sine comes out under the ceiling, plus the oversampled ringing.
		peak := float32(0)
		for i := 0; i < 2000; i++ {
			l, _ := chain.Process(float32(math.Sin(float64(i)*.05)), 0)
			if i > 100 && float32(math.Abs(float64(l))) > peak {
				peak = float32(math.Abs(float64(l)))
			}
		}
		if peak > 0.2512*1.03 || peak < 0.2 {
			t.Fatalf("oversample=%v: peak %v, want about the -12 dB ceiling 0.2512", c.over, peak)
		}
	}

	// Whole-engine path: the insert changes the track's audio.
	cfg := testConfig()
	plain, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Track[0].InsertChain = []TrackEffectConfig{clipperStage(pro.ClipperParams{CeilingDB: -24, Shape: pro.ClipHard, Oversample: true, Mix: 1})}
	clipped, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c := cmd.Command{Op: cmd.OpNoteOn, Track: 0, Arg0: 45 | 100<<8}
	plain.Push(c)
	clipped.Push(c)
	same := true
	var pl, pr, cl, cr [128]float32
	for block := 0; block < 8; block++ {
		plain.Render(pl[:], pr[:])
		clipped.Render(cl[:], cr[:])
		if pl != cl || pr != cr {
			same = false
		}
	}
	if same {
		t.Fatal("the clipper insert left the track's audio unchanged")
	}

	if err := clipperStage(pro.ClipperParams{CeilingDB: 13, Mix: 1}).Validate(48000); err == nil {
		t.Fatal("a ceiling of +13 dB passed validation")
	}
	if err := (TrackEffectConfig{Kind: TrackEffectClipper}).Validate(48000); err == nil {
		t.Fatal("a clipper with no parameters passed validation")
	}
	// Another kind that carries clipper parameters is a mismatch.
	var mismatched TrackEffectConfig
	mismatched.Kind = TrackEffectBitcrush
	mismatched.Clipper = &pro.ClipperParams{Mix: 1}
	if err := mismatched.Validate(48000); err == nil {
		t.Fatal("a bitcrush stage with clipper parameters passed validation")
	}
}

// A clipper that delays its track against the others is a defect: with a
// ceiling no sample reaches, the clipped track comes out exactly as the plain
// track delayed by the reported latency, and every other track is delayed by
// the same amount.
func TestClipperLatencyAligned(t *testing.T) {
	cfg := testConfig()
	cfg.Track[0].InsertChain = []TrackEffectConfig{clipperStage(pro.DefaultClipperParams())}
	wet, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Track[0].InsertChain = nil
	dry, _ := New(cfg)
	if wet.TrackLatencyFrames() != pro.ClipperLatencyFrames || wet.LatencyFrames()-dry.LatencyFrames() != pro.ClipperLatencyFrames {
		t.Fatalf("engine latency: track %d, delta %d, want %d", wet.TrackLatencyFrames(), wet.LatencyFrames()-dry.LatencyFrames(), pro.ClipperLatencyFrames)
	}
	// layerMask 1 plays the acid track that holds the clipper, 2 the drums,
	// which have no insert and are delayed by the engine to line up.
	for _, layer := range []trackMask{1, 2} {
		wet.layerMask, dry.layerMask = layer, layer
		wet.Push(cmd.Command{Op: cmd.OpSeek, Track: 255})
		dry.Push(cmd.Command{Op: cmd.OpSeek, Track: 255})
		for _, e := range []*Engine{wet, dry} {
			e.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 0, Arg0: 45 | 100<<8})
			e.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 1, Arg0: 36 | 100<<8 | 1<<16})
		}
		var wl, wr, dl, dr [1024]float32
		for at := 0; at < 1024; at += 128 {
			wet.Render(wl[at:at+128], wr[at:at+128])
			dry.Render(dl[at:at+128], dr[at:at+128])
		}
		heard := 0.0
		for i := 0; i+pro.ClipperLatencyFrames < 1024; i++ {
			if wl[i+pro.ClipperLatencyFrames] != dl[i] || wr[i+pro.ClipperLatencyFrames] != dr[i] {
				t.Fatalf("layer %d: frame %d of the clipper engine is not frame %d of the plain engine", layer, i+pro.ClipperLatencyFrames, i)
			}
			heard = math.Max(heard, math.Abs(float64(dl[i])))
		}
		if heard == 0 {
			t.Fatalf("layer %d made no sound, so the alignment check proves nothing", layer)
		}
	}
}

// The chain runs once per frame, so the block size cannot change the output.
func TestClipperBlockSizeIndependent(t *testing.T) {
	p := pro.ClipperParams{CeilingDB: -18, Shape: pro.ClipSoft, KneeDB: 6, Oversample: true, Mix: .8}
	var ref [2][]float32
	for n, block := range []int{32, 128, 1024, 4096} {
		cfg := testConfig()
		cfg.MaxBlock = 4096
		cfg.Track[1].InsertChain = []TrackEffectConfig{clipperStage(p)}
		e, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		for _, lane := range []int{36, 38, 42} {
			e.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 1, Arg0: uint32(lane) | 110<<8 | 1<<16})
		}
		var got [2][]float32
		l, r := make([]float32, block), make([]float32, block)
		for done := 0; done < 16384; done += block {
			e.Render(l, r)
			got[0], got[1] = append(got[0], l...), append(got[1], r...)
		}
		if n == 0 {
			ref = got
			continue
		}
		for i := 0; i < 16384; i++ {
			if got[0][i] != ref[0][i] || got[1][i] != ref[1][i] {
				t.Fatalf("block %d differs from block 32 at frame %d", block, i)
			}
		}
	}
}

// A seek to the start leaves the clipper's filters and dry delay as a fresh
// engine has them. The clipper has no live control, so the registry restore
// test does not reach it.
func TestClipperRestoresLikeAFreshEngineAfterSeek(t *testing.T) {
	cfg := testConfig()
	cfg.Track[0].InsertChain = []TrackEffectConfig{clipperStage(pro.ClipperParams{CeilingDB: -12, Oversample: true, Mix: 1})}
	build := func() *Engine {
		e, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	used, fresh := build(), build()
	used.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	used.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 0, Arg0: 45 | 100<<8})
	var l, r [128]float32
	for i := 0; i < 6; i++ {
		used.Render(l[:], r[:])
	}
	used.Push(cmd.Command{Op: cmd.OpSeek, Track: 255})
	used.Render(l[:1], r[:1])
	fresh.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	fresh.Render(l[:1], r[:1])
	for i := 0; i < 400; i++ {
		x := float32(math.Sin(float64(i)*.07)) * 1.5
		ul, ur := used.voices[0].chain.Process(x, -x)
		fl, fr := fresh.voices[0].chain.Process(x, -x)
		if math.Float32bits(ul) != math.Float32bits(fl) || math.Float32bits(ur) != math.Float32bits(fr) {
			t.Fatalf("probe frame %d differs after a seek", i)
		}
	}
}
