package engine

import (
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/fx/tape"
	"math"
	"testing"
)

func vocalTestChain() []TrackEffectConfig {
	eq := pro.Band{Enabled: true, Type: pro.Highpass, FrequencyHz: 80, Q: .707}
	comp := fx.DefaultCompParams()
	comp.MakeupAuto = false
	deess := fx.DefaultDeesserParams()
	return []TrackEffectConfig{{Kind: TrackEffectEQ, EQ: &eq}, {Kind: TrackEffectComp, Comp: &comp}, {Kind: TrackEffectDeesser, Deesser: &deess}}
}
func TestTrackEffectsOwnStateAndHonorChainOrder(t *testing.T) {
	cfg := testConfig()
	cfg.Track[0].InsertChain = vocalTestChain()
	cfg.Track[1].InsertChain = cfg.Track[0].InsertChain
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a, b := e.voices[0].chain, e.voices[1].chain
	for i := 0; i < 48000; i++ {
		a.Process(float32(.8*math.Sin(2*math.Pi*9000*float64(i)/48000)), 0)
	}
	if a.stages[2].deesser.GainReductionDB() < 1 || b.stages[2].deesser.GainReductionDB() != 0 || b.stages[1].comp.GainReductionDB() != 0 {
		t.Fatal("track processor state shared")
	}
	drive := fx.DefaultDriveParams()
	drive.GainDB = 24
	comp := fx.DefaultCompParams()
	comp.MakeupAuto = false
	comp.AttackMs = .1
	first, _ := newTrackEffectChain(48000, []TrackEffectConfig{{Kind: TrackEffectDrive, Drive: &drive}, {Kind: TrackEffectComp, Comp: &comp}})
	second, _ := newTrackEffectChain(48000, []TrackEffectConfig{{Kind: TrackEffectComp, Comp: &comp}, {Kind: TrackEffectDrive, Drive: &drive}})
	var x, y float32
	for i := 0; i < 10000; i++ {
		x, _ = first.Process(.15, .15)
		y, _ = second.Process(.15, .15)
	}
	if math.Abs(float64(x-y)) < .01 {
		t.Fatalf("chain order had no effect %g %g", x, y)
	}
}
func TestTrackEffectsRenderResetAndBlockParityNoAllocation(t *testing.T) {
	cfg := testConfig()
	cfg.MaxBlock = 512
	cfg.Track[0].InsertChain = vocalTestChain()
	a, _ := New(cfg)
	b, _ := New(cfg)
	note := cmd.Command{Op: cmd.OpNoteOn, Track: 0, Arg0: 45 | 100<<8}
	a.Push(note)
	b.Push(note)
	var al, ar, bl, br [512]float32
	a.Render(al[:], ar[:])
	for i := 0; i < 4; i++ {
		b.Render(bl[i*128:(i+1)*128], br[i*128:(i+1)*128])
	}
	if al != bl || ar != br {
		t.Fatal("block size changed processed render")
	}
	a.Reset()
	a.Push(note)
	a.Render(bl[:], br[:])
	if al != bl || ar != br {
		t.Fatal("reset did not clear track insert history")
	}
	if n := testing.AllocsPerRun(100, func() { a.Render(bl[:], br[:]) }); n != 0 {
		t.Fatalf("track chain allocated %g", n)
	}
}
func TestTrackEffectBoundsAndZeroGainBypass(t *testing.T) {
	chain := vocalTestChain()
	chain[0].EQ.Type = pro.Peak
	chain[0].EQ.GainDB = 0
	chain[1].Comp.Mix = 0
	chain[2].Deesser.Mix = 0
	c, err := newTrackEffectChain(48000, chain)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []float32{0, 1, -1, .31, 1e-30} {
		l, r := c.Process(x, -x)
		if l != x || r != -x {
			t.Fatal("zero gain/mix bypass changed PCM")
		}
	}
	if _, err := newTrackEffectChain(48000, append(chain, chain...)); err != nil {
		t.Fatal(err)
	}
	over := append(append(chain, chain...), chain...)
	if _, err := newTrackEffectChain(48000, over); err == nil {
		t.Fatal("accepted unbounded inserts")
	}
	if _, err := newTrackEffectChain(48000, []TrackEffectConfig{{Kind: TrackEffectComp, EQ: chain[0].EQ}}); err == nil {
		t.Fatal("accepted mismatched parameters")
	}
}

func TestTrackChainDriveLatencyAlignsEveryTrack(t *testing.T) {
	cfg := testConfig()
	p := fx.DefaultDriveParams()
	p.Mix = 0
	cfg.Track[0].InsertChain = []TrackEffectConfig{{Kind: TrackEffectDrive, Drive: &p}, {Kind: TrackEffectDrive, Drive: &p}}
	wet, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Track[0].InsertChain = nil
	dry, _ := New(cfg)
	wet.layerMask, dry.layerMask = 2, 2
	if wet.TrackLatencyFrames() != 2*fx.DriveLatencyFrames || wet.LatencyFrames()-dry.LatencyFrames() != 2*fx.DriveLatencyFrames {
		t.Fatal("chain latency not reported")
	}
	c := cmd.Command{Op: cmd.OpNoteOn, Track: 1, Arg0: 36 | 100<<8 | 1<<16}
	wet.Push(c)
	dry.Push(c)
	var wl, wr, dl, dr [512]float32
	for at := 0; at < 512; at += 128 {
		wet.Render(wl[at:at+128], wr[at:at+128])
		dry.Render(dl[at:at+128], dr[at:at+128])
	}
	for i := 0; i+2*fx.DriveLatencyFrames < 512; i++ {
		if wl[i+2*fx.DriveLatencyFrames] != dl[i] || wr[i+2*fx.DriveLatencyFrames] != dr[i] {
			t.Fatal("unprocessed track not aligned to whole chain")
		}
	}
}

func TestTrackTransientAndWidthEffectsAndLatencyAlignment(t *testing.T) {
	tr := pro.DefaultTransientParams()
	tr.Enabled = true
	tr.AttackDB = 3
	wd := pro.WidthParams{Enabled: true, Amount: 0, BassMonoHz: 120}
	c, err := newTrackEffectChain(48000, []TrackEffectConfig{
		{Kind: TrackEffectTransient, Transient: &tr},
		{Kind: TrackEffectWidth, Width: &wd},
	})
	if err != nil {
		t.Fatalf("newTrackEffectChain: %v", err)
	}
	if c.latency != 48 {
		t.Fatalf("expected 48 frames latency for 48kHz transient, got %d", c.latency)
	}
	allocs := testing.AllocsPerRun(100, func() { c.Process(0.3, -0.1) })
	if allocs != 0 {
		t.Fatalf("transient+width Process allocated %g", allocs)
	}
	// Amount=0 sums mid only (mono).
	l, r := c.Process(0.4, 0.2)
	if math.Abs(float64(l-r)) > 1e-6 {
		t.Fatalf("width=0 did not mono signal: L=%g R=%g", l, r)
	}
	c.Reset()
	for i := 0; i < 128; i++ {
		l, r := c.Process(0, 0)
		if l != 0 || r != 0 {
			t.Fatalf("reset retained state at %d: %g %g", i, l, r)
		}
	}

	// Verify validation rejects bad transient/width configs.
	badTr := tr
	badTr.AttackDB = 24
	if err := (TrackEffectConfig{Kind: TrackEffectTransient, Transient: &badTr}).Validate(48000); err == nil {
		t.Fatal("accepted out-of-range transient")
	}
	badWd := wd
	badWd.Amount = 3
	if err := (TrackEffectConfig{Kind: TrackEffectWidth, Width: &badWd}).Validate(48000); err == nil {
		t.Fatal("accepted out-of-range width")
	}

	// Verify active transient aligns dry track by 48 frames at 48 kHz.
	cfg := testConfig()
	trBypass := pro.DefaultTransientParams()
	trBypass.Enabled = true
	trBypass.AttackDB = 3
	// Test track latency reporting through Engine.
	cfg.Track[0].InsertChain = []TrackEffectConfig{{Kind: TrackEffectTransient, Transient: &trBypass}}
	wet, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if wet.TrackLatencyFrames() != 48 {
		t.Fatalf("expected TrackLatencyFrames=48, got %d", wet.TrackLatencyFrames())
	}
}

func TestTrack4BandEQAndLiveBand1PreservesOtherBands(t *testing.T) {
	b1 := pro.Band{Enabled: true, Type: pro.Highpass, FrequencyHz: 120, Q: 0.7, GainDB: 0}
	b2 := pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 800, Q: 2, GainDB: 6}
	b3 := pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 3200, Q: 1.5, GainDB: -4}
	b4 := pro.Band{Enabled: true, Type: pro.HighShelf, FrequencyHz: 8000, Q: 0.7, GainDB: 3}

	fourCfg := TrackEffectConfig{Kind: TrackEffectEQ, EQ: &b1}
	fourCfg.EQBands = [3]pro.Band{b2, b3, b4}
	oneCfg := TrackEffectConfig{Kind: TrackEffectEQ, EQ: &b1}

	four, err := newTrackEffectChain(48000, []TrackEffectConfig{fourCfg})
	if err != nil {
		t.Fatalf("4-band chain: %v", err)
	}
	one, err := newTrackEffectChain(48000, []TrackEffectConfig{oneCfg})
	if err != nil {
		t.Fatalf("1-band chain: %v", err)
	}
	if allocs := testing.AllocsPerRun(100, func() { four.Process(0.25, -0.25) }); allocs != 0 {
		t.Fatalf("4-band EQ Process allocated %g", allocs)
	}
	four.Reset()

	// Update band 1 live and confirm bands 2..4 stay active (output differs from 1-band).
	if err := four.setEQParam(kernel.ParamTrackEqFrequency, 150); err != nil {
		t.Fatalf("setEQParam frequency: %v", err)
	}
	if err := one.setEQParam(kernel.ParamTrackEqFrequency, 150); err != nil {
		t.Fatalf("setEQParam one frequency: %v", err)
	}
	diff := 0.0
	for i := 0; i < 128; i++ {
		in := float32(0.4)
		if i > 0 {
			in = 0
		}
		fl, _ := four.Process(in, in)
		ol, _ := one.Process(in, in)
		diff += math.Abs(float64(fl - ol))
	}
	if diff < 1e-3 {
		t.Fatalf("live band 1 update did not preserve bands 2..4 (diff=%g)", diff)
	}

	// Out-of-range extra band must fail validation.
	bad := fourCfg
	bad.EQBands[1].FrequencyHz = 25000
	if err := bad.Validate(48000); err == nil {
		t.Fatal("accepted out-of-range EQ band 3 frequency")
	}
}

func TestTrackAndGroupBusInlineTimeFXAndTempoSync(t *testing.T) {
	d := fx.DefaultDelayParams()
	d.Mix = 0.25
	tp := tape.DefaultParams()
	rv := fx.DefaultReverbParams()
	rv.Mix = 0.25

	delayStage := TrackEffectConfig{Kind: TrackEffectDelay}
	delayStage.Delay = &d
	tapeStage := TrackEffectConfig{Kind: TrackEffectTape}
	tapeStage.Tape = &tp
	reverbStage := TrackEffectConfig{Kind: TrackEffectReverb}
	reverbStage.Reverb = &rv

	cfg := testConfig()
	cfg.Tracks = 2
	cfg.Track[0].InsertChain = []TrackEffectConfig{delayStage, reverbStage}
	cfg.Track[1].GroupBus = 1
	cfg.GroupBuses = []GroupBusConfig{{
		Name:        "drums",
		GainDB:      0,
		InsertChain: []TrackEffectConfig{tapeStage, delayStage},
	}}

	eng, err := New(cfg)
	if err != nil {
		t.Fatalf("New with inline time FX: %v", err)
	}
	eng.layerMask = 3
	eng.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 0, Arg0: 48 | 100<<8 | 1<<16})
	eng.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 1, Arg0: 36 | 100<<8 | 1<<16})
	eng.Push(cmd.Command{Op: cmd.OpSetTempo, Track: 0xff, Arg0: 140_000})

	var l, r [128]float32
	energy := 0.0
	for block := 0; block < 8; block++ {
		eng.Render(l[:], r[:])
		for i := range l {
			energy += math.Abs(float64(l[i])) + math.Abs(float64(r[i]))
		}
	}
	if energy <= 0 || eng.faulted {
		t.Fatalf("unexpected render output: energy=%g faulted=%v", energy, eng.faulted)
	}

	// Reset must restore authored tempo and silence inline delay/tape/reverb tails.
	eng.Reset()
	eng.layerMask = 0
	for block := 0; block < 4; block++ {
		eng.Render(l[:], r[:])
		for i := range l {
			if l[i] != 0 || r[i] != 0 {
				t.Fatalf("Reset retained inline FX tail at block %d sample %d: (%g,%g)", block, i, l[i], r[i])
			}
		}
	}

	// Slowest scene tempo check must validate inline delay/tape chains too.
	cfgSlow := testConfig()
	dLong := fx.DefaultDelayParams()
	dLong.Division = fx.HalfDotted
	slowStage := TrackEffectConfig{Kind: TrackEffectDelay}
	slowStage.Delay = &dLong
	cfgSlow.BPMMilli = 120_000
	cfgSlow.Track[0].InsertChain = []TrackEffectConfig{slowStage}
	cfgSlow.Schedule = []ScheduleEvent{{Tick: 0, Kind: ScheduleTempo, ID: 20_000}}
	if _, err := New(cfgSlow); err == nil {
		t.Fatal("accepted inline delay division exceeding slowest scheduled tempo")
	}
}

func TestTrackAndGroupBusMultibandAndPhaser(t *testing.T) {
	mb := pro.DefaultMultibandParams()
	mb.Enabled = true
	mb.Upward = 0.8
	ph := pro.DefaultPhaserParams()
	ph.Enabled = true
	ph.Mix = 0.7

	mbStage := TrackEffectConfig{Kind: TrackEffectMultiband}
	mbStage.Multiband = &mb
	phStage := TrackEffectConfig{Kind: TrackEffectPhaser}
	phStage.Phaser = &ph

	cfg := testConfig()
	cfg.Tracks = 2
	cfg.Track[0].InsertChain = []TrackEffectConfig{phStage}
	cfg.Track[1].GroupBus = 1
	cfg.GroupBuses = []GroupBusConfig{{
		Name:        "drums",
		GainDB:      0,
		InsertChain: []TrackEffectConfig{mbStage, phStage},
	}}

	eng, err := New(cfg)
	if err != nil {
		t.Fatalf("New with multiband+phaser: %v", err)
	}
	eng.layerMask = 3
	eng.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 0, Arg0: 48 | 100<<8 | 1<<16})
	eng.Push(cmd.Command{Op: cmd.OpNoteOn, Track: 1, Arg0: 36 | 100<<8 | 1<<16})

	var l, r [128]float32
	energy := 0.0
	for block := 0; block < 8; block++ {
		eng.Render(l[:], r[:])
		for i := range l {
			energy += math.Abs(float64(l[i])) + math.Abs(float64(r[i]))
		}
	}
	if energy <= 0 || eng.faulted {
		t.Fatalf("unexpected render output: energy=%g faulted=%v", energy, eng.faulted)
	}

	eng.Reset()
	eng.layerMask = 0
	for block := 0; block < 4; block++ {
		eng.Render(l[:], r[:])
		for i := range l {
			if l[i] != 0 || r[i] != 0 {
				t.Fatalf("Reset retained multiband/phaser tail at block %d sample %d: (%g,%g)", block, i, l[i], r[i])
			}
		}
	}

	// Out-of-range parameters fail Validate.
	badPh := ph
	badPh.Stages = 5
	badStage := TrackEffectConfig{Kind: TrackEffectPhaser}
	badStage.Phaser = &badPh
	if err := badStage.Validate(48000); err == nil {
		t.Fatal("accepted invalid phaser stages=5")
	}
}
