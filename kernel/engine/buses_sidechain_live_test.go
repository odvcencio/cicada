package engine

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/acid"
	"m31labs.dev/cicada/kernel/voice/polykeys"
	"m31labs.dev/cicada/kernel/voice/strings"
)

func TestTrackExternalSidechainOrderIndependentAndParallelIdentical(t *testing.T) {
	comp := fx.DefaultCompParams()
	comp.Threshold = -40
	comp.Ratio = 20
	comp.AttackMs = 0.5
	comp.ReleaseMs = 50
	comp.MakeupAuto = false
	comp.MakeupDB = 0

	acidLoud := acid.DefaultParams()
	acidLoud.Cutoff = 4000

	cfg := Config{
		SampleRate: 48_000,
		MaxBlock:   128,
		Tracks:     3,
		MaxVoices:  16,
		BPMMilli:   120_000,
		Seed:       42,
		Scenes:     []Scene{{}},
		Song:       []SongEntry{{Scene: 0, Bars: 1}},
	}
	// Track 0 ducks to track 2; track 2 ducks to track 1 (reversed declaration order).
	cfg.Track[0] = TrackConfig{
		Kind:   VoiceAcid,
		Acid:   acidLoud,
		GainDB: 0, GainSet: true,
		InsertChain: []TrackEffectConfig{{Kind: TrackEffectComp, Comp: &comp, SidechainTrack: 3}},
	}
	cfg.Track[1] = TrackConfig{
		Kind:   VoiceAcid,
		Acid:   acidLoud,
		GainDB: 6, GainSet: true,
	}
	cfg.Track[2] = TrackConfig{
		Kind:   VoiceAcid,
		Acid:   acidLoud,
		GainDB: 6, GainSet: true,
		InsertChain: []TrackEffectConfig{{Kind: TrackEffectComp, Comp: &comp, SidechainTrack: 2}},
	}
	cfg.Patterns = make([]PatternBank, 3)
	step, _ := seq.PackStep(seq.Step{Note: 60, Gate: true, Ratchet: 1, Probability: 100, Velocity: 127})
	for tr := 0; tr < 3; tr++ {
		cfg.Patterns[tr].Slots[0] = seq.Pattern{Len: 4, GatePercent: 80}
		cfg.Patterns[tr].Slots[0].Steps[0] = step
		cfg.Scenes[0].Track[tr] = SceneBinding{Mode: SceneSlot, Slot: 0}
	}

	eSerial, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	eParallel, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := eParallel.EnableOfflineParallel(4); err != nil {
		t.Fatal(err)
	}
	if eParallel.parallelAvailable() {
		t.Fatal("parallelAvailable must stay false when track external sidechain is active")
	}

	eSerial.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	eParallel.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})

	var sl, sr, pl, pr [128]float32
	taps := make([]TapFrame, 128)
	var duckedEnergy float64
	for b := 0; b < 16; b++ {
		eSerial.RenderWithTaps(sl[:], sr[:], taps)
		eParallel.Render(pl[:], pr[:])
		for i := range sl {
			if math.Float32bits(sl[i]) != math.Float32bits(pl[i]) || math.Float32bits(sr[i]) != math.Float32bits(pr[i]) {
				t.Fatalf("serial vs parallel mismatch at block %d frame %d", b, i)
			}
			duckedEnergy += float64(taps[i].Tracks[0].Left * taps[i].Tracks[0].Left)
		}
	}

	// Verify sidechain source (track 2) actually reduces track 0 compared to silent track 2.
	cfgSilentKey := cfg
	cfgSilentKey.Track[2].Mute = true
	eQuietKey, err := New(cfgSilentKey)
	if err != nil {
		t.Fatal(err)
	}
	eQuietKey.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	var unduckedEnergy float64
	for b := 0; b < 16; b++ {
		eQuietKey.RenderWithTaps(sl[:], sr[:], taps)
		for i := range taps {
			unduckedEnergy += float64(taps[i].Tracks[0].Left * taps[i].Tracks[0].Left)
		}
	}
	if duckedEnergy >= unduckedEnergy*0.9 {
		t.Fatalf("expected sidechain compression on track 0: ducked=%g unducked=%g", duckedEnergy, unduckedEnergy)
	}
}

func TestTrackExternalSidechainRejectsCycleAndSelf(t *testing.T) {
	comp := fx.DefaultCompParams()
	cfg := Config{SampleRate: 48_000, MaxBlock: 128, Tracks: 2, MaxVoices: 8, BPMMilli: 120_000}
	cfg.Track[0] = TrackConfig{Kind: VoiceAcid, Acid: acid.DefaultParams(), InsertChain: []TrackEffectConfig{{Kind: TrackEffectComp, Comp: &comp, SidechainTrack: 1}}}
	cfg.Track[1] = TrackConfig{Kind: VoiceAcid, Acid: acid.DefaultParams()}
	if _, err := New(cfg); err == nil {
		t.Fatal("expected self-sidechain to fail")
	}
	cfg.Track[0].InsertChain[0].SidechainTrack = 2
	cfg.Track[1].InsertChain = []TrackEffectConfig{{Kind: TrackEffectComp, Comp: &comp, SidechainTrack: 1}}
	if _, err := New(cfg); err == nil {
		t.Fatal("expected sidechain cycle to fail")
	}
}

func TestGroupBusesBypassMusicCompAndAlignLatency(t *testing.T) {
	comp := fx.DefaultCompParams()
	comp.Threshold = -40
	comp.Ratio = 20
	comp.MakeupAuto = false
	comp.MakeupDB = 0
	drive := fx.DefaultDriveParams()
	drive.GainDB = 6

	cfg := Config{
		SampleRate: 48_000,
		MaxBlock:   128,
		Tracks:     2,
		MaxVoices:  8,
		BPMMilli:   120_000,
		Seed:       9,
		CompMusic:  &comp,
		GroupBuses: []GroupBusConfig{
			{
				Name:        "drums",
				GainSet:     true,
				GainDB:      0,
				OutMaster:   true,
				InsertChain: []TrackEffectConfig{{Kind: TrackEffectDrive, Drive: &drive}},
			},
			{
				Name:    "padbus",
				GainSet: true,
				GainDB:  -6,
			},
		},
		Scenes: []Scene{{}},
		Song:   []SongEntry{{Scene: 0, Bars: 1}},
	}
	cfg.Track[0] = TrackConfig{Kind: VoiceAcid, Acid: acid.DefaultParams(), GainDB: 0, GainSet: true, GroupBus: 1}
	cfg.Track[1] = TrackConfig{Kind: VoiceAcid, Acid: acid.DefaultParams(), GainDB: 0, GainSet: true, GroupBus: 2}
	cfg.Patterns = make([]PatternBank, 2)
	step, _ := seq.PackStep(seq.Step{Note: 48, Gate: true, Ratchet: 1, Probability: 100, Velocity: 120})
	cfg.Patterns[0].Slots[0] = seq.Pattern{Len: 4, GatePercent: 80}
	cfg.Patterns[0].Slots[0].Steps[0] = step
	cfg.Patterns[1].Slots[0] = seq.Pattern{Len: 4, GatePercent: 80}
	cfg.Patterns[1].Slots[0].Steps[0] = step
	cfg.Scenes[0].Track[0] = SceneBinding{Mode: SceneSlot, Slot: 0}
	cfg.Scenes[0].Track[1] = SceneBinding{Mode: SceneSlot, Slot: 0}

	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if e.TrackLatencyFrames() < fx.DriveLatencyFrames {
		t.Fatalf("expected TrackLatencyFrames >= %d, got %d", fx.DriveLatencyFrames, e.TrackLatencyFrames())
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	var l, r [128]float32
	taps := make([]TapFrame, 128)
	var bus0Peak, musicPeak, masterInPeak float32
	for b := 0; b < 8; b++ {
		e.RenderWithTaps(l[:], r[:], taps)
		for _, tap := range taps {
			bus0Peak = max(bus0Peak, float32(math.Abs(float64(tap.GroupBuses[0].Left))))
			musicPeak = max(musicPeak, float32(math.Abs(float64(tap.Music.Left))))
			masterInPeak = max(masterInPeak, float32(math.Abs(float64(tap.MasterInput.Left))))
		}
	}
	if bus0Peak == 0 || musicPeak == 0 || masterInPeak <= musicPeak*0.5 {
		t.Fatalf("expected non-zero taps and master bypass contribution: bus0=%g music=%g masterIn=%g", bus0Peak, musicPeak, masterInPeak)
	}
}

func TestSerialChainEQAndDriveLiveAutomation(t *testing.T) {
	eq := pro.Band{Type: pro.Peak, FrequencyHz: 1000, Q: 1.5, GainDB: 6}
	drive := fx.DefaultDriveParams()
	drive.GainDB = 0
	drive.ToneHz = 12000
	drive.Mix = 1

	cfg := Config{
		SampleRate: 48_000,
		MaxBlock:   128,
		Tracks:     1,
		MaxVoices:  8,
		BPMMilli:   120_000,
		Seed:       11,
		Scenes:     []Scene{{}},
		Song:       []SongEntry{{Scene: 0, Bars: 1}},
	}
	cfg.Track[0] = TrackConfig{
		Kind: VoiceAcid,
		Acid: acid.DefaultParams(),
		InsertChain: []TrackEffectConfig{
			{Kind: TrackEffectEQ, EQ: &eq},
			{Kind: TrackEffectDrive, Drive: &drive},
		},
	}
	cfg.Patterns = make([]PatternBank, 1)
	step, _ := seq.PackStep(seq.Step{Note: 36, Gate: true, Ratchet: 1, Probability: 100, Velocity: 120})
	cfg.Patterns[0].Slots[0] = seq.Pattern{Len: 4, GatePercent: 90}
	cfg.Patterns[0].Slots[0].Steps[0] = step
	cfg.Scenes[0].Track[0] = SceneBinding{Mode: SceneSlot, Slot: 0}

	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	e.Push(cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamTrackEqFrequency), Arg0: math.Float32bits(320)})
	e.Push(cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamTrackEqQ), Arg0: math.Float32bits(4)})
	e.Push(cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamTrackEqGain), Arg0: math.Float32bits(-12)})
	e.Push(cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamTrackDriveGain), Arg0: math.Float32bits(18)})
	e.Push(cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamTrackDriveTone), Arg0: math.Float32bits(4000)})
	e.Push(cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamTrackDriveMix), Arg0: math.Float32bits(0.5)})

	var l, r [128]float32
	e.Render(l[:], r[:])
	if e.faulted {
		t.Fatal("engine faulted on serial chain eq/drive automation")
	}
	band, ok := e.voices[0].chain.eqBand()
	if !ok || band.Type != pro.Peak || band.FrequencyHz != 320 || band.Q != 4 || band.GainDB != -12 {
		t.Fatalf("unexpected EQ band after live update: %+v (ok=%v)", band, ok)
	}
	drv, ok := e.voices[0].chain.driveParams()
	if !ok || drv.GainDB != 18 || drv.ToneHz != 4000 || drv.Mix != 0.5 {
		t.Fatalf("unexpected Drive params after live update: %+v (ok=%v)", drv, ok)
	}
}

func TestPolykeysAndStringsUntouchedBitsMatchFresh(t *testing.T) {
	pv, err := polykeys.New(48_000, polykeys.DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	pvFresh, err := polykeys.New(48_000, polykeys.DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	_ = pv.NoteOn(60, 100)
	_ = pvFresh.NoteOn(60, 100)
	for i := 0; i < 128; i++ {
		l1, r1 := pv.NextStereo()
		l2, r2 := pvFresh.NextStereo()
		if math.Float32bits(l1) != math.Float32bits(l2) || math.Float32bits(r1) != math.Float32bits(r2) {
			t.Fatalf("polykeys untouched output drifted at %d", i)
		}
	}
	if err := pv.SetControl(10, 600, 1); err != nil {
		t.Fatal(err)
	}
	if err := pv.SetControl(11, 0.8, 1); err != nil {
		t.Fatal(err)
	}
	l1, _ := pv.NextStereo()
	l2, _ := pvFresh.NextStereo()
	if l1 == l2 {
		t.Fatal("expected polykeys cutoff/resonance change to alter output")
	}

	sv, err := strings.New(48_000, strings.DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	svFresh, err := strings.New(48_000, strings.DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	_ = sv.NoteOn(60, 100)
	_ = svFresh.NoteOn(60, 100)
	for i := 0; i < 128; i++ {
		l1, r1 := sv.NextStereo()
		l2, r2 := svFresh.NextStereo()
		if math.Float32bits(l1) != math.Float32bits(l2) || math.Float32bits(r1) != math.Float32bits(r2) {
			t.Fatalf("strings untouched output drifted at %d", i)
		}
	}
	if err := sv.SetControl(6, 500, 1); err != nil {
		t.Fatal(err)
	}
	l1, _ = sv.NextStereo()
	l2, _ = svFresh.NextStereo()
	if l1 == l2 {
		t.Fatal("expected strings cutoff change to alter output")
	}
}

func TestGroupBusLiveLevelPanAutomationAndRestore(t *testing.T) {
	cfg := Config{
		SampleRate: 48_000,
		Tracks:     1,
		MaxVoices:  1,
		MaxBlock:   128,
		BPMMilli:   120_000,
		GroupBuses: []GroupBusConfig{
			{Name: "b0", GainDB: 0, GainSet: true, OutMaster: true},
			{Name: "b1", GainDB: 0, GainSet: true, Pan: 0, OutMaster: true},
		},
		Automation: []cmd.Command{
			{Op: cmd.OpSetParam, Track: 1, Index: uint16(kernel.ParamMixBusLevel), Tick: 0, Arg0: math.Float32bits(-12)},
			{Op: cmd.OpSetParam, Track: 1, Index: uint16(kernel.ParamMixBusPan), Tick: 960, Arg0: math.Float32bits(1)},
		},
		Scenes:   []Scene{{Track: [MaxTracks]SceneBinding{{Mode: SceneSlot, Slot: 0}}}},
		Schedule: []ScheduleEvent{{Tick: 0, EndTick: 1920, Kind: ScheduleScene, Scene: 0}},
	}
	cfg.Track[0].Kind = VoiceAcid
	cfg.Track[0].GroupBus = 2

	e, err := New(cfg)
	if err != nil {
		t.Fatalf("New with group bus automation (bus index 1 > Tracks-1): %v", err)
	}
	if e.groupBuses[1].gainDB != 0 || e.groupBuses[1].pan != 0 {
		t.Fatalf("expected initial authored bus gain=0 pan=0, got gain=%g pan=%g", e.groupBuses[1].gainDB, e.groupBuses[1].pan)
	}
	var l, r [128]float32
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 255})
	e.Render(l[:], r[:])
	if e.faulted || e.groupBuses[1].gainDB != -12 {
		t.Fatalf("automation tick 0 not applied: faulted=%v gain=%g", e.faulted, e.groupBuses[1].gainDB)
	}
	// Live push on bus 1 changes gain/pan and scene restore returns to authored.
	e.Push(cmd.Command{Op: cmd.OpSetParam, Track: 1, Index: uint16(kernel.ParamMixBusLevel), Arg0: math.Float32bits(-18)})
	e.Push(cmd.Command{Op: cmd.OpSetParam, Track: 1, Index: uint16(kernel.ParamMixBusPan), Arg0: math.Float32bits(-0.75)})
	e.Render(l[:], r[:])
	if e.faulted {
		t.Fatal("engine faulted on live group bus level/pan update")
	}
	if e.groupBuses[1].gainDB != -18 || e.groupBuses[1].pan != -0.75 {
		t.Fatalf("live bus mix not applied: gain=%g pan=%g", e.groupBuses[1].gainDB, e.groupBuses[1].pan)
	}
	if !e.restoreSceneDefaults() {
		t.Fatal("restoreSceneDefaults failed")
	}
	if e.groupBuses[1].gainDB != 0 || e.groupBuses[1].pan != 0 {
		t.Fatalf("restoreSceneDefaults did not restore group bus gain/pan: gain=%g pan=%g", e.groupBuses[1].gainDB, e.groupBuses[1].pan)
	}
}
