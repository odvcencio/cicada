//go:build !tinygo

package engine

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/acid"
)

// gateStage builds a gate insert; Gate is a promoted field, so a composite
// literal cannot set it.
func gateStage(g *pro.GateParams, sidechain int) TrackEffectConfig {
	p := TrackEffectConfig{Kind: TrackEffectGate, SidechainTrack: sidechain}
	p.Gate = g
	return p
}

func gateTestParams(lookaheadMS float64) pro.GateParams {
	g := pro.DefaultGateParams()
	g.LookaheadMS = lookaheadMS
	return g
}

func TestTrackGateLookaheadIsReportedAndAlignsOtherTracks(t *testing.T) {
	g := gateTestParams(5)
	chain, err := newTrackEffectChain(48000, []TrackEffectConfig{gateStage(&g, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if chain.latency != 240 {
		t.Fatalf("chain latency = %d, want 240 for a 5 ms lookahead at 48 kHz", chain.latency)
	}
	// An impulse through the open gate comes out exactly latency frames later.
	for i := 0; i < 600; i++ {
		in := float32(0)
		if i == 0 {
			in = 0.5
		}
		l, _ := chain.Process(in, in)
		if (l != 0) != (i == 240) {
			t.Fatalf("impulse came out at frame %d (value %v), want frame 240", i, l)
		}
	}

	// The engine counts the gate's delay and delays every other track by it,
	// so a plain track lands on the same frame as the gated one.
	cfg := testConfig()
	cfg.Track[0].InsertChain = []TrackEffectConfig{gateStage(&g, 0)}
	wet, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Track[0].InsertChain = nil
	dry, _ := New(cfg)
	wet.layerMask, dry.layerMask = 2, 2
	if wet.TrackLatencyFrames() != 240 || wet.LatencyFrames()-dry.LatencyFrames() != 240 {
		t.Fatalf("engine latency: track %d, delta %d, want 240", wet.TrackLatencyFrames(), wet.LatencyFrames()-dry.LatencyFrames())
	}
	c := cmd.Command{Op: cmd.OpNoteOn, Track: 1, Arg0: 36 | 100<<8 | 1<<16}
	wet.Push(c)
	dry.Push(c)
	var wl, wr, dl, dr [1024]float32
	for at := 0; at < 1024; at += 128 {
		wet.Render(wl[at:at+128], wr[at:at+128])
		dry.Render(dl[at:at+128], dr[at:at+128])
	}
	heard := false
	for i := 0; i+240 < 1024; i++ {
		if wl[i+240] != dl[i] || wr[i+240] != dr[i] {
			t.Fatalf("plain track not aligned to the gate's lookahead at frame %d", i)
		}
		heard = heard || dl[i] != 0
	}
	if !heard {
		t.Fatal("the plain track made no sound, so the alignment check proves nothing")
	}
}

func TestTrackGateRefusesBadSettingsAndSidechainOnOtherKinds(t *testing.T) {
	bad := pro.DefaultGateParams()
	bad.Ratio = 0
	if err := gateStage(&bad, 0).Validate(48000); err == nil {
		t.Fatal("accepted ratio 0")
	}
	if err := (TrackEffectConfig{Kind: TrackEffectGate}).Validate(48000); err == nil {
		t.Fatal("accepted a gate with no settings")
	}
	g := pro.DefaultGateParams()
	if err := (gateStage(&g, 2)).Validate(48000); err != nil {
		t.Fatalf("gate side chain refused: %v", err)
	}
	// A kind that takes no side chain still refuses one.
	wd := pro.WidthParams{Enabled: true, Amount: 1}
	if err := (TrackEffectConfig{Kind: TrackEffectWidth, Width: &wd, SidechainTrack: 2}).Validate(48000); err == nil {
		t.Fatal("width accepted a side chain")
	}
}

func gateKeyConfig(gatedFirst bool, keyed bool) Config {
	acidLoud := acid.DefaultParams()
	acidLoud.Cutoff = 4000
	gate := pro.DefaultGateParams()
	gate.ThresholdDB = -40 // the key track peaks near -33 dBFS, so it opens the gate
	gate.HoldMS = 5
	gate.ReleaseMS = 20
	cfg := Config{SampleRate: 48_000, MaxBlock: 128, Tracks: 2, MaxVoices: 16, BPMMilli: 120_000, Seed: 42, Scenes: []Scene{{}}, Song: []SongEntry{{Scene: 0, Bars: 1}}}
	gated, key := 0, 1
	if !gatedFirst {
		gated, key = 1, 0
	}
	cfg.Track[gated] = TrackConfig{Kind: VoiceAcid, Acid: acidLoud, GainSet: true,
		InsertChain: []TrackEffectConfig{gateStage(&gate, key+1)}}
	cfg.Track[key] = TrackConfig{Kind: VoiceAcid, Acid: acidLoud, GainSet: true}
	cfg.Patterns = make([]PatternBank, 2)
	step, _ := seq.PackStep(seq.Step{Note: 60, Gate: true, Ratchet: 1, Probability: 100, Velocity: 127})
	// The gated track plays one long note; the key plays a short one at the start.
	cfg.Patterns[gated].Slots[0] = seq.Pattern{Len: 16, GatePercent: 100}
	cfg.Patterns[gated].Slots[0].Steps[0] = step
	cfg.Patterns[key].Slots[0] = seq.Pattern{Len: 16, GatePercent: 10}
	cfg.Patterns[key].Slots[0].Steps[0] = step
	for tr := 0; tr < 2; tr++ {
		if tr == key && !keyed {
			continue // the key track plays nothing
		}
		cfg.Scenes[0].Track[tr] = SceneBinding{Mode: SceneSlot, Slot: 0}
	}
	return cfg
}

// renderGateKey renders the master mix of cfg. Both tracks use default level
// and pan, so a swap of track order leaves the sum of two terms unchanged bit
// for bit.
func renderGateKey(t *testing.T, cfg Config) (bits []uint32, left []float64) {
	t.Helper()
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	var l, r [128]float32
	for b := 0; b < 64; b++ {
		e.Render(l[:], r[:])
		for i := range l {
			bits = append(bits, math.Float32bits(l[i]), math.Float32bits(r[i]))
			left = append(left, float64(l[i]))
		}
	}
	return bits, left
}

// gatedEnergy is the energy the gated track adds to the master: the mix with
// the gated track, less the mix with it muted (which leaves the key track's
// own sound).
func gatedEnergy(t *testing.T, cfg Config, gated int) float64 {
	t.Helper()
	_, with := renderGateKey(t, cfg)
	cfg.Track[gated].Mute = true
	_, without := renderGateKey(t, cfg)
	energy := 0.0
	for i := range with {
		d := with[i] - without[i]
		energy += d * d
	}
	return energy
}

func TestTrackGateKeyedFromAnotherTrackIsOrderIndependent(t *testing.T) {
	first, _ := renderGateKey(t, gateKeyConfig(true, true))
	second, _ := renderGateKey(t, gateKeyConfig(false, true))
	if len(first) != len(second) {
		t.Fatalf("lengths differ: %d and %d", len(first), len(second))
	}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("master mix differs with track order at frame %d", i)
		}
	}
	// The key opens the gate: the gated track adds far more energy with a
	// playing key than with a silent one, in both orders.
	open := gatedEnergy(t, gateKeyConfig(true, true), 0)
	openSwapped := gatedEnergy(t, gateKeyConfig(false, true), 1)
	closed := gatedEnergy(t, gateKeyConfig(true, false), 0)
	if open == 0 || closed >= open*0.25 || openSwapped != open {
		t.Fatalf("gated energy: playing key %g (swapped %g), silent key %g", open, openSwapped, closed)
	}
}

// gateLeadConfig is one gated acid track (track 0) that plays one note at
// step 2, with a 5 ms lookahead gate. With keyTrack it is keyed from track 1,
// which plays the same note, is muted (the key is read before the fader) and
// holds keyInsert drive stages that pass the signal and add delay.
func gateLeadConfig(keyTrack bool, keyInserts int, threshold float64) Config {
	return gateLeadConfigOn(false, keyTrack, keyInserts, threshold)
}

// gateLeadConfigOn puts the gate on a group bus that track 0 feeds when onBus.
func gateLeadConfigOn(onBus, keyTrack bool, keyInserts int, threshold float64) Config {
	acidLoud := acid.DefaultParams()
	acidLoud.Cutoff = 4000
	gate := pro.DefaultGateParams()
	gate.ThresholdDB = threshold
	gate.AttackMS = 0.05
	gate.HoldMS = 5
	gate.ReleaseMS = 20
	gate.LookaheadMS = 5
	tracks := 1
	if keyTrack {
		tracks = 2
	}
	cfg := Config{SampleRate: 48_000, MaxBlock: 128, Tracks: tracks, MaxVoices: 16, BPMMilli: 120_000, Seed: 42, Scenes: []Scene{{}}, Song: []SongEntry{{Scene: 0, Bars: 1}}}
	key := 0
	if keyTrack {
		key = 2
	}
	cfg.Track[0] = TrackConfig{Kind: VoiceAcid, Acid: acidLoud, GainSet: true, InsertChain: []TrackEffectConfig{gateStage(&gate, key)}}
	if onBus {
		cfg.Track[0].InsertChain = nil
		cfg.Track[0].GroupBus = 1
		cfg.GroupBuses = []GroupBusConfig{{OutMaster: true, InsertChain: []TrackEffectConfig{gateStage(&gate, key)}}}
	}
	if keyTrack {
		cfg.Track[1] = TrackConfig{Kind: VoiceAcid, Acid: acidLoud, GainSet: true, Mute: true}
		d := fx.DefaultDriveParams()
		d.Mix = 0
		for i := 0; i < keyInserts; i++ {
			stage := TrackEffectConfig{Kind: TrackEffectDrive}
			stage.Drive = &d
			cfg.Track[1].InsertChain = append(cfg.Track[1].InsertChain, stage)
		}
	}
	cfg.Patterns = make([]PatternBank, tracks)
	step, _ := seq.PackStep(seq.Step{Note: 60, Gate: true, Ratchet: 1, Probability: 100, Velocity: 127})
	for tr := 0; tr < tracks; tr++ {
		cfg.Patterns[tr].Slots[0] = seq.Pattern{Len: 16, GatePercent: 100}
		cfg.Patterns[tr].Slots[0].Steps[2] = step
		cfg.Scenes[0].Track[tr] = SceneBinding{Mode: SceneSlot, Slot: 0}
	}
	return cfg
}

func renderLead(t *testing.T, cfg Config) []float32 {
	t.Helper()
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	var l, r [128]float32
	var out []float32
	for b := 0; b < 160; b++ {
		e.Render(l[:], r[:])
		out = append(out, l[:]...)
	}
	return out
}

// The gate keyed from another track is open at the key's first frame, as a
// self-keyed gate is: its output is the self-keyed output delayed by the key
// track's own insert latency, bit for bit, and the first 10 ms of the note
// come through at the level of an always-open gate. Before the key was read
// ahead of the alignment delay the key track was muted into silence here, and
// without the mute the gate opened only when the key arrived.
func TestTrackGateKeyedLookaheadOpensAtTheKeysFirstFrame(t *testing.T) {
	selfKeyed := renderLead(t, gateLeadConfig(false, 0, -40))
	alwaysOpen := renderLead(t, gateLeadConfig(false, 0, -80))
	onset := -1
	for i, v := range alwaysOpen {
		if math.Abs(float64(v)) > 1e-4 {
			onset = i
			break
		}
	}
	if onset < 0 || onset < 10000 {
		t.Fatalf("test note onset at frame %d", onset)
	}
	energy := func(x []float32) (sum float64) {
		for _, v := range x[onset : onset+480] {
			sum += float64(v) * float64(v)
		}
		return sum
	}
	t.Logf("first 10 ms of the note: %.4f of the always-open energy", energy(selfKeyed)/energy(alwaysOpen))
	if energy(selfKeyed) < 0.9*energy(alwaysOpen) {
		t.Fatalf("self-keyed gate cut the first 10 ms: %g against %g", energy(selfKeyed), energy(alwaysOpen))
	}
	amp := fx.DriveLatencyFrames
	for _, inserts := range []int{0, 1, 2} {
		shift := inserts * amp
		keyed := renderLead(t, gateLeadConfig(true, inserts, -40))
		for i := 0; i+shift < len(keyed); i++ {
			if keyed[i+shift] != selfKeyed[i] {
				t.Fatalf("%d key insert(s): keyed output at frame %d is %v, want the self-keyed %v", inserts, i+shift, keyed[i+shift], selfKeyed[i])
			}
		}
		if inserts > 0 && shift == 0 {
			t.Fatal("the key inserts add no latency, so the case proves nothing")
		}
	}
}

// The same holds for a gate on a group bus keyed from a track.
func TestTrackGateOnBusKeyedLookaheadOpensAtTheKeysFirstFrame(t *testing.T) {
	selfKeyed := renderLead(t, gateLeadConfigOn(true, false, 0, -40))
	for _, inserts := range []int{0, 1} {
		shift := inserts * fx.DriveLatencyFrames
		keyed := renderLead(t, gateLeadConfigOn(true, true, inserts, -40))
		// Compare through the note's opening 80 ms: a bus gate keyed from itself
		// hears the track after the track's pan law, so the two differ in
		// level and close at slightly different frames in the tail.
		for i := 0; i+shift < 16000; i++ {
			if keyed[i+shift] != selfKeyed[i] {
				t.Fatalf("%d key insert(s): bus output at frame %d is %v, want the self-keyed %v", inserts, i+shift, keyed[i+shift], selfKeyed[i])
			}
		}
	}
}
