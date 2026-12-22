//go:build !tinygo

package clap

import (
	"context"
	"testing"

	"m31labs.dev/cicada/host/claphost"
)

func TestPluginAutomationSurvivesReplacementRestartAndSeek(t *testing.T) {
	worker, _, _, effect, _ := compileStreamTestBinaries(t)
	ctx := context.Background()
	s, err := OpenSlot(ctx, SlotConfig{WorkerPath: worker, PluginPath: effect})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetParam(0, .75); err != nil {
		t.Fatal(err)
	}
	lane := claphost.AutomationLane{ParamID: 0, Curve: "hold", Points: []claphost.AutomationPoint{
		{Beat: 0, Value: 1}, {Beat: 17.0 / 24000, Value: 2}, {Beat: 1, Value: .25},
	}}
	if err := s.SetAutomation(lane); err != nil {
		t.Fatal(err)
	}
	lane.Points[0].Value = 5
	if err := s.SetAutomation(lane); err == nil {
		t.Fatal("accepted gain above range")
	}
	if err := s.SetParam(0, .5); err == nil {
		t.Fatal("overrode an active lane")
	}
	snapshot := s.Automation()
	if len(snapshot) != 1 || snapshot[0].Points[0].Value != 1 {
		t.Fatalf("bad replacement changed lane: %+v", snapshot)
	}
	snapshot[0].Points[0].Value = 4
	render := func(beat float64) []float32 {
		t.Helper()
		in := make([]float32, 192)
		for i := range in {
			in[i] = 1
		}
		l, r := make([]float32, len(in)), make([]float32, len(in))
		pos := Transport{Frame: int64(beat * 24000), Beat: beat, Tempo: 120, Playing: true, Numerator: 4, Denominator: 4}
		if err := s.RenderAt(pos, nil, in, in, l, r); err != nil {
			t.Fatal(err)
		}
		return l[32:] // reported latency
	}
	if got := render(0); got[0] != 1 || got[16] != 1 || got[17] != 2 {
		t.Fatalf("step at sample 17: %v", got[:20])
	}
	if err := s.Restart(ctx); err != nil {
		t.Fatal(err)
	}
	if got := render(1); got[0] != .25 {
		t.Fatalf("after restart %g", got[0])
	}
	if got := render(0); got[0] != 1 {
		t.Fatalf("after seek %g", got[0])
	}
	lane.Curve = "linear"
	lane.Points = []claphost.AutomationPoint{{Beat: 0, Value: 0}, {Beat: 128.0 / 24000, Value: 1}}
	if err := s.SetAutomation(lane); err != nil {
		t.Fatal(err)
	}
	if got := render(0); got[0] != 0 || got[32] != .25 || got[64] != .5 || got[128] != 1 {
		t.Fatalf("ramp at 0,32,64,128: %g %g %g %g", got[0], got[32], got[64], got[128])
	}
	if err := s.ClearAutomation(0); err != nil {
		t.Fatal(err)
	}
	if got := render(0); got[0] != .75 || got[64] != .75 {
		t.Fatalf("base gain after clear: %v", got[:2])
	}
	t.Log("CLAP gain changed at sample 17. A seek restored beat 0 and clearing the curve restored gain 0.75.")
}
