//go:build !tinygo

package chorus

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
	"m31labs.dev/cicada/kernel/modulate"
)

// StudioEnabled reports whether the native-only studio chorus/ensemble/flanger
// modes are compiled into this binary.
const StudioEnabled = true

// StudioMode selects the analog chorus, ensemble, or flanger topology.
type StudioMode uint8

const (
	ModeLegacy StudioMode = iota
	ModeJuno
	ModeDimension
	ModeEnsemble
	ModeFlanger
	ModeCount
)

// StudioModeNames maps each StudioMode value to its canonical score name.
var StudioModeNames = [ModeCount]string{"legacy", "juno", "dimension", "ensemble", "flanger"}

// ParseStudioMode parses a studio chorus mode name.
func ParseStudioMode(name string) (StudioMode, bool) {
	for i, candidate := range StudioModeNames {
		if candidate == name {
			return StudioMode(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the studio chorus mode.
func (m StudioMode) String() string {
	if m < ModeCount {
		return StudioModeNames[m]
	}
	return "unknown"
}

// StudioParams configures the native-only studio chorus/ensemble/flanger
// extensions: Juno-60 dual-phase inverted BBD chorus, Dimension-D 4-tap
// quadrature widener, Solina 3-phase dual-LFO ensemble, and studio stereo comb
// flanger, with analog BBD warmth and bounded feedback regeneration.
// DefaultStudioParams selects the exact legacy engine behavior.
type StudioParams struct {
	Mode     StudioMode `json:",omitempty"`
	Warmth   float64    `json:",omitempty"` // 0..1, BBD analog warmth & gentle HF smoothing
	Feedback float64    `json:",omitempty"` // 0..0.85, feedback regeneration (bounded)
}

// DefaultStudioParams returns the neutral defaults matching legacy chorus
// behavior.
func DefaultStudioParams() StudioParams {
	return StudioParams{
		Mode:     ModeLegacy,
		Warmth:   0,
		Feedback: 0,
	}
}

// IsLegacy reports whether s selects the exact legacy chorus path.
func (s StudioParams) IsLegacy() bool {
	return s == DefaultStudioParams()
}

// Validate checks bounds and finiteness for all studio chorus controls.
func (s StudioParams) Validate() error {
	if s.Mode >= ModeCount {
		return ErrParams
	}
	if math.IsNaN(s.Warmth) || math.IsInf(s.Warmth, 0) ||
		math.IsNaN(s.Feedback) || math.IsInf(s.Feedback, 0) ||
		s.Warmth < 0 || s.Warmth > 1 ||
		s.Feedback < 0 || s.Feedback > 0.85 {
		return ErrParams
	}
	return nil
}

const chorusButterworthQ = 0.7071067811865476

// chorusBiquad is a deterministic stereo Direct Form II Transposed biquad with
// explicit float64 product rounding to prevent FMA contraction.
type chorusBiquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             [2]float64
}

func designChorusButterworthLP(rate, hz float64) [5]float64 {
	w := 2 * math.Pi * hz / rate
	s, c := detmath.Sincos(w)
	alpha := s / (2 * chorusButterworthQ)
	a0 := 1 + alpha
	return [5]float64{
		((1 - c) * 0.5) / a0,
		(1 - c) / a0,
		((1 - c) * 0.5) / a0,
		(-2 * c) / a0,
		(1 - alpha) / a0,
	}
}

func (f *chorusBiquad) setCoeff(c [5]float64) {
	f.b0, f.b1, f.b2, f.a1, f.a2 = c[0], c[1], c[2], c[3], c[4]
}

func (f *chorusBiquad) process(x float64, ch int) float64 {
	y := float64(f.b0*x) + f.z1[ch]
	f.z1[ch] = float64(f.b1*x) - float64(f.a1*y) + f.z2[ch]
	f.z2[ch] = float64(f.b2*x) - float64(f.a2*y)
	return y
}

func (f *chorusBiquad) reset() {
	f.z1 = [2]float64{}
	f.z2 = [2]float64{}
}

func (f *chorusBiquad) flush() {
	f.z1[0] = subnormal.Flush64(f.z1[0])
	f.z1[1] = subnormal.Flush64(f.z1[1])
	f.z2[0] = subnormal.Flush64(f.z2[0])
	f.z2[1] = subnormal.Flush64(f.z2[1])
}

// triangleLFO maps a Q32 phase to a unit triangle wave in [-1, 1] starting at
// 0 and rising linearly, matching the constant-velocity Juno-60 LFO sweep.
func triangleLFO(ph uint32) float64 {
	shifted := ph + 0x40000000
	if shifted < 0x80000000 {
		return float64(float64(shifted)*(2.0/2147483648.0)) - 1.0
	}
	return 3.0 - float64(float64(shifted)*(2.0/2147483648.0))
}

type chorusStudio struct {
	active      bool
	params      StudioParams
	fadeOldMode StudioMode
	modeFade    float64
	fadeStep    float64

	// Smoothed studio controls.
	warmth, targetWarmth     float64
	feedback, targetFeedback float64
	fbScale, targetFBScale   float64
	effWarm, targetEffWarm   float64

	// 2-pole Butterworth BBD anti-image LPF (smoothed inside stability triangle).
	bbdLP       chorusBiquad
	targetBBDLP [5]float64

	// Feedback return state and 25 Hz DC blocker.
	fbL, fbR float64
	dcCoeff  float64
	dcIn     [2]float64
	dcOut    [2]float64

	// Mode-specific LFO state.
	junoPhase uint32
	dimPhase  uint32
	flangPh   uint32
	ensFastSt uint32
	ensSlow   [3]uint32
	ensFast   [3]uint32
	junoTri   float64
	junoCoeff float64
}

func (p *Processor) initStudio(sampleRate int) {
	sr := float64(sampleRate)
	s := &p.studio
	s.params = DefaultStudioParams()
	s.modeFade = 1
	s.fadeStep = 1.0 / (0.015 * sr)
	s.dcCoeff = detmath.Exp(-2 * math.Pi * 25 / sr)
	s.junoCoeff = 1 - detmath.Exp(-2*math.Pi*12/sr)
	s.ensFastSt = uint32(float64(5.93*(4294967296/sr)) + 0.5)
	s.targetBBDLP = designChorusButterworthLP(sr, 7_500)
	s.bbdLP.setCoeff(s.targetBBDLP)
}

func (p *Processor) studioActive() bool {
	return p.studio.active
}

// Studio returns the configured studio chorus parameters.
func (p *Processor) Studio() StudioParams {
	return p.studio.params
}

// SetStudio configures native-only studio chorus/ensemble/flanger options.
// Passing DefaultStudioParams() (where IsLegacy() is true) disables the studio
// path and restores exact legacy bit-identity.
func (p *Processor) SetStudio(sp StudioParams) error {
	if err := sp.Validate(); err != nil {
		return err
	}
	s := &p.studio
	if sp.IsLegacy() {
		wasActive := s.active
		s.active = false
		s.params = DefaultStudioParams()
		if wasActive {
			p.clearStudioState()
		}
		return nil
	}
	wasActive := s.active
	prevMode := s.params.Mode
	s.active = true
	s.params = sp
	if !wasActive {
		if p.frames > 0 {
			// Entering studio live while audio has already flowed: crossfade
			// smoothly from ModeLegacy and ramp warmth/feedback from 0.
			s.fadeOldMode = ModeLegacy
			s.modeFade = 0
			s.warmth, s.feedback, s.fbScale, s.effWarm = 0, 0, 0, 0
			p.syncStudioParams(false)
			s.bbdLP.setCoeff(s.targetBBDLP)
			return nil
		}
		p.syncStudioParams(true)
		return nil
	}
	if prevMode != sp.Mode {
		s.fadeOldMode = prevMode
		s.modeFade = 0
	}
	p.syncStudioParams(false)
	return nil
}

func (p *Processor) syncStudioParams(immediate bool) {
	s := &p.studio
	if !s.active {
		return
	}
	sp := s.params
	s.targetWarmth = sp.Warmth
	s.targetFeedback = sp.Feedback

	var baseCut, warmCut, baseWarm, fbScale float64
	switch sp.Mode {
	case ModeJuno:
		baseCut, warmCut, baseWarm, fbScale = 7_500, 3_600, 0.22, 0.72
	case ModeDimension:
		baseCut, warmCut, baseWarm, fbScale = 10_500, 4_500, 0.14, 0.65
	case ModeEnsemble:
		baseCut, warmCut, baseWarm, fbScale = 6_800, 3_400, 0.25, 0.70
	case ModeFlanger:
		baseCut, warmCut, baseWarm, fbScale = 14_000, 4_200, 0.08, 1.0
	default: // ModeLegacy with non-default warmth/feedback
		baseCut, warmCut, baseWarm, fbScale = 6_500, 3_200, 0.0, 0.72
	}

	cutoff := baseCut + float64((warmCut-baseCut)*sp.Warmth)
	s.targetBBDLP = designChorusButterworthLP(p.rate, cutoff)
	s.targetEffWarm = baseWarm + float64((1.0-baseWarm)*sp.Warmth)
	s.targetFBScale = fbScale

	if immediate {
		s.warmth = s.targetWarmth
		s.feedback = s.targetFeedback
		s.effWarm = s.targetEffWarm
		s.fbScale = s.targetFBScale
		s.bbdLP.setCoeff(s.targetBBDLP)
		s.modeFade = 1
	}
}

func (p *Processor) clearStudioState() {
	s := &p.studio
	s.fadeOldMode = ModeLegacy
	s.modeFade = 1
	s.warmth, s.targetWarmth = 0, 0
	s.feedback, s.targetFeedback = 0, 0
	s.fbScale, s.targetFBScale = 0, 0
	s.effWarm, s.targetEffWarm = 0, 0
	s.bbdLP.reset()
	s.fbL, s.fbR = 0, 0
	s.dcIn = [2]float64{}
	s.dcOut = [2]float64{}
	s.junoPhase, s.dimPhase, s.flangPh = 0, 0, 0
	s.junoTri = 0
	for i := range s.ensSlow {
		ph := uint32(uint64(i) * (1 << 32) / 3)
		s.ensSlow[i], s.ensFast[i] = ph, ph
	}
}

func (p *Processor) resetStudio() {
	s := &p.studio
	s.bbdLP.reset()
	s.fbL, s.fbR = 0, 0
	s.dcIn = [2]float64{}
	s.dcOut = [2]float64{}
	s.junoPhase, s.dimPhase, s.flangPh = 0, 0, 0
	s.junoTri = 0
	s.modeFade = 1
	for i := range s.ensSlow {
		ph := uint32(uint64(i) * (1 << 32) / 3)
		s.ensSlow[i], s.ensFast[i] = ph, ph
	}
	if s.active {
		p.syncStudioParams(true)
	} else {
		p.clearStudioState()
	}
}

func (p *Processor) flushStudioSubnormals() {
	s := &p.studio
	p.flushSubnormals()
	p.current.Mix = subnormal.Flush64(p.current.Mix)
	s.warmth = subnormal.Flush64(s.warmth)
	s.feedback = subnormal.Flush64(s.feedback)
	s.fbScale = subnormal.Flush64(s.fbScale)
	s.effWarm = subnormal.Flush64(s.effWarm)
	s.bbdLP.flush()
	s.fbL = subnormal.Flush64(s.fbL)
	s.fbR = subnormal.Flush64(s.fbR)
	s.dcIn[0] = subnormal.Flush64(s.dcIn[0])
	s.dcIn[1] = subnormal.Flush64(s.dcIn[1])
	s.dcOut[0] = subnormal.Flush64(s.dcOut[0])
	s.dcOut[1] = subnormal.Flush64(s.dcOut[1])
	s.junoTri = subnormal.Flush64(s.junoTri)
}

// readCubic reads a fractional delay from p.ring using 4-point Catmull-Rom
// cubic interpolation so short flanger and BBD sweeps stay free of linear
// interpolation HF pumping.
func (p *Processor) readCubic(delay float64, left bool) float64 {
	n := len(p.ring)
	maxDelay := float64(n - 4)
	if delay < 2 {
		delay = 2
	} else if delay > maxDelay {
		delay = maxDelay
	}
	whole := int(delay)
	t := delay - float64(whole)

	// p.at is the newest sample (delay 0); older samples are at smaller indices.
	// Interpolate between i1 = at - whole (t=0) and i2 = at - whole - 1 (t=1).
	i1 := p.at - whole
	if i1 < 0 {
		i1 += n
	}
	i0 := i1 + 1
	if i0 >= n {
		i0 -= n
	}
	i2 := i1 - 1
	if i2 < 0 {
		i2 += n
	}
	i3 := i2 - 1
	if i3 < 0 {
		i3 += n
	}

	var y0, y1, y2, y3 float64
	if left {
		y0, y1, y2, y3 = float64(p.ring[i0].left), float64(p.ring[i1].left), float64(p.ring[i2].left), float64(p.ring[i3].left)
	} else {
		y0, y1, y2, y3 = float64(p.ring[i0].right), float64(p.ring[i1].right), float64(p.ring[i2].right), float64(p.ring[i3].right)
	}
	c0 := y1
	c1 := float64(0.5 * (y2 - y0))
	c2 := y0 - float64(2.5*y1) + float64(2.0*y2) - float64(0.5*y3)
	c3 := float64(0.5*(y3-y0)) + float64(1.5*(y1-y2))
	return c0 + float64(t*(c1+float64(t*(c2+float64(t*c3)))))
}

func (p *Processor) evalStudioMode(mode StudioMode, filtL, filtR float64) (wetL, wetR, fbTapL, fbTapR float64) {
	s := &p.studio
	msToFrames := p.rate / 1000.0
	depth := p.current.Depth
	spread := p.current.Spread

	switch mode {
	case ModeJuno:
		// Classic Juno-60 dual-phase inverted BBD stereo chorus: smooth
		// RC-rounded triangle LFO driving L (+) and R (-) in exact inversion
		// around a ~3.5 ms MN3009 center.
		devMs := float64(depth * 0.55)
		baseMs := 3.5
		if devMs > 2.3 {
			baseMs = 1.2 + devMs
		}
		tri := s.junoTri
		dL := float64((baseMs + float64(devMs*tri)) * msToFrames)
		dR := float64((baseMs - float64(devMs*tri)) * msToFrames)
		wetL = p.readCubic(dL, true)
		wetR = p.readCubic(dR, false)
		return wetL, wetR, wetL, wetR

	case ModeDimension:
		// Dimension-D style 4-tap quadrature spatial widener: clean BBD-warmed
		// center anchor plus opposing-phase L/R quadrature halo that collapses
		// cleanly to mono with zero comb hollowing and near-zero pitch wobble.
		// Feedback uses strictly delayed halo taps (never zero-delay anchor).
		devMs := math.Min(1.0, float64(depth*0.18))
		s0 := float64(modulate.Sin(s.dimPhase)) / modulate.One
		s1 := float64(modulate.Sin(s.dimPhase+0x40000000)) / modulate.One
		s2 := float64(modulate.Sin(s.dimPhase+0x80000000)) / modulate.One
		s3 := float64(modulate.Sin(s.dimPhase+0xC0000000)) / modulate.One

		t0 := p.readCubic(float64((5.2+float64(devMs*s0))*msToFrames), true)
		t1 := p.readCubic(float64((6.9+float64(devMs*s1))*msToFrames), true)
		t2 := p.readCubic(float64((8.6+float64(devMs*s2))*msToFrames), false)
		t3 := p.readCubic(float64((10.3+float64(devMs*s3))*msToFrames), false)

		halo := float64(0.45*(t0-t2)) + float64(0.45*(t1-t3))
		wetL = float64(0.92*filtL) + halo
		wetR = float64(0.92*filtR) - halo
		return wetL, wetR, halo, -halo

	case ModeEnsemble:
		// Solina-style 3-phase (120-degree offset) slow+fast dual-LFO lush
		// orchestral ensemble shimmer.
		slowDev := math.Min(4.5, float64(depth*0.75))
		fastDev := 0.45 + float64(depth*0.08)
		bases := [3]float64{9.0, 10.6, 12.2}
		weightsL := [3]float64{0.55, 0.33, 0.12}
		weightsR := [3]float64{0.12, 0.33, 0.55}
		for i := range 3 {
			slow := float64(modulate.Sin(s.ensSlow[i])) / modulate.One
			fast := float64(modulate.Sin(s.ensFast[i])) / modulate.One
			dMs := bases[i] + float64(slowDev*slow) + float64(fastDev*fast)
			if dMs < 1.5 {
				dMs = 1.5
			}
			dFrames := float64(dMs * msToFrames)
			tL := p.readCubic(dFrames, true)
			tR := p.readCubic(dFrames, false)
			wetL += float64(tL * weightsL[i])
			wetR += float64(tR * weightsR[i])
		}
		return wetL, wetR, wetL, wetR

	case ModeFlanger:
		// Studio stereo comb flanger: 0.4..6.0 ms swept fractional delay with
		// logarithmic-feel sweep weighting and quadrature stereo offset.
		spanMs := math.Min(5.6, float64(depth*1.1))
		sinL := float64(float64(modulate.Sin(s.flangPh)) / modulate.One)
		sinQ := float64(float64(modulate.Sin(s.flangPh+0x40000000)) / modulate.One)
		sinR := float64(sinL*(1-spread)) + float64(sinQ*spread)

		uL := float64(0.5 * (1.0 + sinL))
		uR := float64(0.5 * (1.0 + sinR))
		curveL := float64(uL * (0.35 + float64(0.65*uL)))
		curveR := float64(uR * (0.35 + float64(0.65*uR)))

		dL := float64((0.4 + float64(spanMs*curveL)) * msToFrames)
		dR := float64((0.4 + float64(spanMs*curveR)) * msToFrames)
		wetL = p.readCubic(dL, true)
		wetR = p.readCubic(dR, false)
		return wetL, wetR, wetL, wetR

	default: // ModeLegacy with studio warmth/feedback
		for i := 0; i < p.params.Voices; i++ {
			slow := float64(modulate.Sin(p.slowPhase[i])) / modulate.One
			fast := float64(modulate.Sin(p.fastPhase[i])) / modulate.One
			base := [...]float64{16, 17.3, 18.6}[i]
			offset := float64(depth*slow) + float64(0.65*fast)
			wetL += p.readCubic(float64((base+offset)*msToFrames), true)
			wetR += p.readCubic(float64((base-offset)*msToFrames), false)
		}
		invV := 1.0 / float64(p.params.Voices)
		wetL, wetR = float64(wetL*invV), float64(wetR*invV)
		return wetL, wetR, wetL, wetR
	}
}

func (p *Processor) processStudio(left, right float32) (float32, float32) {
	s := &p.studio

	// Smooth base chorus controls.
	p.current.Rate += float64((p.params.Rate - p.current.Rate) * p.smooth)
	p.current.Depth += float64((p.params.Depth - p.current.Depth) * p.smooth)
	p.current.Spread += float64((p.params.Spread - p.current.Spread) * p.smooth)
	p.current.Mix += float64((p.params.Mix - p.current.Mix) * p.smooth)
	if p.params.Mix == 0 && p.current.Mix < 0.000001 {
		p.current.Mix = 0
	}

	// Smooth studio controls and BBD LPF coefficients.
	s.warmth += float64((s.targetWarmth - s.warmth) * p.smooth)
	s.feedback += float64((s.targetFeedback - s.feedback) * p.smooth)
	s.fbScale += float64((s.targetFBScale - s.fbScale) * p.smooth)
	s.effWarm += float64((s.targetEffWarm - s.effWarm) * p.smooth)
	s.bbdLP.b0 += float64((s.targetBBDLP[0] - s.bbdLP.b0) * p.smooth)
	s.bbdLP.b1 += float64((s.targetBBDLP[1] - s.bbdLP.b1) * p.smooth)
	s.bbdLP.b2 += float64((s.targetBBDLP[2] - s.bbdLP.b2) * p.smooth)
	s.bbdLP.a1 += float64((s.targetBBDLP[3] - s.bbdLP.a1) * p.smooth)
	s.bbdLP.a2 += float64((s.targetBBDLP[4] - s.bbdLP.a2) * p.smooth)

	p.frames++

	// DC-blocked, soft-limited feedback injection into the BBD delay line.
	inL, inR := float64(left), float64(right)
	effFB := float64(s.feedback * s.fbScale)
	if effFB > 0 || s.dcOut[0] != 0 || s.dcOut[1] != 0 {
		fbRawL := float64(s.fbL * effFB)
		fbRawR := float64(s.fbR * effFB)
		dcL := fbRawL - s.dcIn[0] + float64(s.dcCoeff*s.dcOut[0])
		s.dcIn[0], s.dcOut[0] = fbRawL, dcL
		dcR := fbRawR - s.dcIn[1] + float64(s.dcCoeff*s.dcOut[1])
		s.dcIn[1], s.dcOut[1] = fbRawR, dcR
		// Passive soft analog ceiling on feedback return: slope <= 1 everywhere.
		inL += fastmath.Tanh(float64(dcL*1.15)) / 1.15
		inR += fastmath.Tanh(float64(dcR*1.15)) / 1.15
	}

	// BBD 2-pole anti-image LPF + gentle BBD analog soft warmth.
	filtL := s.bbdLP.process(inL, 0)
	filtR := s.bbdLP.process(inR, 1)
	if s.effWarm > 0 {
		drv := 1.0 + float64(1.3*s.effWarm)
		satL := fastmath.Tanh(float64(filtL*drv)) / drv
		satR := fastmath.Tanh(float64(filtR*drv)) / drv
		filtL = float64(filtL*(1-s.effWarm)) + float64(satL*s.effWarm)
		filtR = float64(filtR*(1-s.effWarm)) + float64(satR*s.effWarm)
	}
	p.ring[p.at] = frame{subnormal.Flush(float32(filtL)), subnormal.Flush(float32(filtR))}

	// Advance Juno RC-rounded triangle LFO state before evaluating taps.
	rawTri := triangleLFO(s.junoPhase)
	s.junoTri += float64((rawTri - s.junoTri) * s.junoCoeff)

	wetL, wetR, fbTapL, fbTapR := p.evalStudioMode(s.params.Mode, filtL, filtR)
	if s.modeFade < 1 {
		oldL, oldR, oldFBL, oldFBR := p.evalStudioMode(s.fadeOldMode, filtL, filtR)
		wetL = float64(oldL*(1-s.modeFade)) + float64(wetL*s.modeFade)
		wetR = float64(oldR*(1-s.modeFade)) + float64(wetR*s.modeFade)
		fbTapL = float64(oldFBL*(1-s.modeFade)) + float64(fbTapL*s.modeFade)
		fbTapR = float64(oldFBR*(1-s.modeFade)) + float64(fbTapR*s.modeFade)
		s.modeFade += s.fadeStep
		if s.modeFade > 1 {
			s.modeFade = 1
		}
	}

	// Update feedback state (bounded) and advance all LFO phases so live mode
	// switches stay phase-continuous.
	s.fbL = fastmath.Tanh(float64(fbTapL*0.85)) / 0.85
	s.fbR = fastmath.Tanh(float64(fbTapR*0.85)) / 0.85

	phaseScale := 4294967296.0 / p.rate
	rate := p.current.Rate
	s.junoPhase += uint32(float64(rate*phaseScale) + 0.5)
	s.dimPhase += uint32(float64(float64(rate*0.50)*phaseScale) + 0.5)
	s.flangPh += uint32(float64(rate*phaseScale) + 0.5)
	ensSlowStep := uint32(float64(rate*phaseScale) + 0.5)
	for i := range 3 {
		s.ensSlow[i] += ensSlowStep
		s.ensFast[i] += s.ensFastSt
		p.slowPhase[i] += uint32(float64(float64(rate*[...]float64{1, 1.205, 1.410}[i])*phaseScale) + 0.5)
		p.fastPhase[i] += p.fastStep[i]
	}

	p.at++
	if p.at == len(p.ring) {
		p.at = 0
	}
	if p.frames%subnormal.SweepFrames == 0 {
		p.flushStudioSubnormals()
	}

	if p.current.Mix == 0 {
		return left, right
	}

	// Gentle level compensation for BBD soft saturation outside the loop.
	comp := 1.0 + float64(0.10*s.effWarm)
	wetL = float64(wetL * comp)
	wetR = float64(wetR * comp)

	mid := float64((wetL + wetR) * 0.5)
	spread, mix := p.current.Spread, p.current.Mix
	mixWetL := float64((1-spread)*mid) + float64(spread*wetL)
	mixWetR := float64((1-spread)*mid) + float64(spread*wetR)
	outL := float64((1-mix)*float64(left)) + float64(mix*mixWetL)
	outR := float64((1-mix)*float64(right)) + float64(mix*mixWetR)
	if !finite64(outL) || !finite64(outR) || math.Abs(outL) > math.MaxFloat32 || math.Abs(outR) > math.MaxFloat32 {
		p.fault = true
		return 0, 0
	}
	return subnormal.Flush(float32(outL)), subnormal.Flush(float32(outR))
}

func finite64(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
