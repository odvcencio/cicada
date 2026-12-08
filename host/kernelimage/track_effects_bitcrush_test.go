//go:build !tinygo

package kernelimage

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx/pro"
)

func TestEncodeRefusesBitcrush(t *testing.T) {
	b := pro.DefaultBitcrushParams()
	// Bitcrush is a promoted field of an embedded struct, so assign it.
	stage := engine.TrackEffectConfig{Kind: engine.TrackEffectBitcrush}
	stage.Bitcrush = &b
	cfg := engine.Config{
		SampleRate: 48000, MaxBlock: 128, Tracks: 1, MaxVoices: 4, BPMMilli: 120_000,
		Track: [engine.MaxTracks]engine.TrackConfig{{
			Kind:        engine.VoiceAcid,
			InsertChain: []engine.TrackEffectConfig{stage},
		}},
	}
	_, err := Encode(cfg)
	if err == nil || !strings.Contains(err.Error(), "bitcrush inserts are not supported in portable browser images") {
		t.Fatalf("Encode error = %v, want the bitcrush refusal", err)
	}
}
