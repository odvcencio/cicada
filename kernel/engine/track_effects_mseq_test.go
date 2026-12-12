//go:build !tinygo

package engine

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx/pro"
)

// midSideEQStage builds an EQ insert on the mid or the side channel. EQChannel
// is a promoted field of an embedded struct, so a composite literal cannot set
// it.
func midSideEQStage(channel pro.EQChannel, bands ...pro.Band) TrackEffectConfig {
	p := TrackEffectConfig{Kind: TrackEffectEQ}
	first := bands[0]
	p.EQ = &first
	for i := 1; i < len(bands) && i <= 3; i++ {
		p.EQBands[i-1] = bands[i]
	}
	p.EQChannel = channel
	return p
}

func sideHighpass(freq float64) []pro.Band {
	return []pro.Band{
		{Enabled: true, Type: pro.Highpass, FrequencyHz: freq, Q: 0.5412},
		{Enabled: true, Type: pro.Highpass, FrequencyHz: freq, Q: 1.3066},
	}
}

func msNoise(state *uint32) float32 {
	x := *state
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	*state = x
	return float32(int32(x)>>8) / (1 << 24)
}

func TestTrackEffectMidSideEQ(t *testing.T) {
	stage := midSideEQStage(pro.EQChannelSide, sideHighpass(100)...)
	if err := stage.Validate(48000); err != nil {
		t.Fatal(err)
	}
	if !stage.usesExtraEQ() {
		t.Fatal("a side EQ does not use the extra EQ path")
	}
	chain, err := newTrackEffectChain(48000, []TrackEffectConfig{stage})
	if err != nil {
		t.Fatal(err)
	}
	if chain.latency != 0 {
		t.Fatalf("chain latency = %d, want 0", chain.latency)
	}
	if chain.hasEQ() {
		t.Fatal("a side EQ is reported as a plain eq stage, which the live eq controls would move")
	}
	// The chain gives what the processor gives, frame for frame.
	ref, err := pro.NewMSEQ(48000, [4]pro.Band{*stage.EQ, stage.EQBands[0], stage.EQBands[1], stage.EQBands[2]}, pro.EQChannelSide)
	if err != nil {
		t.Fatal(err)
	}
	state := uint32(11)
	for i := 0; i < 5000; i++ {
		l, r := msNoise(&state), msNoise(&state)
		gl, gr := chain.Process(l, r)
		wl, wr := ref.Process(l, r)
		if gl != wl || gr != wr {
			t.Fatalf("frame %d: chain (%v, %v), processor (%v, %v)", i, gl, gr, wl, wr)
		}
	}
	// A mono signal has no side, so the side EQ leaves it as it was.
	chain.Reset()
	state = 12
	for i := 0; i < 2000; i++ {
		x := msNoise(&state)
		gl, gr := chain.Process(x, x)
		if gl != x || gr != x {
			t.Fatalf("mono frame %d changed from %v to (%v, %v)", i, x, gl, gr)
		}
	}
}

func TestTrackEffectMidSideEQValidation(t *testing.T) {
	good := midSideEQStage(pro.EQChannelMid, pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 300, Q: 1, GainDB: -3})
	if err := good.Validate(48000); err != nil {
		t.Fatal(err)
	}
	bad := good
	bad.EQChannel = 3
	if err := bad.Validate(48000); err == nil || !strings.Contains(err.Error(), "stereo, mid or side") {
		t.Fatalf("channel 3: %v", err)
	}
	dyn := good
	bands := [4]pro.DynamicBand{pro.DefaultDynamicBand()}
	bands[0].DynRangeDB = 3
	dyn.DynamicEQ = &bands
	if err := dyn.Validate(48000); err == nil || !strings.Contains(err.Error(), "dynamic") {
		t.Fatalf("channel with a dynamic band: %v", err)
	}
}

// With every band flat a mid or side EQ is an exact bypass, in the chain as
// in the processor.
func TestTrackEffectMidSideEQFlatIsBitExact(t *testing.T) {
	for _, channel := range []pro.EQChannel{pro.EQChannelMid, pro.EQChannelSide} {
		stage := midSideEQStage(channel, pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 1000, Q: 1, GainDB: 0})
		chain, err := newTrackEffectChain(48000, []TrackEffectConfig{stage})
		if err != nil {
			t.Fatal(err)
		}
		state := uint32(77)
		for i := 0; i < 100000; i++ {
			l, r := msNoise(&state), msNoise(&state)
			gl, gr := chain.Process(l, r)
			if math.Float32bits(gl) != math.Float32bits(l) || math.Float32bits(gr) != math.Float32bits(r) {
				t.Fatalf("channel %d frame %d: (%v, %v) became (%v, %v)", channel, i, l, r, gl, gr)
			}
		}
	}
}

// A stereo EQ (the channel at its zero value) is the EQ it was: the plain eq
// stage, with the digest of pro.EQ unchanged. A score that writes channel =
// stereo compiles to the same zero value; project's TestEQChannelParam and
// render's TestEQChannelStereoBytesUnchanged cover that.
func TestEQStereoChannelDigestUnchanged(t *testing.T) {
	bands := []pro.Band{
		{Enabled: true, Type: pro.Peak, FrequencyHz: 1000, Q: 1.3, GainDB: 6},
		{Enabled: true, Type: pro.LowShelf, FrequencyHz: 180, Q: 1, GainDB: -4.5},
		{Enabled: true, Type: pro.HighShelf, FrequencyHz: 6000, Q: 1, GainDB: 3},
		{Enabled: true, Type: pro.Highpass, FrequencyHz: 25, Q: .707},
	}
	digest := func(viaChain bool) [32]byte {
		sum := sha256.New()
		var word [8]byte
		for _, rate := range []int{44100, 48000, 96000} {
			stage := TrackEffectConfig{Kind: TrackEffectEQ}
			first := bands[0]
			stage.EQ = &first
			copy(stage.EQBands[:], bands[1:])
			var process func(l, r float32) (float32, float32)
			if viaChain {
				chain, err := newTrackEffectChain(rate, []TrackEffectConfig{stage})
				if err != nil {
					t.Fatal(err)
				}
				if !chain.hasEQ() {
					t.Fatal("a stereo EQ is not a plain eq stage")
				}
				process = chain.Process
			} else {
				eq, err := pro.NewEQ(rate, [4]pro.Band{bands[0], bands[1], bands[2], bands[3]})
				if err != nil {
					t.Fatal(err)
				}
				process = eq.Process
			}
			state := uint32(rate) + 1
			for i := 0; i < 24000; i++ {
				l, r := process(msNoise(&state), msNoise(&state))
				binary.LittleEndian.PutUint32(word[:4], math.Float32bits(l))
				binary.LittleEndian.PutUint32(word[4:], math.Float32bits(r))
				sum.Write(word[:])
			}
		}
		var out [32]byte
		copy(out[:], sum.Sum(nil))
		return out
	}
	if got, want := digest(true), digest(false); got != want {
		t.Fatal("stereo EQ through the chain differs from pro.EQ")
	}
}

// Block size cannot change a mid or side EQ: the chain runs once per frame.
func TestMidSideEQBlockSizeIndependent(t *testing.T) {
	var ref [2][]float32
	for n, block := range []int{32, 128, 1024, 4096} {
		cfg := testConfig()
		cfg.MaxBlock = 4096
		cfg.Track[0].InsertChain = []TrackEffectConfig{midSideEQStage(pro.EQChannelSide, sideHighpass(150)...)}
		cfg.Track[1].InsertChain = []TrackEffectConfig{midSideEQStage(pro.EQChannelMid, pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 300, Q: 1, GainDB: -4})}
		e, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		e.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 0, Arg0: 33 | 110<<8})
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

// The reset the engine runs at song start, a seek and a loop wrap
// (resetVoice, settleSceneEffects) clears a mid or side EQ to the state of a
// fresh chain: the same input then gives the same samples.
func TestMidSideEQRestoresLikeAFreshChain(t *testing.T) {
	stages := []TrackEffectConfig{
		midSideEQStage(pro.EQChannelSide, sideHighpass(150)...),
		midSideEQStage(pro.EQChannelMid, pro.Band{Enabled: true, Type: pro.HighShelf, FrequencyHz: 6000, Q: 1, GainDB: 3}),
	}
	run := func(chain *trackEffectChain) (out []float32) {
		state := uint32(31)
		for i := 0; i < 4000; i++ {
			l, r := chain.Process(msNoise(&state), msNoise(&state))
			out = append(out, l, r)
		}
		return out
	}
	fresh, err := newTrackEffectChain(48000, stages)
	if err != nil {
		t.Fatal(err)
	}
	want := run(fresh)
	moved, err := newTrackEffectChain(48000, stages)
	if err != nil {
		t.Fatal(err)
	}
	run(moved)
	// A fault, as a NaN leaves, is cleared by the same reset.
	moved.Process(float32(math.NaN()), 0)
	moved.Reset()
	got := run(moved)
	for i := range want {
		if want[i] != got[i] {
			t.Fatalf("sample %d after Reset is %v, a fresh chain gives %v", i, got[i], want[i])
		}
	}
}

// The engine resets a track's chain on every route that restores a track
// (resetVoice), and the reset reaches a mid or side EQ.
func TestEngineResetVoiceClearsAMidSideEQ(t *testing.T) {
	cfg := testConfig()
	cfg.Track[0].InsertChain = []TrackEffectConfig{midSideEQStage(pro.EQChannelSide, sideHighpass(150)...)}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	chain := e.voices[0].chain
	state := uint32(5)
	for i := 0; i < 3000; i++ {
		chain.Process(msNoise(&state), msNoise(&state))
	}
	if chain.stages[0].msEQ.Silent() {
		t.Fatal("the test fed the filter nothing")
	}
	e.resetVoice(0)
	if !chain.stages[0].msEQ.Silent() {
		t.Fatal("resetVoice left state in the mid/side EQ")
	}
}

// The live EQ controls move a plain eq stage; a mid or side EQ has none, so
// the engine refuses a lane or a scene setting that names it, with the error
// it gives for any track the controls do not fit.
func TestLiveEQControlsRefuseAMidSideEQ(t *testing.T) {
	stereo := TrackEffectConfig{Kind: TrackEffectEQ}
	band := pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 1000, Q: 1, GainDB: 3}
	stereo.EQ = &band
	track := TrackConfig{Kind: VoiceAcid, InsertChain: []TrackEffectConfig{stereo}}
	if !EqControlFits(&track) {
		t.Fatal("a lone stereo EQ no longer takes the live eq controls")
	}
	side := midSideEQStage(pro.EQChannelSide, band)
	track = TrackConfig{Kind: VoiceAcid, InsertChain: []TrackEffectConfig{side}}
	if EqControlFits(&track) {
		t.Fatal("a lone side EQ takes the live eq controls")
	}
	track = TrackConfig{Kind: VoiceAcid, InsertChain: []TrackEffectConfig{dynamicEQStage()}}
	if EqControlFits(&track) {
		t.Fatal("a lone dynamic EQ takes the live eq controls")
	}
}

// dynamicEQStage is an EQ stage with a dynamic band: it has no plain eq stage.
func dynamicEQStage() TrackEffectConfig {
	var dyn [4]pro.DynamicBand
	dyn[0] = pro.DefaultDynamicBand()
	dyn[0].DynRangeDB = -4
	stage := TrackEffectConfig{Kind: TrackEffectEQ, EQ: &dyn[0].Band}
	stage.DynamicEQ = &dyn
	return stage
}

// The same refusal reaches the routes this test runs: a lane, a scene setting
// at engine start, and a Studio preview validation. A stereo EQ takes them all;
// a lone side EQ and a lone dynamic EQ refuse them, where the dynamic one used
// to fault at render.
func TestLiveEQControlsRefuseAMidSideEQInEveryRoute(t *testing.T) {
	band := pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 1000, Q: 1, GainDB: 3}
	build := func(stage TrackEffectConfig) Config {
		cfg := testConfig()
		cfg.Track[0].InsertChain = []TrackEffectConfig{stage}
		return cfg
	}
	stereo := TrackEffectConfig{Kind: TrackEffectEQ, EQ: &band}
	side := midSideEQStage(pro.EQChannelSide, band)
	refusedStages := map[string]TrackEffectConfig{"side": side, "dynamic": dynamicEQStage()}
	freq := uint16(kernel.ParamTrackEqFrequency)
	value := math.Float32bits(1200)
	for _, tc := range []struct {
		name   string
		mutate func(*Config)
	}{
		{"lane", func(cfg *Config) {
			cfg.Scenes = []Scene{{}}
			cfg.Song = []SongEntry{{Scene: 0, Bars: 1}}
			cfg.Automation = []cmd.Command{{Op: cmd.OpSetParam, Track: 0, Index: freq, Arg0: value, Tick: 600}}
		}},
		{"scene setting", func(cfg *Config) {
			cfg.Scenes = []Scene{{}, {Settings: []SceneSetting{{Track: 0, ID: kernel.ParamTrackEqFrequency, Value: 1200}}}}
			cfg.Song = []SongEntry{{Scene: 0, Bars: 1}, {Scene: 1, Bars: 1}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok := build(stereo)
			tc.mutate(&ok)
			installControlKeys(t, 1)
			if _, err := New(ok); err != nil {
				t.Fatalf("a stereo EQ refused the %s: %v", tc.name, err)
			}
			for name, stage := range refusedStages {
				refused := build(stage)
				tc.mutate(&refused)
				if _, err := New(refused); err == nil {
					t.Fatalf("a %s EQ took the %s", name, tc.name)
				}
			}
		})
	}
	t.Run("preview", func(t *testing.T) {
		for name, stage := range map[string]TrackEffectConfig{"stereo": stereo, "side": side, "dynamic": dynamicEQStage()} {
			cfg := build(stage)
			validators, err := PrepareParamValidators(&cfg)
			if err != nil {
				t.Fatal(err)
			}
			err = validators[0].Validate(kernel.ParamTrackEqFrequency, 1200)
			if (name == "stereo") != (err == nil) {
				t.Errorf("%s EQ: preview validation error = %v", name, err)
			}
		}
	})
}
