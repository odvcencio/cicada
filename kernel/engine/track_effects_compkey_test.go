//go:build !tinygo

package engine

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/voice/drum"
)

// compKeyStage builds a compressor insert keyed from track 1 (SidechainTrack
// 1 names the first track) with an optional key filter.
func compKeyStage(c fx.CompParams, key *pro.KeyFilterParams) TrackEffectConfig {
	p := TrackEffectConfig{Kind: TrackEffectComp, SidechainTrack: 1, Comp: &c}
	p.CompKey = key
	return p
}

func compKeyTestParams(thresholdDB, ratio float64) fx.CompParams {
	c := fx.DefaultCompParams()
	c.Threshold, c.Ratio, c.Knee = thresholdDB, ratio, 0
	c.AttackMs, c.ReleaseMs, c.MakeupAuto, c.MakeupDB = .1, 1000, false, 0
	return c
}

// settledReduction drives the chain's one compressor with a 0 dBFS sine of
// keyHz as its key and a quiet 1 kHz sine as audio, and returns the gain
// reduction after two seconds.
func settledReduction(t *testing.T, key *pro.KeyFilterParams, keyHz float64) float64 {
	t.Helper()
	chain, err := newTrackEffectChain(48_000, []TrackEffectConfig{compKeyStage(compKeyTestParams(-30, 4), key)})
	if err != nil {
		t.Fatal(err)
	}
	var k float32
	tap := func(int) (float32, float32) { return k, k }
	for i := 0; i < 96_000; i++ {
		k = float32(math.Sin(2 * math.Pi * keyHz * float64(i) / 48_000))
		a := float32(.1 * math.Sin(2*math.Pi*1000*float64(i)/48_000))
		chain.ProcessWithSidechain(a, a, tap)
	}
	return chain.compStage().GainReductionDB()
}

func TestCompKeyHighpassReducesDucking(t *testing.T) {
	// A 60 Hz key at 0 dBFS: the compressor's own 80 Hz one-pole high-pass
	// leaves 60 / sqrt(60^2 + 80^2) = 0.6 (-4.4 dB), which is 25.6 dB over a
	// threshold of -30 dB, so 25.6 * (1 - 1/4) = 19.2 dB of reduction. A 200 Hz
	// second-order high-pass takes 20.9 dB more off the 60 Hz key, which leaves
	// 4.7 dB over and 3.5 dB of reduction.
	plain := settledReduction(t, nil, 60)
	filtered := settledReduction(t, &pro.KeyFilterParams{HighpassHz: 200}, 60)
	t.Logf("60 Hz key: reduction %.2f dB without the key filter, %.2f dB with key_highpass 200 Hz", plain, filtered)
	if math.Abs(plain-19.2) > 1 {
		t.Errorf("reduction without the filter = %.2f dB, want 19.2 within 1", plain)
	}
	if math.Abs(filtered-3.5) > 1 {
		t.Errorf("reduction with the filter = %.2f dB, want 3.5 within 1", filtered)
	}
	// A key above the corner passes: the filter does not change the duck.
	if hi := settledReduction(t, &pro.KeyFilterParams{HighpassHz: 200}, 2000); hi < settledReduction(t, nil, 2000)-.2 {
		t.Errorf("a 2 kHz key lost reduction through a 200 Hz high-pass: %.2f dB", hi)
	}
}

func TestCompKeyLowpassIgnoresHighKey(t *testing.T) {
	plain := settledReduction(t, nil, 8000)
	filtered := settledReduction(t, &pro.KeyFilterParams{LowpassHz: 800}, 8000)
	t.Logf("8 kHz key: reduction %.2f dB without the key filter, %.2f dB with key_lowpass 800 Hz", plain, filtered)
	if plain < 15 || filtered > 1 {
		t.Errorf("8 kHz key: %.2f dB without, %.2f dB with a low-pass at 800 Hz; want over 15 and under 1", plain, filtered)
	}
}

// TestCompKeyFilterLeavesTheAudioPathAlone: with a threshold above anything
// the key reaches, the compressor does not reduce, and its output is its input
// bit for bit whatever the key filter does to the key.
func TestCompKeyFilterLeavesTheAudioPathAlone(t *testing.T) {
	for _, key := range []*pro.KeyFilterParams{
		nil,
		{HighpassHz: 20}, {HighpassHz: 2000}, {LowpassHz: 200}, {LowpassHz: 20_000},
		{HighpassHz: 300, LowpassHz: 5000},
	} {
		c := compKeyTestParams(0, 20)
		chain, err := newTrackEffectChain(48_000, []TrackEffectConfig{compKeyStage(c, key)})
		if err != nil {
			t.Fatal(err)
		}
		var k float32
		tap := func(int) (float32, float32) { return k, -k }
		for i := 0; i < 48_000; i++ {
			k = float32(.5 * math.Sin(2*math.Pi*90*float64(i)/48_000))
			a := float32(.7*math.Sin(2*math.Pi*440*float64(i)/48_000)) + float32(i%13-6)/64
			l, r := chain.ProcessWithSidechain(a, -a, tap)
			if l != a || r != -a {
				t.Fatalf("key %+v: frame %d changed the audio: %v, %v for %v", key, i, l, r, a)
			}
		}
	}
}

func TestCompKeyFilterNeedsASidechain(t *testing.T) {
	c := compKeyTestParams(-30, 4)
	p := TrackEffectConfig{Kind: TrackEffectComp, Comp: &c}
	p.CompKey = &pro.KeyFilterParams{HighpassHz: 200}
	if _, err := newTrackEffectChain(48_000, []TrackEffectConfig{p}); err == nil {
		t.Error("a key filter without a sidechain track was accepted")
	}
	p.SidechainTrack = 1
	p.CompKey = &pro.KeyFilterParams{HighpassHz: 19}
	if _, err := newTrackEffectChain(48_000, []TrackEffectConfig{p}); err == nil {
		t.Error("a key high-pass of 19 Hz was accepted")
	}
	p.CompKey = &pro.KeyFilterParams{}
	if _, err := newTrackEffectChain(48_000, []TrackEffectConfig{p}); err != nil {
		t.Errorf("an empty key filter was refused: %v", err)
	}
}

// TestCompKeyFilterResetsLikeAFreshChain: a reset chain (song start, seek,
// loop wrap) equals a new one, so the key filter's state does not carry over.
func TestCompKeyFilterResetsLikeAFreshChain(t *testing.T) {
	stage := compKeyStage(compKeyTestParams(-30, 4), &pro.KeyFilterParams{HighpassHz: 200, LowpassHz: 6000})
	run := func(chain *trackEffectChain) [2000]float32 {
		var out [2000]float32
		var k float32
		tap := func(int) (float32, float32) { return k, k }
		for i := range out {
			k = float32(math.Sin(2 * math.Pi * 150 * float64(i) / 48_000))
			out[i], _ = chain.ProcessWithSidechain(.3, .3, tap)
		}
		return out
	}
	fresh, _ := newTrackEffectChain(48_000, []TrackEffectConfig{stage})
	want := run(fresh)
	used, _ := newTrackEffectChain(48_000, []TrackEffectConfig{stage})
	run(used)
	used.Reset()
	if got := run(used); got != want {
		t.Fatal("a reset chain differs from a fresh one")
	}
}

func compKeyEngineConfig(key *pro.KeyFilterParams, maxBlock int) Config {
	cfg := Config{SampleRate: 48_000, MaxBlock: maxBlock, Tracks: 2, MaxVoices: 16, BPMMilli: 120_000, Seed: 42}
	// Track 1 plays hats through the compressor; track 0 plays a kick, its key
	// (SidechainTrack 1). Drum voices keep time by the frame, so the block size
	// cannot move a hit.
	cfg.Track[0].Kind = VoiceDrums
	cfg.Track[1] = TrackConfig{Kind: VoiceDrums, InsertChain: []TrackEffectConfig{compKeyStage(compKeyTestParams(-40, 8), key)}}
	return cfg
}

func renderCompKey(t *testing.T, key *pro.KeyFilterParams, block int) [32]byte {
	t.Helper()
	e, err := New(compKeyEngineConfig(key, 4096))
	if err != nil {
		t.Fatal(err)
	}
	// The notes start before the first frame, so no block size moves them.
	for _, lane := range []drum.Lane{drum.CH, drum.OH, drum.SD} {
		e.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 1, Index: uint16(lane), Arg0: 60 | 110<<8 | 1<<16})
	}
	e.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 0, Index: uint16(drum.BD), Arg0: 60 | 127<<8 | 1<<16})
	h := sha256.New()
	l, r := make([]float32, block), make([]float32, block)
	for done := 0; done < 98_304; done += block { // 24 * 4096: whole blocks of every size
		e.Render(l, r)
		for i := range l {
			var b [8]byte
			binary.LittleEndian.PutUint32(b[:4], math.Float32bits(l[i]))
			binary.LittleEndian.PutUint32(b[4:], math.Float32bits(r[i]))
			h.Write(b[:])
		}
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

// TestCompKeyFilterBlockSizeIndependent is rule G5: a render in blocks of 32,
// 128, 1,024 and 4,096 frames has one SHA-256, and the filter changes the
// sound.
func TestCompKeyFilterBlockSizeIndependent(t *testing.T) {
	key := &pro.KeyFilterParams{HighpassHz: 300, LowpassHz: 9000}
	want := renderCompKey(t, key, 128)
	for _, block := range []int{32, 1024, 4096} {
		if got := renderCompKey(t, key, block); got != want {
			t.Errorf("block %d renders differently from block 128", block)
		}
	}
	if renderCompKey(t, nil, 128) == want {
		t.Error("the key filter did not change the render")
	}
	// A filter with both frequencies off is the same as no filter.
	if renderCompKey(t, &pro.KeyFilterParams{}, 128) != renderCompKey(t, nil, 128) {
		t.Error("an empty key filter changed the render")
	}
}

// duckSections plays eight closed hats and then eight kicks on the key track
// (track 0), through a compressor on track 1 keyed from it, and returns the
// largest gain reduction in dB during the hats and during the kicks.
func duckSections(t *testing.T, key *pro.KeyFilterParams) (hats, kicks float64) {
	t.Helper()
	cfg := Config{SampleRate: 48_000, MaxBlock: 128, Tracks: 2, MaxVoices: 16, BPMMilli: 120_000, Seed: 42}
	cfg.Track[0].Kind = VoiceDrums
	c := fx.DefaultCompParams()
	c.Threshold, c.Ratio, c.Knee, c.AttackMs, c.ReleaseMs, c.MakeupAuto = -30, 6, 0, 1, 80, false
	cfg.Track[1] = TrackConfig{Kind: VoiceDrums, InsertChain: []TrackEffectConfig{compKeyStage(c, key)}}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	stage := e.voices[1].chain.compStage()
	l, r := make([]float32, 128), make([]float32, 128)
	const spacing = 6144 // 128 ms, 48 blocks
	for hit := 0; hit < 16; hit++ {
		lane, section := drum.CH, &hats // closed hat
		if hit >= 8 {
			lane, section = drum.BD, &kicks // kick
		}
		e.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 0, Index: uint16(lane), Arg0: 60 | 127<<8 | 1<<16})
		for block := 0; block < spacing/128; block++ {
			e.Render(l, r)
			if red := stage.GainReductionDB(); red > *section {
				*section = red
			}
		}
	}
	return hats, kicks
}

// TestCompKeyLowpassDucksOnTheKickAndIgnoresTheHats: a key track that plays
// hats and kicks. Without a key filter the hats trigger the duck; a low-pass at
// 300 Hz leaves the kick's reduction and takes the hats' away.
func TestCompKeyLowpassDucksOnTheKickAndIgnoresTheHats(t *testing.T) {
	hatsPlain, kicksPlain := duckSections(t, nil)
	hatsLow, kicksLow := duckSections(t, &pro.KeyFilterParams{LowpassHz: 300})
	t.Logf("largest reduction: no key filter: hats %.2f dB, kicks %.2f dB; key_lowpass 300 Hz: hats %.2f dB, kicks %.2f dB", hatsPlain, kicksPlain, hatsLow, kicksLow)
	if hatsPlain < 3 {
		t.Errorf("without the filter the hats reduce only %.2f dB; the fixture does not show the problem", hatsPlain)
	}
	if hatsLow > .5 {
		t.Errorf("with key_lowpass = 300Hz the hats still reduce %.2f dB", hatsLow)
	}
	if kicksLow < kicksPlain-3 || kicksLow < 6 {
		t.Errorf("with key_lowpass = 300Hz the kicks reduce %.2f dB, against %.2f dB without the filter", kicksLow, kicksPlain)
	}
}

// The soft knee starts reducing half the knee below the threshold, so "the
// output equals the input" needs a key more than half the knee under it: with
// the default 6 dB knee, more than 3 dB. This pins the sentence in the manual.
// Without a key filter a key 3.5 dB under leaves every sample alone and a key
// 1 dB under does not; a key filter's overshoot at the start of a loud key
// adds up to about 1 dB, so with a filter the margin is 4.5 dB.
func TestCompKeyFilterAudioPathWithTheDefaultKnee(t *testing.T) {
	differing := func(key *pro.KeyFilterParams, keyPeakDBFS float64) int {
		c := fx.DefaultCompParams() // knee 6 dB
		c.Threshold, c.Ratio, c.MakeupAuto, c.MakeupDB = -20, 4, false, 0
		chain, err := newTrackEffectChain(48_000, []TrackEffectConfig{compKeyStage(c, key)})
		if err != nil {
			t.Fatal(err)
		}
		amp := math.Pow(10, keyPeakDBFS/20)
		var k float32
		tap := func(int) (float32, float32) { return k, k }
		n := 0
		for i := 0; i < 48_000; i++ {
			k = float32(amp * math.Sin(2*math.Pi*1000*float64(i)/48_000))
			a := float32(.5 * math.Sin(2*math.Pi*440*float64(i)/48_000))
			if l, _ := chain.ProcessWithSidechain(a, a, tap); l != a {
				n++
			}
		}
		return n
	}
	filter := &pro.KeyFilterParams{HighpassHz: 300, LowpassHz: 9000}
	if n := differing(nil, -23.5); n != 0 {
		t.Errorf("a key 3.5 dB under the threshold changed %d frames, want 0", n)
	}
	if n := differing(filter, -24.5); n != 0 {
		t.Errorf("a filtered key 4.5 dB under the threshold changed %d frames, want 0", n)
	}
	if n := differing(nil, -21); n == 0 {
		t.Error("a key 1 dB under the threshold with the default knee changed no frame; the manual's sentence needs a wider margin")
	}
	if n := differing(filter, -21); n == 0 {
		t.Error("a filtered key 1 dB under the threshold changed no frame")
	}
}
