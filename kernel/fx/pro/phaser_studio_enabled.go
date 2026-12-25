//go:build !tinygo

package pro

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// PhaserStudioEnabled reports whether the native-only studio analog optical
// and bi-phase stereo phaser extensions are compiled into this binary.
const PhaserStudioEnabled = true

// PhaserMode selects the analog phaser topology and stage count.
type PhaserMode uint8

const (
	PhaserLegacy PhaserMode = iota
	PhaserVintage4
	PhaserStudio8
	PhaserBiPhase
	PhaserModeCount
)

// PhaserModeNames maps each PhaserMode value to its canonical score name.
var PhaserModeNames = [PhaserModeCount]string{"legacy", "vintage4", "studio8", "biphase"}

// ParsePhaserMode parses a phaser mode name.
func ParsePhaserMode(name string) (PhaserMode, bool) {
	for i, candidate := range PhaserModeNames {
		if candidate == name {
			return PhaserMode(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the phaser mode.
func (m PhaserMode) String() string {
	if m < PhaserModeCount {
		return PhaserModeNames[m]
	}
	return "unknown"
}

// PhaserStudioParams configures the native-only studio analog optical and
// bi-phase stereo phaser extensions: classic 4-stage MXR Phase 90 / Small
// Stone optical swirl (Vintage4), lush wide 8-stage quadrature stereo studio
// phaser (Studio8), dual-sweep 12-stage Mu-Tron Bi-Phase inspired stereo
// phaser (BiPhase), and warm optical/JFET feedback saturation plus gentle
// analog HF polish (Warmth 0..1). DefaultPhaserStudioParams selects the exact
// legacy digital phaser path.
type PhaserStudioParams struct {
	Mode   PhaserMode `json:",omitempty"`
	Warmth float64    `json:",omitempty"` // 0..1; optical/JFET feedback saturation + analog HF polish
}

// DefaultPhaserStudioParams returns the neutral defaults matching legacy
// digital phaser behavior.
func DefaultPhaserStudioParams() PhaserStudioParams {
	return PhaserStudioParams{
		Mode:   PhaserLegacy,
		Warmth: 0,
	}
}

// IsLegacy reports whether p selects the exact legacy digital phaser path.
func (p PhaserStudioParams) IsLegacy() bool {
	return p == DefaultPhaserStudioParams()
}

// Validate checks bounds and finiteness for all studio phaser controls.
func (p PhaserStudioParams) Validate() error {
	if p.Mode >= PhaserModeCount ||
		!finite(p.Warmth) || p.Warmth < 0 || p.Warmth > 1 {
		return ErrParams
	}
	return nil
}

const (
	phaserStudioMaxStages   = 12
	phaserStudioSmoothSec   = 0.012
	phaserBiPhaseRateRatio  = 0.6180339887498949 // golden-ratio dual LFO B sweep
	phaserBiPhaseStereoOffB = 0.375              // 135-degree stereo counterpoint for bank B
	phaserButterworthQ      = 0.7071067811865476
	phaserFBSatDrive        = 0.85
	phaserFBSatBias         = 0.36
	phaserWetSatDrive       = 0.72
	phaserWetSatBias        = 0.48
)

// phaserBiquad is a deterministic stereo DF2T biquad used to band-limit the
// optical/JFET harmonic warmth side-paths so upper-register highs never alias.
type phaserBiquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             [2]float64
}

func designPhaserButterworthLP(rate, freqHz float64) phaserBiquad {
	w := 2 * math.Pi * freqHz / rate
	s, c := detmath.Sincos(w)
	alpha := s / (2 * phaserButterworthQ)
	a0 := 1 + alpha
	half := (1 - c) * 0.5
	return phaserBiquad{
		b0: half / a0,
		b1: (1 - c) / a0,
		b2: half / a0,
		a1: (-2 * c) / a0,
		a2: (1 - alpha) / a0,
	}
}

func (f *phaserBiquad) process(x float64, ch int) float64 {
	y := float64(f.b0*x) + f.z1[ch]
	f.z1[ch] = float64(f.b1*x) - float64(f.a1*y) + f.z2[ch]
	f.z2[ch] = float64(f.b2*x) - float64(f.a2*y)
	return y
}

func (f *phaserBiquad) reset() {
	f.z1 = [2]float64{}
	f.z2 = [2]float64{}
}

func (f *phaserBiquad) flush() {
	f.z1[0] = subnormal.Flush64(f.z1[0])
	f.z1[1] = subnormal.Flush64(f.z1[1])
	f.z2[0] = subnormal.Flush64(f.z2[0])
	f.z2[1] = subnormal.Flush64(f.z2[1])
}

func (f *phaserBiquad) silent() bool {
	return f.z1 == [2]float64{} && f.z2 == [2]float64{}
}

var (
	phaserRatiosLegacy = [phaserStudioMaxStages]float64{
		1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
	}
	// Vintage4: classic 4-stage staggered JFET/optical spread (2 wide notches).
	phaserRatiosVintage4 = [phaserStudioMaxStages]float64{
		0.84, 0.95, 1.06, 1.19, 1, 1, 1, 1, 1, 1, 1, 1,
	}
	// Studio8: lush precision 8-stage logarithmic spread (4 deep notches).
	phaserRatiosStudio8 = [phaserStudioMaxStages]float64{
		0.70, 0.78, 0.87, 0.96, 1.05, 1.15, 1.27, 1.41, 1, 1, 1, 1,
	}
	// BiPhase: dual 6+6 stage Mu-Tron Bi-Phase inspired cascade (6 deep notches).
	// Stages 0..5 sweep around lower-mid body (LFO A); stages 6..11 sweep
	// upper-mid presence (LFO B).
	phaserRatiosBiPhase = [phaserStudioMaxStages]float64{
		0.54, 0.60, 0.66, 0.72, 0.79, 0.87,
		1.10, 1.24, 1.40, 1.58, 1.78, 2.00,
	}
)

type phaserStudio struct {
	active    bool
	params    PhaserStudioParams
	smooth    float64
	phaseBInc float64
	phaseB    float64
	frames    uint32

	// 12-stage stereo all-pass cascade state.
	z1      [2][phaserStudioMaxStages]float64
	fbState [2]float64

	// Feedback analog HF damping (6.5 kHz 1-pole LP) & 15 Hz DC blocker.
	fbLPCoeff float64
	fbLP      [2]float64
	dcCoeff   float64
	fbDCIn    [2]float64
	fbDCOut   [2]float64

	// Feedback & wet asymmetric JFET/optical saturation constants and
	// alias-clean Butterworth band-limiting lowpass filters.
	fbT0       float64
	fbInvNorm  float64
	wetT0      float64
	wetInvNorm float64
	fbSatLP    phaserBiquad
	wetSatLP   phaserBiquad

	// Gentle wet analog HF polish (10.5 kHz 1-pole LP) & wet 15 Hz DC blocker.
	hfLPCoeff float64
	hfLP      [2]float64
	wetDCIn   [2]float64
	wetDCOut  [2]float64

	// Smoothed studio controls (~12 ms one-pole) for click-free automation.
	warmth, targetWarmth         float64
	w4, targetW4                 float64
	w6, targetW6                 float64
	w8, targetW8                 float64
	w12, targetW12               float64
	stereoOffA, targetStereoOffA float64
	lfoWarp, targetLFOWarp       float64
	biPhaseMix, targetBiPhaseMix float64
	ratio                        [phaserStudioMaxStages]float64
	targetRatio                  [phaserStudioMaxStages]float64
}

func (p *Phaser) initStudio(sampleRate int, params PhaserParams) {
	sr := float64(sampleRate)
	s := &p.studio
	s.params = DefaultPhaserStudioParams()
	s.smooth = 1 - detmath.Exp(-1/(phaserStudioSmoothSec*sr))
	s.phaseBInc = float64(params.RateHz*phaserBiPhaseRateRatio) / sr
	s.fbLPCoeff = 1 - detmath.Exp(-2*math.Pi*6500.0/sr)
	s.hfLPCoeff = 1 - detmath.Exp(-2*math.Pi*10500.0/sr)
	s.dcCoeff = detmath.Exp(-2 * math.Pi * 15.0 / sr)

	fbT0 := fastmath.Tanh(phaserFBSatBias)
	s.fbT0 = fbT0
	s.fbInvNorm = 1.0 / float64(phaserFBSatDrive*(1.0-float64(fbT0*fbT0)))

	wetT0 := fastmath.Tanh(phaserWetSatBias)
	s.wetT0 = wetT0
	s.wetInvNorm = 1.0 / float64(phaserWetSatDrive*(1.0-float64(wetT0*wetT0)))

	satLPFreq := math.Min(12000.0, float64(sr*0.15625))
	s.fbSatLP = designPhaserButterworthLP(sr, satLPFreq)
	s.wetSatLP = designPhaserButterworthLP(sr, satLPFreq)

	s.ratio = phaserRatiosLegacy
	s.targetRatio = phaserRatiosLegacy
}

func (p *Phaser) studioActive() bool {
	return p.studio.active
}

// Studio returns the active studio analog phaser settings.
func (p *Phaser) Studio() PhaserStudioParams {
	return p.studio.params
}

func (p *Phaser) legacySilent() bool {
	if p.fbState != [2]float64{} {
		return false
	}
	for ch := range 2 {
		for s := range p.stages {
			if p.z1[ch][s] != 0 {
				return false
			}
		}
	}
	return true
}

// SetStudio configures native-only studio analog optical and bi-phase stereo
// phaser extensions. Passing DefaultPhaserStudioParams() (where IsLegacy() is
// true) disables the studio path and restores exact legacy bit-identity.
func (p *Phaser) SetStudio(sp PhaserStudioParams) error {
	if err := sp.Validate(); err != nil {
		return err
	}
	s := &p.studio
	if sp.IsLegacy() {
		wasActive := s.active
		s.active = false
		s.params = DefaultPhaserStudioParams()
		if wasActive {
			// Carry active stage memory back to legacy arrays for safe live bypass;
			// Reset() clears all state for exact legacy bit-identity.
			for ch := range 2 {
				for st := range phaserMaxStages {
					if st < p.stages {
						p.z1[ch][st] = clean(s.z1[ch][st])
					} else {
						p.z1[ch][st] = 0
					}
				}
				p.fbState[ch] = clean(s.fbState[ch])
			}
			p.clearStudioState()
		}
		return nil
	}

	wasActive := s.active
	s.active = true
	s.params = sp

	if !wasActive {
		if p.legacySilent() && p.phase == 0 && s.frames == 0 {
			p.clearStudioAudioState()
			p.syncStudioParams(true)
		} else {
			// Live activation while legacy audio is playing: inherit filter
			// state and glide smoothly from legacy stage configuration.
			p.clearStudioAudioState()
			for ch := range 2 {
				for st := range p.stages {
					s.z1[ch][st] = p.z1[ch][st]
				}
				s.fbState[ch] = p.fbState[ch]
				s.fbLP[ch] = p.fbState[ch]
			}
			s.phaseB = p.phase
			s.warmth = 0
			s.w4, s.w6, s.w8, s.w12 = 0, 0, 0, 0
			switch p.stages {
			case 4:
				s.w4 = 1
			case 6:
				s.w6 = 1
			default:
				s.w8 = 1
			}
			s.stereoOffA = float64(0.25 * p.stereo)
			s.lfoWarp = 0
			s.biPhaseMix = 0
			s.ratio = phaserRatiosLegacy
			p.syncStudioParams(false)
		}
		return nil
	}

	immediate := s.frames == 0 && p.phase == 0 && p.studioSilent()
	p.syncStudioParams(immediate)
	return nil
}

func (p *Phaser) syncStudioParams(immediate bool) {
	s := &p.studio
	if !s.active {
		return
	}
	sp := s.params

	s.targetW4, s.targetW6, s.targetW8, s.targetW12 = 0, 0, 0, 0
	switch sp.Mode {
	case PhaserVintage4:
		s.targetW4 = 1
		s.targetWarmth = 0.42 + float64(0.58*sp.Warmth)
		s.targetStereoOffA = float64(0.25 * p.stereo)
		s.targetLFOWarp = 0.12
		s.targetBiPhaseMix = 0
		s.targetRatio = phaserRatiosVintage4

	case PhaserStudio8:
		s.targetW8 = 1
		s.targetWarmth = 0.15 + float64(0.85*sp.Warmth)
		s.targetStereoOffA = 0.25 // exact 90-degree quadrature L/R LFO offset
		s.targetLFOWarp = 0
		s.targetBiPhaseMix = 0
		s.targetRatio = phaserRatiosStudio8

	case PhaserBiPhase:
		s.targetW12 = 1
		s.targetWarmth = 0.35 + float64(0.65*sp.Warmth)
		s.targetStereoOffA = 0.25 // 90-degree quadrature on bank A (135-degree on bank B)
		s.targetLFOWarp = 0.08
		s.targetBiPhaseMix = 1
		s.targetRatio = phaserRatiosBiPhase

	default: // PhaserLegacy with Warmth > 0
		switch p.stages {
		case 4:
			s.targetW4 = 1
		case 6:
			s.targetW6 = 1
		default:
			s.targetW8 = 1
		}
		s.targetWarmth = sp.Warmth
		s.targetStereoOffA = float64(0.25 * p.stereo)
		s.targetLFOWarp = 0
		s.targetBiPhaseMix = 0
		s.targetRatio = phaserRatiosLegacy
	}

	if immediate {
		s.warmth = s.targetWarmth
		s.w4 = s.targetW4
		s.w6 = s.targetW6
		s.w8 = s.targetW8
		s.w12 = s.targetW12
		s.stereoOffA = s.targetStereoOffA
		s.lfoWarp = s.targetLFOWarp
		s.biPhaseMix = s.targetBiPhaseMix
		s.ratio = s.targetRatio
	}
}

func (p *Phaser) clearStudioAudioState() {
	s := &p.studio
	s.phaseB = 0
	s.z1 = [2][phaserStudioMaxStages]float64{}
	s.fbState = [2]float64{}
	s.fbLP = [2]float64{}
	s.fbDCIn = [2]float64{}
	s.fbDCOut = [2]float64{}
	s.hfLP = [2]float64{}
	s.wetDCIn = [2]float64{}
	s.wetDCOut = [2]float64{}
	s.fbSatLP.reset()
	s.wetSatLP.reset()
	s.frames = 0
}

func (p *Phaser) clearStudioState() {
	s := &p.studio
	p.clearStudioAudioState()
	s.warmth, s.targetWarmth = 0, 0
	s.w4, s.targetW4 = 0, 0
	s.w6, s.targetW6 = 0, 0
	s.w8, s.targetW8 = 0, 0
	s.w12, s.targetW12 = 0, 0
	s.stereoOffA, s.targetStereoOffA = 0, 0
	s.lfoWarp, s.targetLFOWarp = 0, 0
	s.biPhaseMix, s.targetBiPhaseMix = 0, 0
	s.ratio = phaserRatiosLegacy
	s.targetRatio = phaserRatiosLegacy
}

func (p *Phaser) resetStudio() {
	p.clearStudioAudioState()
	if p.studio.active {
		p.syncStudioParams(true)
	} else {
		p.clearStudioState()
	}
}

func (p *Phaser) studioSilent() bool {
	s := &p.studio
	if s.fbState != [2]float64{} ||
		s.fbLP != [2]float64{} ||
		s.fbDCIn != [2]float64{} ||
		s.fbDCOut != [2]float64{} ||
		s.hfLP != [2]float64{} ||
		s.wetDCIn != [2]float64{} ||
		s.wetDCOut != [2]float64{} ||
		!s.fbSatLP.silent() ||
		!s.wetSatLP.silent() {
		return false
	}
	for ch := range 2 {
		for st := range phaserStudioMaxStages {
			if s.z1[ch][st] != 0 {
				return false
			}
		}
	}
	return true
}

func (p *Phaser) flushStudioSubnormals() {
	s := &p.studio
	for ch := range 2 {
		for st := range phaserStudioMaxStages {
			s.z1[ch][st] = subnormal.Flush64(s.z1[ch][st])
		}
		s.fbState[ch] = subnormal.Flush64(s.fbState[ch])
		s.fbLP[ch] = subnormal.Flush64(s.fbLP[ch])
		s.fbDCIn[ch] = subnormal.Flush64(s.fbDCIn[ch])
		s.fbDCOut[ch] = subnormal.Flush64(s.fbDCOut[ch])
		s.hfLP[ch] = subnormal.Flush64(s.hfLP[ch])
		s.wetDCIn[ch] = subnormal.Flush64(s.wetDCIn[ch])
		s.wetDCOut[ch] = subnormal.Flush64(s.wetDCOut[ch])
	}
	s.fbSatLP.flush()
	s.wetSatLP.flush()
	s.warmth = subnormal.Flush64(s.warmth)
	s.w4 = subnormal.Flush64(s.w4)
	s.w6 = subnormal.Flush64(s.w6)
	s.w8 = subnormal.Flush64(s.w8)
	s.w12 = subnormal.Flush64(s.w12)
	s.stereoOffA = subnormal.Flush64(s.stereoOffA)
	s.lfoWarp = subnormal.Flush64(s.lfoWarp)
	s.biPhaseMix = subnormal.Flush64(s.biPhaseMix)
	for st := range phaserStudioMaxStages {
		s.ratio[st] = subnormal.Flush64(s.ratio[st])
	}
}

func (p *Phaser) smoothStudioControls() {
	s := &p.studio
	sm := s.smooth
	if s.warmth != s.targetWarmth {
		s.warmth += float64((s.targetWarmth - s.warmth) * sm)
	}
	if s.w4 != s.targetW4 {
		s.w4 += float64((s.targetW4 - s.w4) * sm)
	}
	if s.w6 != s.targetW6 {
		s.w6 += float64((s.targetW6 - s.w6) * sm)
	}
	if s.w8 != s.targetW8 {
		s.w8 += float64((s.targetW8 - s.w8) * sm)
	}
	if s.w12 != s.targetW12 {
		s.w12 += float64((s.targetW12 - s.w12) * sm)
	}
	if s.stereoOffA != s.targetStereoOffA {
		s.stereoOffA += float64((s.targetStereoOffA - s.stereoOffA) * sm)
	}
	if s.lfoWarp != s.targetLFOWarp {
		s.lfoWarp += float64((s.targetLFOWarp - s.lfoWarp) * sm)
	}
	if s.biPhaseMix != s.targetBiPhaseMix {
		s.biPhaseMix += float64((s.targetBiPhaseMix - s.biPhaseMix) * sm)
	}
	for st := range phaserStudioMaxStages {
		if s.ratio[st] != s.targetRatio[st] {
			s.ratio[st] += float64((s.targetRatio[st] - s.ratio[st]) * sm)
		}
	}
}

func wrapUnitPhase(phase float64) float64 {
	if phase >= 1 {
		phase -= 1
	} else if phase < 0 {
		phase += 1
	}
	return phase
}

func phaserEvalLFO(phase, warp float64) float64 {
	sv := detmath.Sin(2 * math.Pi * phase)
	if warp == 0 {
		return sv
	}
	// Smooth optical CdS/JFET sweep asymmetry, bounded strictly in [-1, 1].
	return sv - float64(warp*(1.0-float64(sv*sv)))
}

func (p *Phaser) studioAllpassCoeff(freq float64) float64 {
	if freq < 20 {
		freq = 20
	} else if freq > p.maxFreq {
		freq = p.maxFreq
	}
	s, c := detmath.Sincos(float64(math.Pi*freq) * p.invRate)
	return (s - c) / (s + c)
}

func (p *Phaser) processStudio(left, right float32) (float32, float32) {
	if p.fault || !finite(float64(left)) || !finite(float64(right)) {
		p.fault = true
		return 0, 0
	}
	if !p.enabled {
		return left, right
	}
	s := &p.studio

	phaseAL := p.phase
	p.phase += p.phaseInc
	if p.phase >= 1 {
		p.phase -= 1
	}
	phaseBL := s.phaseB
	s.phaseB += s.phaseBInc
	if s.phaseB >= 1 {
		s.phaseB -= 1
	}

	p.smoothStudioControls()

	if p.mix == 0 {
		s.frames++
		if s.frames%subnormal.SweepFrames == 0 {
			p.flushStudioSubnormals()
		}
		return left, right
	}
	if left == 0 && right == 0 && p.studioSilent() {
		s.frames++
		if s.frames%subnormal.SweepFrames == 0 {
			p.flushStudioSubnormals()
		}
		return 0, 0
	}

	// Determine highest stage needed for active weights (4, 6, 8, or 12).
	maxStages := 4
	if s.w12 > 0 {
		maxStages = 12
	} else if s.w8 > 0 {
		maxStages = 8
	} else if s.w6 > 0 {
		maxStages = 6
	}

	phaseAR := wrapUnitPhase(phaseAL + s.stereoOffA)
	lfoAL := phaserEvalLFO(phaseAL, s.lfoWarp)
	lfoAR := lfoAL
	if s.stereoOffA != 0 {
		lfoAR = phaserEvalLFO(phaseAR, s.lfoWarp)
	}
	expAL := float64(lfoAL * p.octaves)
	expAR := float64(lfoAR * p.octaves)
	baseLo := [2]float64{
		float64(p.center * fastmath.Exp2(expAL)),
		float64(p.center * fastmath.Exp2(expAR)),
	}
	baseHi := baseLo
	if maxStages > 6 && s.biPhaseMix > 0 {
		phaseBR := wrapUnitPhase(phaseBL + phaserBiPhaseStereoOffB)
		lfoBL := phaserEvalLFO(phaseBL, s.lfoWarp)
		lfoBR := phaserEvalLFO(phaseBR, s.lfoWarp)
		expBL := float64(lfoBL * p.octaves)
		expBR := float64(lfoBR * p.octaves)
		expHiL := expAL + float64(s.biPhaseMix*(expBL-expAL))
		expHiR := expAR + float64(s.biPhaseMix*(expBR-expAR))
		baseHi[0] = float64(p.center * fastmath.Exp2(expHiL))
		baseHi[1] = float64(p.center * fastmath.Exp2(expHiR))
	}

	warmth := s.warmth
	fbDampMix := float64(warmth * 0.65)
	hfPolishMix := float64(warmth * 0.45)
	wetHarmK := float64(warmth * 0.22)
	ins := [2]float64{float64(left), float64(right)}
	var wet [2]float64

	for ch := range 2 {
		in := ins[ch]

		// Feedback path: gentle analog HF damping + bounded asymmetric
		// optical/JFET saturation + 15 Hz DC blocker.
		fbIn := s.fbState[ch]
		lp := s.fbLP[ch] + float64((fbIn-s.fbLP[ch])*s.fbLPCoeff)
		s.fbLP[ch] = lp
		fbSig := fbIn + float64(fbDampMix*(lp-fbIn))

		// Linear inside [-1.2, +1.2] (zero upper-register aliasing), smooth C2
		// soft safety ceiling approaching +/-2.0 so |p.feedback| <= 0.9 stays
		// strictly bounded and unconditionally stable even on hot transients.
		fbSafe := fbSig
		if ax := math.Abs(fbSig); ax > 1.2 {
			fbSafe = math.Copysign(1.2+float64(0.8*fastmath.Tanh(float64((ax-1.2)*1.25))), fbSig)
		}
		fbShaped := fbSafe
		if warmth > 0 || !s.fbSatLP.silent() {
			u := s.fbSatLP.process(fbSafe, ch)
			if warmth > 0 {
				uc := u
				if uc > 2.5 {
					uc = 2.5
				} else if uc < -2.5 {
					uc = -2.5
				}
				fbSat := float64((fastmath.Tanh(float64(uc*phaserFBSatDrive)+phaserFBSatBias) - s.fbT0) * s.fbInvNorm)
				fbShaped = fbSafe + float64(warmth*(fbSat-uc))
				if ax := math.Abs(fbShaped); ax > 1.8 {
					fbShaped = math.Copysign(1.8+float64(0.4*fastmath.Tanh(float64((ax-1.8)*2.5))), fbShaped)
				}
			}
		}
		fbDC := fbShaped - s.fbDCIn[ch] + float64(s.dcCoeff*s.fbDCOut[ch])
		s.fbDCIn[ch], s.fbDCOut[ch] = fbShaped, fbDC

		x := in + float64(p.feedback*fbDC)

		// Cascaded 1st-order all-pass stages with click-free mode tap blending.
		var t4, t6, t8, t12 float64
		for st := 0; st < maxStages; st++ {
			base := baseLo[ch]
			if st >= 6 {
				base = baseHi[ch]
			}
			a := p.studioAllpassCoeff(float64(base * s.ratio[st]))
			y := float64(a*x) + s.z1[ch][st]
			s.z1[ch][st] = x - float64(a*y)
			x = y
			switch st {
			case 3:
				t4 = x
			case 5:
				t6 = x
			case 7:
				t8 = x
			case 11:
				t12 = x
			}
		}
		// Zero unused trailing stages so live stage increases never inject stale state.
		for st := maxStages; st < phaserStudioMaxStages; st++ {
			s.z1[ch][st] = 0
		}

		// Recombine stage tap output (convex weights summing to 1).
		var tap float64
		if s.w4 > 0 {
			tap += float64(s.w4 * t4)
		}
		if s.w6 > 0 {
			tap += float64(s.w6 * t6)
		}
		if s.w8 > 0 {
			tap += float64(s.w8 * t8)
		}
		if s.w12 > 0 {
			tap += float64(s.w12 * t12)
		}
		s.fbState[ch] = tap

		w := float64(0.5 * (in + tap))

		// Gentle analog HF polish & DC-blocked optical/JFET warmth on wet path.
		if hfPolishMix > 0 || s.hfLP[ch] != 0 {
			hf := s.hfLP[ch] + float64((w-s.hfLP[ch])*s.hfLPCoeff)
			s.hfLP[ch] = hf
			w = w + float64(hfPolishMix*(hf-w))
		}
		if wetHarmK > 0 || !s.wetSatLP.silent() || s.wetDCIn[ch] != 0 || s.wetDCOut[ch] != 0 {
			u := s.wetSatLP.process(w, ch)
			var res float64
			if wetHarmK > 0 {
				uc := u
				if uc > 2.5 {
					uc = 2.5
				} else if uc < -2.5 {
					uc = -2.5
				}
				wsat := float64((fastmath.Tanh(float64(uc*phaserWetSatDrive)+phaserWetSatBias) - s.wetT0) * s.wetInvNorm)
				res = float64((wsat - uc) * wetHarmK)
			}
			wdc := res - s.wetDCIn[ch] + float64(s.dcCoeff*s.wetDCOut[ch])
			s.wetDCIn[ch], s.wetDCOut[ch] = res, wdc
			w += wdc
		}
		wet[ch] = w
	}

	if !finite(wet[0]) || !finite(wet[1]) {
		p.fault = true
		return 0, 0
	}

	outL := float64((1-p.mix)*ins[0]) + float64(p.mix*wet[0])
	outR := float64((1-p.mix)*ins[1]) + float64(p.mix*wet[1])
	if !finite(outL) || !finite(outR) || math.Abs(outL) > math.MaxFloat32 || math.Abs(outR) > math.MaxFloat32 {
		p.fault = true
		return 0, 0
	}

	s.frames++
	if s.frames%subnormal.SweepFrames == 0 {
		p.flushStudioSubnormals()
	}
	return subnormal.Flush(float32(outL)), subnormal.Flush(float32(outR))
}
