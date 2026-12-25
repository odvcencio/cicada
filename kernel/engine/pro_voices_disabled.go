//go:build tinygo

package engine

import (
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
)

const proVoicesEnabled = false

type configProVoices struct{}
type trackProVoices struct{}
type voiceSlotProVoices struct{}
type sceneTrackProVoices struct{}

// HasCompMusicStudio reports whether the music bus compressor enables native studio options.
func (c *Config) HasCompMusicStudio() bool { return false }

// HasDelayAStudio reports whether the delay return enables native studio options.
func (c *Config) HasDelayAStudio() bool { return false }

// HasMasterLimiterStudio reports whether the master chain limiter enables native studio options.
func (c *Config) HasMasterLimiterStudio() bool { return false }

func applyCompMusicStudio(*fx.Compressor, *Config) error { return nil }

func applyDelayAStudio(*fx.Delay, *Config) error { return nil }

// HasDrumStudio reports whether the track enables the native studio drum engine.
func (t *TrackConfig) HasDrumStudio() bool { return false }

// HasDriveStudio reports whether the track's single-stage drive enables native studio options.
func (t *TrackConfig) HasDriveStudio() bool { return false }

func applyDrumStudio(*drum.Kit, *TrackConfig) error { return nil }

func applyDriveStudio(*fx.Drive, *TrackConfig) error { return nil }

func isProVoiceKind(kind VoiceKind) bool {
	return false
}

func isProDrumVoiceKind(kind VoiceKind) bool {
	return false
}

func isProVoiceParam(id kernel.ParamID) bool {
	return false
}

func (e *Engine) initProVoice(track int, spec *TrackConfig, cfg *Config) (int, error) {
	return 0, engineError("unknown voice kind")
}

func (e *Engine) renderProVoice(v *voiceSlot) (float32, float32, uint16) {
	return 0, 0, FaultVoiceUnsupported
}

func (e *Engine) noteOnProVoice(v *voiceSlot, note, velocity uint8, slide, accent bool) error {
	return engineError("unknown voice kind")
}

func (e *Engine) noteOnProVoicePattern(track int, p *patternTrack, event seq.Event) bool {
	return false
}

func (e *Engine) applyProVoiceExpression(track int, params seq.Expression) {}

func (e *Engine) releaseProVoicePattern(track int) {}

func (e *Engine) noteOffProVoice(v *voiceSlot, lane uint16) {}

func (e *Engine) resetProVoice(v *voiceSlot) {}

func (e *Engine) setProVoiceParam(v *voiceSlot, id kernel.ParamID, value float32, immediate bool, alpha float32) bool {
	return false
}

func (e *Engine) captureProVoiceScene(v *voiceSlot, p *sceneTrackParameters) {}

func (e *Engine) restoreProVoiceScene(v *voiceSlot, p *sceneTrackParameters) bool {
	return false
}

func (e *Engine) authoredProVoiceValue(p *sceneTrackParameters, id kernel.ParamID) (float32, bool) {
	return 0, false
}

func (e *Engine) proVoiceRouteValid(track uint8, id kernel.ParamID) error {
	return engineError("unknown voice kind")
}

func (e *Engine) proVoiceRouteBase(v *voiceSlot, id kernel.ParamID) (float32, bool) {
	return 0, false
}
