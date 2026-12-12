//go:build !tinygo

package kernelimage

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/pro"
)

// The encoder runs as host code, where fx.CompParams.Validate takes the native
// range, so it refuses a compressor outside the portable range by its own
// check.
func TestEncoderRefusesCompOutsidePortableRange(t *testing.T) {
	const text = "compressor settings outside the portable range (threshold -40 dB, ratio 20, attack 0.1 ms) are not supported in portable browser images"
	for name, c := range map[string]struct {
		mutate func(*fx.CompParams)
		named  string
	}{
		"threshold": {func(p *fx.CompParams) { p.Threshold = -40.1 }, "threshold is -40.1 dB"},
		"ratio":     {func(p *fx.CompParams) { p.Ratio = 20.1 }, "ratio is 20.1"},
		"attack":    {func(p *fx.CompParams) { p.AttackMs = .09 }, "attack is 0.09 ms"},
	} {
		mutate := c.mutate
		text := text + ": " + c.named
		p := fx.DefaultCompParams()
		mutate(&p)
		if err := p.Validate(); err != nil {
			t.Fatalf("%s: the native compressor refuses %+v: %v", name, p, err)
		}
		if err := validatePortableComp(&p); err == nil || !strings.Contains(err.Error(), text) {
			t.Errorf("%s: music-bus compressor error %v", name, err)
		}
		stage := engine.TrackEffectConfig{Kind: engine.TrackEffectComp, Comp: &p}
		if err := validatePortableTrackEffect(stage); err == nil || !strings.Contains(err.Error(), text) {
			t.Errorf("%s: track compressor error %v", name, err)
		}
	}
	for name, edge := range map[string]fx.CompParams{
		"old limits": {Threshold: -40, Ratio: 20, Knee: 6, AttackMs: .1, ReleaseMs: 100, MakeupAuto: true, Mix: 1},
		"defaults":   fx.DefaultCompParams(),
	} {
		if err := validatePortableComp(&edge); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
}

func TestEncoderRefusesCompKeyFilter(t *testing.T) {
	p := fx.DefaultCompParams()
	stage := engine.TrackEffectConfig{Kind: engine.TrackEffectComp, SidechainTrack: 1, Comp: &p}
	stage.CompKey = &pro.KeyFilterParams{HighpassHz: 200}
	if err := validatePortableTrackEffect(stage); err == nil || !strings.Contains(err.Error(), "compressor key filter is not supported in portable browser images") {
		t.Errorf("a key filter: %v", err)
	}
	stage.CompKey = &pro.KeyFilterParams{}
	if err := validatePortableTrackEffect(stage); err != nil {
		t.Errorf("an empty key filter: %v", err)
	}
	stage.CompKey = nil
	if err := validatePortableTrackEffect(stage); err != nil {
		t.Errorf("no key filter: %v", err)
	}
}
