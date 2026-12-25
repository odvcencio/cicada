//go:build !tinygo

package engine

import (
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/dsp/granular"
	"m31labs.dev/cicada/kernel/dsp/wavetable"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/analog"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/kernel/voice/perc"
	"m31labs.dev/cicada/kernel/voice/plucked"
	"m31labs.dev/cicada/kernel/voice/solo"
	"m31labs.dev/cicada/kernel/voice/vocalwind"
)

const proVoicesEnabled = true

type configProVoices struct {
	CompMusicStudio     *fx.CompStudioParams     `json:",omitempty"`
	DelayAStudio        *fx.DelayStudioParams    `json:",omitempty"`
	MasterLimiterStudio *pro.LimiterStudioParams `json:",omitempty"`
}

// HasCompMusicStudio reports whether the music bus compressor enables native studio options.
func (c *Config) HasCompMusicStudio() bool {
	return c != nil && c.CompMusicStudio != nil && !c.CompMusicStudio.IsLegacy()
}

// HasDelayAStudio reports whether the delay return enables native studio options.
func (c *Config) HasDelayAStudio() bool {
	return c != nil && c.DelayAStudio != nil && !c.DelayAStudio.IsLegacy()
}

// HasMasterLimiterStudio reports whether the master chain limiter enables native studio options.
func (c *Config) HasMasterLimiterStudio() bool {
	return c != nil && c.MasterLimiterStudio != nil && !c.MasterLimiterStudio.IsLegacy()
}

func applyCompMusicStudio(comp *fx.Compressor, cfg *Config) error {
	if cfg == nil || cfg.CompMusicStudio == nil || cfg.CompMusicStudio.IsLegacy() {
		return nil
	}
	return comp.SetStudio(*cfg.CompMusicStudio)
}

func applyDelayAStudio(d *fx.Delay, cfg *Config) error {
	if cfg == nil || cfg.DelayAStudio == nil || cfg.DelayAStudio.IsLegacy() {
		return nil
	}
	return d.SetStudio(*cfg.DelayAStudio)
}

type trackProVoices struct {
	Wavetable      *wavetable.Params      `json:",omitempty"`
	Granular       *granular.Params       `json:",omitempty"`
	GranularStudio *granular.StudioParams `json:",omitempty"`
	DrumStudio     *drum.StudioParams     `json:",omitempty"`
	Plucked        *plucked.Params        `json:",omitempty"`
	Choir          *vocalwind.ChoirParams `json:",omitempty"`
	Wind           *vocalwind.WindParams  `json:",omitempty"`
	Orch           *perc.OrchParams       `json:",omitempty"`
	HandPerc       *perc.HandParams       `json:",omitempty"`
	Analog         *analog.Params         `json:",omitempty"`
	SoloVoice      *solo.Params           `json:",omitempty"`
	DriveStudio    *fx.DriveStudioParams  `json:",omitempty"`
}

// HasDrumStudio reports whether the track enables the native studio drum engine.
func (t *TrackConfig) HasDrumStudio() bool {
	return t != nil && t.DrumStudio != nil && !t.DrumStudio.IsLegacy()
}

// HasDriveStudio reports whether the track's single-stage drive enables native studio options.
func (t *TrackConfig) HasDriveStudio() bool {
	return t != nil && t.DriveStudio != nil && !t.DriveStudio.IsLegacy()
}

func applyDrumStudio(k *drum.Kit, spec *TrackConfig) error {
	if spec == nil || spec.DrumStudio == nil || spec.DrumStudio.IsLegacy() {
		return nil
	}
	return k.SetStudio(*spec.DrumStudio)
}

func applyDriveStudio(d *fx.Drive, spec *TrackConfig) error {
	if spec == nil || spec.DriveStudio == nil || spec.DriveStudio.IsLegacy() {
		return nil
	}
	return d.SetStudio(*spec.DriveStudio)
}

type voiceSlotProVoices struct {
	wavetable            *wavetable.Voice
	wavetableTarget      wavetable.Params
	granular             *granular.Voice
	granularTarget       granular.Params
	granularStudioTarget granular.StudioParams
	plucked              *plucked.Synth
	pluckedTarget        plucked.Params
	choir                *vocalwind.Choir
	choirTarget          vocalwind.ChoirParams
	wind                 *vocalwind.Wind
	windTarget           vocalwind.WindParams
	orch                 *perc.Orch
	orchTarget           perc.OrchParams
	handPerc             *perc.HandPerc
	analog               *analog.Synth
	analogTarget         analog.Params
	solo                 *solo.Synth
	soloTarget           solo.Params
}

type sceneTrackProVoices struct {
	wavetable      wavetable.Params
	granular       granular.Params
	granularStudio granular.StudioParams
	plucked        plucked.Params
	choir          vocalwind.ChoirParams
	wind           vocalwind.WindParams
	orch           perc.OrchParams
	analog         analog.Params
	solo           solo.Params
}

func isProVoiceKind(kind VoiceKind) bool {
	return kind == VoiceWavetable || kind == VoiceGranular ||
		kind == VoicePlucked || kind == VoiceChoir || kind == VoiceWind ||
		kind == VoiceOrch || kind == VoiceHandPerc || kind == VoiceAnalog ||
		kind == VoiceSolo
}

func isProDrumVoiceKind(kind VoiceKind) bool {
	return kind == VoiceHandPerc
}

func isWavetableParam(id kernel.ParamID) bool {
	return (id >= kernel.ParamWavetableTable && id <= kernel.ParamWavetableOctave) ||
		(id >= kernel.ParamWavetableFilter && id <= kernel.ParamWavetableLfoPitch)
}

func isStudioVoiceLiveParam(id kernel.ParamID) bool {
	return id >= kernel.ParamGranularShimmer && id <= kernel.ParamSoloGlide
}

func isProVoiceParam(id kernel.ParamID) bool {
	return (isWavetableParam(id) && kernel.Params[id].Live) ||
		(id >= kernel.ParamGranularDensity && id <= kernel.ParamGranularGain && kernel.Params[id].Live) ||
		(isStudioVoiceLiveParam(id) && kernel.Params[id].Live)
}

func (e *Engine) initProVoice(track int, spec *TrackConfig, cfg *Config) (int, error) {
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
		studio := granular.DefaultStudioParams()
		if spec.GranularStudio != nil {
			studio = *spec.GranularStudio
		}
		if !studio.IsLegacy() {
			if err := voice.SetStudio(studio); err != nil {
				return 0, err
			}
		}
		v.granular = voice
		v.granularTarget = params
		v.granularStudioTarget = studio
		return granular.MaxVoices, nil
	case VoicePlucked:
		params := plucked.DefaultBassParams()
		if spec.Plucked != nil {
			params = *spec.Plucked
		}
		seed := cfg.Seed ^ uint32(track+1)*0x9e3779b9
		voice, err := plucked.New(e.sampleRate, seed, params)
		if err != nil {
			return 0, err
		}
		v.plucked = voice
		v.pluckedTarget = params
		if params.Profile.IsBass() {
			return 4, nil
		}
		return 6, nil
	case VoiceChoir:
		params := vocalwind.DefaultChoirParams()
		if spec.Choir != nil {
			params = *spec.Choir
		}
		seed := cfg.Seed ^ uint32(track+1)*0x9e3779b9
		voice, err := vocalwind.NewChoir(e.sampleRate, seed, params)
		if err != nil {
			return 0, err
		}
		v.choir = voice
		v.choirTarget = params
		return params.Desks, nil
	case VoiceWind:
		params := vocalwind.DefaultWindParams()
		if spec.Wind != nil {
			params = *spec.Wind
		}
		seed := cfg.Seed ^ uint32(track+1)*0x9e3779b9
		voice, err := vocalwind.NewWind(e.sampleRate, seed, params)
		if err != nil {
			return 0, err
		}
		v.wind = voice
		v.windTarget = params
		return 2, nil
	case VoiceOrch:
		params := perc.DefaultOrchParams()
		if spec.Orch != nil {
			params = *spec.Orch
		}
		seed := cfg.Seed ^ uint32(track+1)*0x9e3779b9
		voice, err := perc.NewOrch(e.sampleRate, seed, params)
		if err != nil {
			return 0, err
		}
		v.orch = voice
		v.orchTarget = params
		return 4, nil
	case VoiceHandPerc:
		e.patterns[track].drumSlots = new([16][drum.LaneCount]seq.Pattern)
		for slot := range e.patterns[track].drumSlots {
			for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
				e.patterns[track].drumSlots[slot][lane] = e.patterns[track].slots[slot]
			}
		}
		params := perc.DefaultHandParams()
		if spec.HandPerc != nil {
			params = *spec.HandPerc
		}
		seed := cfg.Seed ^ uint32(track+1)*0x9e3779b9
		voice, err := perc.NewHandPerc(e.sampleRate, seed, params)
		if err != nil {
			return 0, err
		}
		v.handPerc = voice
		return 4, nil
	case VoiceAnalog:
		params := analog.DefaultParams()
		if spec.Analog != nil {
			params = *spec.Analog
		}
		seed := cfg.Seed ^ uint32(track+1)*0x9e3779b9
		voice, err := analog.New(e.sampleRate, seed, params)
		if err != nil {
			return 0, err
		}
		v.analog = voice
		v.analogTarget = params
		return 6, nil
	case VoiceSolo:
		params := solo.DefaultParams()
		if spec.SoloVoice != nil {
			params = *spec.SoloVoice
		}
		seed := cfg.Seed ^ uint32(track+1)*0x9e3779b9
		voice, err := solo.New(e.sampleRate, seed, params)
		if err != nil {
			return 0, err
		}
		v.solo = voice
		v.soloTarget = params
		return 4, nil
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
	case VoicePlucked:
		if v.plucked == nil {
			return 0, 0, FaultVoiceUnsupported
		}
		l, r := v.plucked.NextStereo()
		return l, r, 0
	case VoiceChoir:
		if v.choir == nil {
			return 0, 0, FaultVoiceUnsupported
		}
		l, r := v.choir.NextStereo()
		return l, r, 0
	case VoiceWind:
		if v.wind == nil {
			return 0, 0, FaultVoiceUnsupported
		}
		l, r := v.wind.NextStereo()
		return l, r, 0
	case VoiceOrch:
		if v.orch == nil {
			return 0, 0, FaultVoiceUnsupported
		}
		l, r := v.orch.NextStereo()
		return l, r, 0
	case VoiceHandPerc:
		if v.handPerc == nil {
			return 0, 0, FaultVoiceUnsupported
		}
		l, r := v.handPerc.NextStereo()
		return l, r, 0
	case VoiceAnalog:
		if v.analog == nil {
			return 0, 0, FaultVoiceUnsupported
		}
		l, r := v.analog.NextStereo()
		return l, r, 0
	case VoiceSolo:
		if v.solo == nil {
			return 0, 0, FaultVoiceUnsupported
		}
		l, r := v.solo.NextStereo()
		return l, r, 0
	default:
		return 0, 0, FaultVoiceUnsupported
	}
}

func (e *Engine) noteOnProVoice(v *voiceSlot, note, velocity uint8, slide, accent bool) error {
	switch v.kind {
	case VoiceWavetable:
		return v.wavetable.NoteOn(note, velocity, slide)
	case VoiceGranular:
		return v.granular.NoteOn(note, velocity, slide)
	case VoicePlucked:
		if v.plucked == nil {
			return engineError("unsupported pro voice")
		}
		v.plucked.NoteOn(int(note), velocity, slide, accent)
		return nil
	case VoiceChoir:
		if v.choir == nil {
			return engineError("unsupported pro voice")
		}
		v.choir.NoteOn(int(note), velocity, slide, accent)
		return nil
	case VoiceWind:
		if v.wind == nil {
			return engineError("unsupported pro voice")
		}
		v.wind.NoteOn(int(note), velocity, slide, accent)
		return nil
	case VoiceOrch:
		if v.orch == nil {
			return engineError("unsupported pro voice")
		}
		v.orch.NoteOn(int(note), velocity, slide, accent)
		return nil
	case VoiceHandPerc:
		if v.handPerc == nil || note >= uint8(drum.LaneCount) {
			return engineError("unsupported pro voice")
		}
		v.handPerc.Hit(note, velocity, accent)
		return nil
	case VoiceAnalog:
		if v.analog == nil {
			return engineError("unsupported pro voice")
		}
		v.analog.NoteOn(int(note), velocity, slide, accent)
		return nil
	case VoiceSolo:
		if v.solo == nil {
			return engineError("unsupported pro voice")
		}
		v.solo.NoteOn(int(note), velocity, slide, accent)
		return nil
	default:
		return engineError("unsupported pro voice")
	}
}

func (e *Engine) noteOnProVoicePattern(track int, p *patternTrack, event seq.Event) bool {
	v := &e.voices[track]
	if v.kind == VoiceHandPerc {
		if v.handPerc == nil || event.Note >= uint8(drum.LaneCount) {
			e.fault(FaultScheduledNote)
			return false
		}
		v.handPerc.Hit(event.Note, event.Velocity, event.Accent)
		return true
	}
	count := event.NoteCount
	if count == 0 {
		count = 1
	}
	legatoInPlace := event.Slide && p.playingNote != 0 && p.playingPitchCount == 1 && count == 1 &&
		(v.kind == VoicePlucked || v.kind == VoiceChoir || v.kind == VoiceWind || v.kind == VoiceAnalog || v.kind == VoiceSolo)
	if event.Slide && p.playingNote != 0 && !legatoInPlace {
		e.releaseProVoicePattern(track)
	}
	p.playingPitches, p.playingPitchCount = event.Notes, event.NoteCount
	if p.playingPitchCount == 0 {
		p.playingPitches[0], p.playingPitchCount = event.Note, 1
	}
	slide := event.Slide && (v.kind == VoiceWavetable || v.kind == VoicePlucked || v.kind == VoiceChoir || v.kind == VoiceWind || v.kind == VoiceAnalog || v.kind == VoiceSolo)
	for n := uint8(0); n < p.playingPitchCount; n++ {
		if e.noteOnProVoice(v, p.playingPitches[n], event.Velocity, slide && n == 0, event.Accent) != nil {
			e.fault(FaultScheduledNote)
			return false
		}
	}
	return true
}

func (e *Engine) applyProVoiceExpression(track int, params seq.Expression) {
	v := &e.voices[track]
	switch v.kind {
	case VoicePlucked:
		if v.plucked != nil {
			if params.Set {
				v.plucked.SetPitchBend(float64(params.PitchCents))
			} else {
				v.plucked.SetPitchBend(0)
			}
		}
	case VoiceChoir:
		if v.choir != nil {
			if params.Set {
				v.choir.SetPressure(float64(params.Pressure))
			} else {
				v.choir.SetPressure(0.50)
			}
		}
	case VoiceWind:
		if v.wind != nil {
			if params.Set {
				v.wind.SetPressure(float64(params.Pressure))
			} else {
				v.wind.SetPressure(0.50)
			}
		}
	case VoiceAnalog:
		if v.analog != nil {
			if params.Set {
				v.analog.SetPressure(float64(params.Pressure))
			} else {
				v.analog.SetPressure(0)
			}
		}
	case VoiceSolo:
		if v.solo != nil {
			if params.Set {
				v.solo.SetPitchBend(float64(params.PitchCents))
				v.solo.SetPressure(float64(params.Pressure))
			} else {
				v.solo.SetPitchBend(0)
				v.solo.SetPressure(0.50)
			}
		}
	}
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
	case VoicePlucked:
		if v.plucked != nil {
			if lane == 0xffff {
				v.plucked.AllNotesOff()
			} else {
				v.plucked.NoteOff(int(lane))
			}
		}
	case VoiceChoir:
		if v.choir != nil {
			if lane == 0xffff {
				v.choir.AllNotesOff()
			} else {
				v.choir.NoteOff(int(lane))
			}
		}
	case VoiceWind:
		if v.wind != nil {
			if lane == 0xffff {
				v.wind.AllNotesOff()
			} else {
				v.wind.NoteOff(int(lane))
			}
		}
	case VoiceOrch:
		if v.orch != nil {
			if lane == 0xffff {
				v.orch.AllNotesOff()
			} else {
				v.orch.NoteOff(int(lane))
			}
		}
	case VoiceHandPerc:
		if v.handPerc != nil {
			if lane < uint16(drum.LaneCount) {
				v.handPerc.Release(uint8(lane))
			} else {
				for l := uint8(0); l < uint8(drum.LaneCount); l++ {
					v.handPerc.Release(l)
				}
			}
		}
	case VoiceAnalog:
		if v.analog != nil {
			if lane == 0xffff {
				v.analog.AllNotesOff()
			} else {
				v.analog.NoteOff(int(lane))
			}
		}
	case VoiceSolo:
		if v.solo != nil {
			if lane == 0xffff {
				v.solo.AllNotesOff()
			} else {
				v.solo.NoteOff(int(lane))
			}
		}
	}
}

func (e *Engine) resetProVoice(v *voiceSlot) {
	switch v.kind {
	case VoiceWavetable:
		v.wavetable.Reset()
	case VoiceGranular:
		v.granular.Reset()
	case VoicePlucked:
		if v.plucked != nil {
			v.plucked.Reset()
		}
	case VoiceChoir:
		if v.choir != nil {
			v.choir.Reset()
		}
	case VoiceWind:
		if v.wind != nil {
			v.wind.Reset()
		}
	case VoiceOrch:
		if v.orch != nil {
			v.orch.Reset()
		}
	case VoiceHandPerc:
		if v.handPerc != nil {
			v.handPerc.Reset()
		}
	case VoiceAnalog:
		if v.analog != nil {
			v.analog.Reset()
		}
	case VoiceSolo:
		if v.solo != nil {
			v.solo.Reset()
		}
	}
}

func (e *Engine) setProVoiceParam(v *voiceSlot, id kernel.ParamID, value float32, immediate bool, alpha float32) bool {
	if isWavetableParam(id) {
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
		case kernel.ParamWavetableDrive:
			p.Drive = float64(value)
		case kernel.ParamWavetableSub:
			p.Sub = float64(value)
		case kernel.ParamWavetableVelCutoff:
			p.VelCutoff = float64(value)
		case kernel.ParamWavetableKeytrack:
			p.Keytrack = float64(value)
		case kernel.ParamWavetableMorphEnv:
			p.MorphEnv = float64(value)
		case kernel.ParamWavetableLfoRate:
			p.LFORate = float64(value)
		case kernel.ParamWavetableLfoMorph:
			p.LFOMorph = float64(value)
		case kernel.ParamWavetableLfoCutoff:
			p.LFOCutoff = float64(value)
		case kernel.ParamWavetableLfoPitch:
			p.LFOPitch = float64(value)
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
	if id >= kernel.ParamGranularShimmer && id <= kernel.ParamGranularWidth {
		if v.kind != VoiceGranular || v.granular == nil {
			return false
		}
		sp := v.granularStudioTarget
		switch id {
		case kernel.ParamGranularShimmer:
			sp.Shimmer = float64(value)
		case kernel.ParamGranularWarmth:
			sp.Warmth = float64(value)
		case kernel.ParamGranularWidth:
			sp.Width = float64(value)
		default:
			return false
		}
		if err := v.granular.SetStudio(sp); err != nil {
			return false
		}
		v.granularStudioTarget = sp
		return true
	}
	if id >= kernel.ParamAnalogTone && id <= kernel.ParamAnalogWidth {
		if v.kind != VoiceAnalog || v.analog == nil {
			return false
		}
		p := v.analogTarget
		switch id {
		case kernel.ParamAnalogTone:
			p.Tone = float64(value)
		case kernel.ParamAnalogRes:
			r := float64(value)
			if r > 0.95 && value <= float32(0.95) {
				r = 0.95
			}
			p.Res = r
		case kernel.ParamAnalogWarmth:
			p.Warmth = float64(value)
		case kernel.ParamAnalogChorus:
			p.Chorus = float64(value)
		case kernel.ParamAnalogWidth:
			p.Width = float64(value)
		default:
			return false
		}
		if err := v.analog.SetParams(p); err != nil {
			return false
		}
		v.analogTarget = p
		return true
	}
	if id >= kernel.ParamBassTone && id <= kernel.ParamPluckWidth {
		if v.kind != VoicePlucked || v.plucked == nil {
			return false
		}
		p := v.pluckedTarget
		switch id {
		case kernel.ParamBassTone, kernel.ParamPluckTone:
			p.Tone = float64(value)
		case kernel.ParamBassBody, kernel.ParamPluckBody:
			p.Body = float64(value)
		case kernel.ParamBassPluck, kernel.ParamPluckPluck:
			p.Pluck = float64(value)
		case kernel.ParamBassDamping, kernel.ParamPluckDamping:
			p.Damping = float64(value)
		case kernel.ParamBassFretNoise, kernel.ParamPluckFretNoise:
			p.FretNoise = float64(value)
		case kernel.ParamBassWidth, kernel.ParamPluckWidth:
			p.Width = float64(value)
		default:
			return false
		}
		if err := v.plucked.SetParams(p); err != nil {
			return false
		}
		v.pluckedTarget = p
		return true
	}
	if id >= kernel.ParamChoirBreath && id <= kernel.ParamChoirSpread {
		if v.kind != VoiceChoir || v.choir == nil {
			return false
		}
		p := v.choirTarget
		switch id {
		case kernel.ParamChoirBreath:
			p.Breath = float64(value)
		case kernel.ParamChoirVibrato:
			p.Vibrato = float64(value)
		case kernel.ParamChoirWarmth:
			p.Warmth = float64(value)
		case kernel.ParamChoirSpread:
			p.Spread = float64(value)
		default:
			return false
		}
		if err := v.choir.SetParams(p); err != nil {
			return false
		}
		v.choirTarget = p
		return true
	}
	if id >= kernel.ParamWindBreath && id <= kernel.ParamWindSpread {
		if v.kind != VoiceWind || v.wind == nil {
			return false
		}
		p := v.windTarget
		switch id {
		case kernel.ParamWindBreath:
			p.Breath = float64(value)
		case kernel.ParamWindVibrato:
			p.Vibrato = float64(value)
		case kernel.ParamWindBrightness:
			p.Brightness = float64(value)
		case kernel.ParamWindSpread:
			p.Spread = float64(value)
		default:
			return false
		}
		if err := v.wind.SetParams(p); err != nil {
			return false
		}
		v.windTarget = p
		return true
	}
	if id >= kernel.ParamOrchTone && id <= kernel.ParamOrchWidth {
		if v.kind != VoiceOrch || v.orch == nil {
			return false
		}
		p := v.orchTarget
		switch id {
		case kernel.ParamOrchTone:
			p.Tone = float64(value)
		case kernel.ParamOrchBody:
			p.Body = float64(value)
		case kernel.ParamOrchDecay:
			p.Decay = float64(value)
		case kernel.ParamOrchWidth:
			p.Width = float64(value)
		default:
			return false
		}
		if err := v.orch.SetParams(p); err != nil {
			return false
		}
		v.orchTarget = p
		return true
	}
	if id >= kernel.ParamSoloTone && id <= kernel.ParamSoloGlide {
		if v.kind != VoiceSolo || v.solo == nil {
			return false
		}
		p := v.soloTarget
		switch id {
		case kernel.ParamSoloTone:
			p.Tone = float64(value)
		case kernel.ParamSoloBody:
			p.Body = float64(value)
		case kernel.ParamSoloVibrato:
			p.Vibrato = float64(value)
		case kernel.ParamSoloExpression:
			p.Expression = float64(value)
		case kernel.ParamSoloPitchBend:
			p.PitchBend = float64(value)
		case kernel.ParamSoloGlide:
			p.GlideMs = float64(value)
		case kernel.ParamSoloWidth:
			p.Width = float64(value)
		default:
			return false
		}
		if err := v.solo.SetParams(p); err != nil {
			return false
		}
		v.soloTarget = p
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
		p.granularStudio = v.granularStudioTarget
	}
	if v.plucked != nil {
		p.plucked = v.pluckedTarget
	}
	if v.choir != nil {
		p.choir = v.choirTarget
	}
	if v.wind != nil {
		p.wind = v.windTarget
	}
	if v.orch != nil {
		p.orch = v.orchTarget
	}
	if v.analog != nil {
		p.analog = v.analogTarget
	}
	if v.solo != nil {
		p.solo = v.soloTarget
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
		v.granularStudioTarget = p.granularStudio
		if v.granular.SetStudio(p.granularStudio) != nil {
			return false
		}
	}
	if v.plucked != nil {
		v.pluckedTarget = p.plucked
		if v.plucked.SetParams(p.plucked) != nil {
			return false
		}
	}
	if v.choir != nil {
		v.choirTarget = p.choir
		if v.choir.SetParams(p.choir) != nil {
			return false
		}
	}
	if v.wind != nil {
		v.windTarget = p.wind
		if v.wind.SetParams(p.wind) != nil {
			return false
		}
	}
	if v.orch != nil {
		v.orchTarget = p.orch
		if v.orch.SetParams(p.orch) != nil {
			return false
		}
	}
	if v.analog != nil {
		v.analogTarget = p.analog
		if v.analog.SetParams(p.analog) != nil {
			return false
		}
	}
	if v.solo != nil {
		v.soloTarget = p.solo
		if v.solo.SetParams(p.solo) != nil {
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
	case kernel.ParamWavetableDrive:
		return float32(p.wavetable.Drive), true
	case kernel.ParamWavetableSub:
		return float32(p.wavetable.Sub), true
	case kernel.ParamWavetableVelCutoff:
		return float32(p.wavetable.VelCutoff), true
	case kernel.ParamWavetableKeytrack:
		return float32(p.wavetable.Keytrack), true
	case kernel.ParamWavetableMorphEnv:
		return float32(p.wavetable.MorphEnv), true
	case kernel.ParamWavetableLfoRate:
		return float32(p.wavetable.LFORate), true
	case kernel.ParamWavetableLfoMorph:
		return float32(p.wavetable.LFOMorph), true
	case kernel.ParamWavetableLfoCutoff:
		return float32(p.wavetable.LFOCutoff), true
	case kernel.ParamWavetableLfoPitch:
		return float32(p.wavetable.LFOPitch), true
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
	case kernel.ParamGranularShimmer:
		return float32(p.granularStudio.Shimmer), true
	case kernel.ParamGranularWarmth:
		return float32(p.granularStudio.Warmth), true
	case kernel.ParamGranularWidth:
		return float32(p.granularStudio.Width), true
	case kernel.ParamAnalogTone:
		return float32(p.analog.Tone), true
	case kernel.ParamAnalogRes:
		return float32(p.analog.Res), true
	case kernel.ParamAnalogWarmth:
		return float32(p.analog.Warmth), true
	case kernel.ParamAnalogChorus:
		return float32(p.analog.Chorus), true
	case kernel.ParamAnalogWidth:
		return float32(p.analog.Width), true
	case kernel.ParamBassTone, kernel.ParamPluckTone:
		return float32(p.plucked.Tone), true
	case kernel.ParamBassBody, kernel.ParamPluckBody:
		return float32(p.plucked.Body), true
	case kernel.ParamBassPluck, kernel.ParamPluckPluck:
		return float32(p.plucked.Pluck), true
	case kernel.ParamBassDamping, kernel.ParamPluckDamping:
		return float32(p.plucked.Damping), true
	case kernel.ParamBassFretNoise, kernel.ParamPluckFretNoise:
		return float32(p.plucked.FretNoise), true
	case kernel.ParamBassWidth, kernel.ParamPluckWidth:
		return float32(p.plucked.Width), true
	case kernel.ParamChoirBreath:
		return float32(p.choir.Breath), true
	case kernel.ParamChoirVibrato:
		return float32(p.choir.Vibrato), true
	case kernel.ParamChoirWarmth:
		return float32(p.choir.Warmth), true
	case kernel.ParamChoirSpread:
		return float32(p.choir.Spread), true
	case kernel.ParamWindBreath:
		return float32(p.wind.Breath), true
	case kernel.ParamWindVibrato:
		return float32(p.wind.Vibrato), true
	case kernel.ParamWindBrightness:
		return float32(p.wind.Brightness), true
	case kernel.ParamWindSpread:
		return float32(p.wind.Spread), true
	case kernel.ParamOrchTone:
		return float32(p.orch.Tone), true
	case kernel.ParamOrchBody:
		return float32(p.orch.Body), true
	case kernel.ParamOrchDecay:
		return float32(p.orch.Decay), true
	case kernel.ParamOrchWidth:
		return float32(p.orch.Width), true
	case kernel.ParamSoloTone:
		return float32(p.solo.Tone), true
	case kernel.ParamSoloBody:
		return float32(p.solo.Body), true
	case kernel.ParamSoloVibrato:
		return float32(p.solo.Vibrato), true
	case kernel.ParamSoloExpression:
		return float32(p.solo.Expression), true
	case kernel.ParamSoloWidth:
		return float32(p.solo.Width), true
	case kernel.ParamSoloPitchBend:
		return float32(p.solo.PitchBend), true
	case kernel.ParamSoloGlide:
		return float32(p.solo.GlideMs), true
	default:
		return 0, false
	}
}

func (e *Engine) proVoiceRouteValid(track uint8, id kernel.ParamID) error {
	if isWavetableParam(id) {
		if e.voices[track].kind != VoiceWavetable {
			return engineError("wavetable route on a track without the wavetable voice")
		}
		return nil
	}
	if (id >= kernel.ParamGranularSource && id <= kernel.ParamGranularOctave) || (id >= kernel.ParamGranularShimmer && id <= kernel.ParamGranularWidth) {
		if e.voices[track].kind != VoiceGranular {
			return engineError("granular route on a track without the granular voice")
		}
		return nil
	}
	if id >= kernel.ParamAnalogTone && id <= kernel.ParamAnalogWidth {
		if e.voices[track].kind != VoiceAnalog {
			return engineError("analog route on a track without the analog voice")
		}
		return nil
	}
	if id >= kernel.ParamBassTone && id <= kernel.ParamPluckWidth {
		if e.voices[track].kind != VoicePlucked {
			return engineError("plucked route on a track without a bass or pluck voice")
		}
		return nil
	}
	if id >= kernel.ParamChoirBreath && id <= kernel.ParamChoirSpread {
		if e.voices[track].kind != VoiceChoir {
			return engineError("choir route on a track without the choir voice")
		}
		return nil
	}
	if id >= kernel.ParamWindBreath && id <= kernel.ParamWindSpread {
		if e.voices[track].kind != VoiceWind {
			return engineError("wind route on a track without the wind voice")
		}
		return nil
	}
	if id >= kernel.ParamOrchTone && id <= kernel.ParamOrchWidth {
		if e.voices[track].kind != VoiceOrch {
			return engineError("orch route on a track without the orch voice")
		}
		return nil
	}
	if id >= kernel.ParamSoloTone && id <= kernel.ParamSoloGlide {
		if e.voices[track].kind != VoiceSolo {
			return engineError("solo route on a track without the solo voice")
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
	case kernel.ParamWavetableDrive:
		return float32(v.wavetableTarget.Drive), false
	case kernel.ParamWavetableSub:
		return float32(v.wavetableTarget.Sub), false
	case kernel.ParamWavetableVelCutoff:
		return float32(v.wavetableTarget.VelCutoff), false
	case kernel.ParamWavetableKeytrack:
		return float32(v.wavetableTarget.Keytrack), false
	case kernel.ParamWavetableMorphEnv:
		return float32(v.wavetableTarget.MorphEnv), false
	case kernel.ParamWavetableLfoRate:
		return float32(v.wavetableTarget.LFORate), false
	case kernel.ParamWavetableLfoMorph:
		return float32(v.wavetableTarget.LFOMorph), false
	case kernel.ParamWavetableLfoCutoff:
		return float32(v.wavetableTarget.LFOCutoff), false
	case kernel.ParamWavetableLfoPitch:
		return float32(v.wavetableTarget.LFOPitch), false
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
	case kernel.ParamGranularShimmer:
		return float32(v.granularStudioTarget.Shimmer), false
	case kernel.ParamGranularWarmth:
		return float32(v.granularStudioTarget.Warmth), false
	case kernel.ParamGranularWidth:
		return float32(v.granularStudioTarget.Width), false
	case kernel.ParamAnalogTone:
		return float32(v.analogTarget.Tone), false
	case kernel.ParamAnalogRes:
		return float32(v.analogTarget.Res), false
	case kernel.ParamAnalogWarmth:
		return float32(v.analogTarget.Warmth), false
	case kernel.ParamAnalogChorus:
		return float32(v.analogTarget.Chorus), false
	case kernel.ParamAnalogWidth:
		return float32(v.analogTarget.Width), false
	case kernel.ParamBassTone, kernel.ParamPluckTone:
		return float32(v.pluckedTarget.Tone), false
	case kernel.ParamBassBody, kernel.ParamPluckBody:
		return float32(v.pluckedTarget.Body), false
	case kernel.ParamBassPluck, kernel.ParamPluckPluck:
		return float32(v.pluckedTarget.Pluck), false
	case kernel.ParamBassDamping, kernel.ParamPluckDamping:
		return float32(v.pluckedTarget.Damping), false
	case kernel.ParamBassFretNoise, kernel.ParamPluckFretNoise:
		return float32(v.pluckedTarget.FretNoise), false
	case kernel.ParamBassWidth, kernel.ParamPluckWidth:
		return float32(v.pluckedTarget.Width), false
	case kernel.ParamChoirBreath:
		return float32(v.choirTarget.Breath), false
	case kernel.ParamChoirVibrato:
		return float32(v.choirTarget.Vibrato), false
	case kernel.ParamChoirWarmth:
		return float32(v.choirTarget.Warmth), false
	case kernel.ParamChoirSpread:
		return float32(v.choirTarget.Spread), false
	case kernel.ParamWindBreath:
		return float32(v.windTarget.Breath), false
	case kernel.ParamWindVibrato:
		return float32(v.windTarget.Vibrato), false
	case kernel.ParamWindBrightness:
		return float32(v.windTarget.Brightness), false
	case kernel.ParamWindSpread:
		return float32(v.windTarget.Spread), false
	case kernel.ParamOrchTone:
		return float32(v.orchTarget.Tone), false
	case kernel.ParamOrchBody:
		return float32(v.orchTarget.Body), false
	case kernel.ParamOrchDecay:
		return float32(v.orchTarget.Decay), false
	case kernel.ParamOrchWidth:
		return float32(v.orchTarget.Width), false
	case kernel.ParamSoloTone:
		return float32(v.soloTarget.Tone), false
	case kernel.ParamSoloBody:
		return float32(v.soloTarget.Body), false
	case kernel.ParamSoloVibrato:
		return float32(v.soloTarget.Vibrato), false
	case kernel.ParamSoloExpression:
		return float32(v.soloTarget.Expression), false
	case kernel.ParamSoloWidth:
		return float32(v.soloTarget.Width), false
	case kernel.ParamSoloPitchBend:
		return float32(v.soloTarget.PitchBend), false
	case kernel.ParamSoloGlide:
		return float32(v.soloTarget.GlideMs), false
	default:
		return 0, false
	}
}
