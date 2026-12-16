package kernelimage

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
)

func TestPackTimbreRequiresNativePlayback(t *testing.T) {
	cfg := engine.Config{SampleRate: 48000, Tracks: 1, Patterns: []engine.PatternBank{{}}}
	cfg.Track[0].Kind = engine.VoicePrepared
	points := []seq.PerformedExpression{{Params: seq.Expression{Set: true, Timbre: .5}}}
	cfg.Patterns[0].Slots[0].Performance = &seq.Performance{LengthTicks: 3840, Notes: []seq.PerformedNote{{Note: 60, Velocity: 100, EndTick: 960, Expressions: points}}}
	if err := validatePortablePerformances(&cfg); err != nil {
		t.Fatal(err)
	}
	points[0].Params.Timbre = .75
	if err := validatePortablePerformances(&cfg); err == nil || !strings.Contains(err.Error(), "timbre") {
		t.Fatalf("expected native-only timbre diagnostic, got %v", err)
	}
	cfg.Track[0].Kind = engine.VoiceGraph
	if err := validatePortablePerformances(&cfg); err != nil {
		t.Fatal(err)
	}
}
