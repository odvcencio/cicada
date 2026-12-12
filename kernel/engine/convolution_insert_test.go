//go:build !tinygo

package engine

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx/convolution"
	"m31labs.dev/cicada/kernel/mix"
)

func convolutionStage(preset string, amount float64, partition int) TrackEffectConfig {
	p := TrackEffectConfig{Kind: TrackEffectConvolution}
	p.Convolution = &ConvolutionInsertParams{Preset: preset, Mix: amount, Partition: partition}
	return p
}

// convolutionTestInput is a fixed, repeatable stereo signal with different
// left and right channels, built from an integer generator only.
func convolutionTestInput(n int) (left, right []float32) {
	state := uint32(0x9e3779b9)
	next := func() float32 {
		state ^= state << 13
		state ^= state >> 17
		state ^= state << 5
		return float32(int32(state)>>8) / float32(1<<23)
	}
	left, right = make([]float32, n), make([]float32, n)
	for i := range left {
		left[i], right[i] = 0.5*next(), 0.5*next()
	}
	return left, right
}

// The insert mixes dry and wet by the law of the master convolution. This is
// that law written out with the same parts the master uses: the same preset
// builder, the same convolver, the same dry delay.
func TestConvolutionInsertMatchesTheMasterLaw(t *testing.T) {
	for _, tc := range []struct {
		preset    string
		amount    float64
		partition int
	}{{"hall", 0.35, 128}, {"plate", 1, 64}, {"room", 0, 256}, {"spring", 0.8, 512}, {"chamber", 0.15, 2048}} {
		left, right, err := convolution.SynthesizePreset(tc.preset, 48000)
		if err != nil {
			t.Fatal(err)
		}
		wet, err := convolution.New(48000, left, right, tc.partition)
		if err != nil {
			t.Fatal(err)
		}
		dry, err := mix.NewDelay(wet.LatencyFrames())
		if err != nil {
			t.Fatal(err)
		}
		amount := float32(tc.amount)
		chain, err := newTrackEffectChain(48000, []TrackEffectConfig{convolutionStage(tc.preset, tc.amount, tc.partition)})
		if err != nil {
			t.Fatal(err)
		}
		inL, inR := convolutionTestInput(6000)
		for i := range inL {
			wl, wr := wet.Process(inL[i], inR[i])
			dl, dr := dry.Process(inL[i], inR[i])
			wantL := float32(dl*(1-amount)) + float32(wl*amount)
			wantR := float32(dr*(1-amount)) + float32(wr*amount)
			gotL, gotR := chain.Process(inL[i], inR[i])
			if gotL != wantL || gotR != wantR {
				t.Fatalf("%s mix %v partition %d: frame %d = (%v, %v), want (%v, %v)", tc.preset, tc.amount, tc.partition, i, gotL, gotR, wantL, wantR)
			}
		}
	}
}

// Pinned output of one stage. A change here changes the sound of every score
// that uses a convolution insert.
func TestConvolutionInsertDigest(t *testing.T) {
	chain, err := newTrackEffectChain(48000, []TrackEffectConfig{convolutionStage("hall", 0.5, 128)})
	if err != nil {
		t.Fatal(err)
	}
	inL, inR := convolutionTestInput(8192)
	h := sha256.New()
	var word [4]byte
	for i := range inL {
		l, r := chain.Process(inL[i], inR[i])
		for _, v := range []float32{l, r} {
			binary.LittleEndian.PutUint32(word[:], math.Float32bits(v))
			h.Write(word[:])
		}
	}
	got := hex.EncodeToString(h.Sum(nil))
	const want = "852e74bd54c7bf4926661ca360206f392301fd53e7df7b2447fce99aa4a13baa"
	if got != want {
		t.Fatalf("digest = %s, want %s", got, want)
	}
}

func TestConvolutionInsertLatencyIsThePartition(t *testing.T) {
	for _, partition := range []int{64, 128, 1024} {
		stage := convolutionStage("room", 0, partition) // dry only: an impulse shows the delay
		chain, err := newTrackEffectChain(48000, []TrackEffectConfig{stage})
		if err != nil {
			t.Fatal(err)
		}
		if chain.latency != partition {
			t.Fatalf("chain latency = %d, want %d", chain.latency, partition)
		}
		track := TrackConfig{InsertChain: []TrackEffectConfig{stage}}
		if got := trackInsertLatency(&track, 48000); got != partition {
			t.Fatalf("trackInsertLatency = %d, want %d", got, partition)
		}
		for i := 0; i < 3*partition; i++ {
			in := float32(0)
			if i == 0 {
				in = 0.5
			}
			l, _ := chain.Process(in, in)
			if (l != 0) != (i == partition) {
				t.Fatalf("impulse came out at frame %d (value %v), want frame %d", i, l, partition)
			}
		}
	}
}

// A track on a bus with the insert, and a plain track beside it, arrive on
// the same frames as when neither has an insert, shifted by the partition.
func TestConvolutionInsertOnABusKeepsTracksAligned(t *testing.T) {
	const partition = 128
	build := func(withInsert bool) *Engine {
		cfg := testConfig()
		if withInsert {
			cfg.Track[0].GroupBus = 1
			cfg.GroupBuses = []GroupBusConfig{{OutMaster: true, InsertChain: []TrackEffectConfig{convolutionStage("hall", 0, partition)}}}
		}
		e, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		e.layerMask = 2
		return e
	}
	wet, plain := build(true), build(false)
	if got := wet.LatencyFrames() - plain.LatencyFrames(); got != partition {
		t.Fatalf("engine latency grew by %d, want %d", got, partition)
	}
	for _, c := range []cmd.Command{
		{Op: cmd.OpNoteOn, Track: 0, Arg0: 45 | 100<<8},
		{Op: cmd.OpNoteOn, Track: 1, Arg0: 36 | 100<<8 | 1<<16},
	} {
		wet.Push(c)
		plain.Push(c)
	}
	const n = 2048
	var wl, wr, pl, pr [n]float32
	for at := 0; at < n; at += 128 {
		wet.Render(wl[at:at+128], wr[at:at+128])
		plain.Render(pl[at:at+128], pr[at:at+128])
	}
	heard := false
	for i := 0; i+partition < n; i++ {
		if wl[i+partition] != pl[i] || wr[i+partition] != pr[i] {
			t.Fatalf("tracks are out of line at frame %d", i)
		}
		heard = heard || pl[i] != 0
	}
	if !heard {
		t.Fatal("nothing played, so the alignment check proves nothing")
	}
}

func TestConvolutionInsertRefusesBadSettings(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    ConvolutionInsertParams
		want string
	}{
		{"preset", ConvolutionInsertParams{Preset: "cathedral", Mix: .5, Partition: 128}, "preset"},
		{"mix high", ConvolutionInsertParams{Preset: "hall", Mix: 1.01, Partition: 128}, "mix"},
		{"mix low", ConvolutionInsertParams{Preset: "hall", Mix: -.01, Partition: 128}, "mix"},
		{"partition low", ConvolutionInsertParams{Preset: "hall", Mix: .5, Partition: 32}, "partition"},
		{"partition high", ConvolutionInsertParams{Preset: "hall", Mix: .5, Partition: 4096}, "partition"},
		{"partition odd", ConvolutionInsertParams{Preset: "hall", Mix: .5, Partition: 100}, "partition"},
	} {
		stage := TrackEffectConfig{Kind: TrackEffectConvolution}
		stage.Convolution = &tc.p
		err := stage.Validate(48000)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Validate = %v, want an error naming %q", tc.name, err, tc.want)
		}
	}
	if err := (TrackEffectConfig{Kind: TrackEffectConvolution}).Validate(48000); err == nil {
		t.Error("accepted a convolution with no settings")
	}
	ok := convolutionStage("hall", 1, 2048)
	ok2 := convolutionStage("spring", 0, 64)
	if err := ok.Validate(48000); err != nil || ok2.Validate(48000) != nil {
		t.Errorf("refused the edge of the range: %v", err)
	}
}

// A direct engine user who builds an unalignable config gets an error that
// names the track and the delay.
func TestEngineNamesTheTrackItCannotAlign(t *testing.T) {
	cfg := testConfig()
	cfg.Track[0].InsertChain = []TrackEffectConfig{convolutionStage("hall", .3, 2048), convolutionStage("hall", .3, 2048), convolutionStage("hall", .3, 2048)}
	_, err := New(cfg)
	if err == nil || !strings.Contains(err.Error(), "track 2 needs 6144 frames of delay") {
		t.Fatalf("New error = %v, want one that names track 2 and 6144 frames", err)
	}
}
