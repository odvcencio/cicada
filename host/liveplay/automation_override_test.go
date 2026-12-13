//go:build !tinygo && !wasm

package liveplay

import (
	"io"
	"math"
	"sync"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
)

func automationOverridePlayer(t *testing.T) *Player {
	t.Helper()
	cfg := engine.Config{SampleRate: 48_000, MaxBlock: blockFrames, Tracks: 1, MaxVoices: 1, BPMMilli: 120_000}
	cfg.Track[0].Kind = engine.VoiceAcid
	cfg.Automation = []cmd.Command{
		{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamMixPan), Arg0: math.Float32bits(-.6), Tick: 0},
		{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamMixPan), Arg0: math.Float32bits(.2), Tick: 240},
		{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamMixPan), Arg0: math.Float32bits(.6), Tick: 480},
	}
	eng, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(Score{
		Engine: eng, SampleRate: 48_000, BPMMilli: 120_000, Name: "automation-override",
		Tracks: []TrackSlots{{ID: "bass"}},
	}, 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	t.Cleanup(func() { p.Close() })
	return p
}

func readBlocks(t *testing.T, p *Player, blocks int) {
	t.Helper()
	if _, err := io.CopyN(io.Discard, p, int64(blocks)*blockFrames*8); err != nil {
		t.Fatal(err)
	}
}

func TestPlayerAutomationTouchSuppressesTimelineOnRenderThread(t *testing.T) {
	p := automationOverridePlayer(t)
	if err := p.SetAutomationTouch(0, kernel.ParamMixPan, .9); err != nil {
		t.Fatal(err)
	}
	readBlocks(t, p, 2)
	if got, ok := p.EffectiveValue(0, kernel.ParamMixPan); !ok || got != .9 {
		t.Fatalf("effective pan while touched = %g (%v), want 0.9", got, ok)
	}
	// Advance across ticks 240 and 480 while Touch stays active.
	readBlocks(t, p, 120)
	if got, ok := p.EffectiveValue(0, kernel.ParamMixPan); !ok || got != .9 {
		t.Fatalf("timeline overwrote touch value: got %g (%v), want 0.9", got, ok)
	}
	// Release immediately: the recorded timeline value (.6) applies at once.
	if err := p.ReleaseAutomationOverride(0, kernel.ParamMixPan, 0); err != nil {
		t.Fatal(err)
	}
	readBlocks(t, p, 2)
	if got, ok := p.EffectiveValue(0, kernel.ParamMixPan); !ok || math.Abs(float64(got-.6)) > 0.01 {
		t.Fatalf("timeline pan after immediate release = %g (%v), want 0.6", got, ok)
	}
	if err := p.ClearAutomationOverrides(); err != nil {
		t.Fatal(err)
	}
	readBlocks(t, p, 2)
}

func TestPlayerAutomationTrimAndGlideForwarding(t *testing.T) {
	p := automationOverridePlayer(t)
	readBlocks(t, p, 2) // Tick 0 fires (-.6).
	if got, ok := p.EffectiveValue(0, kernel.ParamMixPan); !ok || math.Abs(float64(got+.6)) > 0.01 {
		t.Fatalf("initial pan = %g (%v), want -0.6", got, ok)
	}

	if err := p.SetAutomationTrim(0, kernel.ParamMixPan, .25); err != nil {
		t.Fatal(err)
	}
	readBlocks(t, p, 2)
	if got, ok := p.EffectiveValue(0, kernel.ParamMixPan); !ok || math.Abs(float64(got+.35)) > 0.01 {
		t.Fatalf("trimmed tick-0 pan = %g (%v), want -0.35", got, ok)
	}
	// Advance past tick 480 (.6): .6 + .25 = .85.
	readBlocks(t, p, 120)
	if got, ok := p.EffectiveValue(0, kernel.ParamMixPan); !ok || math.Abs(float64(got-.85)) > 0.01 {
		t.Fatalf("trimmed tick-480 pan = %g (%v), want 0.85", got, ok)
	}

	if err := p.ReleaseAutomationOverride(0, kernel.ParamMixPan, 2400); err != nil {
		t.Fatal(err)
	}
	readBlocks(t, p, 40) // Glides smoothly back to .6.
	if got, ok := p.EffectiveValue(0, kernel.ParamMixPan); !ok || math.Abs(float64(got-.6)) > 0.01 {
		t.Fatalf("glided release pan = %g (%v), want 0.6", got, ok)
	}

	if err := p.SetAutomationTouch(0, kernel.ParamMixPan, -.9); err != nil {
		t.Fatal(err)
	}
	readBlocks(t, p, 2)
	if got, ok := p.EffectiveValue(0, kernel.ParamMixPan); !ok || got != -.9 {
		t.Fatalf("re-touch effective pan = %g (%v), want -0.9", got, ok)
	}
	if err := p.ClearAutomationOverrides(); err != nil {
		t.Fatal(err)
	}
	readBlocks(t, p, 2)
	if p.fault != nil {
		t.Fatalf("player faulted: %v", p.fault)
	}
}

// Override requests are safe to hammer from many goroutines while the
// audio reader drains them, and are refused once the player is closed.
// Run with -race: the engine must only ever be touched by Read.
func TestPlayerAutomationOverridesConcurrentWithRender(t *testing.T) {
	p := automationOverridePlayer(t)
	var wg sync.WaitGroup
	for goroutine := range 8 {
		wg.Add(1)
		go func(goroutine int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				// Queue-full and closed errors are both acceptable
				// under contention; neither may panic or race.
				switch (goroutine + i) % 4 {
				case 0:
					_ = p.SetAutomationTouch(0, kernel.ParamMixPan, float32(i%7)*.1-.3)
				case 1:
					_ = p.SetAutomationTrim(0, kernel.ParamMixPan, .05)
				case 2:
					_ = p.ReleaseAutomationOverride(0, kernel.ParamMixPan, i%13)
				case 3:
					_ = p.ClearAutomationOverrides()
				}
			}
		}(goroutine)
	}
	readBlocks(t, p, 300)
	wg.Wait()
	readBlocks(t, p, 4)

	p.Close()
	for name, call := range map[string]func() error{
		"touch":   func() error { return p.SetAutomationTouch(0, kernel.ParamMixPan, 0) },
		"trim":    func() error { return p.SetAutomationTrim(0, kernel.ParamMixPan, 0) },
		"release": func() error { return p.ReleaseAutomationOverride(0, kernel.ParamMixPan, 0) },
		"clear":   func() error { return p.ClearAutomationOverrides() },
	} {
		if err := call(); err == nil {
			t.Errorf("%s after Close = nil, want error", name)
		}
	}
}
