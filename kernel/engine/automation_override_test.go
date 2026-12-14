//go:build !tinygo && !wasm

package engine

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
)

func overridePanEngine(t *testing.T) *Engine {
	t.Helper()
	cfg := testConfig()
	cfg.Tracks = 1
	cfg.Automation = []cmd.Command{
		{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamMixPan), Arg0: math.Float32bits(-.6), Tick: 0},
		{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamMixPan), Arg0: math.Float32bits(.2), Tick: 240},
		{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamMixPan), Arg0: math.Float32bits(.6), Tick: 480},
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.meterRate = 0
	return e
}

func overrideRender(t *testing.T, e *Engine, frames int) {
	t.Helper()
	var left, right [128]float32
	for frames > 0 {
		n := min(frames, 128)
		e.Render(left[:n], right[:n])
		frames -= n
	}
}

func overrideSeek(t *testing.T, e *Engine, tick int64) {
	t.Helper()
	arg0, arg1 := cmd.SeekArgs(tick)
	if !e.Push(cmd.Command{Op: cmd.OpSeek, Track: 255, Arg0: arg0, Arg1: arg1}) {
		t.Fatal("seek rejected")
	}
	overrideRender(t, e, 1)
}

func overridePlay(t *testing.T, e *Engine) {
	t.Helper()
	if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 255}) {
		t.Fatal("play rejected")
	}
	overrideRender(t, e, 1)
}

func approxPan(t *testing.T, e *Engine, want float32) {
	t.Helper()
	if got := e.voices[0].pan; math.Abs(float64(got-want)) > 0.01 {
		t.Fatalf("pan = %g, want ~%g", got, want)
	}
}

// Touch suppresses every timeline value for its lane across several
// ticks while still recording the latest value for a later release.
func TestAutomationTouchSuppressesTimelineAcrossTicks(t *testing.T) {
	e := overridePanEngine(t)
	overridePlay(t, e)
	if got := e.voices[0].pan; got != -.6 {
		t.Fatalf("initial pan %g, want -.6", got)
	}
	e.SetAutomationTouch(0, kernel.ParamMixPan, .9)
	slot := e.findAutomationOverride(0, kernel.ParamMixPan)
	if slot == nil || slot.mode != automationOverrideTouch || slot.value != .9 {
		t.Fatalf("touch slot = %+v", slot)
	}
	if e.overrideCount != 1 {
		t.Fatalf("overrideCount = %d, want 1", e.overrideCount)
	}
	// Cross the tick-240 and tick-480 points in 4-frame blocks, then seek
	// past the end of the timeline (no further points).
	for _, tick := range []int64{240, 480, 720} {
		overrideSeek(t, e, tick)
		overrideRender(t, e, 4)
		if e.voices[0].pan == .2 || e.voices[0].pan == .6 {
			t.Fatalf("timeline value %g applied at tick %d despite touch", e.voices[0].pan, tick)
		}
	}
	if !slot.hasLastAutoVal || slot.lastAutoVal != .6 {
		t.Fatalf("lastAutoVal = %g (%v), want recorded .6", slot.lastAutoVal, slot.hasLastAutoVal)
	}
	overrideRender(t, e, 3000)
	approxPan(t, e, .9)
	var message cmd.Message
	for e.Poll(&message) {
		if message.Kind == cmd.Fault {
			t.Fatal(message)
		}
	}
}

// A glide release interpolates from the touched value to the recorded
// timeline value: small monotone steps, no snap, no overshoot, and an
// exact landing that frees the slot.
func TestAutomationGlideReleaseIsSmoothWithoutSnapOrOvershoot(t *testing.T) {
	e := overridePanEngine(t)
	var observed []float32
	e.SetParameterObserver(func(track uint8, id kernel.ParamID, value float32) {
		if track == 0 && id == kernel.ParamMixPan {
			observed = append(observed, value)
		}
	})
	overridePlay(t, e)
	e.SetAutomationTouch(0, kernel.ParamMixPan, .9)
	overrideSeek(t, e, 480) // Records .6 while suppressing it.
	overrideRender(t, e, 3000)
	approxPan(t, e, .9)
	observed = observed[:0]

	e.ReleaseAutomationOverride(0, kernel.ParamMixPan, 4800)
	slot := e.findAutomationOverride(0, kernel.ParamMixPan)
	if slot == nil || slot.mode != automationOverrideGlide || slot.glideStart != .9 || slot.glideTotal != 4800 {
		t.Fatalf("glide slot = %+v", slot)
	}
	if e.glidingCount != 1 || e.overrideCount != 1 {
		t.Fatalf("counts = %d gliding, %d total", e.glidingCount, e.overrideCount)
	}
	for frame := 0; frame < 4800; frame++ {
		overrideRender(t, e, 1)
		if pan := e.voices[0].pan; pan < .59 || pan > .91 {
			t.Fatalf("frame %d: pan %g overshot the glide range", frame, pan)
		}
	}
	if len(observed) == 0 {
		t.Fatal("glide produced no parameter targets")
	}
	if first := observed[0]; first < .85 {
		t.Fatalf("first glide target %g snapped toward the timeline value", first)
	}
	for i := 1; i < len(observed); i++ {
		step := observed[i] - observed[i-1]
		if step > 0.0001 || step < -0.01 {
			t.Fatalf("glide step %d: %g -> %g", i, observed[i-1], observed[i])
		}
	}
	if last := observed[len(observed)-1]; last != .6 {
		t.Fatalf("glide landed on %g, want exactly .6", last)
	}
	if e.overrideCount != 0 || e.glidingCount != 0 {
		t.Fatalf("counts after glide = %d/%d, want 0/0", e.overrideCount, e.glidingCount)
	}
	overrideRender(t, e, 3000)
	approxPan(t, e, .6)
}

// Trim offsets every timeline value and clamps through the registry
// bounds, including the -Inf (Off) sentinel rules.
func TestAutomationTrimOffsetsAndClamps(t *testing.T) {
	e := overridePanEngine(t)
	overridePlay(t, e)
	e.SetAutomationTrim(0, kernel.ParamMixPan, .3)
	slot := e.findAutomationOverride(0, kernel.ParamMixPan)
	if slot == nil || slot.mode != automationOverrideTrim || slot.value != .3 {
		t.Fatalf("trim slot = %+v", slot)
	}
	overrideRender(t, e, 2000)
	approxPan(t, e, -.3) // -.6 + .3, already recorded at tick 0.

	overrideSeek(t, e, 240)
	overrideRender(t, e, 2000)
	approxPan(t, e, .5) // .2 + .3

	overrideSeek(t, e, 480)
	overrideRender(t, e, 2000)
	approxPan(t, e, .9) // .6 + .3

	e.SetAutomationTrim(0, kernel.ParamMixPan, 10)
	overrideRender(t, e, 2000)
	approxPan(t, e, 1) // clamp(.6+10) at the pan row's max.

	// Touch creation also clamps.
	e.SetAutomationTouch(0, kernel.ParamMixPan, 99)
	if slot.value != 1 {
		t.Fatalf("touch value = %g, want clamped 1", slot.value)
	}
	e.ClearAutomationOverrides()

	for _, c := range []struct {
		id   kernel.ParamID
		in   float32
		want float32
	}{
		{kernel.ParamMixPan, 5, 1},
		{kernel.ParamMixPan, -5, -1},
		{kernel.ParamMixPan, float32(math.Inf(-1)), -1},                     // Not Off-capable: bounds.
		{kernel.ParamMixGain, float32(math.Inf(-1)), float32(math.Inf(-1))}, // Off sentinel passes.
		{kernel.ParamMixGain, -100, -60},
		{kernel.ParamMixGain, 100, 6},
		{kernel.ParamMixMute, .2, 0},
		{kernel.ParamMixMute, .7, 1},
	} {
		if got := clampAutomationParam(c.id, c.in); got != c.want {
			t.Errorf("clamp(%v, %g) = %g, want %g", kernel.Params[c.id].Name, c.in, got, c.want)
		}
	}
	if got := clampAutomationParam(kernel.ParamMixPan, float32(math.NaN())); got != kernel.Params[kernel.ParamMixPan].Default {
		t.Errorf("clamp(NaN) = %g, want default", got)
	}
}

// An immediate release reapplies the recorded timeline value, Clear
// resumes the timeline at its next point, and Reset drops all state.
func TestAutomationOverrideImmediateReleaseClearAndReset(t *testing.T) {
	e := overridePanEngine(t)
	overridePlay(t, e)
	e.SetAutomationTouch(0, kernel.ParamMixPan, .9)
	overrideSeek(t, e, 480)
	e.ReleaseAutomationOverride(0, kernel.ParamMixPan, 0)
	if e.overrideCount != 0 || e.glidingCount != 0 || e.findAutomationOverride(0, kernel.ParamMixPan) != nil {
		t.Fatalf("counts after immediate release = %d/%d", e.overrideCount, e.glidingCount)
	}
	overrideRender(t, e, 3000)
	approxPan(t, e, .6)

	e.SetAutomationTouch(0, kernel.ParamMixPan, -.9)
	e.ClearAutomationOverrides()
	if e.overrideCount != 0 || e.glidingCount != 0 {
		t.Fatalf("counts after clear = %d/%d", e.overrideCount, e.glidingCount)
	}
	overrideSeek(t, e, 240) // Rewind rebuilds the timeline: .2 applies again.
	overrideRender(t, e, 3000)
	approxPan(t, e, .2)

	e.SetAutomationTouch(0, kernel.ParamMixPan, .9)
	overrideSeek(t, e, 480)
	e.ReleaseAutomationOverride(0, kernel.ParamMixPan, 4800)
	if e.glidingCount != 1 {
		t.Fatalf("glidingCount = %d, want 1", e.glidingCount)
	}
	e.Reset()
	if e.overrideCount != 0 || e.glidingCount != 0 || e.findAutomationOverride(0, kernel.ParamMixPan) != nil {
		t.Fatalf("counts after reset = %d/%d", e.overrideCount, e.glidingCount)
	}
	var message cmd.Message
	for e.Poll(&message) {
		if message.Kind == cmd.Fault {
			t.Fatal(message)
		}
	}
}

// Re-touching a gliding lane cancels the glide count; releasing a lane
// with no override (or touching an unknown lane) is a harmless no-op.
func TestAutomationOverrideRetouchCancelsGlide(t *testing.T) {
	e := overridePanEngine(t)
	overridePlay(t, e)
	e.SetAutomationTouch(0, kernel.ParamMixPan, .9)
	overrideSeek(t, e, 8)
	e.ReleaseAutomationOverride(0, kernel.ParamMixPan, 4800)
	overrideRender(t, e, 10)
	if e.glidingCount != 1 {
		t.Fatalf("glidingCount = %d, want 1", e.glidingCount)
	}
	e.SetAutomationTouch(0, kernel.ParamMixPan, -.5)
	if e.glidingCount != 0 || e.overrideCount != 1 {
		t.Fatalf("counts after re-touch = %d gliding, %d total", e.glidingCount, e.overrideCount)
	}
	e.ReleaseAutomationOverride(0, kernel.ParamMixGain, 4800)
	e.ReleaseAutomationOverride(1, kernel.ParamMixPan, 4800)
	e.SetAutomationTouch(0, kernel.ParamID(9999), 1)
	e.SetAutomationTouch(9, kernel.ParamMixPan, 1)
	if e.faulted {
		t.Fatal("no-op overrides faulted the engine")
	}
	e.ReleaseAutomationOverride(0, kernel.ParamMixPan, 0)
	if e.overrideCount != 0 {
		t.Fatalf("overrideCount = %d, want 0", e.overrideCount)
	}
}
