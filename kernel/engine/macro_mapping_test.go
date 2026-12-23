package engine

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
)

func TestMappedMacrosFollowSmoothedValues(t *testing.T) {
	cfg := modConfig(t)
	cfg.Modulators, cfg.Routes = nil, nil
	cfg.MacroMappings = []MacroMapping{{Macro: 0, Track: 0, Param: uint16(kernel.ParamAcidCutoff), Min: 200, Max: 4000, Exponential: true}}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defineMacro(t, e, 0, 0)
	pushMacroCommand(t, e, cmd.Command{Op: cmd.OpPlay, Track: 255})
	renderMacroFrames(t, e, 1, 1)
	if got := e.voices[0].acidTarget.Cutoff; got != 200 {
		t.Fatalf("initial cutoff = %g", got)
	}
	setMacro(t, e, 0, 1, 256)
	renderMacroFrames(t, e, 128, 128)
	if got := e.voices[0].acidTarget.Cutoff; math.Abs(got-200*math.Pow(20, 127.0/256)) > 3 {
		t.Fatalf("mid-ramp exponential cutoff = %g", got)
	}
	renderMacroFrames(t, e, 256, 128)
	if got := e.voices[0].acidTarget.Cutoff; got != 4000 {
		t.Fatalf("final cutoff = %g", got)
	}
}

func TestMacroOppositeRangesStayInSync(t *testing.T) {
	cfg := modConfig(t)
	cfg.Modulators, cfg.Routes = nil, nil
	cfg.MacroMappings = []MacroMapping{
		{Macro: 0, Track: 0, Param: uint16(kernel.ParamAcidCutoff), Min: 3200, Max: 200, Exponential: true},
		{Macro: 0, Track: 0, Param: uint16(kernel.ParamAcidReso), Min: .2, Max: .8},
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defineMacro(t, e, 0, 0)
	pushMacroCommand(t, e, cmd.Command{Op: cmd.OpPlay, Track: 255})
	check := func(cutoff, reso float64) {
		t.Helper()
		v := e.voices[0].acidTarget
		if math.Abs(v.Cutoff-cutoff) > 3 || math.Abs(v.Resonance-reso) > 0.001 {
			t.Fatalf("cutoff %g, resonance %g, want %g and %g", v.Cutoff, v.Resonance, cutoff, reso)
		}
	}
	renderMacroFrames(t, e, 1, 1)
	check(3200, .2)
	setMacro(t, e, 0, 1, 256)
	renderMacroFrames(t, e, 128, 128)
	check(3200*math.Pow(1.0/16, 127.0/256), .2+.6*127/256)
	renderMacroFrames(t, e, 256, 128)
	check(200, .8)
}
