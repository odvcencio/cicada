//go:build !tinygo

package fx

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// CompStudioEnabled reports whether the native-only studio analog compressor
// extensions are compiled into this binary.
const CompStudioEnabled = true

// CompCharacter selects the analog topology of the studio compressor.
type CompCharacter uint8

const (
	CompClean CompCharacter = iota
	CompVCA
	CompOpto
	CompFET
	CompCharacterCount
)

// CompCharacterNames maps each CompCharacter value to its canonical score name.
var CompCharacterNames = [CompCharacterCount]string{"clean", "vca", "opto", "fet"}

// ParseCompCharacter parses a compressor character name.
func ParseCompCharacter(name string) (CompCharacter, bool) {
	for i, candidate := range CompCharacterNames {
		if candidate == name {
			return CompCharacter(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the compressor character.
func (c CompCharacter) String() string {
	if c < CompCharacterCount {
		return CompCharacterNames[c]
	}
	return "unknown"
}

// CompStudioParams configures the native-only studio analog bus compressor
// extensions: analog character topology (VCA, Opto, FET), 2-pole Butterworth
// sidechain highpass filter (0..300 Hz), and level-compensated harmonic warmth.
// DefaultCompStudioParams selects the exact legacy engine behavior.
type CompStudioParams struct {
	Character    CompCharacter `json:",omitempty"`
	SCHighpassHz float64       `json:",omitempty"` // 0..300 Hz; 0 disables sidechain HPF
	Warmth       float64       `json:",omitempty"` // 0..1; harmonic color on compressed path
}

// DefaultCompStudioParams returns the neutral defaults matching legacy
// compressor behavior.
func DefaultCompStudioParams() CompStudioParams {
	return CompStudioParams{
		Character:    CompClean,
		SCHighpassHz: 0,
		Warmth:       0,
	}
}

// IsLegacy reports whether p selects the exact legacy compressor path.
func (p CompStudioParams) IsLegacy() bool {
	return p == DefaultCompStudioParams()
}

// Validate checks bounds and finiteness for all studio compressor controls.
func (p CompStudioParams) Validate() error {
	if p.Character >= CompCharacterCount {
		return validationError("compressor character is invalid")
	}
	if !finite(p.SCHighpassHz) || p.SCHighpassHz < 0 || p.SCHighpassHz > 300 ||
		!finite(p.Warmth) || p.Warmth < 0 || p.Warmth > 1 {
		return validationError("compressor studio parameter is invalid or out of range")
	}
	return nil
}

const (
	compButterworthQ = 0.7071067811865476
	compSCHPRest     = 1e-9
)

// compBiquad is a deterministic stereo Direct Form II Transposed biquad whose
// products are rounded before additions to prevent FMA contraction.
type compBiquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             [2]float64
}

func designCompButterworthHP(rate, hz float64) compBiquad {
	w := 2 * math.Pi * hz / rate
	s, c := detmath.Sincos(w)
	alpha := s / (2 * compButterworthQ)
	a0 := 1 + alpha
	return compBiquad{
		b0: ((1 + c) * 0.5) / a0,
		b1: (-(1 + c)) / a0,
		b2: ((1 + c) * 0.5) / a0,
		a1: (-2 * c) / a0,
		a2: (1 - alpha) / a0,
	}
}

func (f *compBiquad) process(x float64, ch int) float64 {
	y := float64(f.b0*x) + f.z1[ch]
	f.z1[ch] = float64(f.b1*x) - float64(f.a1*y) + f.z2[ch]
	f.z2[ch] = float64(f.b2*x) - float64(f.a2*y)
	return y
}

func (f *compBiquad) reset() {
	f.z1 = [2]float64{}
	f.z2 = [2]float64{}
}

func (f *compBiquad) flush() {
	f.z1[0] = subnormal.Flush64(f.z1[0])
	f.z1[1] = subnormal.Flush64(f.z1[1])
	f.z2[0] = subnormal.Flush64(f.z2[0])
	f.z2[1] = subnormal.Flush64(f.z2[1])
}

type compStudio struct {
	active bool
	params CompStudioParams

	// 2-pole Butterworth sidechain HPF (coefficients smoothed inside stability triangle).
	scHP          compBiquad
	targetSCHP    compBiquad
	scHPMix       float64
	targetSCHPMix float64

	// Smoothed character time constants & knee.
	charAttack, targetCharAttack     float64
	charSlowAtk, targetCharSlowAtk   float64
	charRelFast, targetCharRelFast   float64
	charRelSlow, targetCharRelSlow   float64
	effKnee, targetEffKnee           float64
	effKneeFloor, targetEffKneeFloor float64
	warmth, targetWarmth             float64

	// Character detector & envelope states.
	optoDetectCoeff float64
	optoLevel       float64
	fetSlowCoeff    float64
	fetSlowLevel    float64
	envFast         float64
	envSlow         float64

	// 15 Hz DC blocker on the compressed warm path.
	dcCoeff float64
	dcIn    [2]float64
	dcOut   [2]float64
}

func (c *Compressor) initStudio(sampleRate int) {
	sr := float64(sampleRate)
	s := &c.studio
	s.params = DefaultCompStudioParams()
	s.optoDetectCoeff = 1 - detmath.Exp(-1/(0.008*sr))
	s.fetSlowCoeff = 1 - detmath.Exp(-1/(0.008*sr))
	s.dcCoeff = detmath.Exp(-2 * math.Pi * 15 / sr)
}

func (c *Compressor) studioActive() bool {
	return c.studio.active
}

// Studio returns the configured studio compressor parameters.
func (c *Compressor) Studio() CompStudioParams {
	return c.studio.params
}

// SetStudio configures native-only analog compressor extensions. Passing
// DefaultCompStudioParams() (where IsLegacy() is true) disables the studio
// path and restores exact legacy bit-identity.
func (c *Compressor) SetStudio(p CompStudioParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	s := &c.studio
	if p.IsLegacy() {
		wasActive := s.active
		s.active = false
		s.params = DefaultCompStudioParams()
		if wasActive {
			c.clearStudioState()
			c.lastLevel = math.NaN()
		}
		return nil
	}
	wasActive := s.active
	prevChar := s.params.Character
	s.active = true
	s.params = p
	c.syncStudioParams()
	if !wasActive {
		c.snapStudioControls()
		s.envFast = float64(c.reduction * 0.52)
		s.envSlow = float64(c.reduction * 0.48)
		s.optoLevel = c.peak
		s.fetSlowLevel = c.peak
	} else if prevChar != p.Character {
		// Rebalance split envelopes cleanly on live character switch.
		if p.Character == CompOpto {
			s.envFast = float64(c.reduction * 0.52)
			s.envSlow = float64(c.reduction * 0.48)
		} else {
			s.envFast = c.reduction
			s.envSlow = float64(c.reduction * 0.5)
		}
	}
	return nil
}

func (c *Compressor) syncStudioParams() {
	s := &c.studio
	if !s.active {
		return
	}
	p := c.targetParams
	sp := s.params
	sr := c.sampleRate

	if sp.SCHighpassHz > 0 {
		s.targetSCHP = designCompButterworthHP(sr, sp.SCHighpassHz)
		s.targetSCHPMix = 1
		if s.scHPMix == 0 {
			s.scHP.b0, s.scHP.b1, s.scHP.b2 = s.targetSCHP.b0, s.targetSCHP.b1, s.targetSCHP.b2
			s.scHP.a1, s.scHP.a2 = s.targetSCHP.a1, s.targetSCHP.a2
		}
	} else {
		s.targetSCHPMix = 0
	}

	s.targetWarmth = sp.Warmth

	var atkMs, slowAtkMs, relFastMs, relSlowMs, effKnee float64
	switch sp.Character {
	case CompVCA:
		// SSL-style bus glue: crisp attack, program-dependent fast+slow dual release,
		// subtle punchy medium knee.
		atkMs = math.Max(0.1, float64(p.AttackMs*0.85))
		slowAtkMs = 140.0
		relFastMs = math.Max(15.0, float64(p.ReleaseMs*0.38))
		relSlowMs = math.Min(1200.0, math.Max(160.0, float64(p.ReleaseMs*2.8)))
		effKnee = math.Min(12.0, math.Max(2.5, float64(p.Knee*0.75)+1.5))
	case CompOpto:
		// LA-2A T4B optical cell: smooth optical attack inertia, fast initial
		// recovery (~50 ms) settling into a slow 420..700 ms phosphor memory tail,
		// wide forgiving soft knee.
		atkMs = math.Max(10.0, float64(p.AttackMs*0.5)+8.0)
		slowAtkMs = 40.0
		relFastMs = math.Min(90.0, math.Max(35.0, float64(p.ReleaseMs*0.55)))
		relSlowMs = math.Min(700.0, math.Max(420.0, 420.0+float64(p.ReleaseMs*0.45)))
		effKnee = math.Min(18.0, float64(p.Knee*0.85)+6.0)
	case CompFET:
		// 1176 FET: ultra-fast grab attack, assertive snappy release, tighter knee.
		atkMs = math.Max(0.05, float64(p.AttackMs*0.20))
		slowAtkMs = 20.0
		relFastMs = math.Max(12.0, float64(p.ReleaseMs*0.45))
		relSlowMs = relFastMs
		effKnee = float64(p.Knee * 0.45)
	default: // CompClean
		atkMs = p.AttackMs
		slowAtkMs = p.AttackMs
		relFastMs = p.ReleaseMs
		relSlowMs = p.ReleaseMs
		effKnee = p.Knee
	}

	s.targetCharAttack = 1 - detmath.Exp(-1/(atkMs*.001*sr))
	s.targetCharSlowAtk = 1 - detmath.Exp(-1/(slowAtkMs*.001*sr))
	s.targetCharRelFast = 1 - detmath.Exp(-1/(relFastMs*.001*sr))
	s.targetCharRelSlow = 1 - detmath.Exp(-1/(relSlowMs*.001*sr))
	s.targetEffKnee = effKnee
	s.targetEffKneeFloor = detmath.Pow(10, (p.Threshold-float64(effKnee*0.5))/20)
}

func (c *Compressor) snapStudioControls() {
	s := &c.studio
	s.scHP.b0, s.scHP.b1, s.scHP.b2 = s.targetSCHP.b0, s.targetSCHP.b1, s.targetSCHP.b2
	s.scHP.a1, s.scHP.a2 = s.targetSCHP.a1, s.targetSCHP.a2
	s.scHPMix = s.targetSCHPMix
	s.charAttack = s.targetCharAttack
	s.charSlowAtk = s.targetCharSlowAtk
	s.charRelFast = s.targetCharRelFast
	s.charRelSlow = s.targetCharRelSlow
	s.effKnee = s.targetEffKnee
	s.effKneeFloor = s.targetEffKneeFloor
	s.warmth = s.targetWarmth
}

func (c *Compressor) clearStudioState() {
	s := &c.studio
	s.scHP.reset()
	s.scHPMix = 0
	s.targetSCHPMix = 0
	s.optoLevel = 0
	s.fetSlowLevel = 0
	s.envFast = 0
	s.envSlow = 0
	s.dcIn = [2]float64{}
	s.dcOut = [2]float64{}
}

func (c *Compressor) resetStudio() {
	s := &c.studio
	s.scHP.reset()
	s.optoLevel = 0
	s.fetSlowLevel = 0
	s.envFast = 0
	s.envSlow = 0
	s.dcIn = [2]float64{}
	s.dcOut = [2]float64{}
	if s.active {
		c.syncStudioParams()
		c.snapStudioControls()
	} else {
		s.scHPMix = 0
		s.targetSCHPMix = 0
		s.warmth = 0
		s.targetWarmth = 0
	}
}

func (c *Compressor) flushStudioSubnormals() {
	s := &c.studio
	s.scHP.flush()
	s.scHPMix = subnormal.Flush64(s.scHPMix)
	s.warmth = subnormal.Flush64(s.warmth)
	s.effKnee = subnormal.Flush64(s.effKnee)
	s.optoLevel = subnormal.Flush64(s.optoLevel)
	s.fetSlowLevel = subnormal.Flush64(s.fetSlowLevel)
	s.envFast = subnormal.Flush64(s.envFast)
	s.envSlow = subnormal.Flush64(s.envSlow)
	c.reduction = subnormal.Flush64(c.reduction)
	c.makeup = subnormal.Flush64(c.makeup)
	s.dcIn[0] = subnormal.Flush64(s.dcIn[0])
	s.dcIn[1] = subnormal.Flush64(s.dcIn[1])
	s.dcOut[0] = subnormal.Flush64(s.dcOut[0])
	s.dcOut[1] = subnormal.Flush64(s.dcOut[1])
}

func (c *Compressor) processStudio(left, right, detectL, detectR float32, external bool) (float32, float32) {
	s := &c.studio
	l, r := float64(left), float64(right)
	dl, dr := float64(detectL), float64(detectR)

	// Smooth base compressor parameters.
	if c.params.Threshold != c.targetParams.Threshold {
		c.params.Threshold += float64((c.targetParams.Threshold - c.params.Threshold) * c.smooth)
		c.kneeFloor += float64((c.targetKneeFloor - c.kneeFloor) * c.smooth)
	}
	if c.params.Ratio != c.targetParams.Ratio {
		c.params.Ratio += float64((c.targetParams.Ratio - c.params.Ratio) * c.smooth)
	}
	if c.params.Knee != c.targetParams.Knee {
		c.params.Knee += float64((c.targetParams.Knee - c.params.Knee) * c.smooth)
	}
	if c.attack != c.targetAttack {
		c.attack += float64((c.targetAttack - c.attack) * c.smooth)
	}
	if c.release != c.targetRelease {
		c.release += float64((c.targetRelease - c.release) * c.smooth)
	}
	c.makeup += float64((c.targetMakeup - c.makeup) * c.smooth)
	c.mix += float64((c.targetMix - c.mix) * c.smooth)

	// Smooth studio character & warmth parameters.
	s.charAttack += float64((s.targetCharAttack - s.charAttack) * c.smooth)
	s.charSlowAtk += float64((s.targetCharSlowAtk - s.charSlowAtk) * c.smooth)
	s.charRelFast += float64((s.targetCharRelFast - s.charRelFast) * c.smooth)
	s.charRelSlow += float64((s.targetCharRelSlow - s.charRelSlow) * c.smooth)
	s.effKnee += float64((s.targetEffKnee - s.effKnee) * c.smooth)
	s.effKneeFloor += float64((s.targetEffKneeFloor - s.effKneeFloor) * c.smooth)
	s.warmth += float64((s.targetWarmth - s.warmth) * c.smooth)

	// Sidechain filtering: 2-pole Butterworth HPF when SCHighpassHz > 0, else
	// legacy 80 Hz 1-pole HPF on external sidechains.
	if s.scHPMix > 0 || s.targetSCHPMix > 0 {
		s.scHPMix += float64((s.targetSCHPMix - s.scHPMix) * c.smooth)
		s.scHP.b0 += float64((s.targetSCHP.b0 - s.scHP.b0) * c.smooth)
		s.scHP.b1 += float64((s.targetSCHP.b1 - s.scHP.b1) * c.smooth)
		s.scHP.b2 += float64((s.targetSCHP.b2 - s.scHP.b2) * c.smooth)
		s.scHP.a1 += float64((s.targetSCHP.a1 - s.scHP.a1) * c.smooth)
		s.scHP.a2 += float64((s.targetSCHP.a2 - s.scHP.a2) * c.smooth)
		hpL := s.scHP.process(dl, 0)
		hpR := s.scHP.process(dr, 1)
		dl = float64(dl*(1-s.scHPMix)) + float64(hpL*s.scHPMix)
		dr = float64(dr*(1-s.scHPMix)) + float64(hpR*s.scHPMix)
		if s.targetSCHPMix == 0 && s.scHPMix < compSCHPRest {
			s.scHPMix = 0
			s.scHP.reset()
		}
	} else if external {
		c.sideLP.left += float64((dl - c.sideLP.left) * c.sideAlpha)
		c.sideLP.right += float64((dr - c.sideLP.right) * c.sideAlpha)
		dl -= c.sideLP.left
		dr -= c.sideLP.right
	}

	// Base detector level (RMS or Peak).
	instant := math.Max(math.Abs(dl), math.Abs(dr))
	var level float64
	if c.params.Detect == RMSDetector {
		energy := float64((float64(dl*dl) + float64(dr*dr)) * 0.5)
		c.rmsSum += energy - c.rms[c.rmsIndex]
		c.rms[c.rmsIndex] = energy
		c.rmsIndex++
		if c.rmsIndex == len(c.rms) {
			c.rmsIndex = 0
		}
		level = math.Sqrt(math.Max(0, c.rmsSum/float64(len(c.rms))))
	} else {
		if instant >= c.peak || c.peakHold == 0 {
			c.peak, c.peakHold = instant, c.holdFrames
		} else {
			c.peakHold--
		}
		level = c.peak
	}

	// Character-specific detector conditioning.
	switch s.params.Character {
	case CompOpto:
		// Smooth T4B optical illumination inertia rounds off ultra-sharp spikes.
		s.optoLevel += float64((level - s.optoLevel) * s.optoDetectCoeff)
		level = s.optoLevel
	case CompFET:
		// Assertive 1176 fast-grab peak detector with transient snap emphasis.
		s.fetSlowLevel += float64((instant - s.fetSlowLevel) * s.fetSlowCoeff)
		trans := math.Max(0, instant-s.fetSlowLevel)
		level = math.Max(instant+float64(trans*0.25), float64(level*0.85))
	}

	// Compute target gain reduction in dB with character knee.
	target := reductionDBFor(level, c.params.Threshold, c.params.Ratio, s.effKnee, s.effKneeFloor)
	c.lastLevel, c.lastTarget = level, target

	// Character-specific gain-reduction ballistics.
	switch s.params.Character {
	case CompVCA:
		// Program-dependent dual release (SSL G-Bus style): short transients
		// recover rapidly via charRelFast while sustained material charges
		// envSlow and holds smoothly through charRelSlow.
		if target > s.envSlow {
			s.envSlow += float64((target - s.envSlow) * s.charSlowAtk)
		} else {
			s.envSlow += float64((target - s.envSlow) * s.charRelSlow)
		}
		if target > c.reduction {
			c.reduction += float64((target - c.reduction) * s.charAttack)
		} else {
			relTarget := math.Max(target, s.envSlow)
			c.reduction += float64((relTarget - c.reduction) * s.charRelFast)
		}
	case CompOpto:
		// LA-2A two-stage optical decay: ~52% recovers fast (~50 ms) while the
		// ~48% phosphor afterglow memory decays smoothly over 420..700 ms.
		fastTarget := float64(target * 0.52)
		slowTarget := float64(target * 0.48)
		if fastTarget > s.envFast {
			s.envFast += float64((fastTarget - s.envFast) * s.charAttack)
		} else {
			s.envFast += float64((fastTarget - s.envFast) * s.charRelFast)
		}
		if slowTarget > s.envSlow {
			s.envSlow += float64((slowTarget - s.envSlow) * s.charSlowAtk)
		} else {
			s.envSlow += float64((slowTarget - s.envSlow) * s.charRelSlow)
		}
		c.reduction = s.envFast + s.envSlow
	case CompFET:
		// 1176 aggressive fast grab + snappy GR-dependent release recovery.
		if target > c.reduction {
			c.reduction += float64((target - c.reduction) * s.charAttack)
		} else {
			boost := 1.0 + float64(0.35*math.Min(1.0, c.reduction/12.0))
			relCoeff := math.Min(0.99, float64(s.charRelFast*boost))
			c.reduction += float64((target - c.reduction) * relCoeff)
		}
	default: // CompClean
		coeff := c.release
		if target > c.reduction {
			coeff = c.attack
		}
		c.reduction += float64((target - c.reduction) * coeff)
	}

	c.frames++
	if c.frames%subnormal.SweepFrames == 0 {
		c.flushControls()
		c.flushStudioSubnormals()
	}

	// Determine effective harmonic warmth on the compressed path.
	var baseWarmth, biasRatio float64
	switch s.params.Character {
	case CompVCA:
		baseWarmth = 0.06
		biasRatio = 0.14
	case CompOpto:
		baseWarmth = 0.16
		biasRatio = 0.44
	case CompFET:
		grColor := float64(math.Min(1.0, c.reduction/12.0) * 0.12)
		baseWarmth = 0.20 + grColor
		biasRatio = 0.30
	default: // CompClean
		baseWarmth = 0
		biasRatio = 0.25
	}
	warmAmt := math.Min(1.25, baseWarmth+float64(s.warmth*0.95))

	if left == 0 && right == 0 && warmAmt == 0 && s.dcOut[0] == 0 && s.dcOut[1] == 0 {
		return 0, 0
	}

	gain := detmath.Exp10(float64((c.makeup - c.reduction) * 0.05))
	wetL := float64(l * gain)
	wetR := float64(r * gain)

	if warmAmt > 0 {
		drv := 1.0 + float64(warmAmt*0.75)
		b := float64(warmAmt * float64(biasRatio*0.38))
		t0 := fastmath.Tanh(float64(b * drv))
		norm := float64(drv * (1.0 - float64(t0*t0)))
		wetL = (fastmath.Tanh(float64((wetL+b)*drv)) - t0) / norm
		wetR = (fastmath.Tanh(float64((wetR+b)*drv)) - t0) / norm
	}

	if warmAmt > 0 || s.dcIn[0] != 0 || s.dcIn[1] != 0 || s.dcOut[0] != 0 || s.dcOut[1] != 0 {
		dcL := wetL - s.dcIn[0] + float64(s.dcCoeff*s.dcOut[0])
		s.dcIn[0], s.dcOut[0] = wetL, dcL
		wetL = dcL
		dcR := wetR - s.dcIn[1] + float64(s.dcCoeff*s.dcOut[1])
		s.dcIn[1], s.dcOut[1] = wetR, dcR
		wetR = dcR
	}

	outL := float64(l*(1-c.mix)) + float64(wetL*c.mix)
	outR := float64(r*(1-c.mix)) + float64(wetR*c.mix)
	if !compressorFinite(outL) || !compressorFinite(outR) || math.Abs(outL) > math.MaxFloat32 || math.Abs(outR) > math.MaxFloat32 {
		c.fault = true
		return 0, 0
	}
	return subnormal.Flush(float32(outL)), subnormal.Flush(float32(outR))
}
