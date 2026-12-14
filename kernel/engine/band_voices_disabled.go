//go:build tinygo && !band

package engine

import (
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/spatial"
)

const bandVoicesEnabled = false

// BrassSectionConfig mirrors band_voices_enabled.go field for field so the
// shared TrackConfig layout is identical in the tinygo core kernel; the
// band voices themselves are compiled out, so no code references it.
type BrassSectionConfig struct {
	Profile        uint8        `json:",omitempty"`
	Desks          uint8        `json:",omitempty"`
	Spread         float32      `json:",omitempty"`
	CorrelationRho float32      `json:",omitempty"`
	RankGroup      uint8        `json:",omitempty"`
	Dynamic        uint8        `json:",omitempty"`
	AttackPack     *PackFactory `json:"-"`
}

// BandStageConfig mirrors band_voices_enabled.go field for field.
type BandStageConfig struct {
	Enabled            bool                  `json:",omitempty"`
	Seats              [4]spatial.SeatConfig `json:",omitempty"`
	Field              spatial.FieldConfig   `json:",omitempty"`
	DriveLatencyFrames int                   `json:",omitempty"`
}

type voiceSlotBandVoices struct{}
type engineBandStage struct{}

func isBandVoiceKind(kind VoiceKind) bool {
	return false
}

func (e *Engine) initBandStage(cfg *Config) error {
	return nil
}

func (e *Engine) bandStageActive() bool {
	return false
}

func (e *Engine) resetBandStage() {}

func (e *Engine) processBandStageFrame(in *[4][2]float32) (float32, float32) {
	var l, r float32
	for g := range in {
		l += in[g][0]
		r += in[g][1]
	}
	return l, r
}

func (e *Engine) trackBandRank(track int) uint8 {
	return 0
}

func (e *Engine) setDrumBandRank(track int) {}

func (e *Engine) applyBandVoiceExpression(track int, params seq.Expression) {}

func bandDriveStaticEligible(cfg *Config, track int) bool {
	return false
}

func (e *Engine) initBandVoice(track int, spec *TrackConfig, cfg *Config) (int, error) {
	return 0, engineError("unknown voice kind")
}

func (e *Engine) renderBandVoice(v *voiceSlot) (float32, float32, uint16) {
	return 0, 0, FaultVoiceUnsupported
}

func (e *Engine) noteOnBandVoice(v *voiceSlot, note, velocity uint8, slide, accent bool) error {
	return engineError("unknown voice kind")
}

func (e *Engine) noteOnBandVoicePattern(track int, p *patternTrack, event seq.Event) bool {
	return false
}

func (e *Engine) releaseBandVoicePattern(track int) {}

func (e *Engine) noteOffBandVoice(v *voiceSlot, lane uint16) {}

func (e *Engine) resetBandVoice(v *voiceSlot) {}
