//go:build !tinygo

package engine

import (
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/dsp/granular"
	"m31labs.dev/cicada/kernel/dsp/wavetable"
	"m31labs.dev/cicada/kernel/seq"
)

const proVoicesEnabled = true

type trackProVoices struct {
	Wavetable *wavetable.Params `json:",omitempty"`
	Granular  *granular.Params  `json:",omitempty"`
}

type voiceSlotProVoices struct {
	wavetable       *wavetable.Voice
	wavetableTarget wavetable.Params
	granular        *granular.Voice
	granularTarget  granular.Params
}

type sceneTrackProVoices struct {
	wavetable wavetable.Params
	granular  granular.Params
}

func isProVoiceKind(kind VoiceKind) bool {
	return kind == VoiceWavetable || kind == VoiceGranular
}

func isProVoiceParam(id kernel.ParamID) bool {
	return (id >= kernel.ParamWavetableMorph && id <= kernel.ParamWavetableGain && kernel.Params[id].Live) ||
		(id >= kernel.ParamGranularDensity && id <= kernel.ParamGranularGain && kernel.Params[id].Live)
}

func (e *Engine) initProVoice(track int, spec *TrackConfig) (int, error) {
	v := &e.voices[track]
	switch spec.Kind {
	case VoiceWavetable:
		params := wavetable.DefaultParams()
		if spec.Wavetable != nil {
			params = *spec.Wavetable
		}
		voice, err := wavetable.New(e.sampleRate, params)
		if err != nil {
			return 0, err
		}
		v.wavetable = voice
		v.wavetableTarget = params
		return wavetable.MaxVoices, nil
	case VoiceGranular:
		params := granular.DefaultParams()
		if spec.Granular != nil {
			params = *spec.Granular
		}
		voice, err := granular.New(e.sampleRate, params)
		if err != nil {
			return 0, err
		}
		v.granular = voice
		v.granularTarget = params
		return granular.MaxVoices, nil
	default:
		return 0, engineError("unknown pro voice kind")
	}
}

func (e *Engine) renderProVoice(v *voiceSlot) (float32, float32, uint16) {
	switch v.kind {
	case VoiceWavetable:
		l, r := v.wavetable.NextStereo()
		if v.wavetable.Fault() {
			return 0, 0, FaultParam
		}
		return l, r, 0
	case VoiceGranular:
		l, r := v.granular.NextStereo()
		if v.granular.Fault() {
			return 0, 0, FaultParam
		}
		return l, r, 0
	default:
		return 0, 0, FaultVoiceUnsupported
	}
}

func (e *Engine) noteOnProVoice(v *voiceSlot, note, velocity uint8, slide bool) error {
	switch v.kind {
	case VoiceWavetable:
		return v.wavetable.NoteOn(note, velocity, slide)
	case VoiceGranular:
		return v.granular.NoteOn(note, velocity, slide)
	default:
		return engineError("unsupported pro voice")
	}
}

func (e *Engine) noteOnProVoicePattern(track int, p *patternTrack, event seq.Event) bool {
	v := &e.voices[track]
	if event.Slide && p.playingNote != 0 {
		e.releaseProVoicePattern(track)
	}
	p.playingPitches, p.playingPitchCount = event.Notes, event.NoteCount
	if p.playingPitchCount == 0 {
		p.playingPitches[0], p.playingPitchCount = event.Note, 1
	}
	for n := uint8(0); n < p.playingPitchCount; n++ {
		if e.noteOnProVoice(v, p.playingPitches[n], event.Velocity, false) != nil {
			e.fault(FaultScheduledNote)
			return false
		}
	}
	return true
}

func (e *Engine) releaseProVoicePattern(track int) {
	v, p := &e.voices[track], &e.patterns[track]
	for n := uint8(0); n < p.playingPitchCount; n++ {
		if p.playingPitches[n] < 128 && (p.performed == nil || p.performed.live[p.playingPitches[n]/64]&(uint64(1)<<(p.playingPitches[n]%64)) == 0) {
			e.noteOffProVoice(v, uint16(p.playingPitches[n]))
		}
	}
	p.playingPitchCount = 0
}

func (e *Engine) noteOffProVoice(v *voiceSlot, lane uint16) {
	switch v.kind {
	case VoiceWavetable:
		if lane == 0xffff {
			v.wavetable.AllNotesOff()
		} else {
			v.wavetable.NoteOff(uint8(lane))
		}
	case VoiceGranular:
		if lane == 0xffff {
			v.granular.AllNotesOff()
		} else {
			v.granular.NoteOff(uint8(lane))
		}
	}
}

func (e *Engine) resetProVoice(v *voiceSlot) {
	switch v.kind {
	case VoiceWavetable:
		v.wavetable.Reset()
	case VoiceGranular:
		v.granular.Reset()
	}
}

func (e *Engine) setProVoiceParam(v *voiceSlot, id kernel.ParamID, value float32, immediate bool, alpha float32) bool {
	if id >= kernel.ParamWavetableTable && id <= kernel.ParamWavetableOctave {
		if v.kind != VoiceWavetable || v.wavetable == nil {
			return false
		}
		p := v.wavetableTarget
		switch id {
		case kernel.ParamWavetableMorph:
			p.Morph = float64(value)
		case kernel.ParamWavetableDetune:
			p.Detune = float64(value)
		case kernel.ParamWavetableCutoff:
			p.Cutoff = float64(value)
		case kernel.ParamWavetableRes:
			r := float64(value)
			if r > 0.98 && value <= float32(0.98) {
				r = 0.98
			}
			p.Res = r
		case kernel.ParamWavetableEnvAmt:
			p.EnvAmt = float64(value)
		case kernel.ParamWavetableGain:
			p.Gain = float64(value)
		default:
			return false
		}
		var err error
		if immediate {
			err = v.wavetable.SetParams(p)
		} else {
			err = v.wavetable.SetParamsTarget(p, float64(alpha))
		}
		if err != nil {
			return false
		}
		v.wavetableTarget = p
		return true
	}
	if id >= kernel.ParamGranularSource && id <= kernel.ParamGranularOctave {
		if v.kind != VoiceGranular || v.granular == nil {
			return false
		}
		p := v.granularTarget
		switch id {
		case kernel.ParamGranularDensity:
			p.Density = float64(value)
		case kernel.ParamGranularGrainMs:
			p.GrainMS = float64(value)
		case kernel.ParamGranularPosition:
			p.Position = float64(value)
		case kernel.ParamGranularSpray:
			p.Spray = float64(value)
		case kernel.ParamGranularPitch:
			p.Pitch = float64(value)
		case kernel.ParamGranularSpread:
			p.Spread = float64(value)
		case kernel.ParamGranularGain:
			p.Gain = float64(value)
		default:
			return false
		}
		var err error
		if immediate {
			err = v.granular.SetParams(p)
		} else {
			err = v.granular.SetParamsTarget(p, float64(alpha))
		}
		if err != nil {
			return false
		}
		v.granularTarget = p
		return true
	}
	return false
}

func (e *Engine) captureProVoiceScene(v *voiceSlot, p *sceneTrackParameters) {
	if v.wavetable != nil {
		p.wavetable = v.wavetableTarget
	}
	if v.granular != nil {
		p.granular = v.granularTarget
	}
}

func (e *Engine) restoreProVoiceScene(v *voiceSlot, p *sceneTrackParameters) bool {
	if v.wavetable != nil {
		v.wavetableTarget = p.wavetable
		if v.wavetable.SetParams(p.wavetable) != nil {
			return false
		}
	}
	if v.granular != nil {
		v.granularTarget = p.granular
		if v.granular.SetParams(p.granular) != nil {
			return false
		}
	}
	return true
}

func (e *Engine) authoredProVoiceValue(p *sceneTrackParameters, id kernel.ParamID) (float32, bool) {
	switch id {
	case kernel.ParamWavetableMorph:
		return float32(p.wavetable.Morph), true
	case kernel.ParamWavetableDetune:
		return float32(p.wavetable.Detune), true
	case kernel.ParamWavetableCutoff:
		return float32(p.wavetable.Cutoff), true
	case kernel.ParamWavetableRes:
		return float32(p.wavetable.Res), true
	case kernel.ParamWavetableEnvAmt:
		return float32(p.wavetable.EnvAmt), true
	case kernel.ParamWavetableGain:
		return float32(p.wavetable.Gain), true
	case kernel.ParamGranularDensity:
		return float32(p.granular.Density), true
	case kernel.ParamGranularGrainMs:
		return float32(p.granular.GrainMS), true
	case kernel.ParamGranularPosition:
		return float32(p.granular.Position), true
	case kernel.ParamGranularSpray:
		return float32(p.granular.Spray), true
	case kernel.ParamGranularPitch:
		return float32(p.granular.Pitch), true
	case kernel.ParamGranularSpread:
		return float32(p.granular.Spread), true
	case kernel.ParamGranularGain:
		return float32(p.granular.Gain), true
	default:
		return 0, false
	}
}

func (e *Engine) proVoiceRouteValid(track uint8, id kernel.ParamID) error {
	if id >= kernel.ParamWavetableTable && id <= kernel.ParamWavetableOctave {
		if e.voices[track].kind != VoiceWavetable {
			return engineError("wavetable route on a track without the wavetable voice")
		}
		return nil
	}
	if id >= kernel.ParamGranularSource && id <= kernel.ParamGranularOctave {
		if e.voices[track].kind != VoiceGranular {
			return engineError("granular route on a track without the granular voice")
		}
		return nil
	}
	return nil
}

func (e *Engine) proVoiceRouteBase(v *voiceSlot, id kernel.ParamID) (float32, bool) {
	switch id {
	case kernel.ParamWavetableMorph:
		return float32(v.wavetableTarget.Morph), false
	case kernel.ParamWavetableDetune:
		return float32(v.wavetableTarget.Detune), false
	case kernel.ParamWavetableCutoff:
		return float32(v.wavetableTarget.Cutoff), false
	case kernel.ParamWavetableRes:
		return float32(v.wavetableTarget.Res), false
	case kernel.ParamWavetableEnvAmt:
		return float32(v.wavetableTarget.EnvAmt), false
	case kernel.ParamWavetableGain:
		return float32(v.wavetableTarget.Gain), false
	case kernel.ParamGranularDensity:
		return float32(v.granularTarget.Density), false
	case kernel.ParamGranularGrainMs:
		return float32(v.granularTarget.GrainMS), false
	case kernel.ParamGranularPosition:
		return float32(v.granularTarget.Position), false
	case kernel.ParamGranularSpray:
		return float32(v.granularTarget.Spray), false
	case kernel.ParamGranularPitch:
		return float32(v.granularTarget.Pitch), false
	case kernel.ParamGranularSpread:
		return float32(v.granularTarget.Spread), false
	case kernel.ParamGranularGain:
		return float32(v.granularTarget.Gain), false
	default:
		return 0, false
	}
}
