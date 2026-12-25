//go:build !tinygo || trackfx

package engine

import (
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/ampcab"
	"m31labs.dev/cicada/kernel/fx/chorus"
	"m31labs.dev/cicada/kernel/fx/pro"
	"math"
)

type trackEffectStage struct {
	drive          *fx.Drive
	eq             *pro.EQ
	eqBand         pro.Band
	comp           *fx.Compressor
	sidechainTrack int
	deesser        *fx.Deesser
	amp            *ampcab.Processor
	chorus         *chorus.Processor
	transient      *pro.Transient
	width          *pro.Width
	trackEffectStageExtra
}

const ampControlsEnabled = true

type trackEffectChain struct {
	stages         [MaxTrackInserts]trackEffectStage
	count, latency int
	fault          bool
}

func newTrackEffectChain(rate int, specs []TrackEffectConfig) (*trackEffectChain, error) {
	return newTrackEffectChainAtTempo(rate, 120_000, specs)
}

func newTrackEffectChainAtTempo(rate int, bpmMilli int64, specs []TrackEffectConfig) (*trackEffectChain, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	if len(specs) > MaxTrackInserts {
		return nil, engineError("track insert chain exceeds eight stages")
	}
	c := &trackEffectChain{count: len(specs)}
	for i, p := range specs {
		if err := p.Validate(rate); err != nil {
			return nil, err
		}
		s := &c.stages[i]
		var err error
		switch p.Kind {
		case TrackEffectDrive:
			s.drive, err = fx.NewDrive(rate)
			if err == nil {
				err = s.drive.SetParams(*p.Drive)
			}
			if err == nil && proVoicesEnabled {
				err = s.initDriveStudio(p)
			}
			c.latency += fx.DriveLatencyFrames
		case TrackEffectEQ:
			if p.usesExtraEQ() {
				err = s.initExtraStage(p, rate, bpmMilli)
			} else {
				s.eq, err = pro.NewEQ(rate, p.eqBands())
				if err == nil {
					s.eqBand = *p.EQ
					err = s.initExtraStage(p, rate, bpmMilli)
				}
				if err == nil && proVoicesEnabled {
					err = s.initEQStudio(p)
				}
			}
		case TrackEffectComp:
			s.comp, err = fx.NewCompressor(rate)
			if err == nil {
				err = s.comp.SetParams(*p.Comp)
				s.sidechainTrack = p.SidechainTrack
				if err == nil && proVoicesEnabled {
					err = s.initCompStudio(p)
				}
				if err == nil {
					err = s.initCompKey(p, rate)
				}
			}
		case TrackEffectDeesser:
			s.deesser, err = fx.NewDeesser(rate, *p.Deesser)
		case TrackEffectAmpCab:
			s.amp, err = ampcab.New(rate, *p.AmpCab)
			if err == nil && proVoicesEnabled {
				err = s.initAmpCabStudio(p)
			}
			c.latency += ampcab.Latency
		case TrackEffectChorus:
			if chorusEnabled {
				s.chorus, err = chorus.New(rate, *p.Chorus)
				if err == nil && proVoicesEnabled {
					err = s.initChorusStudio(p)
				}
			}
		case TrackEffectTransient:
			s.transient, err = pro.NewTransient(rate, *p.Transient)
			if err == nil {
				c.latency += s.transient.LatencyFrames()
			}
		case TrackEffectWidth:
			s.width, err = pro.NewWidth(rate, *p.Width)
		case TrackEffectDelay, TrackEffectTape, TrackEffectReverb, TrackEffectMultiband, TrackEffectPhaser, TrackEffectGate, TrackEffectConvolution, TrackEffectBitcrush, TrackEffectClipper:
			err = s.initExtraStage(p, rate, bpmMilli)
			if err == nil {
				c.latency += p.gateLatency(rate) + p.convolutionLatency() + p.clipperLatency()
			}
		}
		if err != nil {
			return nil, err
		}
	}
	c.Reset()
	return c, nil
}
func (c *trackEffectChain) Process(l, r float32) (float32, float32) {
	return c.processChain(l, r, nil)
}

func (c *trackEffectChain) ProcessWithSidechain(l, r float32, tap func(track int) (float32, float32)) (float32, float32) {
	return c.processChain(l, r, tap)
}

func (c *trackEffectChain) processChain(l, r float32, tap func(track int) (float32, float32)) (float32, float32) {
	if c.fault {
		return 0, 0
	}
	for i := 0; i < c.count; i++ {
		s := &c.stages[i]
		switch {
		case s.drive != nil:
			l, r = s.drive.Process(l, r)
			c.fault = s.drive.Fault()
		case s.eq != nil:
			l, r = s.eq.Process(l, r)
		case s.comp != nil:
			if trackSidechainEnabled && s.sidechainTrack > 0 && tap != nil {
				scL, scR := tap(s.sidechainTrack - 1)
				scL, scR = s.filterCompKey(scL, scR)
				l, r = s.comp.ProcessSidechain(l, r, scL, scR)
			} else {
				l, r = s.comp.Process(l, r)
			}
			c.fault = s.comp.Fault()
		case s.deesser != nil:
			l, r = s.deesser.Process(l, r)
			c.fault = s.deesser.Fault()
		case s.amp != nil:
			l, r = s.amp.Process(l, r)
		case s.chorus != nil:
			l, r = s.chorus.Process(l, r)
			c.fault = s.chorus.Fault()
		case s.transient != nil:
			l, r = s.transient.Process(l, r)
		case s.width != nil:
			l, r = s.width.Process(l, r)
		default:
			var fault, handled bool
			l, r, fault, handled = s.processExtraStageWithSidechain(l, r, tap)
			if handled {
				c.fault = fault
			}
		}
		if c.fault || math.IsNaN(float64(l)) || math.IsNaN(float64(r)) || math.IsInf(float64(l), 0) || math.IsInf(float64(r), 0) {
			c.fault = true
			return 0, 0
		}
	}
	return l, r
}
func (c *trackEffectChain) Reset() {
	c.fault = false
	for i := 0; i < c.count; i++ {
		s := &c.stages[i]
		if s.drive != nil {
			s.drive.Reset()
		}
		if s.eq != nil {
			s.eq.Reset()
		}
		if s.comp != nil {
			s.comp.Reset()
		}
		if s.deesser != nil {
			s.deesser.Reset()
		}
		if s.amp != nil {
			s.amp.Reset()
		}
		if s.chorus != nil {
			s.chorus.Reset()
		}
		if s.transient != nil {
			s.transient.Reset()
		}
		if s.width != nil {
			s.width.Reset()
		}
		s.resetExtraStage()
	}
}

func (c *trackEffectChain) setTempo(bpmMilli int64) error {
	if c == nil {
		return nil
	}
	for i := 0; i < c.count; i++ {
		if err := c.stages[i].setTempoExtraStage(bpmMilli); err != nil {
			return err
		}
	}
	return nil
}

func (c *trackEffectChain) chorusStage() *chorus.Processor {
	if c == nil {
		return nil
	}
	var found *chorus.Processor
	for i := 0; i < c.count; i++ {
		if c.stages[i].chorus != nil {
			if found != nil {
				return nil
			}
			found = c.stages[i].chorus
		}
	}
	return found
}

func (c *trackEffectChain) chorusParams() (chorus.Params, bool) {
	p := c.chorusStage()
	if p == nil {
		return chorus.Params{}, false
	}
	return p.Params(), true
}

func (c *trackEffectChain) setChorusParam(id kernel.ParamID, value float32, immediate bool) error {
	processor := c.chorusStage()
	if processor == nil {
		return engineError("chorus controls require exactly one chorus insert")
	}
	p := processor.Params()
	switch id {
	case kernel.ParamChorusRate:
		p.Rate = float64(value)
	case kernel.ParamChorusDepth:
		p.Depth = float64(value)
	case kernel.ParamChorusSpread:
		p.Spread = float64(value)
	case kernel.ParamChorusMix:
		p.Mix = float64(value)
	default:
		return engineError("unknown chorus control")
	}
	if immediate {
		return processor.SetParamsImmediate(p)
	}
	return processor.SetParams(p)
}

func (c *trackEffectChain) setChorusControls(p chorus.Params, immediate bool) error {
	processor := c.chorusStage()
	if processor == nil {
		return engineError("chorus controls require exactly one chorus insert")
	}
	if immediate {
		return processor.SetParamsImmediate(p)
	}
	return processor.SetParams(p)
}

// ampStage resolves the only amp on this track, refusing ambiguous chains.
func (c *trackEffectChain) ampStage() *ampcab.Processor {
	if c == nil {
		return nil
	}
	var amp *ampcab.Processor
	for i := 0; i < c.count; i++ {
		if c.stages[i].amp != nil {
			if amp != nil {
				return nil
			}
			amp = c.stages[i].amp
		}
	}
	return amp
}

func (c *trackEffectChain) monitorAmpTargets() (AmpTargets, bool) {
	amp := c.ampStage()
	if amp == nil {
		return AmpTargets{}, false
	}
	p := amp.Params()
	return AmpTargets{Drive: p.Drive, Tone: p.Tone, Output: p.Output, Cabinet: p.Cabinet, Bypass: p.Bypass}, true
}
func (c *trackEffectChain) hasAmp() bool { return c.ampStage() != nil }
func (c *trackEffectChain) ampControls() ([3]float64, bool) {
	amp := c.ampStage()
	if amp == nil {
		return [3]float64{}, false
	}
	v := amp.Params()
	return [3]float64{v.Drive, v.Tone, v.Output}, true
}
func (c *trackEffectChain) setAmpControls(v [3]float64, immediate bool) error {
	amp := c.ampStage()
	if amp == nil {
		return engineError("amp controls require exactly one amp insert")
	}
	p := amp.Params()
	p.Drive, p.Tone, p.Output = v[0], v[1], v[2]
	if immediate {
		return amp.SetParamsImmediate(p)
	}
	return amp.SetParams(p)
}
func (c *trackEffectChain) setAmpParam(id kernel.ParamID, value float32, immediate bool) error {
	v, ok := c.ampControls()
	if !ok {
		return engineError("amp controls require exactly one amp insert")
	}
	i := int(id - kernel.ParamAmpDrive)
	if i < 0 || i >= len(v) {
		return engineError("unknown amp control")
	}
	v[i] = float64(value)
	return c.setAmpControls(v, immediate)
}

func (c *trackEffectChain) eqStage() *trackEffectStage {
	if c == nil {
		return nil
	}
	var found *trackEffectStage
	for i := 0; i < c.count; i++ {
		if c.stages[i].eq != nil {
			if found != nil {
				return nil
			}
			found = &c.stages[i]
		}
	}
	return found
}

func (c *trackEffectChain) hasEQ() bool { return c.eqStage() != nil }

func (c *trackEffectChain) eqBand() (pro.Band, bool) {
	s := c.eqStage()
	if s == nil {
		return pro.Band{}, false
	}
	return s.eqBand, true
}

func (c *trackEffectChain) setEQBand(band pro.Band) error {
	s := c.eqStage()
	if s == nil {
		return engineError("eq controls require exactly one eq insert")
	}
	if err := s.eq.SetBand(0, band); err != nil {
		return err
	}
	s.eqBand = band
	return nil
}

func (c *trackEffectChain) setEQParam(id kernel.ParamID, value float32) error {
	s := c.eqStage()
	if s == nil {
		return engineError("eq controls require exactly one eq insert")
	}
	band := s.eqBand
	switch id {
	case kernel.ParamTrackEqFrequency:
		band.FrequencyHz = float64(value)
	case kernel.ParamTrackEqQ:
		band.Q = float64(value)
	case kernel.ParamTrackEqGain:
		band.GainDB = float64(value)
	default:
		return engineError("unknown eq control")
	}
	return c.setEQBand(band)
}

func (c *trackEffectChain) driveStage() *fx.Drive {
	if c == nil {
		return nil
	}
	var found *fx.Drive
	for i := 0; i < c.count; i++ {
		if c.stages[i].drive != nil {
			if found != nil {
				return nil
			}
			found = c.stages[i].drive
		}
	}
	return found
}

func (c *trackEffectChain) hasDrive() bool { return c.driveStage() != nil }

func (c *trackEffectChain) driveParams() (fx.DriveParams, bool) {
	d := c.driveStage()
	if d == nil {
		return fx.DriveParams{}, false
	}
	return d.Params(), true
}

func (c *trackEffectChain) setDriveParams(p fx.DriveParams, immediate bool) error {
	d := c.driveStage()
	if d == nil {
		return engineError("drive controls require exactly one drive insert")
	}
	if immediate {
		return d.SetParamsImmediate(p)
	}
	return d.SetParams(p)
}

func (c *trackEffectChain) setDriveParam(id kernel.ParamID, value float32, immediate bool) error {
	p, ok := c.driveParams()
	if !ok {
		return engineError("drive controls require exactly one drive insert")
	}
	switch id {
	case kernel.ParamTrackDriveGain:
		p.GainDB = float64(value)
	case kernel.ParamTrackDriveTone:
		p.ToneHz = float64(value)
	case kernel.ParamTrackDriveMix:
		p.Mix = float64(value)
	default:
		return engineError("unknown drive control")
	}
	return c.setDriveParams(p, immediate)
}
