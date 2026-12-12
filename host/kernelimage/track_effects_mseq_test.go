//go:build !tinygo

package kernelimage

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx/pro"
)

func TestEncodeRefusesMidSideEQ(t *testing.T) {
	for _, channel := range []pro.EQChannel{pro.EQChannelMid, pro.EQChannelSide} {
		band := pro.Band{Enabled: true, Type: pro.Highpass, FrequencyHz: 100, Q: 0.5412}
		stage := engine.TrackEffectConfig{Kind: engine.TrackEffectEQ, EQ: &band}
		// EQChannel is a promoted field of an embedded struct, so assign it.
		stage.EQChannel = channel
		cfg := engine.Config{
			SampleRate: 48000, MaxBlock: 128, Tracks: 1, MaxVoices: 4, BPMMilli: 120_000,
			Track: [engine.MaxTracks]engine.TrackConfig{{
				Kind:        engine.VoiceAcid,
				InsertChain: []engine.TrackEffectConfig{stage},
			}},
		}
		_, err := Encode(cfg)
		if err == nil || !strings.Contains(err.Error(), "mid/side EQ is not supported in portable browser images") {
			t.Fatalf("channel %d: Encode error = %v, want the mid/side EQ refusal", channel, err)
		}
		// The same EQ on the stereo pair still encodes.
		stage.EQChannel = pro.EQChannelStereo
		cfg.Track[0].InsertChain = []engine.TrackEffectConfig{stage}
		if _, err := Encode(cfg); err != nil {
			t.Fatalf("a stereo EQ no longer encodes: %v", err)
		}
	}
}
