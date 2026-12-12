//go:build !tinygo

package engine

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
)

// dynDuckStage is a low-shelf dynamic EQ keyed from track 1 (SidechainTrack 1
// names the first track), with optional timing and key options.
func dynDuckStage(opts *pro.DynamicOptions) TrackEffectConfig {
	var bands [4]pro.DynamicBand
	bands[0] = pro.DynamicBand{Band: pro.Band{Enabled: true, Type: pro.LowShelf, FrequencyHz: 300, Q: 0.707}, DynThreshDB: -26, DynRangeDB: -9}
	p := TrackEffectConfig{Kind: TrackEffectEQ, SidechainTrack: 1}
	p.DynamicEQ, p.DynOptions = &bands, opts
	first := bands[0].Band
	p.EQ = &first
	return p
}

func TestDynamicEQOptionsConfigRefusals(t *testing.T) {
	ok := dynDuckStage(&pro.DynamicOptions{AttackMS: 0.1, ReleaseMS: 1000, KeyHighpassHz: 20})
	if _, err := newTrackEffectChain(48_000, []TrackEffectConfig{ok}); err != nil {
		t.Fatalf("the bounds were refused: %v", err)
	}
	for name, mutate := range map[string]func(*TrackEffectConfig){
		"attack under 0.1 ms": func(p *TrackEffectConfig) { p.DynOptions = &pro.DynamicOptions{AttackMS: 0.0999, ReleaseMS: 80} },
		"release over 1 s":    func(p *TrackEffectConfig) { p.DynOptions = &pro.DynamicOptions{AttackMS: 5, ReleaseMS: 1001} },
		"release under 10 ms": func(p *TrackEffectConfig) { p.DynOptions = &pro.DynamicOptions{AttackMS: 5, ReleaseMS: 9.9} },
		"key under 20 Hz": func(p *TrackEffectConfig) {
			p.DynOptions = &pro.DynamicOptions{AttackMS: 5, ReleaseMS: 80, KeyHighpassHz: 19}
		},
		"key filter, no sidechain": func(p *TrackEffectConfig) {
			p.SidechainTrack = 0
			p.DynOptions = &pro.DynamicOptions{AttackMS: 5, ReleaseMS: 80, KeyHighpassHz: 100}
		},
		"options, no dynamic band": func(p *TrackEffectConfig) {
			p.DynamicEQ, p.SidechainTrack = nil, 0 // no band, so no key either
			p.DynOptions = &pro.DynamicOptions{AttackMS: 5, ReleaseMS: 80}
		},
		"zero options (not defaults)": func(p *TrackEffectConfig) { p.DynOptions = &pro.DynamicOptions{} },
	} {
		p := dynDuckStage(nil)
		mutate(&p)
		if _, err := newTrackEffectChain(48_000, []TrackEffectConfig{p}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func renderDynDuck(t *testing.T, opts *pro.DynamicOptions, block int, loop bool) ([32]byte, float64) {
	t.Helper()
	cfg := Config{SampleRate: 48_000, MaxBlock: 4096, Tracks: 2, MaxVoices: 16, BPMMilli: 120_000, Seed: 42}
	// Track 0 is the kick that keys the dynamic EQ (SidechainTrack 1); track 1
	// is a bass note through it.
	cfg.Track[0].Kind = VoiceDrums
	cfg.Track[1] = TrackConfig{Kind: VoiceAcid, InsertChain: []TrackEffectConfig{dynDuckStage(opts)}}
	if loop {
		cfg.Scenes = []Scene{{}}
		cfg.Song = []SongEntry{{Scene: 0, Bars: 1}}
		cfg.LoopSong = true
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if loop {
		e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	}
	e.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 1, Arg0: 33 | 110<<8})
	e.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 0, Index: uint16(drum.BD), Arg0: 60 | 127<<8 | 1<<16})
	h := sha256.New()
	l, r := make([]float32, block), make([]float32, block)
	frames := 98_304
	if loop {
		frames = 3 * 98_304 // three bars of 2 s: two wraps, and the song is one bar long
	}
	var lastBar float64
	for done := 0; done < frames; done += block {
		e.Render(l, r)
		for i := range l {
			var b [8]byte
			binary.LittleEndian.PutUint32(b[:4], math.Float32bits(l[i]))
			binary.LittleEndian.PutUint32(b[4:], math.Float32bits(r[i]))
			h.Write(b[:])
			if done >= frames-98_304/2 {
				lastBar += float64(l[i])*float64(l[i]) + float64(r[i])*float64(r[i])
			}
			if math.IsNaN(float64(l[i])) || math.IsInf(float64(l[i]), 0) {
				t.Fatal("non-finite output")
			}
		}
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum, lastBar
}

// Rule G5: blocks of 32, 128, 1,024 and 4,096 frames have one SHA-256 with the
// options set, and the options change the render. Options equal to the defaults
// render the bytes of no options.
func TestDynamicEQOptionsBlockSizeIndependentAndDefaultsUnchanged(t *testing.T) {
	opts := &pro.DynamicOptions{AttackMS: 0.5, ReleaseMS: 300, KeyHighpassHz: 150}
	want, _ := renderDynDuck(t, opts, 128, false)
	for _, block := range []int{32, 1024, 4096} {
		if got, _ := renderDynDuck(t, opts, block, false); got != want {
			t.Errorf("block %d renders differently from block 128", block)
		}
	}
	none, _ := renderDynDuck(t, nil, 128, false)
	if none == want {
		t.Error("the options did not change the render")
	}
	defaults := pro.DefaultDynamicOptions()
	if got, _ := renderDynDuck(t, &defaults, 128, false); got != none {
		t.Error("options equal to the defaults render differently from no options")
	}
	for name, o := range map[string]*pro.DynamicOptions{
		"attack":  {AttackMS: 0.5, ReleaseMS: 80},
		"release": {AttackMS: 5, ReleaseMS: 300},
		"key":     {AttackMS: 5, ReleaseMS: 80, KeyHighpassHz: 150},
	} {
		if got, _ := renderDynDuck(t, o, 128, false); got == none {
			t.Errorf("%s alone did not change the render", name)
		}
	}
}

// A looping render is a different program from a one-pass render: the song is
// one bar and plays three. The engine resets nothing at a wrap (state carries
// across it, as for every insert); the bar after the second wrap still sounds,
// with finite samples. TestDynamicEQOptionsLoopEqualsAnUnrolledSong is the strict
// version.
func TestDynamicEQOptionsPlayAfterTheLoopWrap(t *testing.T) {
	opts := &pro.DynamicOptions{AttackMS: 0.5, ReleaseMS: 300, KeyHighpassHz: 150}
	_, energy := renderDynDuck(t, opts, 128, true)
	t.Logf("energy in the last half bar after two wraps: %.6g", energy)
	if energy < 1e-6 {
		t.Fatalf("the engine is silent after the loop wrap (energy %.3g)", energy)
	}
}

// A reset chain (song start and seek reset it; a loop wrap does not) equals a
// new one: the key filter and the envelope do not carry state over.
func TestDynamicEQOptionsResetLikeAFreshChain(t *testing.T) {
	stage := dynDuckStage(&pro.DynamicOptions{AttackMS: 1, ReleaseMS: 200, KeyHighpassHz: 120})
	run := func(chain *trackEffectChain) [3000]float32 {
		var out [3000]float32
		var k float32
		tap := func(int) (float32, float32) { return k, k }
		for i := range out {
			k = float32(.8 * math.Sin(2*math.Pi*70*float64(i)/48_000))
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

// Lane, scene setting and preview validation refuse a lone dynamic EQ whatever
// its options (R1-2's route test covers the same refusal for a plain one).
func TestDynamicEQOptionsEQControlsRefused(t *testing.T) {
	track := TrackConfig{Kind: VoiceAcid, InsertChain: []TrackEffectConfig{dynDuckStage(&pro.DynamicOptions{AttackMS: 1, ReleaseMS: 200, KeyHighpassHz: 120})}}
	if EqControlFits(&track) {
		t.Fatal("a lone dynamic EQ with options takes the live eq controls")
	}
}

// loopScene builds a keyed dynamic EQ with the three options set to non-default
// values on track 1, keyed from the notes of track 0, both playing a one-bar
// pattern with a note on step 1 and one on step 9.
func loopConfig(song []SongEntry, loop bool) Config {
	step := func(note uint8) uint32 {
		packed, _ := seq.PackStep(seq.Step{Note: note, Gate: true, Ratchet: 1, Probability: 100, Velocity: 127})
		return packed
	}
	patterns := make([]PatternBank, 2)
	for track, notes := range [][2]uint8{{36, 31}, {45, 40}} {
		patterns[track].Slots[0] = seq.Pattern{Len: 16, GatePercent: 80, Seed: 42}
		patterns[track].Slots[0].Steps[0] = step(notes[0])
		patterns[track].Slots[0].Steps[8] = step(notes[1])
	}
	opts := &pro.DynamicOptions{AttackMS: 0.5, ReleaseMS: 300, KeyHighpassHz: 120}
	cfg := Config{SampleRate: 48_000, MaxBlock: 128, Tracks: 2, MaxVoices: 16, BPMMilli: 120_000, Seed: 42, Patterns: patterns}
	cfg.Track[0].Kind = VoiceAcid
	cfg.Track[1] = TrackConfig{Kind: VoiceAcid, InsertChain: []TrackEffectConfig{dynDuckStage(opts)}}
	cfg.Scenes = []Scene{{Track: [MaxTracks]SceneBinding{{Mode: SceneSlot, Slot: 0}, {Mode: SceneSlot, Slot: 0}}}}
	cfg.Song, cfg.LoopSong = song, loop
	return cfg
}

func renderLoopHash(t *testing.T, cfg Config, frames int) ([32]byte, float64) {
	t.Helper()
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	h := sha256.New()
	l, r := make([]float32, 128), make([]float32, 128)
	var energy float64
	for done := 0; done < frames; done += 128 {
		e.Render(l, r)
		for i := range l {
			var b [8]byte
			binary.LittleEndian.PutUint32(b[:4], math.Float32bits(l[i]))
			binary.LittleEndian.PutUint32(b[4:], math.Float32bits(r[i]))
			h.Write(b[:])
			energy += float64(l[i])*float64(l[i]) + float64(r[i])*float64(r[i])
		}
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum, energy
}

// A one-bar song with LoopSong, played for three bars, equals bit for bit the
// same score with the song written three bars long and played once, with a
// non-default attack, release and key filter. A loop wrap that lost or kept
// state the unrolled song does not would show here.
func TestDynamicEQOptionsLoopEqualsAnUnrolledSong(t *testing.T) {
	const frames = 3 * 96_000
	looped, e1 := renderLoopHash(t, loopConfig([]SongEntry{{Scene: 0, Bars: 1}}, true), frames)
	unrolled, e2 := renderLoopHash(t, loopConfig([]SongEntry{{Scene: 0, Bars: 3}}, false), frames)
	t.Logf("energy: looped %.6g, unrolled %.6g", e1, e2)
	if e1 < 1e-3 || e2 < 1e-3 {
		t.Fatal("the fixture is silent")
	}
	if looped != unrolled {
		t.Fatal("a one-bar song looped three times differs from the same song written three bars long")
	}
}
