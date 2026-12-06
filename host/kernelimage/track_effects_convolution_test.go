//go:build !tinygo

package kernelimage

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
)

func TestPortableImageRefusesAConvolutionInsert(t *testing.T) {
	stage := engine.TrackEffectConfig{Kind: engine.TrackEffectConvolution}
	stage.Convolution = &engine.ConvolutionInsertParams{Preset: "hall", Mix: .5, Partition: 128}
	cfg := engine.Config{
		SampleRate: 48000, MaxBlock: 128, Tracks: 1, MaxVoices: 4, BPMMilli: 120_000,
		Track: [engine.MaxTracks]engine.TrackConfig{{
			Kind:        engine.VoiceAcid,
			InsertChain: []engine.TrackEffectConfig{stage},
		}},
	}
	_, err := Encode(cfg)
	if err == nil || !strings.Contains(err.Error(), "convolution inserts are not supported in portable browser images") {
		t.Fatalf("Encode error = %v, want the convolution refusal", err)
	}
}
