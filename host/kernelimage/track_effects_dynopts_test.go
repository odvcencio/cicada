package kernelimage

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx/pro"
)

// A dynamic EQ with its own attack and release is still a dynamic EQ: the
// encoder refuses it with the dynamic EQ sentence. One that is keyed from
// another track (key_highpass needs that) is refused for its external sidechain
// first. Either way the options are never dropped from a portable image.
func TestEncodeRefusesADynamicEQWithOptions(t *testing.T) {
	for name, tc := range map[string]struct {
		sidechain int
		opts      pro.DynamicOptions
		want      string
	}{
		"timing only":       {0, pro.DynamicOptions{AttackMS: 1, ReleaseMS: 300}, "dynamic EQ is not supported in portable browser images"},
		"keyed with filter": {1, pro.DynamicOptions{AttackMS: 1, ReleaseMS: 300, KeyHighpassHz: 150}, "portable images do not support track external sidechain"},
	} {
		stage := engine.TrackEffectConfig{Kind: engine.TrackEffectEQ, SidechainTrack: tc.sidechain}
		stage.DynamicEQ = &[4]pro.DynamicBand{{
			Band:        pro.Band{Enabled: true, Type: pro.LowShelf, FrequencyHz: 300, Q: 0.707},
			DynThreshDB: -26, DynRangeDB: -9,
		}}
		stage.EQ = &stage.DynamicEQ[0].Band
		opts := tc.opts
		stage.DynOptions = &opts
		cfg := engine.Config{SampleRate: 48000, MaxBlock: 128, Tracks: 2, MaxVoices: 4, BPMMilli: 120_000}
		cfg.Track[0].Kind = engine.VoiceDrums
		cfg.Track[1] = engine.TrackConfig{Kind: engine.VoiceAcid, InsertChain: []engine.TrackEffectConfig{stage}}
		if _, err := Encode(cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Encode = %v, want %q", name, err, tc.want)
		}
	}
}
