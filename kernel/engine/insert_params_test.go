//go:build !tinygo

package engine

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx"
)

// compTrackConfig plays seconds of a constant signal (0.25 on both channels,
// -12 dBFS) through one track whose insert chain holds one compressor. The
// constant signal puts the compressor in a steady state, so its gain reduction
// at a threshold has a closed form: with a 4:1 ratio and a 6 dB knee, a level
// 8 dB over the threshold reduces by 6 dB, and 18 dB over by 13.5 dB.
func compTrackConfig(seconds float64, comp fx.CompParams, automation ...cmd.Command) Config {
	n := int(masterTestRate * seconds)
	l, r := make([]float32, n), make([]float32, n)
	for i := range l {
		l[i], r[i] = 0.25, 0.25
	}
	cfg := Config{SampleRate: masterTestRate, MaxBlock: 128, Tracks: 1, MaxVoices: 4, BPMMilli: 120000}
	cfg.Track[0] = TrackConfig{Kind: VoiceAudio, InsertChain: []TrackEffectConfig{{Kind: TrackEffectComp, Comp: &comp}}}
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

// steadyComp is a compressor with a fixed makeup of 0 dB, so the output level
// shows the gain reduction directly.
func steadyComp(threshold float64) fx.CompParams {
	p := fx.DefaultCompParams()
	p.Threshold, p.MakeupAuto, p.MakeupDB = threshold, false, 0
	return p
}

func compParamPoint(id kernel.ParamID, tick int64, value float32) cmd.Command {
	return cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(id), Tick: tick, Arg0: math.Float32bits(value)}
}

func compRenderBlocks(e *Engine, blocks int) {
	var l, r [128]float32
	for range blocks {
		e.Render(l[:], r[:])
	}
}

// compSteadyReduction is the gain reduction in dB of a 4:1 compressor with a 6
// dB knee on a -12 dBFS constant, for a threshold in dB.
func compSteadyReduction(threshold float64) float64 {
	over := -12 - threshold
	const slope, knee = 0.75, 6.0
	switch {
	case over <= -knee/2:
		return 0
	case over >= knee/2:
		return over * slope
	}
	x := over + knee/2
	return slope * x * x / (2 * knee)
}

// A lane on a track compressor's threshold from 0 dB to -30 dB, one step a
// bar, raises the gain reduction bar by bar, to the closed-form value of each
// threshold.
func TestTrackCompThresholdLaneRaisesGainReductionBarByBar(t *testing.T) {
	const barTicks = 3840 // 120 BPM: a bar is two seconds
	thresholds := []float32{0, -10, -20, -30}
	var lane []cmd.Command
	for bar, v := range thresholds {
		lane = append(lane, compParamPoint(kernel.ParamTrackCompThreshold, int64(bar)*barTicks, v))
	}
	e, err := New(compTrackConfig(8, steadyComp(-18), lane...))
	if err != nil {
		t.Fatal(err)
	}
	comp := e.voices[0].chain.compStage()
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	blocksPerBar := masterTestRate * 2 / 128
	prev := -1.0
	for bar, v := range thresholds {
		compRenderBlocks(e, blocksPerBar-8) // ends 21 ms before the next bar
		got, want := comp.GainReductionDB(), compSteadyReduction(float64(v))
		if math.Abs(got-want) > 0.05 {
			t.Errorf("bar %d at %g dB: gain reduction %.3f dB, want %.3f", bar+1, v, got, want)
		}
		if got <= prev {
			t.Errorf("bar %d: gain reduction %.3f dB did not rise above bar %d at %.3f dB", bar+1, got, bar, prev)
		}
		prev = got
		compRenderBlocks(e, 8)
	}
	if e.faulted {
		t.Fatal("engine faulted")
	}
}

// Every live compressor control reaches its field of the one compressor and
// leaves the others alone; the gain control turns automatic makeup off.
func TestTrackCompControlsSetOneField(t *testing.T) {
	e, err := New(compTrackConfig(1, fx.DefaultCompParams()))
	if err != nil {
		t.Fatal(err)
	}
	comp := e.voices[0].chain.compStage()
	base := comp.Params()
	if !base.MakeupAuto {
		t.Fatal("the fixture should start with automatic makeup")
	}
	for _, tc := range []struct {
		id    kernel.ParamID
		value float32
		get   func(fx.CompParams) float64
	}{
		{kernel.ParamTrackCompThreshold, -27, func(p fx.CompParams) float64 { return p.Threshold }},
		{kernel.ParamTrackCompRatio, 7, func(p fx.CompParams) float64 { return p.Ratio }},
		{kernel.ParamTrackCompAttack, 33, func(p fx.CompParams) float64 { return p.AttackMs }},
		{kernel.ParamTrackCompRelease, 410, func(p fx.CompParams) float64 { return p.ReleaseMs }},
		{kernel.ParamTrackCompGain, 5, func(p fx.CompParams) float64 { return p.MakeupDB }},
	} {
		e.Push(cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(tc.id), Arg0: math.Float32bits(tc.value)})
		compRenderBlocks(e, 1)
		got := comp.Params()
		if tc.get(got) != float64(tc.value) {
			t.Errorf("%s = %g, want %g", kernel.Params[tc.id].Name, tc.get(got), tc.value)
		}
		if tc.id == kernel.ParamTrackCompGain && got.MakeupAuto {
			t.Error("a makeup gain left automatic makeup on")
		}
	}
	final := comp.Params()
	if final.Knee != base.Knee || final.Mix != base.Mix || final.Detect != base.Detect {
		t.Errorf("a control moved a field it does not own: %+v from %+v", final, base)
	}
	if e.faulted {
		t.Fatal("engine faulted")
	}
}

// A loop restarts at the authored threshold: a lane has moved it, and both the
// restore a song start runs and a loop wrap's lane restart bring it back.
func TestTrackCompRestoresAuthoredThresholdAtSongStartAndLoop(t *testing.T) {
	cfg := compTrackConfig(1, steadyComp(-6), compParamPoint(kernel.ParamTrackCompThreshold, 0, -30))
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	comp := e.voices[0].chain.compStage()
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	compRenderBlocks(e, 4)
	if got := comp.Params().Threshold; got != -30 {
		t.Fatalf("the lane left the threshold at %g, want -30", got)
	}
	if !e.restoreSceneDefaults() {
		t.Fatal("restoreSceneDefaults failed")
	}
	if got := comp.Params().Threshold; got != -6 {
		t.Fatalf("a song start restored threshold %g, want the authored -6", got)
	}
	e.Push(compParamPoint(kernel.ParamTrackCompThreshold, 0, -25))
	compRenderBlocks(e, 1)
	if got := comp.Params().Threshold; got != -25 {
		t.Fatalf("setup: threshold %g, want -25", got)
	}
	if !e.restartAutomationLanes() {
		t.Fatal("restartAutomationLanes failed")
	}
	if got := comp.Params().Threshold; got != -6 {
		t.Fatalf("a loop restart left the threshold at %g, want the authored -6", got)
	}
}

// A loop wrap during playback: the threshold falls to -30 dB at 0.5 s, the song
// ends at 1.5 s and starts again, and the second pass opens at the authored
// threshold (no gain reduction at -6 dB on a -12 dBFS signal) before the lane
// moves it again.
func TestTrackCompThresholdLaneRestartsOnSongLoop(t *testing.T) {
	fast := steadyComp(-6)
	fast.ReleaseMs = 10 // the reduction lets go within 50 ms, so only a held threshold keeps it
	// The lane has no point before 0.5 s, so the authored threshold is the
	// only thing that can bring the control back at the wrap.
	cfg := compTrackConfig(1.5, fast, compParamPoint(kernel.ParamTrackCompThreshold, 960, -30))
	cfg.LoopSong = true
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	comp := e.voices[0].chain.compStage()
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	block := func(seconds float64) { compRenderBlocks(e, int(seconds*masterTestRate/128)) }
	block(0.45)
	if got := comp.GainReductionDB(); got > 0.01 {
		t.Fatalf("before the lane moves: reduction %.3f dB, want 0", got)
	}
	block(0.9) // 1.35 s: the lane has held -30 dB for 0.85 s
	if got, want := comp.GainReductionDB(), compSteadyReduction(-30); math.Abs(got-want) > 0.1 {
		t.Fatalf("late in the first pass: reduction %.3f dB, want %.3f", got, want)
	}
	block(0.3) // 1.65 s: the loop wrapped at 1.5 s; 0.15 s into the second pass
	if got := comp.Params().Threshold; got != -6 {
		t.Fatalf("early in the second pass the threshold is %g, want the authored -6 until the lane moves it", got)
	}
	if got := comp.GainReductionDB(); got > 0.5 {
		t.Fatalf("early in the second pass: reduction %.3f dB, still carrying the lane's -30 dB value", got)
	}
	block(0.9) // 2.55 s: the lane moved it again
	if got := comp.Params().Threshold; got != -30 {
		t.Fatalf("late in the second pass the threshold is %g, want -30", got)
	}
}

// A compressor whose makeup is automatic returns to automatic makeup at a loop
// restart, after a lane on the gain control moved it.
func TestTrackCompGainLaneReturnsToAutomaticMakeup(t *testing.T) {
	comp := fx.DefaultCompParams() // automatic makeup
	e, err := New(compTrackConfig(1, comp, compParamPoint(kernel.ParamTrackCompGain, 0, 6)))
	if err != nil {
		t.Fatal(err)
	}
	stage := e.voices[0].chain.compStage()
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	compRenderBlocks(e, 4)
	if got := stage.Params(); got.MakeupAuto || got.MakeupDB != 6 {
		t.Fatalf("the lane left makeup %+v, want 6 dB fixed", got)
	}
	if !e.restartAutomationLanes() {
		t.Fatal("restartAutomationLanes failed")
	}
	if got := stage.Params(); !got.MakeupAuto {
		t.Fatalf("a loop restart left makeup %+v, want automatic", got)
	}
}

// Two compressors on one track, a track without one, and a track named by a
// lane that does not exist have no live compressor control: the engine
// refuses the lane, the scene setting and the macro mapping at load.
func TestTrackCompControlsRequireExactlyOneCompressor(t *testing.T) {
	comp := fx.DefaultCompParams()
	two := compTrackConfig(1, comp)
	two.Track[0].InsertChain = append(two.Track[0].InsertChain, TrackEffectConfig{Kind: TrackEffectComp, Comp: &comp})
	none := compTrackConfig(1, comp)
	none.Track[0].InsertChain = nil
	point := compParamPoint(kernel.ParamTrackCompThreshold, 0, -20)
	for name, base := range map[string]Config{"two compressors": two, "no compressor": none} {
		lane := base
		lane.Automation = []cmd.Command{point}
		if _, err := New(lane); err == nil {
			t.Errorf("%s: a lane was accepted", name)
		}
		scene := base
		scene.Scenes = []Scene{{Settings: []SceneSetting{{Track: 0, ID: kernel.ParamTrackCompThreshold, Value: -20}}}}
		if _, err := New(scene); err == nil {
			t.Errorf("%s: a scene setting was accepted", name)
		}
		validators, err := PrepareParamValidators(&base)
		if err != nil {
			t.Fatal(err)
		}
		if err := validators[0].Validate(kernel.ParamTrackCompThreshold, -20); err == nil {
			t.Errorf("%s: a preview was accepted", name)
		}
	}
	one := compTrackConfig(1, comp)
	validators, err := PrepareParamValidators(&one)
	if err != nil {
		t.Fatal(err)
	}
	if err := validators[0].Validate(kernel.ParamTrackCompThreshold, -20); err != nil {
		t.Errorf("a preview for one compressor was refused: %v", err)
	}
	if err := validators[0].Validate(kernel.ParamTrackCompThreshold, 3); err == nil {
		t.Error("a threshold of +3 dB was accepted")
	}
	// The engine's own validator for a built track agrees.
	e, err := New(one)
	if err != nil {
		t.Fatal(err)
	}
	if v := e.PreviewParamValidator(0); v.Validate(kernel.ParamTrackCompRatio, 8) != nil {
		t.Error("PreviewParamValidator refused a ratio for a track with one compressor")
	}
}

// A mapped macro and a route use the one-compressor rule too: a macro maps
// onto the control only with exactly one compressor, and a route to it is not
// supported at all.
func TestTrackCompMacroAndRouteRules(t *testing.T) {
	if RouteSupported(kernel.ParamTrackCompThreshold) {
		t.Error("a route may target a track compressor control")
	}
	comp := fx.DefaultCompParams()
	mapping := MacroMapping{Macro: 0, Track: 0, Param: uint16(kernel.ParamTrackCompThreshold), Min: -30, Max: -6}
	one := compTrackConfig(1, comp)
	one.MacroMappings = []MacroMapping{mapping}
	if _, err := New(one); err != nil {
		t.Errorf("a macro mapping onto one compressor was refused: %v", err)
	}
	none := compTrackConfig(1, comp)
	none.Track[0].InsertChain = nil
	none.MacroMappings = []MacroMapping{mapping}
	if _, err := New(none); err == nil {
		t.Error("a macro mapping onto a track without a compressor was accepted")
	}
}

// A mapped macro moves the compressor's threshold across its mapped range, on
// the track that holds the compressor.
func TestTrackCompMacroMovesTheThreshold(t *testing.T) {
	cfg := compTrackConfig(6, steadyComp(-6))
	cfg.MacroMappings = []MacroMapping{{Macro: 0, Track: 0, Param: uint16(kernel.ParamTrackCompThreshold), Min: -30, Max: -6}}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	comp := e.voices[0].chain.compStage()
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	for _, tc := range []struct {
		macro float32
		want  float64
	}{{1, -6}, {0, -30}, {0.5, -18}} {
		pushMacroCommand(t, e, cmd.Command{Op: cmd.OpSetMacro, Track: 255, Index: 0, Arg0: math.Float32bits(tc.macro)})
		compRenderBlocks(e, 400)
		if got := comp.Params().Threshold; math.Abs(got-tc.want) > 0.01 {
			t.Errorf("macro at %g: threshold %g, want %g", tc.macro, got, tc.want)
		}
	}
	if e.faulted {
		t.Fatal("engine faulted")
	}
}

// A 30 dB threshold step through the track control does not click more than the
// same step through the by-kind music compressor's control. The signal is a
// constant, so any jump between neighbouring samples is the gain moving; the
// attack is 0.1 ms, so the gain follows the threshold as fast as the
// compressor's 5 ms smoothing of the threshold lets it. The figure is the
// largest jump as a share of the whole change in level across the step. A
// control that jumped to the new threshold at once would move most of the
// change in a few samples.
func TestTrackCompThresholdStepClicksNoMoreThanTheByKindControl(t *testing.T) {
	const stepBlock = 100
	comp := steadyComp(-5)
	comp.AttackMs = 0.1
	track := compTrackConfig(1, comp)
	music := compTrackConfig(1, comp)
	music.Track[0].InsertChain = nil
	music.CompMusic = &comp
	run := func(cfg Config, id kernel.ParamID, owner uint8) (share float64) {
		e, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
		var out []float32
		var l, r [128]float32
		for block := 0; block < 300; block++ {
			if block == stepBlock {
				// Threshold -5 dB leaves the -12 dBFS constant alone; -35 dB
				// reduces it by 8 dB or more: a 30 dB step of the threshold.
				e.Push(cmd.Command{Op: cmd.OpSetParam, Track: owner, Index: uint16(id), Arg0: math.Float32bits(-35)})
			}
			e.Render(l[:], r[:])
			out = append(out, l[:]...)
		}
		if e.faulted {
			t.Fatal("engine faulted")
		}
		from := (stepBlock - 1) * 128
		before, after := float64(out[from]), float64(out[len(out)-1])
		if before/after < 2 {
			t.Fatalf("the step moved the level only from %g to %g", before, after)
		}
		var worst float64
		for i := from; i < len(out)-1; i++ {
			worst = math.Max(worst, math.Abs(float64(out[i+1]-out[i])))
		}
		return worst / (before - after)
	}
	trackShare := run(track, kernel.ParamTrackCompThreshold, 0)
	musicShare := run(music, kernel.ParamFxCompThreshold, 0xff)
	t.Logf("largest jump as a share of the level change: track %.5f, by-kind %.5f", trackShare, musicShare)
	if trackShare > musicShare*1.001 {
		t.Fatalf("the track control clicks more than the by-kind control: %.5f against %.5f", trackShare, musicShare)
	}
	// With the smoothing the largest share is under 20%; a step with none puts
	// the whole change into the few samples the 0.1 ms attack takes.
	if trackShare > 0.25 {
		t.Fatalf("one sample carries %.2f%% of a 30 dB threshold step; the step is not smoothed", trackShare*100)
	}
}
