//go:build !tinygo

package kernelimage

import (
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func TestPortableImageRejectsDynamicEQNestedBusesAndMasterProcessor(t *testing.T) {
	// Dynamic EQ on track is rejected.
	dynStage := engine.TrackEffectConfig{
		Kind: engine.TrackEffectEQ,
	}
	dynStage.DynamicEQ = &[4]pro.DynamicBand{
		{
			Band:        pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 1000, Q: 1, GainDB: 0},
			DynThreshDB: -24,
			DynRangeDB:  -6,
		},
	}
	dynStage.EQ = &dynStage.DynamicEQ[0].Band
	dynCfg := engine.Config{
		SampleRate: 48000,
		MaxBlock:   128,
		Tracks:     1,
		MaxVoices:  4,
		BPMMilli:   120_000,
		Track: [engine.MaxTracks]engine.TrackConfig{{
			Kind:        engine.VoiceAcid,
			GainDB:      -6,
			InsertChain: []engine.TrackEffectConfig{dynStage},
		}},
	}
	if _, err := Encode(dynCfg); err == nil {
		t.Fatal("expected dynamic EQ to fail portable Encode")
	}

	// Nested bus-to-bus routing is rejected.
	busCfg := engine.Config{
		SampleRate: 48000,
		MaxBlock:   128,
		Tracks:     1,
		MaxVoices:  4,
		BPMMilli:   120_000,
		Track: [engine.MaxTracks]engine.TrackConfig{{
			Kind:     engine.VoiceAcid,
			GainDB:   -6,
			GroupBus: 2,
		}},
		GroupBuses: []engine.GroupBusConfig{
			{OutMaster: true},
			{OutGroupBus: 1, OutMaster: true},
		},
	}
	if _, err := Encode(busCfg); err == nil {
		t.Fatal("expected nested bus-to-bus routing to fail portable Encode")
	}

	// Procedural IR master processor is rejected by portable image encoding.
	src := "cicada 2\ntempo 120\nfx space convolution { preset = hall mix = 0.25 }\ntrack lead acid {}\nmaster { insert = space }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n"
	score, ds := notation.Parse([]byte(src))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse error: %+v", d)
		}
	}
	p, ds := project.FromScore(score)
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("fromScore error: %+v", d)
		}
	}
	cfg, err := project.CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatalf("CompileEngine failed: %v", err)
	}
	if _, err := Encode(cfg); err == nil {
		t.Fatal("expected compiled procedural convolution master processor to fail portable Encode")
	}
}
