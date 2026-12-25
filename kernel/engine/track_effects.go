package engine

import (
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/ampcab"
	"m31labs.dev/cicada/kernel/fx/chorus"
	"m31labs.dev/cicada/kernel/fx/pro"
	"math"
)

const MaxTrackInserts = 8

// ChorusControlFits requires a single owned chorus stage for a track control.
func ChorusControlFits(track *TrackConfig) bool {
	return uniqueInsertKind(track, TrackEffectChorus) && chorusEnabled
}

// EqControlFits requires a single owned eq stage for a track control.
func EqControlFits(track *TrackConfig) bool {
	return serialChainLiveEnabled && uniqueInsertKind(track, TrackEffectEQ) && eqControlStereo(track)
}

// DriveControlFits requires a single owned drive stage for a track control.
func DriveControlFits(track *TrackConfig) bool {
	return serialChainLiveEnabled && uniqueInsertKind(track, TrackEffectDrive)
}

func uniqueInsertKind(track *TrackConfig, kind TrackEffectKind) bool {
	if track == nil {
		return false
	}
	count := 0
	for _, stage := range track.InsertChain {
		if stage.Kind == kind {
			count++
		}
	}
	return count == 1
}

type TrackEffectKind uint8

const (
	TrackEffectDrive TrackEffectKind = iota + 1
	TrackEffectEQ
	TrackEffectComp
	TrackEffectDeesser
	TrackEffectAmpCab
	TrackEffectChorus
	TrackEffectTransient
	TrackEffectWidth
	TrackEffectDelay
	TrackEffectTape
	TrackEffectReverb
	TrackEffectMultiband
	TrackEffectPhaser
	TrackEffectGate
	TrackEffectConvolution
	TrackEffectBitcrush
	TrackEffectClipper
)

// TrackEffectConfig is copied into independent, bounded audio-thread state.
// Effects run in authored order before the fader and the existing send taps.
type TrackEffectConfig struct {
	Kind           TrackEffectKind
	SidechainTrack int                  `json:",omitempty"`
	Drive          *fx.DriveParams      `json:",omitempty"`
	EQ             *pro.Band            `json:",omitempty"`
	Comp           *fx.CompParams       `json:",omitempty"`
	Deesser        *fx.DeesserParams    `json:",omitempty"`
	AmpCab         *ampcab.Params       `json:",omitempty"`
	Chorus         *chorus.Params       `json:",omitempty"`
	Transient      *pro.TransientParams `json:",omitempty"`
	Width          *pro.WidthParams     `json:",omitempty"`
	trackEffectExtra
}

func (p TrackEffectConfig) Validate(rate int) error {
	if p.SidechainTrack < 0 || p.SidechainTrack > MaxTracks {
		return engineError("track compressor sidechain track is out of range")
	}
	if p.SidechainTrack != 0 && p.Kind != TrackEffectComp && !(p.Kind == TrackEffectEQ && p.hasDynamicEQ()) && !(inlineTimeFXEnabled && p.Kind == TrackEffectGate) {
		return engineError("external sidechain is only supported on " + sidechainKinds + " inserts")
	}
	if p.SidechainTrack != 0 && !trackSidechainEnabled {
		return engineError("external track sidechain is not supported in this kernel build")
	}
	count := p.extraParamCount()
	for _, present := range []bool{p.Drive != nil, p.EQ != nil, p.Comp != nil, p.Deesser != nil, p.AmpCab != nil, p.Chorus != nil, p.Transient != nil, p.Width != nil} {
		if present {
			count++
		}
	}
	if count != 1 {
		return engineError("track effect requires exactly one parameter set")
	}
	switch p.Kind {
	case TrackEffectDrive:
		if p.Drive != nil {
			if inlineTimeFXEnabled {
				if err := p.validateExtra(rate); err != nil {
					return err
				}
			}
			return p.Drive.Validate()
		}
	case TrackEffectEQ:
		if p.EQ != nil {
			if err := validateEQBand(p.EQ, rate); err != nil {
				return err
			}
			return p.validateExtra(rate)
		}
	case TrackEffectComp:
		if p.Comp != nil {
			if inlineTimeFXEnabled {
				if err := p.validateExtra(rate); err != nil {
					return err
				}
			}
			return p.Comp.Validate()
		}
	case TrackEffectDeesser:
		if p.Deesser != nil {
			return p.Deesser.Validate()
		}
	case TrackEffectAmpCab:
		if p.AmpCab != nil {
			if inlineTimeFXEnabled {
				if err := p.validateExtra(rate); err != nil {
					return err
				}
			}
			return p.AmpCab.Validate()
		}
	case TrackEffectChorus:
		if !chorusEnabled {
			return engineError("chorus requires the modular kernel")
		}
		if p.Chorus != nil {
			if inlineTimeFXEnabled {
				if err := p.validateExtra(rate); err != nil {
					return err
				}
			}
			return p.Chorus.Validate()
		}
	case TrackEffectTransient:
		if p.Transient != nil {
			return p.Transient.Validate()
		}
	case TrackEffectWidth:
		if p.Width != nil {
			return p.Width.Validate()
		}
	case TrackEffectDelay, TrackEffectTape, TrackEffectReverb:
		if !inlineTimeFXEnabled {
			return engineError("inline delay, tape, and reverb require the full kernel")
		}
		return p.validateExtra(rate)
	default:
		if inlineTimeFXEnabled {
			return p.validateExtra(rate)
		}
	}
	return engineError("track effect kind and parameters do not match")
}

func validateEQBand(q *pro.Band, rate int) error {
	if math.IsNaN(q.FrequencyHz) || math.IsInf(q.FrequencyHz, 0) || math.IsNaN(q.Q) || math.IsInf(q.Q, 0) || math.IsNaN(q.GainDB) || math.IsInf(q.GainDB, 0) || q.Type > pro.Lowpass || q.FrequencyHz < 10 || q.FrequencyHz > .45*float64(rate) || q.Q < .1 || q.Q > 20 || q.GainDB < -24 || q.GainDB > 24 {
		return engineError("track EQ parameter is invalid or out of range")
	}
	return nil
}

func trackInsertLatency(p *TrackConfig, rate int) int {
	n := 0
	if p.InsertDrive != nil {
		n += fx.DriveLatencyFrames
	}
	for _, s := range p.InsertChain {
		if s.Kind == TrackEffectDrive {
			n += fx.DriveLatencyFrames
		}
		if s.Kind == TrackEffectAmpCab {
			n += ampcab.Latency
		}
		if s.Kind == TrackEffectTransient && s.Transient != nil && (s.Transient.AttackDB != 0 || s.Transient.SustainDB != 0) {
			n += int(math.Ceil(.001 * float64(rate)))
		}
		if inlineTimeFXEnabled && s.Kind == TrackEffectGate {
			n += s.gateLatency(rate)
		}
		if inlineTimeFXEnabled && s.Kind == TrackEffectConvolution {
			n += s.convolutionLatency()
		}
		if inlineTimeFXEnabled && s.Kind == TrackEffectClipper {
			n += s.clipperLatency()
		}
	}
	return n
}
