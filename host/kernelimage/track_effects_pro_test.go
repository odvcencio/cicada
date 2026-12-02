//go:build !tinygo

package kernelimage

import (
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/fx/tape"
)

func TestPortableImageRejectsMultiBandEQAndInlineTimeFX(t *testing.T) {
	baseCfg := func(stage engine.TrackEffectConfig) engine.Config {
		return engine.Config{
			SampleRate: 48000,
			MaxBlock:   128,
			Tracks:     1,
			MaxVoices:  4,
			BPMMilli:   120_000,
			Track: [engine.MaxTracks]engine.TrackConfig{{
				Kind:        engine.VoiceAcid,
				GainDB:      -6,
				InsertChain: []engine.TrackEffectConfig{stage},
			}},
		}
	}

	// Single-band track EQ continues to encode/decode cleanly.
	oneBand := engine.TrackEffectConfig{
		Kind: engine.TrackEffectEQ,
		EQ:   &pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 1000, Q: 1, GainDB: 3},
	}
	if _, err := Encode(baseCfg(oneBand)); err != nil {
		t.Fatalf("single-band track EQ failed Encode: %v", err)
	}

	// Multi-band track EQ is rejected for portable browser images.
	fourBand := oneBand
	fourBand.EQBands[0] = pro.Band{Enabled: true, Type: pro.HighShelf, FrequencyHz: 6000, Q: 0.7, GainDB: 2}
	if _, err := Encode(baseCfg(fourBand)); err == nil {
		t.Fatal("expected multi-band track EQ to fail Encode")
	}

	d := fx.DefaultDelayParams()
	tp := tape.DefaultParams()
	rv := fx.DefaultReverbParams()
	delayStage := engine.TrackEffectConfig{Kind: engine.TrackEffectDelay}
	delayStage.Delay = &d
	tapeStage := engine.TrackEffectConfig{Kind: engine.TrackEffectTape}
	tapeStage.Tape = &tp
	reverbStage := engine.TrackEffectConfig{Kind: engine.TrackEffectReverb}
	reverbStage.Reverb = &rv
	mb := pro.DefaultMultibandParams()
	mb.Enabled = true
	ph := pro.DefaultPhaserParams()
	ph.Enabled = true
	mbStage := engine.TrackEffectConfig{Kind: engine.TrackEffectMultiband}
	mbStage.Multiband = &mb
	phStage := engine.TrackEffectConfig{Kind: engine.TrackEffectPhaser}
	phStage.Phaser = &ph
	for _, stage := range []engine.TrackEffectConfig{delayStage, tapeStage, reverbStage, mbStage, phStage} {
		if _, err := Encode(baseCfg(stage)); err == nil {
			t.Fatalf("expected inline stage kind %d to fail Encode", stage.Kind)
		}
	}

	for _, kind := range []engine.VoiceKind{engine.VoiceWavetable, engine.VoiceGranular} {
		cfg := engine.Config{
			SampleRate: 48000,
			MaxBlock:   128,
			Tracks:     1,
			MaxVoices:  8,
			BPMMilli:   120_000,
			Track:      [engine.MaxTracks]engine.TrackConfig{{Kind: kind, GainDB: -6}},
		}
		if _, err := Encode(cfg); err == nil {
			t.Fatalf("expected voice kind %d to fail portable Encode", kind)
		}
	}
}
