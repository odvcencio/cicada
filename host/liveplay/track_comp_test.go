package liveplay

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/graph"
)

// compPairScore has two tracks: bass with one compressor insert and pad with
// none, so a live compressor control belongs to bass alone.
func compPairScore(t *testing.T) Score {
	t.Helper()
	cfg := engine.Config{SampleRate: 48_000, MaxBlock: blockFrames, Tracks: 2, MaxVoices: 2, BPMMilli: 120_000}
	program := graph.Program{}
	program.Nodes[0] = graph.Node{Op: graph.Constant, Value: 375}
	program.Nodes[1] = graph.Node{Op: graph.Sine, A: 0}
	program.Len, program.Output = 2, 1
	comp := fx.DefaultCompParams()
	comp.MakeupAuto, comp.MakeupDB = false, 2 // a live gain needs a written makeup
	for i := range 2 {
		cfg.Track[i].Kind, cfg.Track[i].Graph = engine.VoiceGraph, program
		cfg.Track[i].Pan, cfg.Track[i].BusSFX = -1, true
	}
	cfg.Track[0].InsertChain = []engine.TrackEffectConfig{{Kind: engine.TrackEffectComp, Comp: &comp}}
	created, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return Score{
		Engine: created, SampleRate: 48_000, BPMMilli: 120_000, Name: "comp",
		Tracks: []TrackSlots{{ID: "bass"}, {ID: "pad"}}, HasSFX: true,
	}
}

// Studio's live preview reaches a track compressor control for the track that
// holds the compressor, through both the preview and the patch validator, and
// refuses it for the track that does not.
func TestTrackCompressorPreviewReachesOnlyTheTrackWithOne(t *testing.T) {
	p, err := New(compPairScore(t), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	for _, id := range []kernel.ParamID{kernel.ParamTrackCompThreshold, kernel.ParamTrackCompRatio, kernel.ParamTrackCompAttack, kernel.ParamTrackCompRelease, kernel.ParamTrackCompGain} {
		value := kernel.Params[id].Min
		if _, err := p.SetPreview(0, id, value); err != nil {
			t.Errorf("preview of %s on the track with a compressor: %v", kernel.Params[id].Name, err)
		}
		if got, ok := p.OverrideValue(0, id); !ok || got != value {
			t.Errorf("override of %s = %g, %v; want %g, true", kernel.Params[id].Name, got, ok, value)
		}
		if _, err := p.SetPreview(1, id, value); err == nil {
			t.Errorf("preview of %s on a track without a compressor was accepted", kernel.Params[id].Name)
		}
		if err := validatePatchParam(p.trackNames.Load(), 0, id, value); err != nil {
			t.Errorf("patch of %s on the track with a compressor: %v", kernel.Params[id].Name, err)
		}
		if err := validatePatchParam(p.trackNames.Load(), 1, id, value); err == nil {
			t.Errorf("patch of %s on a track without a compressor was accepted", kernel.Params[id].Name)
		}
	}
	if _, err := p.SetPreview(0, kernel.ParamTrackCompThreshold, 6); err == nil {
		t.Error("a threshold above 0 dB was accepted")
	}
	if _, err := p.SetPreview(0xff, kernel.ParamTrackCompThreshold, -12); err == nil {
		t.Error("a track control was accepted on the global route")
	}
}

// While the compressor's makeup is automatic a preview of its gain is refused
// by name, and the other four controls are accepted.
func TestTrackCompressorGainPreviewIsRefusedWhileMakeupIsAutomatic(t *testing.T) {
	cfg := engine.Config{SampleRate: 48_000, MaxBlock: blockFrames, Tracks: 1, MaxVoices: 1, BPMMilli: 120_000}
	program := graph.Program{}
	program.Nodes[0] = graph.Node{Op: graph.Constant, Value: 375}
	program.Nodes[1] = graph.Node{Op: graph.Sine, A: 0}
	program.Len, program.Output = 2, 1
	comp := fx.DefaultCompParams()
	cfg.Track[0].Kind, cfg.Track[0].Graph = engine.VoiceGraph, program
	cfg.Track[0].InsertChain = []engine.TrackEffectConfig{{Kind: engine.TrackEffectComp, Comp: &comp}}
	created, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(Score{Engine: created, SampleRate: 48_000, BPMMilli: 120_000, Name: "auto", Tracks: []TrackSlots{{ID: "bass"}}}, 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	if _, err := p.SetPreview(0, kernel.ParamTrackCompGain, 3); err == nil || !strings.Contains(err.Error(), "makeup is automatic; write makeup = <dB> to ride it live") {
		t.Fatalf("gain preview with automatic makeup: %v", err)
	}
	if err := validatePatchParam(p.trackNames.Load(), 0, kernel.ParamTrackCompGain, 3); err == nil {
		t.Fatal("patch accepted the gain with automatic makeup")
	}
	if _, err := p.SetPreview(0, kernel.ParamTrackCompRatio, 6); err != nil {
		t.Fatalf("ratio preview: %v", err)
	}
}
