//go:build !tinygo

package engine

import (
	"crypto/sha256"
	"fmt"
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/ampcab"
	"m31labs.dev/cicada/kernel/fx/chorus"
	"m31labs.dev/cicada/kernel/fx/pro"
)

// slotKindConfig is a stage of each live kind with settings that make it do
// something to noise, so a change of any control changes the output.
func slotKindConfig(kind string) TrackEffectConfig {
	switch kind {
	case "eq":
		band := pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 1000, Q: 1, GainDB: 6}
		return TrackEffectConfig{Kind: TrackEffectEQ, EQ: &band}
	case "drive":
		p := fx.DefaultDriveParams()
		p.GainDB = 12
		return TrackEffectConfig{Kind: TrackEffectDrive, Drive: &p}
	case "comp":
		p := fx.DefaultCompParams()
		p.Threshold, p.Mix, p.MakeupAuto = -30, .8, false
		return TrackEffectConfig{Kind: TrackEffectComp, Comp: &p}
	case "ampcab":
		p := ampcab.DefaultParams()
		return TrackEffectConfig{Kind: TrackEffectAmpCab, AmpCab: &p}
	case "chorus":
		p := chorus.DefaultParams()
		return TrackEffectConfig{Kind: TrackEffectChorus, Chorus: &p}
	case "delay":
		p := fx.DefaultDelayParams()
		p.Mix = .5
		c := TrackEffectConfig{Kind: TrackEffectDelay}
		c.Delay = &p
		return c
	case "reverb":
		p := fx.DefaultReverbParams()
		p.Mix = .5
		c := TrackEffectConfig{Kind: TrackEffectReverb}
		c.Reverb = &p
		return c
	}
	panic("no such kind " + kind)
}

// slotNoise is deterministic noise at about -12 dBFS.
func slotNoise(n int) (l, r []float32) {
	l, r = make([]float32, n), make([]float32, n)
	state := uint32(12345)
	next := func() float32 {
		state = state*1664525 + 1013904223
		return float32(int32(state)>>8) / float32(1<<23) * .25
	}
	for i := range l {
		l[i], r[i] = next(), next()
	}
	return l, r
}

// slotTrackConfig plays seconds of noise through one track with the given insert chain.
func slotTrackConfig(seconds float64, chain []TrackEffectConfig, block int, automation ...cmd.Command) Config {
	n := int(masterTestRate * seconds)
	l, r := slotNoise(n)
	cfg := Config{SampleRate: masterTestRate, MaxBlock: block, Tracks: 1, MaxVoices: 4, BPMMilli: 120000}
	cfg.Track[0] = TrackConfig{Kind: VoiceAudio, InsertChain: chain}
	cfg.Assets = []AudioAsset{{Left: l, Right: r, SampleRate: masterTestRate}}
	cfg.Clips = []ClipConfig{{EndFrame: int64(n)}}
	ticks := int64(seconds * 1920)
	cfg.Schedule = []ScheduleEvent{
		{Tick: 0, EndTick: ticks, Kind: ScheduleClip, Track: 0, Index: 0, ID: 1},
		{Tick: ticks, EndTick: ticks, Kind: ScheduleClipEnd, Track: 0, ID: 1},
	}
	cfg.Automation = automation
	return cfg
}

func slotPoint(stage, control int, tick int64, value float32) cmd.Command {
	id, _ := InsertSlotParam(stage, control)
	return cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(id), Tick: tick, Arg0: math.Float32bits(value)}
}

func newSlotEngine(t *testing.T, cfg Config) *Engine {
	t.Helper()
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.meterRate = 0
	return e
}

// TestInsertSlotTableMatchesEngine keeps the paramdefs kind table and the
// engine's table equal: the same kinds, the same count of controls, the same
// default, and the same edges as the processor's own Validate. A kind added to
// one without the other fails here.
func TestInsertSlotTableMatchesEngine(t *testing.T) {
	for _, kind := range paramdefs.InsertKinds() {
		config := slotKindConfig(kind.Kind)
		count, why := InsertSlotControls(config)
		if count != len(kind.Controls) {
			t.Errorf("%s: the engine has %d controls (%s), the table %d", kind.Kind, count, why, len(kind.Controls))
			continue
		}
		_, numbers := InsertSlotValues(config)
		for i, control := range kind.Controls {
			name := kind.Kind + "." + control.Name
			if !numbers[i] {
				t.Errorf("%s: authored value is not a number", name)
			}
			// the probes: both edges pass, a step outside either fails
			span := math.Max(math.Abs(control.Max-control.Min)*1e-6, 1e-6)
			for _, v := range []float64{control.Min, control.Max, control.Default} {
				if err := InsertSlotProbe(config, i, v); err != nil {
					t.Errorf("%s: %g is inside the table's range and the processor refuses it: %v", name, v, err)
				}
			}
			for _, v := range []float64{control.Min - span, control.Max + span} {
				if err := InsertSlotProbe(config, i, v); err == nil {
					t.Errorf("%s: %g is outside the table's range and the processor accepts it", name, v)
				}
			}
			if control.Default < control.Min || control.Default > control.Max {
				t.Errorf("%s: default %g is outside %g to %g", name, control.Default, control.Min, control.Max)
			}
		}
	}
	// Every kind the engine can address has a table entry.
	for _, kind := range []string{"eq", "drive", "comp", "ampcab", "chorus", "delay", "reverb"} {
		if paramdefs.InsertKindControls(kind) == nil {
			t.Errorf("%s has engine controls and no table entry", kind)
		}
	}
	// The kinds that stay fixed have none.
	fixed := func(kind TrackEffectKind, set func(*TrackEffectConfig)) TrackEffectConfig {
		c := TrackEffectConfig{Kind: kind}
		if set != nil {
			set(&c)
		}
		return c
	}
	for _, c := range []TrackEffectConfig{
		fixed(TrackEffectGate, func(c *TrackEffectConfig) { c.Gate = &pro.GateParams{} }),
		fixed(TrackEffectBitcrush, func(c *TrackEffectConfig) { c.Bitcrush = &pro.BitcrushParams{} }),
		fixed(TrackEffectPhaser, func(c *TrackEffectConfig) { c.Phaser = &pro.PhaserParams{} }),
		fixed(TrackEffectMultiband, func(c *TrackEffectConfig) { c.Multiband = &pro.MultibandParams{} }),
		{Kind: TrackEffectDeesser, Deesser: &fx.DeesserParams{}},
		{Kind: TrackEffectTransient, Transient: &pro.TransientParams{}},
		{Kind: TrackEffectWidth, Width: &pro.WidthParams{}},
		fixed(TrackEffectConvolution, func(c *TrackEffectConfig) { c.Convolution = &ConvolutionInsertParams{} }),
		{Kind: TrackEffectTape},
	} {
		if n, _ := InsertSlotControls(c); n != 0 {
			t.Errorf("kind %d reports %d live controls", c.Kind, n)
		}
	}
	dyn := slotKindConfig("eq")
	dyn.DynamicEQ = new([4]pro.DynamicBand)
	if n, _ := InsertSlotControls(dyn); n != 0 {
		t.Errorf("a dynamic EQ reports %d live controls", n)
	}
}

// processorField reads the named setting of a configured stage directly from
// the processor's own parameter struct, written out here by hand so that a
// transposition in insertStage.get shows up.
func processorField(c *trackEffectChain, kind, setting string) float64 {
	st := &c.stages[0]
	switch kind + "." + setting {
	case "eq.frequency":
		return st.eqBand.FrequencyHz
	case "eq.q":
		return st.eqBand.Q
	case "eq.gain":
		return st.eqBand.GainDB
	case "drive.gain":
		return st.drive.Params().GainDB
	case "drive.tone":
		return st.drive.Params().ToneHz
	case "drive.mix":
		return st.drive.Params().Mix
	case "comp.threshold":
		return st.comp.Params().Threshold
	case "comp.ratio":
		return st.comp.Params().Ratio
	case "comp.attack":
		return st.comp.Params().AttackMs
	case "comp.release":
		return st.comp.Params().ReleaseMs
	case "comp.makeup":
		return st.comp.Params().MakeupDB
	case "comp.mix":
		return st.comp.Params().Mix
	case "ampcab.drive":
		return st.amp.Params().Drive
	case "ampcab.tone":
		return st.amp.Params().Tone
	case "ampcab.output":
		return st.amp.Params().Output
	case "chorus.rate":
		return st.chorus.Params().Rate
	case "chorus.depth":
		return st.chorus.Params().Depth
	case "chorus.spread":
		return st.chorus.Params().Spread
	case "chorus.mix":
		return st.chorus.Params().Mix
	case "delay.feedback":
		return st.delay.Params().Feedback
	case "delay.mix":
		return st.delay.Params().Mix
	case "delay.damp":
		return st.delay.Params().DampHz
	case "delay.width":
		return st.delay.Params().Width
	case "reverb.mix":
		return st.reverb.Params().Mix
	case "reverb.decay":
		return st.reverb.Params().DecaySec * 1000
	case "reverb.damp":
		return st.reverb.Params().DampHz
	case "reverb.size":
		return st.reverb.Params().Size
	case "reverb.predelay":
		return st.reverb.Params().PredelayMs
	case "reverb.highpass":
		return st.reverb.Params().HighpassHz
	}
	panic("no field for " + kind + "." + setting)
}

// Each slot control of each kind moves the named field of its processor's own
// parameters, to the value sent, and leaves every other setting of the stage
// where it was.
func TestInsertSlotControlsSetTheirNamedField(t *testing.T) {
	cases := 0
	for _, kind := range paramdefs.InsertKinds() {
		for i, control := range kind.Controls {
			chain, err := newTrackEffectChain(masterTestRate, []TrackEffectConfig{slotKindConfig(kind.Kind)})
			if err != nil {
				t.Fatal(err)
			}
			before := make([]float64, len(kind.Controls))
			for j, other := range kind.Controls {
				before[j] = processorField(chain, kind.Kind, other.Name)
			}
			target := control.Min + .37*(control.Max-control.Min)
			if err := chain.setSlot(0, i, float32(target), false); err != nil {
				t.Fatalf("%s.%s: %v", kind.Kind, control.Name, err)
			}
			for j, other := range kind.Controls {
				got := processorField(chain, kind.Kind, other.Name)
				want := before[j]
				if j == i {
					want = float64(float32(target))
				}
				if math.Abs(got-want) > 1e-9*math.Max(1, math.Abs(want)) {
					t.Errorf("setting %s.%s moved %s to %g, want %g", kind.Kind, control.Name, other.Name, got, want)
				}
			}
			cases++
		}
	}
	if cases != 3+3+6+3+4+4+6 {
		t.Fatalf("%d cases", cases)
	}
}

// A slot moves only the stage at its position: with two EQs on a track the
// second one (stage 2 of three) is addressable, and the first and the
// compressor between them do not move.
func TestInsertSlotSetsItsStage(t *testing.T) {
	tone := slotKindConfig("eq")
	tone.EQ.Type, tone.EQ.FrequencyHz = pro.HighShelf, 6000
	sweep := slotKindConfig("eq")
	sweep.EQ.Type, sweep.EQ.FrequencyHz = pro.Lowpass, 18000
	glue := slotKindConfig("comp")
	e := newSlotEngine(t, slotTrackConfig(1, []TrackEffectConfig{tone, glue, sweep}, 128))
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	e.Push(slotPoint(2, 0, 0, 400))
	compRenderBlocks(e, 200) // 0.53 s: far past the 5 ms glide
	chain := e.voices[0].chain
	if got := chain.stages[2].eqBand.FrequencyHz; got != 400 {
		t.Errorf("stage 2 frequency %g, want 400", got)
	}
	if got := chain.stages[0].eqBand.FrequencyHz; got != 6000 {
		t.Errorf("stage 0 moved to %g", got)
	}
	if got := chain.stages[1].comp.Params(); got != *glue.Comp {
		t.Errorf("the compressor moved: %+v", got)
	}
	if e.faulted {
		t.Fatal("engine faulted")
	}
	// A control the kind lacks, and a stage that is not there, fault.
	for _, c := range []cmd.Command{slotPoint(2, 4, 0, 1), slotPoint(4, 0, 0, 1), slotPoint(0, 3, 0, 1)} {
		f := newSlotEngine(t, slotTrackConfig(1, []TrackEffectConfig{tone, glue, sweep}, 128))
		f.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
		c.Tick = 0
		f.Push(c)
		compRenderBlocks(f, 2)
		if !f.faulted {
			t.Errorf("command %+v did not fault the engine", c)
		}
	}
}

// A full-range step of each control, through the slot, gives the same samples
// as the stage's own setter called at the same sample: the slot adds no glide
// and removes none. So it clicks exactly as much as the stage's own by-kind
// control does, for every kind and every control.
func TestInsertSlotStepIsTheStagesOwnStep(t *testing.T) {
	const frames, stepAt = 12000, 4000
	l, r := slotNoise(frames)
	cases := 0
	for _, kind := range paramdefs.InsertKinds() {
		for i, control := range kind.Controls {
			for _, to := range []float64{inside(control.Min, true), inside(control.Max, false)} {
				name := fmt.Sprintf("%s.%s to %g", kind.Kind, control.Name, to)
				slot, err1 := newTrackEffectChain(masterTestRate, []TrackEffectConfig{slotKindConfig(kind.Kind)})
				direct, err2 := newTrackEffectChain(masterTestRate, []TrackEffectConfig{slotKindConfig(kind.Kind)})
				if err1 != nil || err2 != nil {
					t.Fatal(err1, err2)
				}
				// The direct chain's own setter, written out per kind.
				stage := direct.insertStageNow(0)
				stage.set(i, to)
				var outSlot, outDirect []float32
				for n := 0; n < frames; n++ {
					if n == stepAt {
						if err := slot.setSlot(0, i, float32(to), false); err != nil {
							t.Fatalf("%s: %v", name, err)
						}
						stage.set(i, float64(float32(to)))
						if err := applyDirect(direct, &stage); err != nil {
							t.Fatalf("%s: %v", name, err)
						}
					}
					a, _ := slot.Process(l[n], r[n])
					b, _ := direct.Process(l[n], r[n])
					outSlot, outDirect = append(outSlot, a), append(outDirect, b)
				}
				for n := range outSlot {
					if outSlot[n] != outDirect[n] {
						t.Fatalf("%s: the slot and the stage's own setter differ at frame %d: %g and %g", name, n, outSlot[n], outDirect[n])
					}
				}
				cases++
			}
		}
	}
	if cases != 2*(3+3+6+3+4+4+6) {
		t.Fatalf("%d cases", cases)
	}
}

// inside rounds an edge of a range to the nearest float32 that is still inside
// it: a control travels as a float32, and one that rounded out of the range
// would be refused by the processor's float64 check.
func inside(edge float64, lower bool) float64 {
	f := float32(edge)
	for lower && float64(f) < edge {
		f = math.Nextafter32(f, float32(math.Inf(1)))
	}
	for !lower && float64(f) > edge {
		f = math.Nextafter32(f, float32(math.Inf(-1)))
	}
	return float64(f)
}

// applyDirect calls the stage's processor directly, the way the by-kind rows
// and the processors' own tests do, without the slot path.
func applyDirect(c *trackEffectChain, s *insertStage) error {
	st := &c.stages[0]
	switch s.kind {
	case TrackEffectEQ:
		st.eqBand = s.band
		return st.eq.SetBand(0, s.band)
	case TrackEffectDrive:
		return st.drive.SetParams(s.drive)
	case TrackEffectComp:
		return st.comp.SetParams(s.comp)
	case TrackEffectAmpCab:
		return st.amp.SetParams(s.amp)
	case TrackEffectChorus:
		return st.chorus.SetParams(s.chorus)
	case TrackEffectDelay:
		return st.delay.SetParams(s.delay)
	case TrackEffectReverb:
		return st.reverb.SetParams(s.reverb)
	}
	return fmt.Errorf("kind %d", s.kind)
}

// insertSlotLaneDigest is the SHA-256 of the 32,768 frames the test below
// renders, as float32 bits of both channels. It is computed on amd64; the same
// arithmetic must give the same digest on arm64 (run this test on a Mac).
const insertSlotLaneDigest = "49e2aa9b80a56014bbc3c330063ab13086c7a23904349701772a5b5c7718cdc5"

// A slot lane renders to one SHA-256 at every block size.
func TestInsertSlotBlockSizeIndependent(t *testing.T) {
	tone := slotKindConfig("eq")
	sweep := slotKindConfig("eq")
	sweep.EQ.Type, sweep.EQ.FrequencyHz = pro.Lowpass, 18000
	glue := slotKindConfig("comp")
	lane := []cmd.Command{slotPoint(2, 0, 0, 400), slotPoint(1, 0, 480, -24), slotPoint(2, 0, 960, 9000), slotPoint(1, 5, 1500, .3)}
	var want [32]byte
	for _, block := range []int{32, 128, 1024, 4096} {
		e := newSlotEngine(t, slotTrackConfig(1, []TrackEffectConfig{tone, glue, sweep, slotKindConfig("comp")}, block, lane...))
		e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
		h := sha256.New()
		l, r := make([]float32, block), make([]float32, block)
		for rendered := 0; rendered < 32768; rendered += block {
			e.Render(l, r)
			for i := range l {
				fmt.Fprintf(h, "%08x%08x", math.Float32bits(l[i]), math.Float32bits(r[i]))
			}
		}
		if e.faulted {
			t.Fatalf("block %d: engine faulted", block)
		}
		var sum [32]byte
		copy(sum[:], h.Sum(nil))
		if block == 32 {
			want = sum
			t.Logf("digest %x", sum)
			if got := fmt.Sprintf("%x", sum); got != insertSlotLaneDigest {
				t.Errorf("the slot lane renders to %s, pinned %s: an output that was pinned changed", got, insertSlotLaneDigest)
			}
		} else if sum != want {
			t.Errorf("block %d renders to %x, block 32 to %x", block, sum, want)
		}
	}
}

// A step of a slot at tick 960 first changes the output on the frame where a
// track-gain step at that tick does: the latency of the control path is the
// engine's own.
func TestInsertSlotLandsOnTheFrame(t *testing.T) {
	first := func(chain []TrackEffectConfig, point ...cmd.Command) int {
		base := newSlotEngine(t, slotTrackConfig(1, chain, 128))
		moved := newSlotEngine(t, slotTrackConfig(1, chain, 128, point...))
		for _, e := range []*Engine{base, moved} {
			e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
		}
		var a, b, c, d [128]float32
		for block := 0; block < 400; block++ {
			base.Render(a[:], b[:])
			moved.Render(c[:], d[:])
			for i := range a {
				if a[i] != c[i] {
					return block*128 + i
				}
			}
		}
		return -1
	}
	chain := []TrackEffectConfig{slotKindConfig("eq"), slotKindConfig("eq")}
	viaSlot := first(chain, slotPoint(0, 2, 960, -12))
	viaGain := first(chain, cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamMixGain), Tick: 960, Arg0: math.Float32bits(-20)})
	if viaSlot < 0 || viaGain < 0 {
		t.Fatalf("no change seen: slot %d, gain %d", viaSlot, viaGain)
	}
	if viaSlot != viaGain {
		t.Errorf("the slot step lands on frame %d, the track gain step on frame %d", viaSlot, viaGain)
	}
}

// What the engine accepts at load, for lanes, scene settings and macros.
func TestInsertSlotLoadRules(t *testing.T) {
	chain := []TrackEffectConfig{slotKindConfig("eq"), slotKindConfig("eq"), slotKindConfig("comp"), slotKindConfig("comp")}
	ok := func(cfg Config, what string) {
		t.Helper()
		if _, err := New(cfg); err != nil {
			t.Errorf("%s was refused: %v", what, err)
		}
	}
	refused := func(cfg Config, what string) {
		t.Helper()
		if _, err := New(cfg); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}
	scene := func(stage, control int, v float32) Config {
		id, _ := InsertSlotParam(stage, control)
		cfg := slotTrackConfig(1, chain, 128)
		cfg.Schedule, cfg.Clips, cfg.Assets = nil, nil, nil // a song schedule replaces the clip schedule
		cfg.Track[0].Kind = VoiceAcid
		cfg.Scenes = []Scene{{Settings: []SceneSetting{{Track: 0, ID: id, Value: v}}}}
		cfg.Song = []SongEntry{{Scene: 0, Bars: 1}}
		return cfg
	}
	macro := func(stage, control int, lo, hi float32) Config {
		id, _ := InsertSlotParam(stage, control)
		cfg := slotTrackConfig(1, chain, 128)
		cfg.MacroMappings = []MacroMapping{{Macro: 0, Track: 0, Param: uint16(id), Min: lo, Max: hi}}
		return cfg
	}
	ok(slotTrackConfig(1, chain, 128, slotPoint(0, 0, 0, 500)), "a lane on stage 0")
	ok(slotTrackConfig(1, chain, 128, slotPoint(2, 5, 0, .5)), "a lane on the compressor's mix")
	refused(slotTrackConfig(1, chain, 128, slotPoint(4, 0, 0, 500)), "a lane on a stage that is not there")
	refused(slotTrackConfig(1, chain, 128, slotPoint(0, 3, 0, 1)), "a lane on a control the EQ lacks")
	refused(slotTrackConfig(1, chain, 128, slotPoint(0, 0, 0, 20000)), "a lane value above the EQ's range")
	refused(slotTrackConfig(1, chain, 128, slotPoint(2, 1, 0, 0.5)), "a lane value below the compressor's ratio range")
	refused(slotTrackConfig(1, nil, 128, slotPoint(0, 0, 0, 500)), "a lane on a track with no inserts")
	ok(scene(2, 0, -26), "a scene setting on the compressor")
	refused(scene(2, 0, 3), "a scene setting above the threshold range")
	ok(macro(0, 0, 100, 2000), "a macro on the EQ's frequency")
	refused(macro(0, 0, 100, 25000), "a macro whose top is outside the EQ's range")
	refused(macro(0, 3, 100, 200), "a macro on a control the EQ lacks")
	// A slot id for a control that has an older row is refused, naming the row.
	single := []TrackEffectConfig{slotKindConfig("eq"), slotKindConfig("comp")}
	for what, cfg := range map[string]Config{
		"lane":  slotTrackConfig(1, single, 128, slotPoint(0, 0, 0, 500)),
		"scene": func() Config { c := scene(0, 0, 500); c.Track[0].InsertChain = single; return c }(),
		"macro": func() Config { c := macro(1, 0, -30, -10); c.Track[0].InsertChain = single; return c }(),
	} {
		_, err := New(cfg)
		if err == nil || !strings.Contains(err.Error(), "older row, track.") {
			t.Errorf("a %s on the slot of a control with an older row: %v", what, err)
		}
	}
	// The compressor's mix has no older row, so its slot is accepted on a lone compressor.
	ok(slotTrackConfig(1, single, 128, slotPoint(1, 5, 0, .5)), "a lane on the lone compressor's mix")
	// A value outside the range is refused with the setting, the value, the unit and the range.
	if _, err := New(slotTrackConfig(1, chain, 128, slotPoint(0, 0, 0, 20000))); err == nil || !strings.Contains(err.Error(), "eq.frequency = 20000Hz is outside 10Hz to 19845Hz") {
		t.Errorf("the refusal of 20 kHz: %v", err)
	}
	// A route to a slot is not supported.
	id, _ := InsertSlotParam(0, 0)
	if RouteSupported(id) {
		t.Error("a modulator route may target an insert slot")
	}
}

// The preview validator checks a value with the stage's own Validate, refuses a
// stage or control that is not there, and refuses a preview of automatic
// makeup that nothing could put back, while the score may write it.
func TestInsertSlotPreviewValidator(t *testing.T) {
	auto := slotKindConfig("comp")
	auto.Comp.MakeupAuto = true
	cfg := slotTrackConfig(1, []TrackEffectConfig{slotKindConfig("eq"), slotKindConfig("eq"), auto, slotKindConfig("comp")}, 128)
	validators, err := PrepareParamValidators(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	v := validators[0]
	e := newSlotEngine(t, cfg)
	live := e.PreviewParamValidator(0)
	for name, v := range map[string]PreviewParamValidator{"prepared": v, "engine": live} {
		id := func(stage, control int) kernel.ParamID { x, _ := InsertSlotParam(stage, control); return x }
		if err := v.Validate(id(0, 0), 500); err != nil {
			t.Errorf("%s: a good frequency was refused: %v", name, err)
		}
		if err := v.Validate(id(0, 0), 25000); err == nil {
			t.Errorf("%s: a frequency above the range was accepted", name)
		}
		if err := v.Validate(id(0, 3), 1); err == nil {
			t.Errorf("%s: a control the EQ lacks was accepted", name)
		}
		if err := v.Validate(id(5, 0), 1); err == nil {
			t.Errorf("%s: a stage that is not there was accepted", name)
		}
		if err := v.Validate(id(2, 4), 3); err == nil {
			t.Errorf("%s: a preview of automatic makeup was accepted", name)
		}
		if err := v.ValidateAuthored(id(2, 4), 3); err != nil {
			t.Errorf("%s: the score's own makeup was refused: %v", name, err)
		}
		if err := v.Validate(id(2, 0), -20); err != nil {
			t.Errorf("%s: a threshold preview was refused: %v", name, err)
		}
	}
	// A lone EQ and a lone compressor: the slot ids of controls with an older row are refused.
	lone := slotTrackConfig(1, []TrackEffectConfig{slotKindConfig("eq"), slotKindConfig("comp")}, 128)
	loneValidators, err := PrepareParamValidators(&lone)
	if err != nil {
		t.Fatal(err)
	}
	lv := loneValidators[0]
	for _, tc := range []struct {
		stage, control int
		row            string
	}{{0, 0, "track.eq.frequency"}, {0, 2, "track.eq.gain"}, {1, 0, "track.comp.threshold"}, {1, 4, "track.comp.gain"}} {
		id, _ := InsertSlotParam(tc.stage, tc.control)
		// Validate gives a fixed error (it runs on the render thread); the sentence
		// that names the row is built on the control thread.
		if err := lv.Validate(id, 1); err != errInsertOlderRow {
			t.Errorf("slot s%d.c%d of a lone stage: %v, want the fixed older-row error", tc.stage, tc.control, err)
		}
		if got := lv.InsertSlotRefusal(id, 1, "x"); !strings.Contains(got, tc.row) {
			t.Errorf("slot s%d.c%d of a lone stage: sentence %q does not name %s", tc.stage, tc.control, got, tc.row)
		}
		if err := lv.ValidateAuthored(id, 1); err == nil {
			t.Errorf("slot s%d.c%d of a lone stage was accepted as authored", tc.stage, tc.control)
		}
	}
	mixID, _ := InsertSlotParam(1, 5)
	if err := lv.Validate(mixID, .5); err != nil {
		t.Errorf("the lone compressor's mix has no older row and was refused: %v", err)
	}
	// A refused value gets a sentence with the setting, the value, the unit and the range.
	twoEQ := slotTrackConfig(1, []TrackEffectConfig{slotKindConfig("eq"), slotKindConfig("eq")}, 128)
	twoValidators, _ := PrepareParamValidators(&twoEQ)
	tv := twoValidators[0]
	freq, _ := InsertSlotParam(1, 0)
	if err := tv.Validate(freq, 30000); err == nil {
		t.Error("30 kHz was accepted")
	}
	if got, want := tv.InsertSlotRefusal(freq, 30000, "sweep"), "sweep.frequency = 30000Hz is outside 10Hz to 19845Hz"; got != want {
		t.Errorf("sentence %q, want %q", got, want)
	}
	if got := tv.InsertSlotRefusal(freq, 500, "sweep"); got != "" {
		t.Errorf("an accepted value has the sentence %q", got)
	}
	bare := PreviewParamValidator{}
	id, _ := InsertSlotParam(0, 0)
	if err := bare.Validate(id, 500); err == nil {
		t.Error("a validator with no stages accepted a slot")
	}
}

// slotState is the state of every stage of the track, for the restore tests.
func slotState(c *trackEffectChain) string {
	if c == nil {
		return ""
	}
	var s string
	for i := 0; i < c.count; i++ {
		s += fmt.Sprintf("%+v", c.insertStageNow(i))
	}
	return roundNumbers(s)
}

// A lane or a scene setting on any control of any kind is put back by a song
// start and a loop restart, to the state a fresh engine has, with the stage
// two places down a chain of other effects.
func TestEveryInsertSlotRestoresLikeAFreshEngine(t *testing.T) {
	cases := 0
	for _, kind := range paramdefs.InsertKinds() {
		for i, control := range kind.Controls {
			for _, variant := range []string{"lane", "scene"} {
				t.Run(fmt.Sprintf("%s.%s/%s", kind.Kind, control.Name, variant), func(t *testing.T) {
					// The stage under test is the third of three; the first is of its kind
					// too, so no older row also moves it.
					other := slotKindConfig("drive")
					if kind.Kind == "drive" {
						other = slotKindConfig("eq")
					}
					chain := []TrackEffectConfig{slotKindConfig(kind.Kind), other, slotKindConfig(kind.Kind)}
					value := float32(control.Min + .31*(control.Max-control.Min))
					id, _ := InsertSlotParam(2, i)
					cfg := slotTrackConfig(1, chain, 128)
					if variant == "lane" {
						cfg.Automation = []cmd.Command{slotPoint(2, i, 0, value)}
					} else {
						// A song schedule replaces the clip schedule.
						cfg.Schedule, cfg.Clips, cfg.Assets = nil, nil, nil
						cfg.Track[0].Kind = VoiceAcid
						cfg.Scenes = []Scene{{Settings: []SceneSetting{{Track: 0, ID: id, Value: value}}}}
						cfg.Song = []SongEntry{{Scene: 0, Bars: 1}}
					}
					fresh := newSlotEngine(t, cfg)
					want := slotState(fresh.voices[0].chain)
					e := newSlotEngine(t, cfg)
					e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
					compRenderBlocks(e, 8)
					if slotState(e.voices[0].chain) == want {
						t.Fatal("the control never moved")
					}
					if !e.restoreSceneDefaults() {
						t.Fatal("restoreSceneDefaults failed")
					}
					if got := slotState(e.voices[0].chain); got != want {
						t.Fatalf("a song start left\n got %.500s\nwant %.500s", got, want)
					}
					// A loop restart returns what a lane moves; a scene's setting holds, by design.
					if variant == "lane" {
						e.Push(slotPoint(2, i, 0, value))
						compRenderBlocks(e, 2)
						if slotState(e.voices[0].chain) == want {
							t.Fatal("the control did not move again")
						}
						if !e.restartAutomationLanes() {
							t.Fatal("restartAutomationLanes failed")
						}
						if got := slotState(e.voices[0].chain); got != want {
							t.Fatalf("a loop restart left\n got %.500s\nwant %.500s", got, want)
						}
					}
					if e.faulted {
						t.Fatal("engine faulted")
					}
				})
				cases++
			}
		}
	}
	if cases != 2*(3+3+6+3+4+4+6) {
		t.Fatalf("%d cases", cases)
	}
}

// A compressor's makeup written as automatic is put back as automatic through
// the slot, like through the by-kind row (the lesson of the make-up gain).
func TestInsertSlotMakeupReturnsToAutomatic(t *testing.T) {
	auto := slotKindConfig("comp")
	auto.Comp.MakeupAuto = true
	cfg := slotTrackConfig(1, []TrackEffectConfig{slotKindConfig("eq"), auto, slotKindConfig("comp")}, 128, slotPoint(1, 4, 0, 6))
	e := newSlotEngine(t, cfg)
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	compRenderBlocks(e, 4)
	if p := e.voices[0].chain.stages[1].comp.Params(); p.MakeupAuto || p.MakeupDB != 6 {
		t.Fatalf("the lane left makeup %+v", p)
	}
	if !e.restartAutomationLanes() {
		t.Fatal("restartAutomationLanes failed")
	}
	if p := e.voices[0].chain.stages[1].comp.Params(); !p.MakeupAuto {
		t.Fatalf("a loop restart left makeup %+v, want automatic", p)
	}
	e.Push(slotPoint(1, 4, 0, 6))
	compRenderBlocks(e, 2)
	if !e.restoreSceneDefaults() {
		t.Fatal("restoreSceneDefaults failed")
	}
	if p := e.voices[0].chain.stages[1].comp.Params(); !p.MakeupAuto {
		t.Fatalf("a song start left makeup %+v, want automatic", p)
	}
}

// The by-kind row and the slot of one control are one control: at run time
// either id moves the same stage to the same state, a raw value saved under
// either id is kept once, under the by-kind id, and every admission point
// (preview, lane, scene setting, macro) refuses the slot id and names the
// by-kind row.
func TestInsertSlotAndByKindRowAreOneControl(t *testing.T) {
	type pair struct {
		legacy    kernel.ParamID
		control   int
		value     float32
		stageKind string
	}
	for _, p := range []pair{
		{kernel.ParamTrackCompThreshold, 0, -33, "comp"}, {kernel.ParamTrackCompRelease, 3, 330, "comp"}, {kernel.ParamTrackCompGain, 4, 4, "comp"},
		{kernel.ParamTrackEqGain, 2, -9, "eq"}, {kernel.ParamTrackDriveTone, 1, 4000, "drive"},
		{kernel.ParamAmpTone, 1, .8, "ampcab"}, {kernel.ParamChorusDepth, 1, 5, "chorus"},
	} {
		chain := []TrackEffectConfig{slotKindConfig(p.stageKind)}
		slotID, _ := InsertSlotParam(0, p.control)
		run := func(id kernel.ParamID) string {
			e := newSlotEngine(t, slotTrackConfig(1, chain, 128))
			e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
			e.Push(cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(id), Arg0: math.Float32bits(p.value)})
			compRenderBlocks(e, 20)
			return slotState(e.voices[0].chain)
		}
		if a, b := run(p.legacy), run(slotID); a != b {
			t.Errorf("%s: the by-kind id and the slot id leave different stages:\n%s\n%s", kernel.Params[p.legacy].Name, a, b)
		}
		saved := newSlotEngine(t, slotTrackConfig(1, chain, 128))
		if !saved.PushCommittedBatch([]cmd.Command{{Op: cmd.OpSetParam, Track: 0, Index: uint16(slotID), Arg0: math.Float32bits(p.value)}}) {
			t.Fatal("PushCommittedBatch refused")
		}
		if v, ok := saved.committedValue(0, p.legacy); !ok || v != p.value {
			t.Errorf("%s: a value saved under the slot id is not kept under the by-kind id (%g, %v)", kernel.Params[p.legacy].Name, v, ok)
		}
		if _, ok := saved.committedValue(0, slotID); ok {
			t.Errorf("%s: the value was also kept under the slot id", kernel.Params[p.legacy].Name)
		}
		// Every admission point refuses the slot id and names the by-kind row.
		cfg := slotTrackConfig(1, chain, 128)
		validators, _ := PrepareParamValidators(&cfg)
		if err := validators[0].Validate(slotID, p.value); err == nil {
			t.Errorf("preview of slot %d was accepted", slotID)
		}
		if got := validators[0].InsertSlotRefusal(slotID, p.value, "x"); !strings.Contains(got, kernel.Params[p.legacy].Name) {
			t.Errorf("sentence for slot %d: %q", slotID, got)
		}
		lane := slotTrackConfig(1, chain, 128, cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(slotID), Arg0: math.Float32bits(p.value)})
		if _, err := New(lane); err == nil || !strings.Contains(err.Error(), kernel.Params[p.legacy].Name) {
			t.Errorf("lane on slot %d: %v", slotID, err)
		}
	}
	// A second EQ has no by-kind row: its slot value is saved under the slot id.
	two := []TrackEffectConfig{slotKindConfig("eq"), slotKindConfig("eq")}
	saved := newSlotEngine(t, slotTrackConfig(1, two, 128))
	id, _ := InsertSlotParam(1, 0)
	saved.PushCommittedBatch([]cmd.Command{{Op: cmd.OpSetParam, Track: 0, Index: uint16(id), Arg0: math.Float32bits(700)}})
	if v, ok := saved.committedValue(0, id); !ok || v != 700 {
		t.Errorf("the second EQ's value was not saved under its slot id (%g, %v)", v, ok)
	}
	if _, ok := saved.committedValue(0, kernel.ParamTrackEqFrequency); ok {
		t.Error("the second EQ's value was saved under the by-kind EQ row")
	}
}

// A plain EQ next to a mid/side EQ is not "the only EQ": the resolver counts
// both, so the plain EQ has no older row and its slot is the address. The
// engine counts them the same way, in the validator, the load check and the
// saved-value key.
func TestInsertSlotCanonicalCountsMidSideEQsLikeTheResolver(t *testing.T) {
	plain := slotKindConfig("eq")
	side := midSideEQStage(pro.EQChannelSide, pro.Band{Enabled: true, Type: pro.Highpass, FrequencyHz: 200, Q: 0.7})
	chain := []TrackEffectConfig{plain, side}
	id, _ := InsertSlotParam(0, 0)
	cfg := slotTrackConfig(1, chain, 128)
	validators, err := PrepareParamValidators(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := validators[0].Validate(id, 500); err != nil {
		t.Errorf("the prepared validator refuses the plain EQ's slot beside a side EQ: %v", err)
	}
	e := newSlotEngine(t, slotTrackConfig(1, chain, 128, slotPoint(0, 0, 0, 500)))
	live := e.PreviewParamValidator(0)
	if err := live.Validate(id, 500); err != nil {
		t.Errorf("the engine's validator refuses it: %v", err)
	}
	if got := e.canonicalInsertParam(0, id); got != id {
		t.Errorf("a value for the slot is saved under %s, not under the slot", kernel.Params[got].Name)
	}
	// Without the side EQ the same slot belongs to the older row.
	alone := slotTrackConfig(1, []TrackEffectConfig{plain}, 128)
	aloneValidators, _ := PrepareParamValidators(&alone)
	if err := aloneValidators[0].Validate(id, 500); err == nil {
		t.Error("the lone EQ's slot was accepted")
	}
}
