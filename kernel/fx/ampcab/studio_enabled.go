//go:build !tinygo

package ampcab

import (
	"errors"
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// StudioEnabled reports whether the native-only studio guitar/bass amp,
// multi-mic cabinet, and mechanical spring reverb models are compiled into
// this binary.
const StudioEnabled = true

// AmpModel selects the studio amplifier and cabinet voicing.
type AmpModel uint8

const (
	AmpLegacy AmpModel = iota
	AmpTwin
	AmpTweed
	AmpBritish
	AmpModern
	AmpSVT
	AmpModelCount
)

// AmpModelNames maps each AmpModel value to its canonical score name.
var AmpModelNames = [AmpModelCount]string{"legacy", "twin", "tweed", "british", "modern", "svt"}

// ParseAmpModel parses a studio amp model name.
func ParseAmpModel(name string) (AmpModel, bool) {
	for i, candidate := range AmpModelNames {
		if candidate == name {
			return AmpModel(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the studio amp model.
func (m AmpModel) String() string {
	if m < AmpModelCount {
		return AmpModelNames[m]
	}
	return "unknown"
}

// StudioParams configures the native-only studio guitar and bass amplifier,
// power-amp presence, mechanical spring reverb, and cabinet microphone
// placement. DefaultStudioParams selects the exact legacy ampcab engine.
type StudioParams struct {
	Model    AmpModel `json:",omitempty"`
	Presence float64  `json:",omitempty"` // 0..1 (default 0.5), power-amp negative-feedback presence shimmer (~3-5 kHz)
	Spring   float64  `json:",omitempty"` // 0..1 (default 0), mechanical spring tank reverb
	Mic      float64  `json:",omitempty"` // 0..1 (default 0.5), mic placement: 0 bright on-axis center -> 1 warm off-axis edge + cab air
}

// DefaultStudioParams returns the neutral defaults matching legacy ampcab
// behavior.
func DefaultStudioParams() StudioParams {
	return StudioParams{
		Model:    AmpLegacy,
		Presence: 0.5,
		Spring:   0,
		Mic:      0.5,
	}
}

// IsLegacy reports whether p selects the exact legacy ampcab path.
func (p StudioParams) IsLegacy() bool {
	return p == DefaultStudioParams()
}

// Validate checks bounds and finiteness for all studio amp controls.
func (p StudioParams) Validate() error {
	if p.Model >= AmpModelCount {
		return errors.New("amp studio model is invalid")
	}
	for _, v := range [...]float64{p.Presence, p.Spring, p.Mic} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return errors.New("non-finite amp studio control")
		}
		if v < 0 || v > 1 {
			return errors.New("amp studio control out of range")
		}
	}
	return nil
}

// ampBiquad is a deterministic stereo Direct Form II Transposed biquad whose
// products are rounded before additions/subtractions to prevent FMA contraction.
type ampBiquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             [2]float64
}

func identityBiquad() ampBiquad {
	return ampBiquad{b0: 1}
}

func clampFilterHz(rate, hz float64) float64 {
	maxHz := float64(rate * 0.45)
	if hz < 10 {
		return 10
	}
	if hz > maxHz {
		return maxHz
	}
	return hz
}

func designAmpLP(rate, hz, q float64) ampBiquad {
	hz = clampFilterHz(rate, hz)
	w := float64(2*math.Pi*hz) / rate
	sn, cs := detmath.Sincos(w)
	alpha := sn / float64(2*q)
	a0 := 1 + alpha
	oneMinusC := 1 - cs
	b0 := float64(oneMinusC*0.5) / a0
	return ampBiquad{
		b0: b0,
		b1: oneMinusC / a0,
		b2: b0,
		a1: float64(-2*cs) / a0,
		a2: (1 - alpha) / a0,
	}
}

func designAmpHP(rate, hz, q float64) ampBiquad {
	hz = clampFilterHz(rate, hz)
	w := float64(2*math.Pi*hz) / rate
	sn, cs := detmath.Sincos(w)
	alpha := sn / float64(2*q)
	a0 := 1 + alpha
	onePlusC := 1 + cs
	b0 := float64(onePlusC*0.5) / a0
	return ampBiquad{
		b0: b0,
		b1: -onePlusC / a0,
		b2: b0,
		a1: float64(-2*cs) / a0,
		a2: (1 - alpha) / a0,
	}
}

func designAmpPeak(rate, hz, q, gainDB float64) ampBiquad {
	if gainDB == 0 {
		return identityBiquad()
	}
	hz = clampFilterHz(rate, hz)
	a := detmath.Pow(10, gainDB/40)
	w := float64(2*math.Pi*hz) / rate
	sn, cs := detmath.Sincos(w)
	alpha := sn / float64(2*q)
	alphaA := float64(alpha * a)
	alphaDivA := alpha / a
	a0 := 1 + alphaDivA
	b1 := float64(-2*cs) / a0
	return ampBiquad{
		b0: (1 + alphaA) / a0,
		b1: b1,
		b2: (1 - alphaA) / a0,
		a1: b1,
		a2: (1 - alphaDivA) / a0,
	}
}

func designAmpBPF(rate, hz, q float64) ampBiquad {
	hz = clampFilterHz(rate, hz)
	w := float64(2*math.Pi*hz) / rate
	sn, cs := detmath.Sincos(w)
	alpha := sn / float64(2*q)
	a0 := 1 + alpha
	return ampBiquad{
		b0: alpha / a0,
		b1: 0,
		b2: -alpha / a0,
		a1: float64(-2*cs) / a0,
		a2: (1 - alpha) / a0,
	}
}

func (f *ampBiquad) setCoeff(src ampBiquad) {
	f.b0, f.b1, f.b2, f.a1, f.a2 = src.b0, src.b1, src.b2, src.a1, src.a2
}

func (f *ampBiquad) process(x float64, ch int) float64 {
	y := float64(f.b0*x) + f.z1[ch]
	f.z1[ch] = float64(f.b1*x) - float64(f.a1*y) + f.z2[ch]
	f.z2[ch] = float64(f.b2*x) - float64(f.a2*y)
	return y
}

func (f *ampBiquad) reset() {
	f.z1 = [2]float64{}
	f.z2 = [2]float64{}
}

func (f *ampBiquad) flush() {
	f.z1[0] = subnormal.Flush64(f.z1[0])
	f.z1[1] = subnormal.Flush64(f.z1[1])
	f.z2[0] = subnormal.Flush64(f.z2[0])
	f.z2[1] = subnormal.Flush64(f.z2[1])
}

type ampModelSpec struct {
	// Pre-gain input conditioning (1x rate, before 4x oversampling).
	preHPHz      float64
	preMidHz     float64
	preMidQ      float64
	preMidDB     float64
	preBrightAmt float64 // bright-cap pre-emphasis above 3.5 kHz

	// 4x oversampled dual-stage tube preamp + power-amp nonlinearity.
	g1Base     float64 // stage-1 gain at Drive=0
	g1Span     float64 // additional stage-1 gain at Drive=1
	bias1      float64 // asymmetric cathode-bias offset for stage 1
	softBlend1 float64 // 0=pure tanh, >0 blends rational soft knee for headroom/warmth
	millerHz   float64 // inter-stage Miller capacitance LPF at 4x rate
	osDCHz     float64 // inter-stage coupling-cap DC blocker HPF at 4x rate
	g2Base     float64 // stage-2 gain at Drive=0
	g2Span     float64 // additional stage-2 gain at Drive=1
	bias2      float64 // stage-2 asymmetry (opposite sign models inverting cascaded triode)
	postOSLPHz float64 // gentle 4x post-clipping fizz guard LPF (0 = bypass)
	makeup     float64 // base output makeup scaling

	// Multi-pole cabinet + tone-stack EQ (1x rate, after 4x downsampling).
	cabHPHz   float64
	cabHPQ    float64
	cabResHz  float64
	cabResQ   float64
	cabResDB  float64
	cabMid1Hz float64
	cabMid1Q  float64
	cabMid1DB float64
	cabMid2Hz float64
	cabMid2Q  float64
	cabMid2DB float64
	cabLPHz   float64
	cabLPQ    float64
	cabLP2Hz  float64 // extra 1-pole cone rolloff (0 = off)
	micOffHz  float64 // off-axis mic cone-edge LPF cutoff
}

var ampModelSpecs = [AmpModelCount]ampModelSpec{
	AmpTwin: {
		// Fender Blackface Twin Reverb 2x12: sparkling clean to edge-of-breakup,
		// classic ~450 Hz mid-scoop tone stack, airy open-back 2x12 cab.
		preHPHz:      42,
		preMidHz:     1000,
		preMidQ:      0.8,
		preMidDB:     0,
		preBrightAmt: 0.28,
		g1Base:       1.05,
		g1Span:       2.95,
		bias1:        0.12,
		softBlend1:   0.45,
		millerHz:     11_500,
		osDCHz:       24,
		g2Base:       0.85,
		g2Span:       0.75,
		bias2:        0.0,
		postOSLPHz:   16_000,
		makeup:       0.92,
		cabHPHz:      82,
		cabHPQ:       0.72,
		cabResHz:     120,
		cabResQ:      1.20,
		cabResDB:     2.2,
		cabMid1Hz:    450,
		cabMid1Q:     0.95,
		cabMid1DB:    -6.8,
		cabMid2Hz:    3100,
		cabMid2Q:     1.05,
		cabMid2DB:    3.2,
		cabLPHz:      5800,
		cabLPQ:       0.72,
		cabLP2Hz:     0,
		micOffHz:     2400,
	},
	AmpTweed: {
		// Fender Tweed Deluxe (5E3) 1x12: warm woody midrange push,
		// creamy asymmetric cathode-biased tube breakup.
		preHPHz:      55,
		preMidHz:     430,
		preMidQ:      0.85,
		preMidDB:     2.4,
		preBrightAmt: 0.0,
		g1Base:       1.45,
		g1Span:       5.15,
		bias1:        0.48,
		softBlend1:   0.20,
		millerHz:     7_200,
		osDCHz:       26,
		g2Base:       1.05,
		g2Span:       1.45,
		bias2:        0.18,
		postOSLPHz:   13_000,
		makeup:       0.50,
		cabHPHz:      92,
		cabHPQ:       0.74,
		cabResHz:     140,
		cabResQ:      1.25,
		cabResDB:     2.8,
		cabMid1Hz:    560,
		cabMid1Q:     0.90,
		cabMid1DB:    4.4,
		cabMid2Hz:    2500,
		cabMid2Q:     1.00,
		cabMid2DB:    -1.6,
		cabLPHz:      4300,
		cabLPQ:       0.76,
		cabLP2Hz:     0,
		micOffHz:     2100,
	},
	AmpBritish: {
		// Marshall Plexi / JCM800 4x12: punchy rock crunch, assertive
		// ~1.4-2.4 kHz bite, tight low end.
		preHPHz:      115,
		preMidHz:     1150,
		preMidQ:      0.85,
		preMidDB:     3.2,
		preBrightAmt: 0.14,
		g1Base:       1.85,
		g1Span:       6.85,
		bias1:        0.34,
		softBlend1:   0.08,
		millerHz:     6_400,
		osDCHz:       30,
		g2Base:       1.30,
		g2Span:       2.45,
		bias2:        -0.14,
		postOSLPHz:   11_500,
		makeup:       0.48,
		cabHPHz:      86,
		cabHPQ:       0.76,
		cabResHz:     112,
		cabResQ:      1.35,
		cabResDB:     3.0,
		cabMid1Hz:    360,
		cabMid1Q:     1.00,
		cabMid1DB:    -2.2,
		cabMid2Hz:    1850,
		cabMid2Q:     1.05,
		cabMid2DB:    4.8,
		cabLPHz:      4900,
		cabLPQ:       0.80,
		cabLP2Hz:     0,
		micOffHz:     2250,
	},
	AmpModern: {
		// Tight high-gain dual-stage modern rock/metal 4x12 V30:
		// pre-gain sub-tightening HPF, tight 4x12 V30 resonant bite,
		// inter-stage Miller LPF inside 4x loop for zero digital fizz.
		preHPHz:      185,
		preMidHz:     1050,
		preMidQ:      0.90,
		preMidDB:     4.0,
		preBrightAmt: 0.08,
		g1Base:       2.40,
		g1Span:       7.40,
		bias1:        0.38,
		softBlend1:   0.0,
		millerHz:     4_800,
		osDCHz:       38,
		g2Base:       1.75,
		g2Span:       4.25,
		bias2:        -0.24,
		postOSLPHz:   9_200,
		makeup:       0.44,
		cabHPHz:      76,
		cabHPQ:       0.75,
		cabResHz:     106,
		cabResQ:      1.45,
		cabResDB:     4.2,
		cabMid1Hz:    420,
		cabMid1Q:     1.05,
		cabMid1DB:    -4.2,
		cabMid2Hz:    2650,
		cabMid2Q:     1.25,
		cabMid2DB:    5.2,
		cabLPHz:      4900,
		cabLPQ:       0.85,
		cabLP2Hz:     5800,
		micOffHz:     2150,
	},
	AmpSVT: {
		// Classic Ampeg SVT 8x10 bass stack: massive warm 80-160 Hz weight,
		// growly ~700 Hz midrange punch, smooth 3.5-5 kHz sealed 8x10 rolloff.
		preHPHz:      28,
		preMidHz:     95,
		preMidQ:      0.80,
		preMidDB:     2.2,
		preBrightAmt: 0.0,
		g1Base:       1.25,
		g1Span:       4.85,
		bias1:        0.28,
		softBlend1:   0.32,
		millerHz:     5_200,
		osDCHz:       16,
		g2Base:       0.95,
		g2Span:       1.45,
		bias2:        0.08,
		postOSLPHz:   10_500,
		makeup:       0.65,
		cabHPHz:      34,
		cabHPQ:       0.71,
		cabResHz:     105,
		cabResQ:      0.85,
		cabResDB:     6.0,
		cabMid1Hz:    280,
		cabMid1Q:     1.00,
		cabMid1DB:    -1.8,
		cabMid2Hz:    710,
		cabMid2Q:     1.15,
		cabMid2DB:    4.4,
		cabLPHz:      3500,
		cabLPQ:       0.72,
		cabLP2Hz:     4600,
		micOffHz:     1600,
	},
}

// ampStudio holds a single pointer so Processor struct size stays well within
// kernel/engine's 16 KiB fixedEffectAllowance while keeping hot paths 0-alloc.
type ampStudio struct {
	st *ampStudioState
}

const (
	springDispStages = 6
	springFeedback   = 0.82
	springRotCos     = 0.9287 // cos(0.38 rad), orthogonal 2x2 tank coupling
	springRotSin     = 0.3709 // sin(0.38 rad)
	springAPGain     = 0.56
)

// springDispFreqsHz places the 6 series dispersive allpass phase knees across
// the classic steel-spring chirp band (1.05..3.45 kHz), rate-compensated via
// bilinear transform so 44.1/48/96 kHz share the same physical dispersion.
var springDispFreqsHz = [springDispStages]float64{1050, 1400, 1800, 2250, 2800, 3450}

type ampStudioState struct {
	active bool
	params StudioParams
	rate   float64

	// ~12 ms one-pole smoother for Presence, Spring, and Mic.
	smooth   float64
	presence float64
	spring   float64
	mic      float64

	// Click-free short de-click blend when Model changes live.
	modelFade     float64
	modelFadeStep float64
	holdWet       [2]float64

	// Pre-gain input conditioning filters (1x rate).
	preHP          ampBiquad
	preMid         ampBiquad
	preBrightCoeff float64
	preBrightLP    [2]float64

	// 4x oversampled inter-stage tube filter coefficients & state.
	osDCCoeff     float64
	osDCIn        [2]float64
	osDCOut       [2]float64
	osMillerCoeff float64
	osMiller      [2]float64
	osPostLPCoeff float64
	osPostLP      [2]float64

	// Post-4x 15 Hz DC blocker and post-transformer 15 Hz DC blocker.
	postDCCoeff float64
	postDCIn    [2]float64
	postDCOut   [2]float64
	outDCIn     [2]float64
	outDCOut    [2]float64

	// Multi-pole cabinet & tone-stack filters (1x rate).
	cabHP       ampBiquad
	cabRes      ampBiquad
	cabMid1     ampBiquad
	cabMid2     ampBiquad
	cabLP       ampBiquad
	cabLP2Coeff float64
	cabLP2      [2]float64
	toneState   [2]float64

	// Power-amp negative-feedback presence shimmer (~3-5 kHz).
	presBPF     ampBiquad
	presLPCoeff float64
	presLP      [2]float64

	// Multi-mic placement (bright center cone -> warm off-axis edge + cab air).
	micCenterBPF ampBiquad
	micOffLP     ampBiquad
	micBodyBPF   ampBiquad
	airBuf       [2][]float64
	airIdx       int
	airTap1      [2]int
	airTap2      [2]int
	airHPCoeff   float64
	airHPIn      [2]float64
	airHPOut     [2]float64
	airLPCoeff   float64
	airLP        [2]float64

	// Mechanical spring tank reverb.
	sprExcited     bool
	sprInHPCoeff   float64
	sprInHPIn      float64
	sprInHPOut     float64
	sprInLPCoeff   float64
	sprInLP        float64
	sprDispA       [springDispStages]float64
	sprDispZ       [springDispStages]float64
	sprAPBuf       [2][]float64
	sprAPIdx       [2]int
	sprTankBuf     [2][]float64
	sprTankIdx     [2]int
	sprMidTap      [2]int
	sprTankLPCoeff float64
	sprTankLP      [2]float64
	sprTankHPCoeff float64
	sprTankHPIn    [2]float64
	sprTankHPOut   [2]float64
}

func onePoleLP(rate, hz float64) float64 {
	if hz <= 0 {
		return 1
	}
	return 1 - detmath.Exp(-float64(2*math.Pi*hz)/rate)
}

func onePoleHPAlpha(rate, hz float64) float64 {
	return detmath.Exp(-float64(2*math.Pi*hz) / rate)
}

func msToFrames(rate, ms float64, minimum int) int {
	n := int(math.Round(float64(ms*0.001) * rate))
	if n < minimum {
		return minimum
	}
	return n
}

func (p *Processor) initStudio(sampleRate int) {
	sr := float64(sampleRate)
	airLen := int(math.Ceil(float64(0.008*sr))) + 2
	ap0Len := msToFrames(sr, 1.85, 16)
	ap1Len := msToFrames(sr, 3.15, 24)
	tank0Len := msToFrames(sr, 31.7, 128)
	tank1Len := msToFrames(sr, 38.9, 128)

	// Pack all studio delay lines into a single contiguous slab.
	total := airLen*2 + ap0Len + ap1Len + tank0Len + tank1Len
	slab := make([]float64, total)
	off := 0
	take := func(n int) []float64 {
		s := slab[off : off+n]
		off += n
		return s
	}

	st := &ampStudioState{
		params:         DefaultStudioParams(),
		rate:           sr,
		smooth:         1 - detmath.Exp(-1/float64(0.012*sr)),
		presence:       0.5,
		spring:         0,
		mic:            0.5,
		modelFade:      1,
		modelFadeStep:  1 / float64(0.008*sr),
		preBrightCoeff: onePoleLP(sr, 3500),
		postDCCoeff:    onePoleHPAlpha(sr, 15),
		presBPF:        designAmpBPF(sr, 3800, 0.85),
		presLPCoeff:    onePoleLP(sr, 3200),
		micCenterBPF:   designAmpBPF(sr, 3000, 0.95),
		micOffLP:       designAmpLP(sr, 2250, 0.7071067811865476),
		micBodyBPF:     designAmpBPF(sr, 220, 0.90),
		airBuf:         [2][]float64{take(airLen), take(airLen)},
		airTap1:        [2]int{msToFrames(sr, 2.3, 4), msToFrames(sr, 3.4, 4)},
		airTap2:        [2]int{msToFrames(sr, 5.1, 8), msToFrames(sr, 6.7, 8)},
		airHPCoeff:     onePoleHPAlpha(sr, 250),
		airLPCoeff:     onePoleLP(sr, 5200),
		sprInHPCoeff:   onePoleHPAlpha(sr, 260),
		sprInLPCoeff:   onePoleLP(sr, 4200),
		sprAPBuf:       [2][]float64{take(ap0Len), take(ap1Len)},
		sprTankBuf:     [2][]float64{take(tank0Len), take(tank1Len)},
		sprMidTap:      [2]int{msToFrames(sr, 19.3, 32), msToFrames(sr, 24.1, 32)},
		sprTankLPCoeff: onePoleLP(sr, 3400),
		sprTankHPCoeff: onePoleHPAlpha(sr, 210),
	}
	for i, hz := range springDispFreqsHz {
		t := detmath.Tan(float64(math.Pi*hz) / sr)
		st.sprDispA[i] = (1 - t) / (1 + t)
	}
	st.applyModelCoeffs(AmpTwin)
	p.studio.st = st
}

func (st *ampStudioState) applyModelCoeffs(model AmpModel) {
	if model == AmpLegacy || model >= AmpModelCount {
		st.micOffLP.setCoeff(designAmpLP(st.rate, 2250, 0.7071067811865476))
		return
	}
	spec := &ampModelSpecs[model]
	sr := st.rate
	sr4 := float64(sr * 4)

	st.preHP.setCoeff(designAmpHP(sr, spec.preHPHz, 0.7071067811865476))
	st.preMid.setCoeff(designAmpPeak(sr, spec.preMidHz, spec.preMidQ, spec.preMidDB))

	st.osDCCoeff = onePoleHPAlpha(sr4, spec.osDCHz)
	st.osMillerCoeff = onePoleLP(sr4, spec.millerHz)
	st.osPostLPCoeff = onePoleLP(sr4, spec.postOSLPHz)

	st.cabHP.setCoeff(designAmpHP(sr, spec.cabHPHz, spec.cabHPQ))
	st.cabRes.setCoeff(designAmpPeak(sr, spec.cabResHz, spec.cabResQ, spec.cabResDB))
	st.cabMid1.setCoeff(designAmpPeak(sr, spec.cabMid1Hz, spec.cabMid1Q, spec.cabMid1DB))
	st.cabMid2.setCoeff(designAmpPeak(sr, spec.cabMid2Hz, spec.cabMid2Q, spec.cabMid2DB))
	st.cabLP.setCoeff(designAmpLP(sr, spec.cabLPHz, spec.cabLPQ))
	st.cabLP2Coeff = onePoleLP(sr, spec.cabLP2Hz)
	st.micOffLP.setCoeff(designAmpLP(sr, spec.micOffHz, 0.7071067811865476))
}

func (p *Processor) studioActive() bool {
	return p.studio.st != nil && p.studio.st.active
}

// Studio returns the configured studio amp parameters.
func (p *Processor) Studio() StudioParams {
	if p.studio.st == nil {
		return DefaultStudioParams()
	}
	return p.studio.st.params
}

// SetStudio configures native-only studio guitar/bass amp, cabinet mic, and
// spring reverb options. Passing DefaultStudioParams() (where IsLegacy() is
// true) disables the studio path and restores exact legacy bit-identity.
func (p *Processor) SetStudio(sp StudioParams) error {
	if err := sp.Validate(); err != nil {
		return err
	}
	st := p.studio.st
	if st == nil {
		p.initStudio(p.rate)
		st = p.studio.st
	}
	if sp.IsLegacy() {
		wasActive := st.active
		st.active = false
		st.params = DefaultStudioParams()
		if wasActive {
			st.clearAudioState()
			st.presence, st.spring, st.mic = 0.5, 0, 0.5
			st.modelFade = 1
		}
		return nil
	}
	wasActive := st.active
	prevModel := st.params.Model
	st.active = true
	st.params = sp
	if !wasActive {
		st.applyModelCoeffs(sp.Model)
		if p.frames > 0 {
			// Entering studio live: smooth Presence/Spring/Mic from neutral defaults
			// and crossfade smoothly from the legacy wet output.
			st.presence, st.spring, st.mic = 0.5, 0, 0.5
			st.holdWet[0], st.holdWet[1] = p.left.tone, p.right.tone
			st.modelFade = 0
		} else {
			st.presence, st.spring, st.mic = sp.Presence, sp.Spring, sp.Mic
			st.modelFade = 1
		}
		return nil
	}
	if prevModel != sp.Model {
		st.applyModelCoeffs(sp.Model)
		if p.frames > 0 {
			st.modelFade = 0
		}
	}
	if p.frames == 0 {
		st.presence, st.spring, st.mic = sp.Presence, sp.Spring, sp.Mic
		st.modelFade = 1
	}
	return nil
}

func (p *Processor) syncStudioParams(immediate bool) {
	st := p.studio.st
	if st == nil || !st.active {
		return
	}
	if immediate {
		st.presence = st.params.Presence
		st.spring = st.params.Spring
		st.mic = st.params.Mic
		st.modelFade = 1
	}
}

func (st *ampStudioState) clearAudioState() {
	st.preHP.reset()
	st.preMid.reset()
	st.preBrightLP = [2]float64{}
	st.osDCIn = [2]float64{}
	st.osDCOut = [2]float64{}
	st.osMiller = [2]float64{}
	st.osPostLP = [2]float64{}
	st.postDCIn = [2]float64{}
	st.postDCOut = [2]float64{}
	st.outDCIn = [2]float64{}
	st.outDCOut = [2]float64{}
	st.cabHP.reset()
	st.cabRes.reset()
	st.cabMid1.reset()
	st.cabMid2.reset()
	st.cabLP.reset()
	st.cabLP2 = [2]float64{}
	st.toneState = [2]float64{}
	st.presBPF.reset()
	st.presLP = [2]float64{}
	st.micCenterBPF.reset()
	st.micOffLP.reset()
	st.micBodyBPF.reset()
	clear(st.airBuf[0])
	clear(st.airBuf[1])
	st.airIdx = 0
	st.airHPIn = [2]float64{}
	st.airHPOut = [2]float64{}
	st.airLP = [2]float64{}
	st.sprExcited = false
	st.sprInHPIn = 0
	st.sprInHPOut = 0
	st.sprInLP = 0
	st.sprDispZ = [springDispStages]float64{}
	clear(st.sprAPBuf[0])
	clear(st.sprAPBuf[1])
	st.sprAPIdx = [2]int{}
	clear(st.sprTankBuf[0])
	clear(st.sprTankBuf[1])
	st.sprTankIdx = [2]int{}
	st.sprTankLP = [2]float64{}
	st.sprTankHPIn = [2]float64{}
	st.sprTankHPOut = [2]float64{}
	st.holdWet = [2]float64{}
}

func (p *Processor) resetStudio() {
	st := p.studio.st
	if st == nil {
		return
	}
	st.clearAudioState()
	st.modelFade = 1
	if st.active {
		st.applyModelCoeffs(st.params.Model)
		st.presence = st.params.Presence
		st.spring = st.params.Spring
		st.mic = st.params.Mic
	} else {
		st.presence, st.spring, st.mic = 0.5, 0, 0.5
	}
}

func flushRecent64(buf []float64, idx, count int) {
	n := len(buf)
	if n == 0 {
		return
	}
	if count >= n {
		for i, v := range buf {
			buf[i] = subnormal.Flush64(v)
		}
		return
	}
	if idx >= count {
		for i := idx - count; i < idx; i++ {
			buf[i] = subnormal.Flush64(buf[i])
		}
		return
	}
	for i := 0; i < idx; i++ {
		buf[i] = subnormal.Flush64(buf[i])
	}
	for i := n - (count - idx); i < n; i++ {
		buf[i] = subnormal.Flush64(buf[i])
	}
}

func (p *Processor) flushStudioSubnormals() {
	p.flushSubnormals()
	st := p.studio.st
	st.presence = subnormal.Flush64(st.presence)
	st.spring = subnormal.Flush64(st.spring)
	st.mic = subnormal.Flush64(st.mic)
	st.modelFade = subnormal.Flush64(st.modelFade)
	st.holdWet[0] = subnormal.Flush64(st.holdWet[0])
	st.holdWet[1] = subnormal.Flush64(st.holdWet[1])

	st.preHP.flush()
	st.preMid.flush()
	st.cabHP.flush()
	st.cabRes.flush()
	st.cabMid1.flush()
	st.cabMid2.flush()
	st.cabLP.flush()
	st.presBPF.flush()
	st.micCenterBPF.flush()
	st.micOffLP.flush()
	st.micBodyBPF.flush()

	for ch := range 2 {
		st.preBrightLP[ch] = subnormal.Flush64(st.preBrightLP[ch])
		st.osDCIn[ch] = subnormal.Flush64(st.osDCIn[ch])
		st.osDCOut[ch] = subnormal.Flush64(st.osDCOut[ch])
		st.osMiller[ch] = subnormal.Flush64(st.osMiller[ch])
		st.osPostLP[ch] = subnormal.Flush64(st.osPostLP[ch])
		st.postDCIn[ch] = subnormal.Flush64(st.postDCIn[ch])
		st.postDCOut[ch] = subnormal.Flush64(st.postDCOut[ch])
		st.outDCIn[ch] = subnormal.Flush64(st.outDCIn[ch])
		st.outDCOut[ch] = subnormal.Flush64(st.outDCOut[ch])
		st.cabLP2[ch] = subnormal.Flush64(st.cabLP2[ch])
		st.toneState[ch] = subnormal.Flush64(st.toneState[ch])
		st.presLP[ch] = subnormal.Flush64(st.presLP[ch])
		st.airHPIn[ch] = subnormal.Flush64(st.airHPIn[ch])
		st.airHPOut[ch] = subnormal.Flush64(st.airHPOut[ch])
		st.airLP[ch] = subnormal.Flush64(st.airLP[ch])
		flushRecent64(st.airBuf[ch], st.airIdx, subnormal.SweepFrames)
	}

	if st.sprExcited {
		st.sprInHPIn = subnormal.Flush64(st.sprInHPIn)
		st.sprInHPOut = subnormal.Flush64(st.sprInHPOut)
		st.sprInLP = subnormal.Flush64(st.sprInLP)
		for i := range st.sprDispZ {
			st.sprDispZ[i] = subnormal.Flush64(st.sprDispZ[i])
		}
		for i := range 2 {
			flushRecent64(st.sprAPBuf[i], st.sprAPIdx[i], subnormal.SweepFrames)
			flushRecent64(st.sprTankBuf[i], st.sprTankIdx[i], subnormal.SweepFrames)
			st.sprTankLP[i] = subnormal.Flush64(st.sprTankLP[i])
			st.sprTankHPIn[i] = subnormal.Flush64(st.sprTankHPIn[i])
			st.sprTankHPOut[i] = subnormal.Flush64(st.sprTankHPOut[i])
		}
	}

	if st.params.Model == AmpLegacy {
		for i := range p.left.history {
			p.left.history[i] = subnormal.Flush64(p.left.history[i])
			p.right.history[i] = subnormal.Flush64(p.right.history[i])
		}
	}
}

// tubeStage1 models a cathode-biased 12AX7 triode stage with exact zero at x=0,
// asymmetric even+odd harmonics from bias, and optional rational soft-knee blend
// for high-headroom clean/bass stages.
func tubeStage1(x, gain, bias, softBlend float64) float64 {
	u := float64(x * gain)
	v := u + bias
	tv := fastmath.Tanh(v)
	var gv float64
	if softBlend > 0 {
		sv := v / math.Sqrt(1+float64(0.42*float64(v*v)))
		gv = float64((1-softBlend)*tv) + float64(softBlend*sv)
	} else {
		gv = tv
	}
	if bias == 0 {
		return gv
	}
	tb := fastmath.Tanh(bias)
	var gb float64
	if softBlend > 0 {
		sb := bias / math.Sqrt(1+float64(0.42*float64(bias*bias)))
		gb = float64((1-softBlend)*tb) + float64(softBlend*sb)
	} else {
		gb = tb
	}
	return gv - gb
}

// tubeStage2 models the second triode / push-pull power-amp stage.
func tubeStage2(x, gain, bias float64) float64 {
	u := float64(x * gain)
	if bias == 0 {
		return fastmath.Tanh(u)
	}
	return fastmath.Tanh(u+bias) - fastmath.Tanh(bias)
}

func (st *ampStudioState) shape4xSample(ch int, x float64, spec *ampModelSpec, g1, g2 float64) float64 {
	// Stage 1: asymmetric cathode-biased triode preamp.
	s1 := tubeStage1(x, g1, spec.bias1, spec.softBlend1)

	// Inter-stage coupling-cap DC blocker + Miller capacitance LPF at 4x rate.
	dc := float64(st.osDCCoeff * (st.osDCOut[ch] + s1 - st.osDCIn[ch]))
	st.osDCIn[ch], st.osDCOut[ch] = s1, dc
	st.osMiller[ch] += float64(st.osMillerCoeff * (dc - st.osMiller[ch]))

	// Stage 2: second cascaded triode / power-amp saturation.
	s2 := tubeStage2(st.osMiller[ch], g2, spec.bias2)

	// Gentle 4x post-clipping fizz guard before decimation.
	if spec.postOSLPHz > 0 {
		st.osPostLP[ch] += float64(st.osPostLPCoeff * (s2 - st.osPostLP[ch]))
		return st.osPostLP[ch]
	}
	return s2
}

func (p *Processor) processStudioChannel(ch int, c *channel, x float64, legacyGain float64) (dry, wet float64) {
	st := p.studio.st
	if math.IsNaN(x) || math.IsInf(x, 0) {
		x = 0
	}
	// Exact Latency = 31 dry alignment buffer.
	dry = c.dry[c.dryPos]
	c.dry[c.dryPos] = x
	c.dryPos = (c.dryPos + 1) % Latency

	model := st.params.Model
	if model == AmpLegacy {
		// Legacy saturation + 96-tap cabinet IR + tone, followed by studio Presence/Mic.
		filtered := float64(p.dcAlpha * (c.dc + x - c.previousInput))
		c.previousInput, c.dc = x, filtered
		preSig := subnormal.Flush64(filtered)
		a, b := c.up1.Upsample(preSig)
		a0, a1 := c.up2.Upsample(a)
		b0, b1 := c.up2.Upsample(b)
		norm := p.norm
		a0 = float64(fastmath.Tanh(float64(a0*legacyGain)) * norm)
		a1 = float64(fastmath.Tanh(float64(a1*legacyGain)) * norm)
		b0 = float64(fastmath.Tanh(float64(b0*legacyGain)) * norm)
		b1 = float64(fastmath.Tanh(float64(b1*legacyGain)) * norm)
		a0, a1, b0, b1, c.phase = c.phase, a0, a1, b0, b1
		a = c.down2.Downsample(a0, a1)
		b = c.down2.Downsample(b0, b1)
		y := subnormal.Flush64(c.down1.Downsample(a, b))
		c.history[c.pos] = y
		var z float64
		idx := c.pos
		for _, h := range p.blend {
			z += float64(h * c.history[idx])
			idx--
			if idx < 0 {
				idx = taps - 1
			}
		}
		c.pos = (c.pos + 1) % taps
		c.tone += float64(p.tone * (z - c.tone))
		wet = c.tone
	} else {
		spec := &ampModelSpecs[model]

		// 1. Pre-gain input tightening & bright-cap conditioning (1x rate).
		pre := st.preHP.process(x, ch)
		pre = st.preMid.process(pre, ch)
		if spec.preBrightAmt > 0 {
			st.preBrightLP[ch] += float64(st.preBrightCoeff * (pre - st.preBrightLP[ch]))
			// Bright cap is most audible at lower drive, matching vintage volume-pot taper.
			bAmt := float64(spec.preBrightAmt * (1 - float64(0.55*p.drive)))
			pre += float64((pre - st.preBrightLP[ch]) * bAmt)
		}
		pre = subnormal.Flush64(pre)

		// 2. 4x oversampled dual-stage tube preamp + power-amp (exact Latency = 31).
		a, b := c.up1.Upsample(pre)
		a0, a1 := c.up2.Upsample(a)
		b0, b1 := c.up2.Upsample(b)

		g1 := spec.g1Base + float64(spec.g1Span*p.drive)
		g2 := spec.g2Base + float64(spec.g2Span*p.drive)

		a0 = st.shape4xSample(ch, a0, spec, g1, g2)
		a1 = st.shape4xSample(ch, a1, spec, g1, g2)
		b0 = st.shape4xSample(ch, b0, spec, g1, g2)
		b1 = st.shape4xSample(ch, b1, spec, g1, g2)

		a0, a1, b0, b1, c.phase = c.phase, a0, a1, b0, b1
		a = c.down2.Downsample(a0, a1)
		b = c.down2.Downsample(b0, b1)
		sig := c.down1.Downsample(a, b)

		// 3. Post-saturation 15 Hz DC blocker & drive-compensated level makeup.
		dc := float64(st.postDCCoeff * (st.postDCOut[ch] + sig - st.postDCIn[ch]))
		st.postDCIn[ch], st.postDCOut[ch] = sig, dc
		// Subtle level compensation so low-drive clean isn't overly quiet vs high-drive saturation.
		comp := float64(spec.makeup * (1.22 - float64(0.32*p.drive)))
		sig = float64(dc * comp)

		// 4. Multi-pole tone stack & cabinet/speaker resonant EQ.
		sig = st.cabHP.process(sig, ch)
		sig = st.cabRes.process(sig, ch)
		sig = st.cabMid1.process(sig, ch)
		sig = st.cabMid2.process(sig, ch)
		sig = st.cabLP.process(sig, ch)
		if spec.cabLP2Hz > 0 {
			st.cabLP2[ch] += float64(st.cabLP2Coeff * (sig - st.cabLP2[ch]))
			sig = st.cabLP2[ch]
		}

		// 5. User Tone 1-pole control (1.2..8.0 kHz).
		st.toneState[ch] += float64(p.tone * (sig - st.toneState[ch]))
		wet = st.toneState[ch]
	}

	// 6. Power-amp negative-feedback Presence shimmer (~3-5 kHz).
	st.presLP[ch] += float64(st.presLPCoeff * (wet - st.presLP[ch]))
	presHP := wet - st.presLP[ch]
	presBand := st.presBPF.process(wet, ch)
	presTilt := float64((st.presence - 0.5) * 2.0)
	if presTilt >= 0 {
		wet += float64(presTilt * (float64(0.85*presBand) + float64(0.45*presHP)))
	} else {
		wet += float64(presTilt * (float64(0.42*presBand) + float64(0.28*presHP)))
	}

	// 7. Multi-Mic placement: Mic=0 bright on-axis center cone -> Mic=1 warm off-axis edge.
	centerEdge := st.micCenterBPF.process(wet, ch)
	offLP := st.micOffLP.process(wet, ch)
	warmBody := st.micBodyBPF.process(wet, ch)
	if st.mic < 0.5 {
		brightAmt := float64((0.5 - st.mic) * 2.0)
		wet += float64(brightAmt * float64(0.55*centerEdge))
	} else if st.mic > 0.5 {
		warmAmt := float64((st.mic - 0.5) * 2.0)
		offSig := float64(0.22*wet) + float64(0.78*offLP) + float64(0.28*warmBody)
		wet = float64((1-warmAmt)*wet) + float64(warmAmt*offSig)
	}

	// 8. Output transformer soft safety ceiling (transparent on normal levels,
	// guarantees bounded peaks under hot slammed inputs) + DC blocker so any
	// asymmetric peak compression never leaks DC.
	sat := float64(2.4 * fastmath.Tanh(float64(wet*(1.0/2.4))))
	wet = float64(st.postDCCoeff * (st.outDCOut[ch] + sat - st.outDCIn[ch]))
	st.outDCIn[ch], st.outDCOut[ch] = sat, wet

	return dry, wet
}

// processCabAir adds subtle stereo studio-room cabinet air reflections scaled
// by Mic placement (0 at on-axis Mic=0 -> subtle warm studio room air at Mic=1).
func (st *ampStudioState) processCabAir(wetL, wetR float64) (float64, float64) {
	n := len(st.airBuf[0])
	idx := st.airIdx

	// Band-limit studio cab air reflections (250 Hz..5.2 kHz).
	hpL := float64(st.airHPCoeff * (st.airHPOut[0] + wetL - st.airHPIn[0]))
	st.airHPIn[0], st.airHPOut[0] = wetL, hpL
	st.airLP[0] += float64(st.airLPCoeff * (hpL - st.airLP[0]))

	hpR := float64(st.airHPCoeff * (st.airHPOut[1] + wetR - st.airHPIn[1]))
	st.airHPIn[1], st.airHPOut[1] = wetR, hpR
	st.airLP[1] += float64(st.airLPCoeff * (hpR - st.airLP[1]))

	st.airBuf[0][idx] = st.airLP[0]
	st.airBuf[1][idx] = st.airLP[1]

	readTap := func(ch, offset int) float64 {
		pos := idx - offset
		if pos < 0 {
			pos += n
		}
		return st.airBuf[ch][pos]
	}

	airL := float64(0.58*readTap(0, st.airTap1[0])) - float64(0.42*readTap(1, st.airTap2[0]))
	airR := float64(0.58*readTap(1, st.airTap1[1])) - float64(0.42*readTap(0, st.airTap2[1]))

	st.airIdx = idx + 1
	if st.airIdx == n {
		st.airIdx = 0
	}

	airMix := float64(float64(st.mic*st.mic) * 0.11)
	if airMix == 0 {
		return wetL, wetR
	}
	return wetL + float64(airMix*airL), wetR + float64(airMix*airR)
}

// processSpring runs the mechanical spring tank reverb: tight 260 Hz input HPF,
// 6-stage rate-compensated dispersive allpass chirp chain, 2 short Schroeder
// spring diffusers, and a cross-coupled stereo dual-spring tank with warm HF
// damping and tight LF damping.
func (st *ampStudioState) processSpring(inL, inR float64) (float64, float64) {
	if st.spring > 0 || st.params.Spring > 0 {
		st.sprExcited = true
	}
	if !st.sprExcited {
		return 0, 0
	}

	// Mono tank drive (scaled to 0 when Spring target and smoother are 0 so the
	// tank drains cleanly to zero).
	mono := float64(0.5 * (inL + inR))
	if st.spring == 0 && st.params.Spring == 0 {
		mono = 0
	}

	// Tight 260 Hz HPF + 4.2 kHz LPF keeps bass tight and spring splash focused.
	hp := float64(st.sprInHPCoeff * (st.sprInHPOut + mono - st.sprInHPIn))
	st.sprInHPIn, st.sprInHPOut = mono, hp
	st.sprInLP += float64(st.sprInLPCoeff * (hp - st.sprInLP))
	x := st.sprInLP

	// 6 cascaded 1st-order dispersive allpasses for authentic steel-spring chirp.
	for i := range springDispStages {
		a := st.sprDispA[i]
		z := st.sprDispZ[i]
		v := x - float64(a*z)
		x = float64(a*v) + z
		st.sprDispZ[i] = v
	}

	// 2 short delay-line Schroeder allpasses for dense metallic spring drip.
	for i := range 2 {
		buf := st.sprAPBuf[i]
		idx := st.sprAPIdx[i]
		d := buf[idx]
		v := x - float64(springAPGain*d)
		x = float64(springAPGain*v) + d
		buf[idx] = v
		idx++
		if idx == len(buf) {
			idx = 0
		}
		st.sprAPIdx[i] = idx
	}

	// Dual-line stereo spring tank with 2x2 orthogonal cross-coupling.
	len0, len1 := len(st.sprTankBuf[0]), len(st.sprTankBuf[1])
	idx0, idx1 := st.sprTankIdx[0], st.sprTankIdx[1]
	t0 := st.sprTankBuf[0][idx0]
	t1 := st.sprTankBuf[1][idx1]

	midPos0 := idx0 - st.sprMidTap[0]
	if midPos0 < 0 {
		midPos0 += len0
	}
	midPos1 := idx1 - st.sprMidTap[1]
	if midPos1 < 0 {
		midPos1 += len1
	}
	m0 := st.sprTankBuf[0][midPos0]
	m1 := st.sprTankBuf[1][midPos1]

	// Warm mechanical HF damping + tight 210 Hz LF damping inside the tank loop.
	st.sprTankLP[0] += float64(st.sprTankLPCoeff * (t0 - st.sprTankLP[0]))
	st.sprTankLP[1] += float64(st.sprTankLPCoeff * (t1 - st.sprTankLP[1]))

	thp0 := float64(st.sprTankHPCoeff * (st.sprTankHPOut[0] + st.sprTankLP[0] - st.sprTankHPIn[0]))
	st.sprTankHPIn[0], st.sprTankHPOut[0] = st.sprTankLP[0], thp0
	thp1 := float64(st.sprTankHPCoeff * (st.sprTankHPOut[1] + st.sprTankLP[1] - st.sprTankHPIn[1]))
	st.sprTankHPIn[1], st.sprTankHPOut[1] = st.sprTankLP[1], thp1

	// Orthogonal rotation feedback scaled by springFeedback < 1 (strictly passive).
	rot0 := float64(springRotCos*thp0) - float64(springRotSin*thp1)
	rot1 := float64(springRotSin*thp0) + float64(springRotCos*thp1)
	fb0 := float64(springFeedback * rot0)
	fb1 := float64(springFeedback * rot1)

	// Soft-bounded tank write prevents overload even under hot signals.
	w0 := float64(fastmath.Tanh(float64((x+fb0)*0.75)) * (1.0 / 0.75))
	w1 := float64(fastmath.Tanh(float64((-float64(0.85*x)+fb1)*0.75)) * (1.0 / 0.75))
	st.sprTankBuf[0][idx0] = w0
	st.sprTankBuf[1][idx1] = w1

	idx0++
	if idx0 == len0 {
		idx0 = 0
	}
	idx1++
	if idx1 == len1 {
		idx1 = 0
	}
	st.sprTankIdx[0], st.sprTankIdx[1] = idx0, idx1

	// Decorrelated stereo tank output with spring-chirp early + late reflection blend.
	sprL := float64(0.62*t0) + float64(0.32*m1) - float64(0.20*t1) + float64(0.18*x)
	sprR := float64(0.62*t1) - float64(0.32*m0) + float64(0.20*t0) - float64(0.18*x)
	return sprL, sprR
}

func (p *Processor) processStudio(l, r float32) (float32, float32) {
	st := p.studio.st

	// Smooth base ampcab parameters identically to legacy mode.
	p.drive += float64(p.smooth * (p.params.Drive - p.drive))
	p.tone += float64(p.smooth * (p.targetTone - p.tone))
	p.out += float64(p.smooth * (p.targetOut - p.out))
	for i := range p.weights {
		target := 0.0
		if i == p.params.Cabinet {
			target = 1
		}
		p.weights[i] += float64(p.smooth * (target - p.weights[i]))
	}
	bypassTarget := 0.0
	if p.params.Bypass {
		bypassTarget = 1
	}
	p.bypass += float64(p.smooth * (bypassTarget - p.bypass))

	// Smooth studio controls (~12 ms one-pole).
	st.presence += float64(st.smooth * (st.params.Presence - st.presence))
	st.spring += float64(st.smooth * (st.params.Spring - st.spring))
	st.mic += float64(st.smooth * (st.params.Mic - st.mic))

	p.frames++

	var legacyGain float64
	if st.params.Model == AmpLegacy {
		legacyGain = 1 + float64(12*p.drive)
		if legacyGain != p.normGain {
			p.normGain, p.norm = legacyGain, 1/detmath.Tanh(legacyGain)
		}
		if w := [3]uint64{math.Float64bits(p.weights[0]), math.Float64bits(p.weights[1]), math.Float64bits(p.weights[2])}; !p.blendValid || w != p.blendWeights {
			p.blendWeights, p.blendValid = w, true
			for i := range p.blend {
				p.blend[i] = float64(p.weights[0]*p.ir[0][i]) + float64(p.weights[1]*p.ir[1][i]) + float64(p.weights[2]*p.ir[2][i])
			}
		}
	}

	dryL, wetL := p.processStudioChannel(0, &p.left, float64(l), legacyGain)
	dryR, wetR := p.processStudioChannel(1, &p.right, float64(r), legacyGain)

	// Smooth brief crossfade when Model changes live so switching amps is click-free.
	if st.modelFade < 1 {
		wetL = float64((1-st.modelFade)*st.holdWet[0]) + float64(st.modelFade*wetL)
		wetR = float64((1-st.modelFade)*st.holdWet[1]) + float64(st.modelFade*wetR)
		st.modelFade += st.modelFadeStep
		if st.modelFade > 1 {
			st.modelFade = 1
		}
	}
	st.holdWet[0], st.holdWet[1] = wetL, wetR

	// Subtle studio cab air scaled by Mic placement.
	wetL, wetR = st.processCabAir(wetL, wetR)

	// Mechanical spring tank reverb (0 = zero spring bleed).
	sprL, sprR := st.processSpring(wetL, wetR)
	if st.spring > 0 {
		sprMix := float64(st.spring * 0.65)
		wetL += float64(sprMix * sprL)
		wetR += float64(sprMix * sprR)
	}

	if p.frames%subnormal.SweepFrames == 0 {
		p.flushStudioSubnormals()
	}

	wetGain := float64((1 - p.bypass) * p.out)
	outL := float64(wetGain*wetL) + float64(p.bypass*dryL)
	outR := float64(wetGain*wetR) + float64(p.bypass*dryR)

	return subnormal.Flush(float32(outL)), subnormal.Flush(float32(outR))
}
