//go:build !tinygo

package engine

import (
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/acid"
)

func openLookaheadGateStage(ms float64) TrackEffectConfig {
	g := gateTestParams(ms)
	g.ThresholdDB = -80
	g.AttackMS = 0.05
	g.HoldMS = 10
	g.ReleaseMS = 50
	return gateStage(&g, 0)
}

func firstNonZeroTap(taps []TapFrame, pick func(TapFrame) Stereo) int {
	for i, f := range taps {
		s := pick(f)
		if s.Left != 0 || s.Right != 0 {
			return i
		}
	}
	return -1
}

func firstNonZeroSlice(buf []float32) int {
	for i, s := range buf {
		if s != 0 {
			return i
		}
	}
	return -1
}

func TestPDCDryAndLatentBusSendAlign(t *testing.T) {
	gate5ms := openLookaheadGateStage(5)
	if got := InsertLatencyFrames(gate5ms, 48_000); got != 240 {
		t.Fatalf("InsertLatencyFrames = %d, want 240", got)
	}

	buses := []GroupBusConfig{
		{Name: "par", GainDB: 0, GainSet: true, OutMaster: true, InsertChain: []TrackEffectConfig{gate5ms}},
	}
	routing := &RoutingConfig{
		TrackBusSends: [][]BusSendConfig{{{Bus: 1, Gain: 1, Pre: true}}},
	}
	cfg := busSendConfig(buses, routing)
	cfg.Track[0].GainDB = 0

	dryCfg := testConfig()
	dryCfg.Tracks = 1
	dryEng, err := New(dryCfg)
	if err != nil {
		t.Fatal(err)
	}

	tracks, busLats, longest := InsertPathLatencies(cfg)
	if len(busLats) != 1 || busLats[0] != 240 || len(tracks) != 1 || tracks[0] != 240 || longest != 240 {
		t.Fatalf("InsertPathLatencies = (%v, %v, %d), want ([240], [240], 240)", tracks, busLats, longest)
	}

	eng, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := eng.TrackLatencyFrames(); got != 240 {
		t.Fatalf("TrackLatencyFrames = %d, want 240", got)
	}
	if got, want := eng.LatencyFrames()-dryEng.LatencyFrames(), 240; got != want {
		t.Fatalf("LatencyFrames delta = %d, want %d", got, want)
	}

	taps := renderBusTaps(t, cfg, 6)
	dryOnset := firstNonZeroTap(taps, func(f TapFrame) Stereo { return f.Tracks[0] })
	busOnset := firstNonZeroTap(taps, func(f TapFrame) Stereo { return f.GroupBuses[0] })
	if dryOnset < 240 || busOnset != dryOnset {
		t.Fatalf("onset mismatch: dry=%d bus=%d (want equal >= 240)", dryOnset, busOnset)
	}

	// EnableOfflineParallel must detect pre-align bus sends and preserve bit-exact serial output.
	parCfg := cfg
	parCfg.Tracks = 8
	parCfg.Patterns = make([]PatternBank, 8)
	parCfg.Patterns[0] = cfg.Patterns[0]
	parCfg.Scenes = []Scene{{Track: [MaxTracks]SceneBinding{{Mode: SceneSlot, Slot: 0}}}}
	serialEng, err := New(parCfg)
	if err != nil {
		t.Fatal(err)
	}
	parEng, err := New(parCfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := parEng.EnableOfflineParallel(4); err != nil {
		t.Fatalf("EnableOfflineParallel: %v", err)
	}
	serialEng.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	parEng.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	sL, sR := make([]float32, 128), make([]float32, 128)
	pL, pR := make([]float32, 128), make([]float32, 128)
	for b := 0; b < 6; b++ {
		serialEng.Render(sL, sR)
		parEng.Render(pL, pR)
		for i := range sL {
			if sL[i] != pL[i] || sR[i] != pR[i] {
				t.Fatalf("block %d frame %d: parallel (%v,%v) != serial (%v,%v)", b, i, pL[i], pR[i], sL[i], sR[i])
			}
		}
	}
}

func TestPDCMultiHopBusSendDAGAlign(t *testing.T) {
	gate25 := openLookaheadGateStage(2.5) // 120 frames
	gate50 := openLookaheadGateStage(5.0) // 240 frames
	step, _ := seq.PackStep(seq.Step{Note: 36, Gate: true, Ratchet: 1, Probability: 100, Velocity: 127})
	patterns := make([]PatternBank, 2)
	patterns[0].Slots[0] = seq.Pattern{Len: 4, GatePercent: 80}
	patterns[0].Slots[0].Steps[0] = step
	patterns[1].Slots[0] = patterns[0].Slots[0]

	cfg := Config{
		SampleRate: 48_000,
		MaxBlock:   128,
		Tracks:     2,
		MaxVoices:  4,
		BPMMilli:   120_000,
		Seed:       7,
		Patterns:   patterns,
		Scenes: []Scene{{Track: [MaxTracks]SceneBinding{
			{Mode: SceneSlot, Slot: 0},
			{Mode: SceneSlot, Slot: 0},
		}}},
		Song: []SongEntry{{Scene: 0, Bars: 1}},
		GroupBuses: []GroupBusConfig{
			{Name: "b1", GainDB: 0, GainSet: true, OutMaster: true, InsertChain: []TrackEffectConfig{gate25}},
			{Name: "b2", GainDB: 0, GainSet: true, OutMaster: true, InsertChain: []TrackEffectConfig{gate50}},
		},
		Routing: &RoutingConfig{
			BusBusSends: [][]BusSendConfig{{{Bus: 2, Gain: 1, Pre: true}}},
		},
	}
	cfg.Track[0] = TrackConfig{Kind: VoiceAcid, Acid: acid.DefaultParams(), GainDB: 0, GainSet: true, GroupBus: 1}
	cfg.Track[1] = TrackConfig{Kind: VoiceAcid, Acid: acid.DefaultParams(), GainDB: 0, GainSet: true, GroupBus: 2}

	tracks, buses, longest := InsertPathLatencies(cfg)
	if buses[0] != 360 || buses[1] != 240 || tracks[0] != 360 || tracks[1] != 240 || longest != 360 {
		t.Fatalf("InsertPathLatencies = (%v, %v, %d), want ([360 240], [360 240], 360)", tracks, buses, longest)
	}

	taps := renderBusTaps(t, cfg, 6)
	t0 := firstNonZeroTap(taps, func(f TapFrame) Stereo { return f.Tracks[0] })
	t1 := firstNonZeroTap(taps, func(f TapFrame) Stereo { return f.Tracks[1] })
	b1 := firstNonZeroTap(taps, func(f TapFrame) Stereo { return f.GroupBuses[0] })
	b2 := firstNonZeroTap(taps, func(f TapFrame) Stereo { return f.GroupBuses[1] })
	if t0 < 360 || t0 != t1 || t0 != b1 || t0 != b2 {
		t.Fatalf("multi-hop alignment mismatch: track0=%d track1=%d b1=%d b2=%d (want equal >= 360)", t0, t1, b1, b2)
	}
}

func TestPDCReturnSendAndCompMusicSidechain(t *testing.T) {
	gate5ms := openLookaheadGateStage(5)
	delay := fx.DefaultDelayParams()
	delay.Division = fx.FreeDelay
	delay.TimeMs = 1
	delay.Feedback = 0
	delay.Mix = 1

	comp := fx.DefaultCompParams()
	comp.Threshold = -40
	comp.Ratio = 8
	comp.AttackMs = 0.05
	comp.ReleaseMs = 50
	comp.MakeupAuto = false

	step, _ := seq.PackStep(seq.Step{Note: 36, Gate: true, Ratchet: 1, Probability: 100, Velocity: 127})
	patterns := make([]PatternBank, 2)
	patterns[0].Slots[0] = seq.Pattern{Len: 4, GatePercent: 80}
	patterns[0].Slots[0].Steps[0] = step
	patterns[1].Slots[0] = patterns[0].Slots[0]

	makeCfg := func(busLatency bool) Config {
		cfg := Config{
			SampleRate:         48_000,
			MaxBlock:           128,
			Tracks:             2,
			MaxVoices:          4,
			BPMMilli:           120_000,
			Seed:               7,
			Patterns:           patterns,
			Scenes:             []Scene{{Track: [MaxTracks]SceneBinding{{Mode: SceneSlot, Slot: 0}, {Mode: SceneSlot, Slot: 0}}}},
			Song:               []SongEntry{{Scene: 0, Bars: 1}},
			DelayA:             &delay,
			CompMusic:          &comp,
			CompSidechainTrack: 1,
		}
		if busLatency {
			cfg.GroupBuses = []GroupBusConfig{
				{Name: "bus1", GainDB: 0, GainSet: true, OutMaster: false, InsertChain: []TrackEffectConfig{gate5ms}},
			}
			cfg.Track[0] = TrackConfig{Kind: VoiceAcid, Acid: acid.DefaultParams(), GainDB: 0, GainSet: true, GroupBus: 1, SendA: 1, SendPre: true}
			cfg.Track[1] = TrackConfig{Kind: VoiceAcid, Acid: acid.DefaultParams(), GainDB: 0, GainSet: true}
		} else {
			cfg.Track[0] = TrackConfig{Kind: VoiceAcid, Acid: acid.DefaultParams(), GainDB: 0, GainSet: true, InsertChain: []TrackEffectConfig{gate5ms}, SendA: 1, SendPre: true}
			cfg.Track[1] = TrackConfig{Kind: VoiceAcid, Acid: acid.DefaultParams(), GainDB: 0, GainSet: true}
		}
		return cfg
	}

	busTaps := renderBusTaps(t, makeCfg(true), 6)
	trkTaps := renderBusTaps(t, makeCfg(false), 6)

	busRet := firstNonZeroTap(busTaps, func(f TapFrame) Stereo { return f.ReturnA })
	trkRet := firstNonZeroTap(trkTaps, func(f TapFrame) Stereo { return f.ReturnA })
	if busRet < 240 || busRet != trkRet {
		t.Fatalf("return send onset mismatch: bus-latent=%d track-latent=%d", busRet, trkRet)
	}

	// Render with CompSidechainTrack ducking track 2 and compare against a silent sidechain.
	duckCfg := makeCfg(true)
	duckCfg.Track[0].Mute = false
	noduckCfg := makeCfg(true)
	noduckCfg.Track[0].Mute = true
	noduckCfg.Track[0].SendA = 0

	duckEng, err := New(duckCfg)
	if err != nil {
		t.Fatal(err)
	}
	noduckEng, err := New(noduckCfg)
	if err != nil {
		t.Fatal(err)
	}
	duckEng.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	noduckEng.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	dL, dR := make([]float32, 6*128), make([]float32, 6*128)
	nL, nR := make([]float32, 6*128), make([]float32, 6*128)
	for b := 0; b < 6; b++ {
		off := b * 128
		duckEng.Render(dL[off:off+128], dR[off:off+128])
		noduckEng.Render(nL[off:off+128], nR[off:off+128])
	}
	diff := make([]float32, len(dL))
	for i := range diff {
		diff[i] = dL[i] - nL[i]
	}
	// First divergence between ducked and unducked master cannot occur before track horizon (240).
	if onset := firstNonZeroSlice(diff); onset < 240 {
		t.Fatalf("compMusic sidechain fired before latent horizon: onset=%d < 240", onset)
	}
}

func TestPDCTapFramesAlignToHorizon(t *testing.T) {
	gate25 := openLookaheadGateStage(2.5) // 120 frames
	gate50 := openLookaheadGateStage(5.0) // 240 frames
	buses := []GroupBusConfig{
		{Name: "parent", GainDB: 0, GainSet: true, OutMaster: true, InsertChain: []TrackEffectConfig{gate50}},
		{Name: "child", GainDB: 0, GainSet: true, OutGroupBus: 1, InsertChain: []TrackEffectConfig{gate25}},
	}
	cfg := busSendConfig(buses, nil)
	cfg.Track[0].GroupBus = 2
	cfg.Track[0].GainDB = 0

	taps := renderBusTaps(t, cfg, 6)
	trkOn := firstNonZeroTap(taps, func(f TapFrame) Stereo { return f.Tracks[0] })
	childOn := firstNonZeroTap(taps, func(f TapFrame) Stereo { return f.GroupBuses[1] })
	parentOn := firstNonZeroTap(taps, func(f TapFrame) Stereo { return f.GroupBuses[0] })
	if parentOn < 360 || trkOn != parentOn || childOn != parentOn {
		t.Fatalf("tap horizon mismatch: track=%d child=%d parent=%d (want equal >= 360)", trkOn, childOn, parentOn)
	}
}
