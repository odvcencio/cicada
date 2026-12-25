//go:build !tinygo

package engine

import (
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/ampcab"
	"m31labs.dev/cicada/kernel/fx/chorus"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/fx/tape"
)

// sidechainKinds names the inserts that take an external key, for the refusal
// message. The core build keeps its original text, so its bytes do not change.
const sidechainKinds = "compressor, dynamic EQ or gate"

const (
	inlineTimeFXEnabled = true
	inlineTapeWet       = 0.25
	inlineTapeDry       = 1.0 - inlineTapeWet
)

type trackEffectExtra struct {
	EQBands   [3]pro.Band          `json:",omitempty"`
	DynamicEQ *[4]pro.DynamicBand  `json:",omitempty"`
	Delay     *fx.DelayParams      `json:",omitempty"`
	Tape      *tape.Params         `json:",omitempty"`
	Reverb    *fx.ReverbParams     `json:",omitempty"`
	Multiband *pro.MultibandParams `json:",omitempty"`
	Phaser    *pro.PhaserParams    `json:",omitempty"`
	Gate      *pro.GateParams      `json:",omitempty"`
	Bitcrush  *pro.BitcrushParams  `json:",omitempty"`
	Clipper   *pro.ClipperParams   `json:",omitempty"`

	Convolution *ConvolutionInsertParams `json:",omitempty"`

	// EQChannel is the channel an EQ filters: stereo (0, the default and the
	// existing code path), mid (1) or side (2). A mid or side EQ runs as an
	// MSEQ and has no eq stage of its own, so the live eq controls refuse it.
	EQChannel pro.EQChannel `json:",omitempty"`

	// CompKey filters the key of a compressor that takes its key from another
	// track (SidechainTrack). The filter acts on the key only, never on the
	// audio.
	CompKey *pro.KeyFilterParams `json:",omitempty"`

	// CompStudio enables native analog compressor topology, sidechain HPF,
	// and harmonic warmth. Nil or legacy default preserves exact legacy DSP.
	CompStudio *fx.CompStudioParams `json:",omitempty"`

	// DriveStudio enables native analog drive modes (tape, console, tube),
	// head bump, bias, and air. Nil or legacy default preserves exact legacy DSP.
	DriveStudio *fx.DriveStudioParams `json:",omitempty"`

	// DelayStudio enables native studio delay modes (tape, bbd, duck, shimmer),
	// modulation, ducking, and drive. Nil or legacy default preserves exact legacy DSP.
	DelayStudio *fx.DelayStudioParams `json:",omitempty"`

	// ChorusStudio enables native analog chorus/ensemble/flanger modes (juno,
	// dimension, ensemble, flanger), warmth, and feedback. Nil or legacy default
	// preserves exact legacy DSP.
	ChorusStudio *chorus.StudioParams `json:",omitempty"`

	// AmpCabStudio enables native studio guitar/bass amp models (twin, tweed,
	// british, modern, svt), presence, mechanical spring reverb, and cabinet
	// mic placement. Nil or legacy default preserves exact legacy DSP.
	AmpCabStudio *ampcab.StudioParams `json:",omitempty"`

	// EQStudio enables native studio analog mastering and console EQ character
	// (pultec, neve, ssl, air), air, punch, and warmth. Nil or legacy default
	// preserves exact legacy DSP.
	EQStudio *pro.EQStudioParams `json:",omitempty"`

	// PhaserStudio enables native studio analog phaser topology (vintage4,
	// studio8, biphase) and optical/JFET preamp warmth. Nil or legacy default
	// preserves exact legacy DSP.
	PhaserStudio *pro.PhaserStudioParams `json:",omitempty"`

	// DynOptions sets the attack, release and key high-pass of DynamicEQ; nil
	// keeps the defaults (5 ms, 80 ms, no key filter).
	DynOptions *pro.DynamicOptions `json:",omitempty"`

	// keyExtra is the audio delay, in frames, that a gate keyed from another
	// track adds so the key lines up with the audio. New sets it; a config
	// never carries it.
	keyExtra int
}

type trackEffectStageExtra struct {
	eqExtra   [3]pro.Band
	dynEQ     *pro.DynamicEQ
	delay     *fx.Delay
	tape      *tape.Tape
	reverb    *fx.Reverb
	multiband *pro.Multiband
	phaser    *pro.Phaser
	gate      *pro.Gate
	bitcrush  *pro.Bitcrush
	clipper   *pro.Clipper
	conv      *convolutionInsert
	msEQ      *pro.MSEQ
	compKey   *pro.KeyFilter
	// keyTap reads the key track before its alignment delay; the engine sets
	// it for a gate keyed from another track.
	keyTap func(track int) (float32, float32)
}

func (p TrackEffectConfig) hasDynamicEQ() bool {
	return p.DynamicEQ != nil
}

// usesExtraEQ reports whether an EQ stage is built by initExtraStage and has
// no plain eq stage: a dynamic EQ, or an EQ on the mid or side channel.
func (p TrackEffectConfig) usesExtraEQ() bool {
	return p.DynamicEQ != nil || p.EQChannel != pro.EQChannelStereo
}

// eqControlStereo reports whether every EQ insert of the track is a plain eq
// stage. The live EQ controls move a plain eq stage, which a mid or side EQ and
// a dynamic EQ do not have.
func eqControlStereo(track *TrackConfig) bool {
	for i := range track.InsertChain {
		if track.InsertChain[i].Kind == TrackEffectEQ && track.InsertChain[i].usesExtraEQ() {
			return false
		}
	}
	return true
}

func (p TrackEffectConfig) extraParamCount() int {
	count := 0
	if p.Delay != nil {
		count++
	}
	if p.Tape != nil {
		count++
	}
	if p.Reverb != nil {
		count++
	}
	if p.Multiband != nil {
		count++
	}
	if p.Phaser != nil {
		count++
	}
	if p.Gate != nil {
		count++
	}
	if p.Bitcrush != nil {
		count++
	}
	if p.Clipper != nil {
		count++
	}
	if p.Convolution != nil {
		count++
	}
	return count
}

// gateLatency is the lookahead delay of a gate stage in frames, or zero.
func (p TrackEffectConfig) gateLatency(rate int) int {
	if p.Kind == TrackEffectGate && p.Gate != nil {
		return p.Gate.LookaheadFrames(rate) + p.keyExtra
	}
	return 0
}

// convolutionLatency is the partition size of a convolution stage in frames,
// or zero. The wet path is that many frames late and the dry path is delayed
// to match, so the whole stage is that many frames late.
func (p TrackEffectConfig) convolutionLatency() int {
	if p.Kind == TrackEffectConvolution && p.Convolution != nil {
		return p.Convolution.Partition
	}
	return 0
}

// clipperLatency is the delay of a clipper stage in frames, or zero: the
// oversampling filters of the clipper delay the audio by ClipperLatencyFrames,
// and the clipper delays its dry path to match.
func (p TrackEffectConfig) clipperLatency() int {
	if p.Kind == TrackEffectClipper && p.Clipper != nil && p.Clipper.Oversample {
		return pro.ClipperLatencyFrames
	}
	return 0
}

// canTakeSidechain reports whether the stage can be keyed from another track.
func (p TrackEffectConfig) canTakeSidechain() bool {
	return p.Kind == TrackEffectComp || (p.Kind == TrackEffectEQ && p.hasDynamicEQ()) || p.Kind == TrackEffectGate
}

func (p TrackEffectConfig) validateExtra(rate int) error {
	switch p.Kind {
	case TrackEffectDrive:
		if p.DriveStudio != nil {
			if err := p.DriveStudio.Validate(); err != nil {
				return engineError(err.Error())
			}
		}
		return nil
	case TrackEffectComp:
		if p.CompStudio != nil {
			if err := p.CompStudio.Validate(); err != nil {
				return engineError(err.Error())
			}
		}
		return nil
	case TrackEffectEQ:
		for i := range p.EQBands {
			if !p.EQBands[i].Enabled {
				continue
			}
			if err := validateEQBand(&p.EQBands[i], rate); err != nil {
				return err
			}
		}
		if p.EQChannel > pro.EQChannelSide {
			return engineError("track EQ channel must be stereo, mid or side")
		}
		if p.EQChannel != pro.EQChannelStereo && p.DynamicEQ != nil {
			return engineError("track EQ on the mid or side channel takes no dynamic band")
		}
		if p.DynamicEQ != nil {
			for i := range p.DynamicEQ {
				b := p.DynamicEQ[i]
				if !b.Enabled {
					continue
				}
				if b.FrequencyHz < 10 || b.FrequencyHz > .45*float64(rate) || pro.ValidateDynamicBand(rate, b) != nil {
					return engineError("track dynamic EQ parameter is invalid or out of range")
				}
			}
		}
		if p.DynOptions != nil {
			if p.DynamicEQ == nil {
				return engineError("track EQ attack, release and key filter need a dynamic band")
			}
			if err := p.DynOptions.Validate(); err != nil {
				return engineError("track dynamic EQ attack, release or key filter is out of range")
			}
		}
		if p.EQStudio != nil {
			if err := p.EQStudio.Validate(); err != nil {
				return engineError(err.Error())
			}
			if !p.EQStudio.IsLegacy() {
				if p.EQChannel != pro.EQChannelStereo {
					return engineError("track EQ studio character cannot combine with mid or side channel")
				}
				if p.DynamicEQ != nil {
					return engineError("track EQ studio character cannot combine with a dynamic band")
				}
			}
		}
		return nil
	case TrackEffectAmpCab:
		if p.AmpCabStudio != nil {
			if err := p.AmpCabStudio.Validate(); err != nil {
				return engineError(err.Error())
			}
		}
		return nil
	case TrackEffectChorus:
		if p.ChorusStudio != nil {
			if err := p.ChorusStudio.Validate(); err != nil {
				return engineError(err.Error())
			}
		}
		return nil
	case TrackEffectDelay:
		if p.Delay != nil {
			if err := p.Delay.Validate(); err != nil {
				return engineError(err.Error())
			}
			if p.DelayStudio != nil {
				if err := p.DelayStudio.Validate(); err != nil {
					return engineError(err.Error())
				}
			}
			return nil
		}
	case TrackEffectTape:
		if p.Tape != nil {
			if err := p.Tape.Validate(); err != nil {
				return engineError(err.Error())
			}
			return nil
		}
	case TrackEffectReverb:
		if p.Reverb != nil {
			if err := p.Reverb.Validate(); err != nil {
				return engineError(err.Error())
			}
			return nil
		}
	case TrackEffectMultiband:
		if p.Multiband != nil {
			if err := p.Multiband.Validate(); err != nil {
				return engineError(err.Error())
			}
			return nil
		}
	case TrackEffectPhaser:
		if p.Phaser != nil {
			if err := p.Phaser.Validate(); err != nil {
				return engineError(err.Error())
			}
			if p.PhaserStudio != nil {
				if err := p.PhaserStudio.Validate(); err != nil {
					return engineError(err.Error())
				}
			}
			return nil
		}
	case TrackEffectGate:
		if p.Gate != nil {
			if err := p.Gate.Validate(); err != nil {
				return engineError(err.Error())
			}
			return nil
		}
	case TrackEffectConvolution:
		if p.Convolution != nil {
			return p.Convolution.Validate()
		}
	case TrackEffectBitcrush:
		if p.Bitcrush != nil {
			if err := p.Bitcrush.Validate(); err != nil {
				return engineError(err.Error())
			}
			return nil
		}
	case TrackEffectClipper:
		if p.Clipper != nil {
			if err := p.Clipper.Validate(); err != nil {
				return engineError(err.Error())
			}
			return nil
		}
	default:
		return engineError("track effect kind and parameters do not match")
	}
	return engineError("track effect parameter is missing")
}

func (p TrackEffectConfig) eqBands() [4]pro.Band {
	return [4]pro.Band{*p.EQ, p.EQBands[0], p.EQBands[1], p.EQBands[2]}
}

func (s *trackEffectStage) initExtraStage(p TrackEffectConfig, rate int, bpmMilli int64) error {
	var err error
	switch p.Kind {
	case TrackEffectEQ:
		s.eqExtra = p.EQBands
		if p.EQChannel != pro.EQChannelStereo {
			s.msEQ, err = pro.NewMSEQ(rate, p.eqBands(), p.EQChannel)
			return err
		}
		if p.DynamicEQ != nil {
			opts := pro.DefaultDynamicOptions()
			if p.DynOptions != nil {
				opts = *p.DynOptions
			}
			if opts.KeyHighpassHz != 0 && p.SidechainTrack == 0 {
				return engineError("track dynamic EQ key filter requires a sidechain track")
			}
			s.dynEQ, err = pro.NewDynamicEQWith(rate, *p.DynamicEQ, opts)
			if err == nil {
				s.sidechainTrack = p.SidechainTrack
			}
			return err
		}
		return nil
	case TrackEffectDelay:
		s.delay, err = fx.NewDelay(rate, bpmMilli)
		if err != nil {
			return err
		}
		if err := s.delay.SetParams(*p.Delay); err != nil {
			return err
		}
		if p.DelayStudio != nil && !p.DelayStudio.IsLegacy() {
			return s.delay.SetStudio(*p.DelayStudio)
		}
		return nil
	case TrackEffectTape:
		s.tape, err = tape.New(rate, bpmMilli)
		if err != nil {
			return err
		}
		return s.tape.SetParams(*p.Tape)
	case TrackEffectReverb:
		s.reverb, err = fx.NewReverb(rate)
		if err != nil {
			return err
		}
		return s.reverb.SetParams(*p.Reverb)
	case TrackEffectMultiband:
		s.multiband, err = pro.NewMultiband(rate, *p.Multiband)
		return err
	case TrackEffectPhaser:
		s.phaser, err = pro.NewPhaser(rate, *p.Phaser)
		if err == nil && p.PhaserStudio != nil && !p.PhaserStudio.IsLegacy() {
			err = s.phaser.SetStudio(*p.PhaserStudio)
		}
		return err
	case TrackEffectGate:
		s.gate, err = pro.NewGate(rate, *p.Gate)
		if err == nil {
			s.sidechainTrack = p.SidechainTrack
			s.gate.AddAudioDelay(p.keyExtra)
		}
		return err
	case TrackEffectConvolution:
		s.conv, err = newConvolutionInsert(rate, *p.Convolution)
		return err
	case TrackEffectBitcrush:
		s.bitcrush, err = pro.NewBitcrush(rate, *p.Bitcrush)
		return err
	case TrackEffectClipper:
		s.clipper, err = pro.NewClipper(rate, *p.Clipper)
		return err
	default:
		return nil
	}
}

func (s *trackEffectStage) processExtraStageWithSidechain(l, r float32, tap func(int) (float32, float32)) (float32, float32, bool, bool) {
	if s.dynEQ != nil {
		if s.sidechainTrack > 0 && tap != nil {
			scL, scR := tap(s.sidechainTrack - 1)
			outL, outR := s.dynEQ.ProcessSidechain(l, r, scL, scR)
			return outL, outR, s.dynEQ.Fault(), true
		}
		outL, outR := s.dynEQ.Process(l, r)
		return outL, outR, s.dynEQ.Fault(), true
	}
	if s.gate != nil {
		if s.sidechainTrack > 0 && (s.keyTap != nil || tap != nil) {
			var keyL, keyR float32
			if s.keyTap != nil {
				keyL, keyR = s.keyTap(s.sidechainTrack - 1)
			} else {
				keyL, keyR = tap(s.sidechainTrack - 1)
			}
			outL, outR := s.gate.ProcessSidechain(l, r, keyL, keyR)
			return outL, outR, s.gate.Fault(), true
		}
		outL, outR := s.gate.Process(l, r)
		return outL, outR, s.gate.Fault(), true
	}
	return s.processExtraStage(l, r)
}

func (s *trackEffectStage) processExtraStage(l, r float32) (float32, float32, bool, bool) {
	switch {
	case s.delay != nil:
		outL, outR := s.delay.Process(l, r)
		return outL, outR, s.delay.Fault(), true
	case s.tape != nil:
		wl, wr := s.tape.Process(l, r)
		outL := float64(float64(l)*inlineTapeDry) + float64(float64(wl)*inlineTapeWet)
		outR := float64(float64(r)*inlineTapeDry) + float64(float64(wr)*inlineTapeWet)
		return float32(outL), float32(outR), s.tape.Fault(), true
	case s.reverb != nil:
		outL, outR := s.reverb.Process(l, r)
		return outL, outR, s.reverb.Fault(), true
	case s.multiband != nil:
		outL, outR := s.multiband.Process(l, r)
		return outL, outR, s.multiband.Fault(), true
	case s.phaser != nil:
		outL, outR := s.phaser.Process(l, r)
		return outL, outR, s.phaser.Fault(), true
	case s.conv != nil:
		outL, outR := s.conv.Process(l, r)
		return outL, outR, s.conv.wet.Fault(), true
	case s.bitcrush != nil:
		outL, outR := s.bitcrush.Process(l, r)
		return outL, outR, s.bitcrush.Fault(), true
	case s.clipper != nil:
		outL, outR := s.clipper.Process(l, r)
		return outL, outR, s.clipper.Fault(), true
	case s.msEQ != nil:
		outL, outR := s.msEQ.Process(l, r)
		return outL, outR, s.msEQ.Fault(), true
	default:
		return l, r, false, false
	}
}

func (s *trackEffectStage) resetExtraStage() {
	if s.compKey != nil {
		s.compKey.Reset()
	}
	if s.dynEQ != nil {
		s.dynEQ.Reset()
	}
	if s.delay != nil {
		s.delay.Reset()
	}
	if s.tape != nil {
		s.tape.Reset()
	}
	if s.reverb != nil {
		s.reverb.Reset()
	}
	if s.multiband != nil {
		s.multiband.Reset()
	}
	if s.phaser != nil {
		s.phaser.Reset()
	}
	if s.gate != nil {
		s.gate.Reset()
	}
	if s.conv != nil {
		s.conv.Reset()
	}
	if s.bitcrush != nil {
		s.bitcrush.Reset()
	}
	if s.clipper != nil {
		s.clipper.Reset()
	}
	if s.msEQ != nil {
		s.msEQ.Reset()
	}
}

func (s *trackEffectStage) setTempoExtraStage(bpmMilli int64) error {
	if s.delay != nil {
		if err := s.delay.SetTempo(bpmMilli); err != nil {
			return err
		}
	}
	if s.tape != nil {
		if err := s.tape.SetTempo(bpmMilli); err != nil {
			return err
		}
	}
	return nil
}

func validateChainTempoList(chain *trackEffectChain, slowest int64) error {
	if chain == nil {
		return nil
	}
	for _, s := range chain.stages {
		if s.delay != nil && s.delay.Params().ValidateTempo(slowest) != nil {
			return engineError("delay division does not fit the slowest scene tempo")
		}
		if s.tape != nil && s.tape.Params().ValidateTempo(slowest) != nil {
			return engineError("tape echo division does not fit the slowest scene tempo")
		}
	}
	return nil
}

func (e *Engine) validateChainTempo(slowest int64) error {
	for i := 0; i < e.tracks; i++ {
		if err := validateChainTempoList(e.voices[i].chain, slowest); err != nil {
			return err
		}
	}
	for i := range e.groupBuses {
		if err := validateChainTempoList(e.groupBuses[i].chain, slowest); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) setChainTempo(bpmMilli int64) error {
	for i := 0; i < e.tracks; i++ {
		if err := e.voices[i].chain.setTempo(bpmMilli); err != nil {
			return err
		}
	}
	for i := range e.groupBuses {
		if err := e.groupBuses[i].chain.setTempo(bpmMilli); err != nil {
			return err
		}
	}
	return nil
}

// initDriveStudio applies optional native studio analog drive parameters.
func (s *trackEffectStage) initDriveStudio(p TrackEffectConfig) error {
	if s.drive == nil || p.DriveStudio == nil || p.DriveStudio.IsLegacy() {
		return nil
	}
	return s.drive.SetStudio(*p.DriveStudio)
}

// initCompStudio applies optional native studio analog compressor parameters.
func (s *trackEffectStage) initCompStudio(p TrackEffectConfig) error {
	if s.comp == nil || p.CompStudio == nil || p.CompStudio.IsLegacy() {
		return nil
	}
	return s.comp.SetStudio(*p.CompStudio)
}

// initChorusStudio applies optional native studio analog chorus/flanger parameters.
func (s *trackEffectStage) initChorusStudio(p TrackEffectConfig) error {
	if s.chorus == nil || p.ChorusStudio == nil || p.ChorusStudio.IsLegacy() {
		return nil
	}
	return s.chorus.SetStudio(*p.ChorusStudio)
}

// initAmpCabStudio applies optional native studio guitar/bass amp, cabinet mic,
// and spring reverb parameters.
func (s *trackEffectStage) initAmpCabStudio(p TrackEffectConfig) error {
	if s.amp == nil || p.AmpCabStudio == nil || p.AmpCabStudio.IsLegacy() {
		return nil
	}
	return s.amp.SetStudio(*p.AmpCabStudio)
}

// initEQStudio applies optional native studio analog EQ character parameters.
func (s *trackEffectStage) initEQStudio(p TrackEffectConfig) error {
	if s.eq == nil || p.EQStudio == nil || p.EQStudio.IsLegacy() {
		return nil
	}
	return s.eq.SetStudio(*p.EQStudio)
}

// initCompKey builds the key filter of a compressor stage. A key filter needs
// an external key: a compressor that listens to its own input has no key to
// shape.
func (s *trackEffectStage) initCompKey(p TrackEffectConfig, rate int) error {
	if p.CompKey == nil || !p.CompKey.Active() {
		return nil
	}
	if p.SidechainTrack == 0 {
		return engineError("compressor key filter requires a sidechain track")
	}
	k, err := pro.NewKeyFilter(rate, *p.CompKey)
	if err != nil {
		return engineError("compressor key filter parameter is invalid or out of range")
	}
	s.compKey = k
	return nil
}

// filterCompKey passes a compressor's key through its key filter. It is the
// identity when the stage has none.
func (s *trackEffectStage) filterCompKey(l, r float32) (float32, float32) {
	if s.compKey == nil {
		return l, r
	}
	return s.compKey.Process(l, r)
}
