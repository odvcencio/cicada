//go:build tinygo && !modular && !band

package sample

import "m31labs.dev/cicada/kernel/expression"

// The tinygo core kernel has no band state: every hook below is a no-op
// stub so instrument.go keeps one code path at zero rich-logic cost.
const sampleBandEnabled = false

type bandState struct{}

// BandConfig mirrors the band build's configuration surface.
type BandConfig struct {
	JoinMS, BreathGapMS, ChokeDampMS float64
	ReleaseOnChoke                   bool
}

// SectionDeskConfig mirrors the band build's ensemble surface.
type SectionDeskConfig struct {
	Desks                                                 int
	TimingSpreadMS, DetuneCents, PanSpread, AccentTighten float32
	Seed                                                  uint64
}

func (p *Instrument) SetBandConfig(BandConfig) error {
	return validationError("band sample features require the modular kernel")
}
func (p *Instrument) BandConfig() BandConfig { return BandConfig{} }
func (p *Instrument) NoteOnEnsemble(uint8, uint8, SectionDeskConfig, bool) ([]Handle, error) {
	return nil, validationError("band sample features require the modular kernel")
}
func (p *Instrument) NoteOnEnsembleInto([]Handle, uint8, uint8, SectionDeskConfig, bool) ([]Handle, error) {
	return nil, validationError("band sample features require the modular kernel")
}
func (p *Instrument) CrossZoneLegato(Handle, uint8, float64) (Handle, error) {
	return Handle{}, validationError("band sample features require the modular kernel")
}

func (p *Instrument) bandInit() error                        { return nil }
func (p *Instrument) bandRecordSteal()                         {}
func (p *Instrument) bandStealCount() uint64                   { return 0 }
func (p *Instrument) bandBeforeRender(int, *instrumentVoice) {}
func (p *Instrument) bandReleaseLayers(*instrumentVoice)     {}
func (p *Instrument) bandLegatoRetune(*instrumentVoice, uint8, float64) error {
	return nil
}
func (p *Instrument) bandJoinMS() float64                           { return 36 }
func (p *Instrument) bandChokeMS() float64                          { return 2 }
func (p *Instrument) bandReleaseGrace(*instrumentVoice) bool        { return false }
func (p *Instrument) bandCrossZoneOK(*instrumentVoice, [2]int) bool { return false }
func (p *Instrument) bandJoinStopRelease(*instrumentVoice)          {}
func (p *Instrument) bandReleaseStart(*instrumentVoice)             {}
func (p *Instrument) bandChokeRelease(*instrumentVoice)             {}
func (p *Instrument) bandReset()                                    {}
func (p *Instrument) bandAfterNoteOn(int, *instrumentVoice, expression.Articulation, Handle) {
}
func (p *Instrument) bandMix(_ int, _ *instrumentVoice, l, r float64) (float64, float64) {
	return l, r
}
func (p *Instrument) bandSetExpression(_ *instrumentVoice, params expression.Params) (expression.Params, error) {
	return params, nil
}
