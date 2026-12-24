//go:build !tinygo || band

package bowed

import (
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// maxDelaySamples bounds each fractional-delay string rail (power of
// two so fractional indexing uses bit masking). At 48 kHz a full
// 4096-sample speaking length covers fundamentals down to ~11.7 Hz.
const (
	maxDelaySamples = 4096
	maxDelayMask    = maxDelaySamples - 1
	pi64            = 3.141592653589793
	twoPi64         = 2 * pi64
)

func clamp01(x float32) float32 {
	if x < 0 {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x
}

func clamp(x, lo, hi float32) float32 {
	if x < lo {
		return lo
	}
	if x > hi {
		return hi
	}
	return x
}

func onePoleAlpha(freqHz, sampleRate float64) float32 {
	if freqHz <= 0 || sampleRate <= 0 {
		return 0
	}
	u := freqHz / sampleRate
	if u > 0.48 {
		u = 0.48
	}
	return float32(detmath.OneMinusExpNeg2Pi32(float32(u)))
}

// bowCurve is the deterministic Friedlander-style bow friction curve:
// bowCurve(dv) = dv / (1 + 4.5*dv*dv), where dv is the relative
// velocity between bow hair and string at the contact point. It rises
// through the stick region, peaks at |dv| = 1/3 and falls through the
// slip region, which is what feeds energy into the Helmholtz motion.
func bowCurve(dv float32) float32 {
	return dv / (1 + float32(4.5*dv*dv))
}

// Voice is one deterministic bowed-string voice: a two-rail
// fractional-delay string waveguide joined at the bow contact point
// by the bowCurve friction junction, a pitch-tracked one-pole loop
// damping filter (its phase lag is subtracted from the delay length
// on a 64-frame tick so tuning stays within ~2 cents), a four-mode
// Cremonese body resonator bank, and a 15 Hz DC-blocked soft limiter.
// Next and ProcessBlock allocate no heap memory; all state lives in
// fixed-size fields.
type Voice struct {
	profile    Profile
	spec       Spec
	sampleRate float64

	// fixed coefficients, computed at construction
	controlAlpha  float32 // edge smoothing (18 ms)
	pressAlpha    float32 // pressure smoothing (18 ms default, per-desk lag)
	dynGainAlpha  float32 // dynamic-gain smoothing (~70 ms default, per-desk lag)
	bendAlpha     float32 // pitch-bend smoothing (5 ms)
	joinAlpha     float64 // delay-length glide smoothing (6 ms)
	bowAlpha      float32 // bow engagement attack (6..20 ms, graded by profile)
	biteDecayMul  float32 // per-desk rosin-bite decay (catch decay, 35 ms default)
	turnAlpha     float32 // bow-turn recovery (45 ms)
	rosinHPAlpha  float32 // rosin bandpass highpass (1.6 kHz)
	rosinLPAlpha  float32 // rosin bandpass lowpass (3.9 kHz)
	dcR           float64 // 15 Hz DC blocker pole
	releaseNatTau float64 // natural release time constant (s)
	releaseCutTau float64 // cutoff release time constant (s)

	// tick coefficients (64-frame grid)
	loopAlpha     float32 // string loop damping one-pole alpha
	loopPole      float64 // loop one-pole pole radius R
	targetLen     float64 // phase-corrected speaking length (samples)
	delayLen      float64 // smoothed speaking length actually read
	betaSmooth    float32 // smoothed bow contact fraction
	hpAlpha       float32 // body highpass alpha
	outLPAlpha    float32 // bridge rolloff alpha (pole 1)
	outLP2Alpha   float32 // bridge rolloff alpha (pole 2)
	currentFreq   float64 // tick-computed instantaneous fundamental

	// body resonator coefficients (peak-normalised)
	bodyB     [4]float32 // 2*R*cos(w)
	bodyC     [4]float32 // -R^2
	bodyCoeff [4]float32

	// player / desk configuration (persists across NoteOn and Reset)
	baseSeed         uint32
	detuneCents      float32
	bodyScale        float32
	brightScale      float32
	attackScale      float32
	releaseScale     float32
	catchGain        float32 // per-desk rosin catch strength (0.15..2.5, default 1)
	catchDecayMS     float32 // per-desk rosin catch decay (8..220 ms, default 35)
	formantCenterScale float64
	vibDepth         float32 // cents peak
	vibRateHz        float32
	vibDelayMS       float32

	// requested performance controls
	dynamic        DynamicLevel
	pressure       float32 // bow pressure 0..1
	edge           float32 // sul-ponticello tilt 0..1
	edgeRiseMS     float32
	pitchBendCents float32

	// smoothed control state
	pressureSmooth  float32
	edgeReqSmooth   float32
	pitchBendSmooth float32
	dynGainSmooth   float32 // smoothed velocity*dynamic.Gain() target

	// note state
	midiNote     int
	noteCount    uint32
	baseFreq     float64
	phase        float64 // cycles, kept in [0,1)
	velocity     float32
	gate         bool
	age          int // samples since note-on
	ampEnv       float32
	ampAge       int
	ampStart     float32
	attackSamples float64
	edgeEnv      float32
	edgeAge      int
	edgeStart    float32
	edgeSamples  float64
	bowEngage    float32
	biteEnv      float32
	bowPos       float32 // continuous bow travel position 0..1
	bowDir       float32 // bow stroke direction +1/-1
	bowStrokeSec float32 // seconds for a full one-way stroke (default 1.8)
	bowInitialPos float32 // bowPos at NoteOn/Reset (default 0.15)
	turnEnv      float32 // bow-turn dip envelope (0.62 at a turn, recovering to 1)
	bowLiftDecay float32 // fast bow-lift decay on release (10 ms tau)
	bowCarryActive bool    // true after first NoteOn since Reset/NewVoice
	releaseDecayEff float32
	releaseCutoff   bool
	joinCents    float32
	rng          uint32
	driftPhaseA  float64
	driftPhaseB  float64
	driftRateA   float64 // Hz
	driftRateB   float64 // Hz
	vibPhase     float64 // cycles
	frameTick    int     // 0..63 tick grid position
	totalFrames  uint64  // own sample count (subnormal sweep grid)

	// string waveguide: two fractional-delay rails joined at the bow
	bridgeBuf [maxDelaySamples]float32
	neckBuf   [maxDelaySamples]float32
	bridgePos int
	neckPos   int
	bridgeLP  float32 // loop damping filter state on the bridge rail
	noiseLP   float32 // rosin noise highpass colour state
	rosinBP   float32 // rosin bandpass state (1.6-3.7 kHz, pole 1)
	rosinLP2  float32 // rosin cascaded lowpass state (pole 2, v26)

	// body / output filters
	bodyY       [4][2]float32
	bodyInPrev1 float32
	bodyInPrev2 float32
	bodyLP      float32 // body highpass one-pole state
	outLP       float32
	outLP2      float32
	dcPrevIn    float64
	dcPrevOut   float64
}

// NewVoice builds a voice for a profile at a sample rate. Invalid
// sample rates fall back to 48000 and invalid profiles to violin, so
// construction never fails; use SpecFor to inspect the chosen spec.
func NewVoice(sampleRate int, profile Profile) *Voice {
	sr := sampleRate
	if sr <= 0 {
		sr = 48000
	}
	if profile >= ProfileCount {
		profile = ProfileViolin
	}
	spec := SpecFor(profile)
	v := &Voice{
		profile:    profile,
		spec:       spec,
		sampleRate: float64(sr),
		dynamic:    DynamicMF,
		pressure:   DynamicMF.Pressure(),
		edge:       0.5,
		edgeRiseMS: spec.EdgeRiseMS,
		bodyScale:  1, brightScale: 1, attackScale: 1, releaseScale: 1,
		catchGain: 1, catchDecayMS: 35,
		formantCenterScale: 1.0,
		vibRateHz:          5.2,
		vibDelayMS:         240,
		bowStrokeSec:       1.8,
		bowInitialPos:      0.15,
		bowDir:             1,
		turnEnv:            1,
	}
	// Profile-differentiated release taus: violins/violas clear
	// cleanly within 0.5 s; cello/contrabass ring down longer.
	switch profile {
	case ProfileViola:
		v.releaseNatTau = 0.020
		v.releaseCutTau = 0.007
	case ProfileCello:
		v.releaseNatTau = 0.036
		v.releaseCutTau = 0.011
	case ProfileContrabass:
		v.releaseNatTau = 0.048
		v.releaseCutTau = 0.014
	default:
		v.releaseNatTau = 0.017
		v.releaseCutTau = 0.007
	}
	v.bowLiftDecay = float32(detmath.Exp2(-1 / (0.010 * v.sampleRate)))
	v.controlAlpha = float32(1 - detmath.Exp(-1/(0.018*v.sampleRate)))
	v.pressAlpha = v.controlAlpha
	v.dynGainAlpha = float32(1 - detmath.Exp(-1/(0.070*v.sampleRate)))
	v.bendAlpha = float32(1 - detmath.Exp(-1/(0.005*v.sampleRate)))
	v.joinAlpha = 1 - detmath.Exp(-1/(0.006*v.sampleRate))
	// Keep uniform 6 ms bow engagement so heavy low-string FF waveguides
	// lock reliably within the initial attack/steady window.
	v.bowAlpha = float32(1 - detmath.Exp(-1/(0.006*v.sampleRate)))
	v.biteDecayMul = float32(detmath.Exp2(-1 / (0.035 * v.sampleRate)))
	v.turnAlpha = float32(1 - detmath.Exp(-1/(0.045*v.sampleRate)))
	v.rosinHPAlpha = onePoleAlpha(1600, v.sampleRate)
	v.rosinLPAlpha = onePoleAlpha(3900, v.sampleRate)
	v.dcR = detmath.Exp(-twoPi64 * 15 / v.sampleRate)
	v.driftRateA = 0.11
	v.driftRateB = 0.073
	v.betaSmooth = spec.BowBeta
	v.loopPole = detmath.Exp(-twoPi64 * float64(spec.DampLPHz) / v.sampleRate)
	v.loopAlpha = float32(1 - v.loopPole)
	v.hpAlpha = onePoleAlpha(float64(spec.BodyHighpassHz), v.sampleRate)
	v.outLPAlpha = onePoleAlpha(float64(spec.DampLPHz), v.sampleRate)
	v.outLP2Alpha = v.outLPAlpha
	v.setBodyScale(1.0)
	v.Reset()
	return v
}

// Profile returns the voice's profile.
func (v *Voice) Profile() Profile { return v.profile }

// Spec returns the voice's authored spec.
func (v *Voice) Spec() Spec { return v.spec }

// SampleRate returns the voice's sample rate.
func (v *Voice) SampleRate() int { return int(v.sampleRate) }

// setBodyScale computes peak-normalised 2-pole body resonators:
// poles at FormantHz*centerScale with radius from FormantQ, numerator
// proportional to (1 - z^-2) (a zero at DC), scaled so the peak gain
// at resonance equals FormantGain.
func (v *Voice) setBodyScale(centerScale float64) {
	for i := 0; i < 4; i++ {
		f := float64(v.spec.FormantHz[i]) * centerScale
		if f > 0.45*v.sampleRate {
			f = 0.45 * v.sampleRate
		}
		if f < 1 {
			f = 1
		}
		r := detmath.Exp(-pi64 * f / (float64(v.spec.FormantQ) * v.sampleRate))
		w := twoPi64 * f / v.sampleRate
		v.bodyB[i] = float32(2 * r * detmath.Cos(w))
		v.bodyC[i] = float32(-r * r)
		sinW := detmath.Sin(w)
		if sinW < 0.02 {
			sinW = 0.02
		} else if sinW < 0 {
			sinW = -sinW
		}
		v.bodyCoeff[i] = v.spec.FormantGain[i] * float32(1-r) * 1.4 / float32(2*sinW)
		if v.bodyCoeff[i] > 24 {
			v.bodyCoeff[i] = 24
		}
	}
}

// SetSeed sets a deterministic desk/player seed: independent initial
// phase, rosin noise stream, slow drift phases/rates and a subtle
// per-desk body centre variance.
func (v *Voice) SetSeed(seed uint32) {
	v.baseSeed = seed
	if v.bodyScale == 0 {
		v.bodyScale = 1
	}
	if seed != 0 {
		h1 := seed*0x9e3779b1 ^ 0x85ebca6b
		h2 := (seed+1)*0xc2b2ae35 ^ 0x27d4eb2f
		h3 := (seed+2)*0x9e3779b1 ^ 0x27d4eb2f
		h4 := (seed+3)*0xc2b2ae35 ^ 0x85ebca6b
		v.driftPhaseA = float64(h1&0xffff) / 65536.0
		v.driftPhaseB = float64(h2&0xffff) / 65536.0
		uFormant := (float64(h3&0xffff)/65535.0)*2.0 - 1.0
		uDrift := (float64(h4&0xffff)/65535.0)*2.0 - 1.0
		v.driftRateA = 0.11 * (1.0 + float64(0.25*uDrift))
		v.driftRateB = 0.073 * (1.0 - float64(0.25*uDrift))
		v.formantCenterScale = 1.0 + float64(0.035*uFormant)
		v.setBodyScale(v.formantCenterScale * float64(v.bodyScale))
		v.rng = seed ^ 0xa5a55a5a
		if v.rng == 0 {
			v.rng = 1
		}
	} else {
		v.driftPhaseA = 0
		v.driftPhaseB = 0
		v.driftRateA = 0.11
		v.driftRateB = 0.073
		v.formantCenterScale = 1.0
		v.setBodyScale(float64(v.bodyScale))
		v.rng = 0x12345678
	}
}

// SetBowStroke sets continuous bow travel: strokeSec is the
// one-way stroke duration clamped to [1.0, 3.6] seconds and
// initialPos (0..1) is where bowPos starts on NoteOn/Reset. Both
// persist across Reset/BeginPhrase. Zero-alloc.
func (v *Voice) SetBowStroke(strokeSec, initialPos float32) {
	v.bowStrokeSec = clamp(strokeSec, 1.0, 3.6)
	v.bowInitialPos = clamp01(initialPos)
	v.bowPos = v.bowInitialPos
	v.bowDir = 1
	v.turnEnv = 1
}

// SetControlLag sets per-desk control smoothing time constants:
// pressTauMS (5..350 ms) for bow pressure, dynTauMS (10..500 ms)
// for the dynamic-gain target. Non-positive values keep the
// current/default lag (pressure ~18 ms, dynamic gain ~70 ms).
// Zero-alloc; the lags persist across Reset like other desk traits.
func (v *Voice) SetControlLag(pressTauMS, dynTauMS float32) {
	if pressTauMS > 0 && v.sampleRate > 0 {
		tau := clamp(pressTauMS, 5, 350)
		v.pressAlpha = float32(1 - detmath.Exp(-1/(float64(tau)*0.001*v.sampleRate)))
	}
	if dynTauMS > 0 && v.sampleRate > 0 {
		tau := clamp(dynTauMS, 10, 500)
		v.dynGainAlpha = float32(1 - detmath.Exp(-1/(float64(tau)*0.001*v.sampleRate)))
	}
}

// SetTimbreVariation sets per-desk timbre scales, clamped:
// bodyScale 0.85..1.15 (body resonance centres), brightScale
// 0.82..1.20 (string damping / bridge rolloff), attackScale
// 0.75..1.35 (attack time). Zero-alloc: recomputes only body poles.
func (v *Voice) SetTimbreVariation(bodyScale, brightScale, attackScale float32) {
	v.bodyScale = clamp(bodyScale, 0.85, 1.15)
	v.brightScale = clamp(brightScale, 0.82, 1.20)
	v.attackScale = clamp(attackScale, 0.75, 1.35)
	if v.formantCenterScale == 0 {
		v.formantCenterScale = 1.0
	}
	v.setBodyScale(v.formantCenterScale * float64(v.bodyScale))
}

// effectiveCatchGain returns the per-desk rosin catch strength,
// defaulting to 1 for a zero-value voice.
func (v *Voice) effectiveCatchGain() float32 {
	if v.catchGain <= 0 {
		return 1
	}
	return v.catchGain
}

// triggerCatch sets the rosin bite envelope from a base articulation
// level scaled by this desk's catch trait. It fires on cold NoteOn,
// on cross-note bow carries, on Retongue and (as a floor) on bow
// turnaround reversals, so each chair catches with a distinct bite.
func (v *Voice) triggerCatch(base float32) {
	v.biteEnv = base * v.effectiveCatchGain()
}

// SetBowCatch sets this desk's seeded rosin catch traits: gain is
// clamped to 0.15..2.5 (1 is the neutral desk) and decayMS to
// 8..220 ms (a non-positive decay keeps the current value, default
// 35 ms). Both persist across Reset like other desk traits, and the
// setter allocates nothing.
func (v *Voice) SetBowCatch(gain, decayMS float32) {
	v.catchGain = clamp(gain, 0.15, 2.50)
	if decayMS > 0 {
		v.catchDecayMS = clamp(decayMS, 8, 220)
	} else if v.catchDecayMS <= 0 {
		v.catchDecayMS = 35
	}
	if v.sampleRate > 0 && v.catchDecayMS > 0 {
		v.biteDecayMul = float32(detmath.Exp2(-1 / (float64(v.catchDecayMS) * 0.001 * v.sampleRate)))
	}
}

// BowCatch returns this desk's rosin catch gain and decay (ms).
func (v *Voice) BowCatch() (float32, float32) {
	gain := v.catchGain
	if gain <= 0 {
		gain = 1
	}
	decay := v.catchDecayMS
	if decay <= 0 {
		decay = 35
	}
	return gain, decay
}

// SetReleaseScale scales the release time constant (clamped
// 0.50..2.00); section desks stagger their releases around it.
func (v *Voice) SetReleaseScale(scale float32) {
	v.releaseScale = clamp(scale, 0.50, 2.00)
}

// ReleaseScale returns the current release time scale.
func (v *Voice) ReleaseScale() float32 { return v.releaseScale }

// SetDetuneCents sets the fixed per-desk tuning offset (-100..+100).
func (v *Voice) SetDetuneCents(cents float32) { v.detuneCents = clamp(cents, -100, 100) }

// DetuneCents returns the fixed per-desk tuning offset in cents.
func (v *Voice) DetuneCents() float32 { return v.detuneCents }

// SetPitchBendCents sets an expressive pitch bend (clamped ±2400).
func (v *Voice) SetPitchBendCents(cents float32) {
	v.pitchBendCents = clamp(cents, -2400, 2400)
}

// PitchBendCents returns the requested pitch bend in cents.
func (v *Voice) PitchBendCents() float32 { return v.pitchBendCents }

// SetVibrato configures delayed sinusoidal vibrato: depthCents peak
// (0..100), rateHz (0.5..12), delayMS onset delay (0..2000).
func (v *Voice) SetVibrato(depthCents, rateHz, delayMS float32) {
	v.vibDepth = clamp(depthCents, 0, 100)
	if rateHz <= 0 {
		rateHz = 5.2
	}
	v.vibRateHz = clamp(rateHz, 0.5, 12)
	v.vibDelayMS = clamp(delayMS, 0, 2000)
}

// SetDynamic sets a named dynamic: it sets both the bow pressure and
// the gain target. A later SetPressure overrides pressure only.
func (v *Voice) SetDynamic(level DynamicLevel) {
	if level >= DynamicCount {
		level = DynamicFF
	}
	v.dynamic = level
	v.pressure = level.Pressure()
}

// Dynamic returns the current named dynamic.
func (v *Voice) Dynamic() DynamicLevel { return v.dynamic }

// SetPressure sets bow pressure 0..1 (clamped). Pressure drives bow
// force and string damping, hence brightness as well as level.
func (v *Voice) SetPressure(p float32) { v.pressure = clamp01(p) }

// Pressure returns the current bow pressure.
func (v *Voice) Pressure() float32 { return v.pressure }

// SetEdge sets the sul-ponticello edge tilt 0..1 (clamped): the bow
// contact moves toward the bridge, thinning the fundamental comb.
// The applied tilt is edgeEnv, which opens over EdgeRiseMS.
func (v *Voice) SetEdge(edge float32) { v.edge = clamp01(edge) }

// Edge returns the requested edge tilt.
func (v *Voice) Edge() float32 { return v.edge }

// SetEdgeRiseMS sets the edge-opening time, clamped to 25..90 ms. It
// moves spectrum, not output RMS gain.
func (v *Voice) SetEdgeRiseMS(ms float32) { v.edgeRiseMS = clamp(ms, 25, 90) }

// EdgeRiseMS returns the current edge-opening time in milliseconds.
func (v *Voice) EdgeRiseMS() float32 { return v.edgeRiseMS }

// EdgeEnvelope returns the current smoothed edge tilt (0..1).
func (v *Voice) EdgeEnvelope() float32 { return v.edgeEnv }

func (v *Voice) nextRand() float32 {
	if v.rng == 0 {
		v.rng = 0x12345678
	}
	v.rng ^= v.rng << 13
	v.rng ^= v.rng >> 17
	v.rng ^= v.rng << 5
	return float32(float32(int32(v.rng)) * (1.0 / 2147483648.0))
}

// readRail reads a fractional delay of n samples behind the rail's
// write position (linear interpolation, deterministic everywhere).
func readRail(buf *[maxDelaySamples]float32, pos int, n float64) float32 {
	if n < 1 {
		n = 1
	} else if n > maxDelaySamples-2 {
		n = maxDelaySamples - 2
	}
	p := float64(pos) - n
	if p < 0 {
		p += maxDelaySamples
	}
	i := int(p)
	f := float32(p - float64(i))
	j := i + 1
	if j >= maxDelaySamples {
		j = 0
	}
	return float32(buf[i]*(1-f)) + float32(buf[j]*f)
}

// tickUpdate refreshes slow coefficients on a fixed 64-frame grid:
// instantaneous pitch (detune + bend + join + drift + delayed
// vibrato), phase-corrected speaking length, bow fraction, loop
// damping and body/bridge filter alphas. No transcendentals run
// per-sample. snap=true (note-on) sets the delay length immediately
// so the first periods are already in tune.
func (v *Voice) tickUpdate(snap bool) {
	// Slow pitch drift: two detuned sinusoids, a few cents peak.
	driftCents := float64(1.2*detmath.Sin(twoPi64*v.driftPhaseA)) + float64(0.9*detmath.Sin(twoPi64*v.driftPhaseB))
	// Delayed vibrato: ramps in over 350 ms after its delay.
	vibCents := 0.0
	if v.vibDepth > 0 && v.gate {
		ageMS := float64(v.age) * 1000.0 / v.sampleRate
		if ageMS > float64(v.vibDelayMS) {
			ramp := (ageMS - float64(v.vibDelayMS)) / 350.0
			if ramp > 1 {
				ramp = 1
			}
			vibCents = float64(v.vibDepth) * ramp * detmath.Sin(twoPi64*v.vibPhase)
		}
	}
	cents := float64(v.detuneCents) + float64(v.pitchBendSmooth) + float64(v.joinCents) + driftCents + vibCents
	freq := v.baseFreq
	if freq <= 0 {
		freq = 220
	}
	freq *= detmath.Exp2(cents / 1200.0)
	if freq < 20 {
		freq = 20
	} else if maxF := 0.25 * v.sampleRate; freq > maxF {
		freq = maxF
	}
	v.currentFreq = freq

	// String loop damping: one-pole LP whose cutoff follows the
	// authored DampLPHz, per-desk brightness, bow pressure (harder
	// bow, brighter string) and low-register extra damping.
	loopHz := float64(v.spec.DampLPHz) * float64(v.brightScale) *
		(0.85 + float64(0.75*float64(v.pressureSmooth)))
	if loopHz < 300 {
		loopHz = 300
	} else if loopHz > 0.40*v.sampleRate {
		loopHz = 0.40 * v.sampleRate
	}
	v.loopPole = detmath.Exp(-twoPi64 * loopHz / v.sampleRate)
	v.loopAlpha = float32(1 - v.loopPole)

	// Phase correction: subtract the one-pole LP phase lag at f0
	// from the speaking length so the loop period is sr/f0 to
	// within a small fraction of a cent.
	w := twoPi64 * freq / v.sampleRate
	lag := detmath.Atan(v.loopPole*detmath.Sin(w)/(1-float64(v.loopPole*detmath.Cos(w)))) / w
	period := v.sampleRate / freq
	if lag < 0 {
		lag = 0
	} else if lag > 0.45*period {
		lag = 0.45 * period
	}
	length := period - lag
	if length < 2 {
		length = 2
	} else if length > maxDelaySamples-4 {
		length = maxDelaySamples - 4
	}
	v.targetLen = length
	if snap {
		v.delayLen = length
	}

	// Bow contact fraction: edge (sul ponticello) moves the contact
	// toward the bridge; harder pressure settles it slightly back.
	beta := float64(v.spec.BowBeta) * (1 - float64(0.45*float64(v.edgeEnv))) * (1 + float64(0.10*float64(v.pressureSmooth)))
	if beta < 0.03 {
		beta = 0.03
	} else if beta > 0.35 {
		beta = 0.35
	}
	if snap {
		v.betaSmooth = float32(beta)
	} else {
		v.betaSmooth += float32(float32(v.joinAlpha) * (float32(beta) - v.betaSmooth))
	}

	// Body highpass: authored cutoff capped below the fundamental.
	hpHz := float64(v.spec.BodyHighpassHz)
	if capHz := 0.45 * freq; hpHz > capHz {
		hpHz = capHz
	}
	v.hpAlpha = onePoleAlpha(hpHz, v.sampleRate)

	// Bridge rolloff: gentle two-pole LP at DampLPHz scaled by
	// brightness, pressure and edge opening.
	outHz := float64(v.spec.DampLPHz) * float64(v.brightScale) *
		(0.70 + float64(0.60*float64(v.pressureSmooth))) * (0.75 + float64(0.55*float64(v.edgeEnv)))
	if outHz < 400 {
		outHz = 400
	} else if outHz > 0.42*v.sampleRate {
		outHz = 0.42 * v.sampleRate
	}
	v.outLPAlpha = onePoleAlpha(outHz, v.sampleRate)
	v.outLP2Alpha = v.outLPAlpha
}

func (v *Voice) clearTransient() {
	v.bridgeBuf = [maxDelaySamples]float32{}
	v.neckBuf = [maxDelaySamples]float32{}
	v.bridgePos, v.neckPos = 0, 0
	v.bridgeLP = 0
	v.noiseLP = 0
	v.rosinBP = 0
	v.rosinLP2 = 0
	v.bodyY = [4][2]float32{}
	v.bodyInPrev1, v.bodyInPrev2 = 0, 0
	v.bodyLP = 0
	v.outLP, v.outLP2 = 0, 0
	v.dcPrevIn, v.dcPrevOut = 0, 0
	v.frameTick = 0
}

// BeginPhrase starts a cold phrase: transient filters and string
// rails are cleared and a fresh note begins, while player desk
// identity (profile, detune, vibrato, dynamic/pressure/edge
// settings) is kept. A non-zero seed reseeds the desk.
func (v *Voice) BeginPhrase(midiNote int, vel float32, seed uint32) {
	if seed != 0 {
		v.SetSeed(seed)
	}
	v.clearTransient()
	v.releaseCutoff = false
	v.NoteOn(midiNote, vel)
}

// Retongue re-bows with a fresh rosin bite without tearing down the
// string rails, body state or carrier phase: the bow engagement dips
// briefly and the amplitude envelope morphs continuously from its
// current value into the fresh attack, so there is no click.
func (v *Voice) Retongue(vel float32) {
	if vel <= 0 {
		vel = 1
	}
	v.velocity = clamp01(vel)
	v.gate = true
	v.releaseCutoff = false
	v.triggerCatch(1)
	v.bowEngage *= 0.55
	v.ampAge = 0
	v.ampStart = v.ampEnv
	v.edgeAge = 0
	v.edgeStart = v.edgeEnv
}

// ContinueHold sustains the current bow hold across a control
// gap (e.g. a step-gate note-off too brief to lift the bow): if
// vel > 0 the velocity is updated (clamped 0..1), the gate is
// kept/ restored without a release, and the amplitude envelope
// morphs from its current value (ampStart=ampEnv, ampAge=0).
// String rails, bite, bow position/direction, age and noteCount
// are untouched, so there is no re-attack or accordion pulse.
// Zero-alloc.
func (v *Voice) ContinueHold(vel float32) {
	if vel > 0 {
		v.velocity = clamp01(vel)
	}
	v.gate = true
	v.releaseCutoff = false
	v.ampStart = v.ampEnv
	v.ampAge = 0
	if v.attackSamples <= 0 && v.sampleRate > 0 {
		ms := float64(v.spec.AttackMS) * float64(v.attackScale)
		if v.attackScale == 0 {
			ms = float64(v.spec.AttackMS)
		}
		if ms < 6 {
			ms = 6
		}
		v.attackSamples = ms * 0.001 * v.sampleRate
	}
	if v.dynGainAlpha <= 0 && v.sampleRate > 0 {
		v.dynGainAlpha = float32(1 - detmath.Exp(-1/(0.070*v.sampleRate)))
	}
}

// Join is a legato slur: string rails, filters and envelopes are
// preserved (age continues), the speaking length glides to the new
// pitch over a few ms, so carrier energy stays continuous with no
// re-attack transient or click. cents offsets the new pitch.
func (v *Voice) Join(midiNote int, cents float32) {
	if midiNote < 0 {
		midiNote = 0
	} else if midiNote > 127 {
		midiNote = 127
	}
	wasGate := v.gate
	v.midiNote = midiNote
	v.joinCents = clamp(cents, -2400, 2400)
	v.baseFreq = 440 * detmath.Exp2((float64(midiNote)-69)/12.0)
	v.gate = true
	v.releaseCutoff = false
	if !wasGate && v.ampEnv > 0 {
		// Re-engaging mid-release: morph from the current effective
		// level back to the target without a jump.
		v.ampAge = 0
		v.ampStart = v.ampEnv
		v.edgeAge = 0
		v.edgeStart = v.edgeEnv
	}
	v.frameTick = 63 // force a tick refresh on the next sample
}

// Release begins release. cutoff=true is a conducted cutoff (fast
// decay); cutoff=false lets the bow lift naturally.
func (v *Voice) Release(cutoff bool) {
	v.gate = false
	v.releaseCutoff = cutoff
	tau := v.releaseNatTau
	if cutoff {
		tau = v.releaseCutTau
	}
	tau *= float64(v.releaseScale)
	if tau <= 0 {
		tau = 0.018
	}
	v.releaseDecayEff = float32(detmath.Exp2(-1 / (tau * v.sampleRate)))
	liftTau := 0.010
	if cutoff {
		liftTau = 0.004
	}
	if v.sampleRate > 0 {
		v.bowLiftDecay = float32(detmath.Exp2(-1 / (liftTau * v.sampleRate)))
	}
}

// NoteOn starts (or retriggers) the bowed string at a MIDI note.
// Velocity is clamped to 0..1; zero velocity plays at full velocity.
func (v *Voice) NoteOn(midiNote int, vel float32) {
	if midiNote < 0 {
		midiNote = 0
	} else if midiNote > 127 {
		midiNote = 127
	}
	v.noteCount++
	v.midiNote = midiNote
	v.joinCents = 0
	v.baseFreq = 440 * detmath.Exp2((float64(midiNote)-69)/12.0)
	if vel <= 0 {
		vel = 1
	}
	v.velocity = clamp01(vel)
	v.bridgeBuf = [maxDelaySamples]float32{}
	v.neckBuf = [maxDelaySamples]float32{}
	v.bridgePos, v.neckPos = 0, 0
	v.bridgeLP = 0

	if v.baseSeed != 0 {
		mix := v.baseSeed ^ (v.noteCount * 0x9e3779b1) ^ (uint32(midiNote) * 0x85ebca6b)
		v.phase = float64(mix&0xffff) / 65536.0
		v.rng = mix | 1
		v.vibPhase = float64((mix>>16)&0xff) / 256.0
	} else {
		v.phase = 0
		v.rng = 0x12345678
		v.vibPhase = 0
	}

	attackMS := float64(v.spec.AttackMS) * float64(v.attackScale) * (1 - float64(0.22*float64(v.pressureSmooth)))
	if attackMS < 6 {
		attackMS = 6
	}
	v.attackSamples = attackMS * 0.001 * v.sampleRate
	v.edgeSamples = float64(v.edgeRiseMS) * 0.001 * v.sampleRate
	if v.edgeSamples < 1 {
		v.edgeSamples = 1
	}
	v.age = 0
	v.ampAge = 0
	v.ampStart = 0
	v.ampEnv = 0
	// Cold attack: snap the smoothed dynamic gain to target so the
	// authored attack shape is unchanged; later dynamic/velocity
	// changes swell through dynGainAlpha instead of pulsing.
	v.dynGainSmooth = v.velocity * v.dynamic.Gain()
	v.edgeAge = 0
	v.edgeStart = 0
	v.edgeEnv = 0
	v.bowEngage = 0
	if v.bowCarryActive {
		// Cross-note carry: alternate bow direction, keep remaining
		// bow position, softer bite and a dipped turn envelope.
		v.bowDir = -v.bowDir
		if v.bowDir == 0 {
			v.bowDir = 1
		}
		v.bowPos = clamp(v.bowPos, 0.08, 0.92)
		v.triggerCatch(0.72 + float32(0.28*v.velocity))
		v.turnEnv = 0.68
	} else {
		v.triggerCatch(1)
		v.bowPos = v.bowInitialPos
		v.bowDir = 1
		v.turnEnv = 1
		v.bowCarryActive = true
	}
	v.gate = true
	v.releaseCutoff = false
	v.frameTick = 0
	v.tickUpdate(true)
}

// NoteOff releases the note naturally.
func (v *Voice) NoteOff() { v.Release(false) }

// Reset silences the voice and clears all transient state, restoring
// the seeded RNG/drift stream and default controls, so replaying
// the same calls after Reset is bit-identical. Player identity
// (seed, detune, vibrato, timbre, bow-catch and release scales) is retained.
func (v *Voice) Reset() {
	v.clearTransient()
	v.phase = 0
	v.vibPhase = 0
	v.age = 0
	v.midiNote = 0
	v.baseFreq = 0
	v.currentFreq = 0
	v.ampEnv = 0
	v.dynGainSmooth = 0
	if v.dynGainAlpha <= 0 && v.sampleRate > 0 {
		v.dynGainAlpha = float32(1 - detmath.Exp(-1/(0.070*v.sampleRate)))
	}
	if v.pressAlpha <= 0 && v.controlAlpha > 0 {
		v.pressAlpha = v.controlAlpha
	}
	// Per-desk bow catch traits persist across Reset (player
	// identity); only a zero-value voice takes the neutral defaults.
	if v.catchGain <= 0 {
		v.catchGain = 1
	}
	if v.catchDecayMS <= 0 {
		v.catchDecayMS = 35
	}
	if v.sampleRate > 0 {
		v.biteDecayMul = float32(detmath.Exp2(-1 / (float64(v.catchDecayMS) * 0.001 * v.sampleRate)))
	}
	v.edgeEnv = 0
	v.bowEngage = 0
	v.biteEnv = 0
	if v.bowStrokeSec <= 0 {
		v.bowStrokeSec = 1.8
	}
	v.bowPos = v.bowInitialPos
	v.bowDir = 1
	v.bowCarryActive = false
	if v.sampleRate > 0 {
		v.bowLiftDecay = float32(detmath.Exp2(-1 / (0.010 * v.sampleRate)))
	}
	v.turnEnv = 1
	v.gate = false
	v.releaseCutoff = false
	v.ampAge, v.edgeAge = 0, 0
	v.ampStart, v.edgeStart, v.joinCents = 0, 0, 0
	v.noteCount = 0
	v.velocity = 0
	v.delayLen = 0
	v.targetLen = 0
	v.totalFrames = 0
	// Requested controls return to their defaults (player identity:
	// seed, detune, vibrato, timbre/release scales are retained), so
	// a replay after Reset follows the identical smoothing path.
	v.dynamic = DynamicMF
	v.pressure = DynamicMF.Pressure()
	v.edge = 0.5
	v.edgeRiseMS = v.spec.EdgeRiseMS
	v.pitchBendCents = 0
	v.pressureSmooth = v.pressure
	v.edgeReqSmooth = v.edge
	v.pitchBendSmooth = 0
	v.betaSmooth = v.spec.BowBeta
	v.loopPole = detmath.Exp(-twoPi64 * float64(v.spec.DampLPHz) / v.sampleRate)
	v.loopAlpha = float32(1 - v.loopPole)
	v.hpAlpha = onePoleAlpha(float64(v.spec.BodyHighpassHz), v.sampleRate)
	v.outLPAlpha = onePoleAlpha(float64(v.spec.DampLPHz), v.sampleRate)
	v.outLP2Alpha = v.outLPAlpha
	v.SetSeed(v.baseSeed)
}

// ProcessBlock renders len(buf) samples into buf. It allocates nothing.
func (v *Voice) ProcessBlock(buf []float32) {
	for i := range buf {
		buf[i] = v.Next()
	}
}

func smoothStep(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	return t * t * (3 - 2*t)
}

// Next renders one sample. It allocates nothing.
func (v *Voice) Next() float32 {
	// --- smoothed performance controls (cheap one-poles) ---
	pressAlpha := v.pressAlpha
	if pressAlpha <= 0 {
		pressAlpha = v.controlAlpha
	}
	v.pressureSmooth += float32(pressAlpha * (v.pressure - v.pressureSmooth))
	v.edgeReqSmooth += float32(v.controlAlpha * (v.edge - v.edgeReqSmooth))
	v.pitchBendSmooth += float32(v.bendAlpha * (v.pitchBendCents - v.pitchBendSmooth))

	// --- envelopes ---
	if v.gate {
		v.age++
		v.ampAge++
		target := float32(v.velocity * v.dynamic.Gain())
		if v.dynGainAlpha > 0 {
			v.dynGainSmooth += float32(v.dynGainAlpha * (target - v.dynGainSmooth))
		} else {
			v.dynGainSmooth = target
		}
		t := smoothStep(float64(v.ampAge) / v.attackSamples)
		v.ampEnv = v.ampStart + float32((v.dynGainSmooth-v.ampStart)*float32(t))
		v.edgeAge++
		et := smoothStep(float64(v.edgeAge) / v.edgeSamples)
		v.edgeEnv = v.edgeStart + float32((v.edgeReqSmooth-v.edgeStart)*float32(et))
		v.bowEngage += float32(v.bowAlpha * (1 - v.bowEngage))
		// Continuous bow travel: advance along the stroke while
		// gated; at either end flip direction, dip turnEnv and
		// nudge a rosin bite, without clearing the string rails.
		if v.bowStrokeSec <= 0 {
			v.bowStrokeSec = 1.8
		}
		if v.bowDir == 0 {
			v.bowDir = 1
		}
		if v.turnEnv == 0 {
			v.turnEnv = 1
		}
		v.bowPos += v.bowDir / (v.bowStrokeSec * float32(v.sampleRate))
		if v.bowPos >= 1 {
			v.bowPos = 1
			v.bowDir = -1
			v.turnEnv = 0.50
			if floor := 0.52 * v.effectiveCatchGain(); v.biteEnv < floor {
				v.biteEnv = floor
			}
		} else if v.bowPos <= 0 {
			v.bowPos = 0
			v.bowDir = 1
			v.turnEnv = 0.50
			if floor := 0.52 * v.effectiveCatchGain(); v.biteEnv < floor {
				v.biteEnv = floor
			}
		}
		if v.turnAlpha > 0 {
			v.turnEnv += float32(v.turnAlpha * (1 - v.turnEnv))
		}
	} else {
		if v.releaseDecayEff <= 0 {
			v.releaseDecayEff = float32(detmath.Exp2(-1 / (v.releaseNatTau * v.sampleRate)))
		}
		if v.bowLiftDecay <= 0 && v.sampleRate > 0 {
			liftTau := 0.010
			if v.releaseCutoff {
				liftTau = 0.004
			}
			v.bowLiftDecay = float32(detmath.Exp2(-1 / (liftTau * v.sampleRate)))
		}
		v.ampEnv *= v.releaseDecayEff
		v.bowEngage *= v.bowLiftDecay
		if v.ampEnv < 1e-7 {
			v.ampEnv = 0
		}
		if v.bowEngage < 1e-6 {
			v.bowEngage = 0
		}
	}
	v.biteEnv *= v.biteDecayMul

	// --- 64-frame tick: pitch, phase correction, damping ---
	v.frameTick++
	if v.frameTick >= 64 {
		v.frameTick = 0
		if v.baseFreq > 0 {
			v.driftPhaseA += v.driftRateA * 64 / v.sampleRate
			v.driftPhaseB += v.driftRateB * 64 / v.sampleRate
			v.vibPhase += float64(v.vibRateHz) * 64 / v.sampleRate
			v.tickUpdate(false)
		}
	}
	if v.delayLen > 0 {
		v.delayLen += float64(v.joinAlpha * (v.targetLen - v.delayLen))
	}
	if v.currentFreq > 0 {
		v.phase += v.currentFreq / v.sampleRate
		if v.phase >= 1 {
			v.phase -= float64(int(v.phase))
		}
	}

	// Subnormal sweep on the voice's own 256-frame grid.
	v.totalFrames++
	if v.totalFrames%256 == 0 {
		for i := 0; i < 4; i++ {
			v.bodyY[i][0] = subnormal.Flush(v.bodyY[i][0])
			v.bodyY[i][1] = subnormal.Flush(v.bodyY[i][1])
		}
		v.bridgeLP = subnormal.Flush(v.bridgeLP)
		v.noiseLP = subnormal.Flush(v.noiseLP)
		v.rosinBP = subnormal.Flush(v.rosinBP)
		v.rosinLP2 = subnormal.Flush(v.rosinLP2)
		v.bodyLP = subnormal.Flush(v.bodyLP)
		v.outLP = subnormal.Flush(v.outLP)
		v.outLP2 = subnormal.Flush(v.outLP2)
		v.ampEnv = subnormal.Flush(v.ampEnv)
		v.bowEngage = subnormal.Flush(v.bowEngage)
		v.biteEnv = subnormal.Flush(v.biteEnv)
	}

	if v.delayLen <= 0 || v.ampEnv == 0 && v.bowEngage == 0 {
		// Silent voice (never started, or fully released): still
		// decay the body/DC state deterministically via the sweep
		// above, and emit exact silence.
		if v.ampEnv == 0 && v.bowEngage == 0 {
			v.dcPrevIn = 0
			v.dcPrevOut = 0
			return 0
		}
		return 0
	}

	// --- string waveguide rails at the current bow fraction ---
	beta := float64(v.betaSmooth)
	bridgeIn := readRail(&v.bridgeBuf, v.bridgePos, beta*v.delayLen)
	neckIn := readRail(&v.neckBuf, v.neckPos, (1-beta)*v.delayLen)

	// Damped bridge reflection (phase-corrected on the tick grid).
	v.bridgeLP += float32(v.loopAlpha * (bridgeIn - v.bridgeLP))
	bridgeGain := float32(0.990 + float64(0.007*float64(v.pressureSmooth)))
	if !v.gate && v.bowEngage < 0.05 {
		freeDamp := float32(0.012)
		bridgeGain = float32(bridgeGain*(1-freeDamp)) + float32(0.988*freeDamp)
	}
	refBridge := float32(-bridgeGain * v.bridgeLP)
	refNut := float32(-0.999 * neckIn)

	// --- bow friction junction (Helmholtz stick-slip) ---
	bowVel := float32(v.bowEngage * (0.135 + float32(0.020*v.pressureSmooth)) * (0.85 + float32(0.25*v.velocity)) * (0.85 + float32(0.30*v.turnEnv)))
	relative := bowVel - refBridge - refNut
	engage := clamp01(v.bowEngage * 1.6)
	force := float32(bowCurve(relative*2.6) * 0.34 * engage)

	// Asymmetric rosin noise at the contact point: a per-desk catch
	// bite burst on attack/turn/carry over a low sustained hair floor.
	n := v.nextRand()
	// Bandpass-focused rosin hair (1.6-4.1 kHz): the 1.6 kHz highpass
	// removes low thump below the bow-hair friction band and the
	// 4.1 kHz lowpass softens harsh sustained 6-12 kHz hiss above it,
	// so catch energy lands crisply in 2-5 kHz without piling into
	// 100-250 Hz or continuous upper-band scrape.
	hpA := v.rosinHPAlpha
	if hpA <= 0 {
		hpA = 0.35
	}
	lpA := v.rosinLPAlpha
	if lpA <= 0 {
		lpA = hpA
	}
	v.noiseLP += float32(hpA * (n - v.noiseLP))
	v.rosinBP += float32(lpA * ((n - v.noiseLP) - v.rosinBP))
	v.rosinLP2 += float32(lpA * (v.rosinBP - v.rosinLP2))
	scratch := v.rosinLP2 * 1.6
	rosin := (v.spec.RosinFloor + float32(v.spec.BiteGain*v.biteEnv)) * (0.4 + float32(0.6*v.pressureSmooth)) * engage * (0.86 + float32(0.28*(1-v.bowPos)))
	force += float32(scratch * rosin * 0.35)

	pushB := clamp(refNut+force, -2.5, 2.5)
	pushN := clamp(refBridge+force, -2.5, 2.5)
	v.bridgeBuf[v.bridgePos] = pushB
	v.bridgePos = (v.bridgePos + 1) & maxDelayMask
	v.neckBuf[v.neckPos] = pushN
	v.neckPos = (v.neckPos + 1) & maxDelayMask

	// --- Cremonese body: highpass, 4-mode resonator bank ---
	v.bodyLP += float32(v.hpAlpha * (bridgeIn - v.bodyLP))
	hp := bridgeIn - v.bodyLP
	bodySum := float32(0)
	for i := 0; i < 4; i++ {
		y := float32(v.bodyCoeff[i]*(hp-v.bodyInPrev2)) + float32(v.bodyB[i]*v.bodyY[i][0]) + float32(v.bodyC[i]*v.bodyY[i][1])
		v.bodyY[i][1] = v.bodyY[i][0]
		v.bodyY[i][0] = y
		// v26 phrase-pressure carve: at a crest, trim only the
		// low-mid mud formant (cello 245 Hz, viola 225 Hz) so the
		// 220 Hz room clears without thinning contrabass/violin.
		if (v.profile == ProfileCello && i == 2) || (v.profile == ProfileViola && i == 0) {
			y *= 1 - float32(0.18*clamp01((v.pressureSmooth-0.58)/0.34))
		}
		bodySum += y
	}
	v.bodyInPrev2 = v.bodyInPrev1
	v.bodyInPrev1 = hp
	rosinDirect := float32(0.24) + float32(float32(0.40)*clamp01((v.pressureSmooth-0.30)/0.50))
	frogBody := float32(0.44) + float32(float32(0.05)*(1-v.bowPos))
	body := float32(hp*0.80) + float32(bodySum*frogBody) + float32(scratch*rosin*rosinDirect)

	// --- gentle bridge rolloff (two poles) ---
	v.outLP += float32(v.outLPAlpha * (body - v.outLP))
	v.outLP2 += float32(v.outLP2Alpha * (v.outLP - v.outLP2))

	// Bounded post-bridge rosin share (v26): quiet sustained floor under a
	// cascaded 3.9 kHz lowpass so 6-12 kHz grain recedes cleanly behind
	// pitched sustain, paired with a brisk transient catch tied to biteEnv
	// and bow-turn reversal.
	floorMul := float32(6.4)
	switch v.profile {
	case ProfileContrabass:
		floorMul = 3.0
	case ProfileCello:
		floorMul = 5.5
	case ProfileViola:
		floorMul = 8.4
	}
	floorTerm := v.spec.RosinFloor * floorMul
	catchTerm := v.spec.BiteGain * (float32(v.biteEnv*8.8) + float32(v.turnEnv*1.4))
	presScale := (0.38 + float32(0.62*v.pressureSmooth)) * engage
	catchEnv := v.ampEnv
	// Bounded attack-window-only soft-dynamic catch survival
	// (v27): at low pressure the pitched envelope rises slowly,
	// which would strangle the rosin catch via ampEnv before the
	// bite decays. Inside the first 2*attack window (gate on,
	// bite still live) floor the catch envelope at a share of the
	// dynamic-gain target and lift the catch term at soft
	// pressures. Sustain (ampAge >= 2*attackSamples, biteEnv -> 0)
	// and release (!gate) take the plain path below, unchanged.
	if v.gate && v.attackSamples > 0 && float64(v.ampAge) < 2*v.attackSamples && v.biteEnv > 0.001 {
		// Profile-scaled attack-window catch survival (v27): upper strings
		// carry strong soft-dynamic rosin bite while low strings keep their
		// slower fundamental emergence intact.
		floorFrac := float32(0.85)
		softLiftMax := float32(0.95)
		switch v.profile {
		case ProfileViola:
			floorFrac = 0.50
			softLiftMax = 0.45
		case ProfileCello:
			floorFrac = 0.28
			softLiftMax = 0.25
		case ProfileContrabass:
			floorFrac = 0.14
			softLiftMax = 0.10
		}
		catchOnset := clamp01(float32(v.ampAge) / (0.015 * float32(v.sampleRate)))
		floorEnv := v.dynGainSmooth * floorFrac * engage * catchOnset
		if floorEnv > catchEnv {
			catchEnv = floorEnv
		}
		softLift := float32(1.0) + float32(softLiftMax*clamp01((0.55-v.pressureSmooth)/0.35))
		catchTerm *= softLift
	}
	sig := subnormal.Flush(float32(v.outLP2*v.ampEnv) + float32(scratch*floorTerm*presScale*0.75*v.ampEnv) + float32(scratch*catchTerm*presScale*0.75*catchEnv))

	// --- soft tanh limiter -> 15 Hz DC blocker ---
	x := float64(sig * 0.192)
	limited := float64(0.94 * detmath.Tanh(x))
	dcOut64 := limited - v.dcPrevIn + float64(v.dcR*v.dcPrevOut)
	v.dcPrevIn = limited
	v.dcPrevOut = dcOut64
	return float32(dcOut64)
}
