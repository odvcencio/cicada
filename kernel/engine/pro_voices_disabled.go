//go:build tinygo

package engine

import (
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/seq"
)

const proVoicesEnabled = false

type trackProVoices struct{}
type voiceSlotProVoices struct{}
type sceneTrackProVoices struct{}

func isProVoiceKind(kind VoiceKind) bool {
	return false
}

func isProVoiceParam(id kernel.ParamID) bool {
	return false
}

func (e *Engine) initProVoice(track int, spec *TrackConfig) (int, error) {
	return 0, engineError("unknown voice kind")
}

func (e *Engine) renderProVoice(v *voiceSlot) (float32, float32, uint16) {
	return 0, 0, FaultVoiceUnsupported
}

func (e *Engine) noteOnProVoice(v *voiceSlot, note, velocity uint8, slide bool) error {
	return engineError("unknown voice kind")
}

func (e *Engine) noteOnProVoicePattern(track int, p *patternTrack, event seq.Event) bool {
	return false
}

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
