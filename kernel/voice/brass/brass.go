package brass

import (
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// maxDelaySamples bounds the bore reflection delay line (power of two so
// fractional indexing uses bit masking). At 48 kHz it covers fundamentals
// down to ~23.5 Hz.
const (
	maxDelaySamples = 2048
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

// LipState is the optional research physical lip solver state
// (Tier 3-H). It is a damped second-order aperture oscillator
//
//	x'' + 2*zeta*w*x' + w^2*(x-x0) = k*dp,  dp = mouth - return
//
// integrated with a bilinear (trapezoidal) step at 2x substep rate.
// Aperture A = clamp(x, 0, Amax); flow
//
//	U = C * A * sign(dp) * sqrt(|dp|)   (via detmath.Pow)
//
// is coupled to the delayed lossy bore reflection and radiated
// separately from the master carrier seed. Disabled by default.
type LipState struct {
	X              float64 // aperture displacement (normalised)
	V              float64 // aperture velocity
	Aperture       float64 // clamp(X,0,Amax)
	Flow           float64 // U
	MouthPressure  float64
	ReturnPressure float64
	Equilibrium    float64 // x0
	Amax           float64
	// precomputed bilinear coefficients (per substep)
	omega  float64
	zeta   float64
	gainK  float64
	denom  float64 // 1 + a*c + a*a*w^2, a=subDt/2
	subDt  float64
	flowLP float64
}

// Voice is one deterministic marching-brass voice. Next and ProcessBlock
// allocate no heap memory: all state lives in fixed-size fields.
type Voice struct {
	profile    Profile
	spec       Spec
	sampleRate float64

	// fixed coefficients, computed at construction
	bellHPAlpha          float32
	edgeAlpha            float32
	cuivreAlpha          float32
	controlAlpha         float32
	bendAlpha            float32
	chiffHPAlpha         float32
	chiffLPAlpha         float32
	chiffAttackRate      float32
	chiffDecayMul        float32
	lipLockDecayMul      float32
	releaseDecay         float32
	releaseEdgeDecay     float32
	releasePressDecay    float32
	dcR                  float64
	driftRateA           float64
	driftRateB           float64
	formantB             [3]float32 // 2*R*cos(w)
	formantC             [3]float32 // -R^2
	formantCoeff         [3]float32
	ceilAlpha            float32 // precomputed fixed bell ceiling one-pole
	releaseDecayCut      float32
	releaseEdgeDecayCut  float32
	releasePressDecayCut float32
	bellAlphaTick        float32 // bell LP alpha, refreshed on 64-frame tick
	loopAlpha            float32 // bore loop-loss one-pole alpha (tick)
	loopLagSamples       float64 // bounded phase correction for loop LP (tick)
	lipFlowAlpha         float32 // lip flow smoother alpha (tick)
	apertureAlpha        float32 // aperture-gated noise colour alpha
	joinAlpha            float64 // smooth legato pitch transition alpha
	atkBloomDecayMul     float32 // precomputed 36 ms bloom decay multiplier
	midiSmooth           float32 // continuous register glide state (Join slur)
	slurAlpha            float64 // per-Join glide alpha (tau by interval size)
	slurBreakEnv         float32 // partial-break notch envelope (16 ms decay)
	slurBreakDecay       float32
	slurBloomEnv         float32 // post-break bloom envelope (55 ms decay)
	slurBloomDecay       float32
	// Per-chair slur arc (persists across NoteOn/Reset like SetSlurProfile;
	// all zero by default so a solo voice keeps the immediate glide).
	slurHoldMS        float32
	slurHoldRem       int
	slurCatchBias     float32
	slurBloomDelayMS  float32
	slurBloomDelayRem int
	slurBloomPending  float32
	slurBreathDip     float32

	// player / desk configuration (persists across NoteOn and Reset)
	baseSeed    uint32
	detuneCents float32
	// Per-voice timbre variation (persists across Reset/BeginPhrase;
	// SetSeed only recomputes formantCenterScale).
	formantScale       float32
	bellScale          float32
	attackScale        float32
	releaseScale       float32 // natural-release tau scale, persists across Reset/BeginPhrase
	// Per-player slur/tongue profile (persists across Reset/BeginPhrase;
	// <= 0 falls back to the neutral 1 in Join/chiffGainScale).
	slurSpeedScale  float32 // Join glide tau scale, 0.60..1.55
	lipLockScale    float32 // Join lip-lock depth scale, 0.50..1.60
	chiffDeskScale  float32 // per-desk tongue chiff scale, 0.60..1.50
	formantCenterScale float64
	vibDepth    float32 // cents peak
	vibRateHz   float32
	vibDelayMS  float32

	// requested performance controls
	dynamic        DynamicLevel
	pressure       float32 // 0..1 blowing pressure
	edge           float32 // 0..1 requested edge opening
	edgeRiseMS     float32
	pitchBendCents float32

	// smoothed control state
	pressureSmooth  float32
	edgeReqSmooth   float32
	pitchBendSmooth float32
	dynGainSmooth   float32 // smoothed dynamic gain (velocity applied separately)
	dynGainAlpha    float32 // per-sample one-pole alpha for dynGainSmooth
	dynLagMS        float32 // dynamic gain lag in ms (default 35)
	controlLagMS    float32 // per-desk control smoothing lag in ms (default 18)
	atkBloomInit    float32 // initial attack bloom (default 0.055)
	phraseAttackMul float32 // per-phrase attack time scale (default 1)

	// note state
	midiNote      int
	noteCount     uint32
	freq          float64
	freqSmooth    float64
	phase         float64 // cycles, kept in [0,1)
	atkBloomState float32
	driftPhaseA  float64
	driftPhaseB  float64
	vibPhase     float64
	velocity     float32
	gate         bool
	age          int     // samples since note-on
	ampEnv       float32 // amplitude envelope (edge-independent)
	edgeEnv      float32 // smoothed 0..1 edge opening progress
	openFracHold float32 // held bell opening fraction across release
	lipLockCents float32
	chiffEnv     float32
	chiffScale   float32 // tongue chiff amplitude scale from velocity+pressure (1 = neutral)
	rng          uint32
	// phrase/transition state (Tier 2-D)
	ampAge        int
	ampStart      float32
	edgeAge       int
	edgeStart     float32
	chiffAge      int
	joinCents     float32
	releaseCutoff bool
	frameTick     int
	prevOpenFrac  float32
	prevEdgeOpen  float32
	prevP2        float32
	prevP3        float32
	prevLowComp   float32
	tickBellAlpha float32
	// optional lip solver
	lipEnabled bool
	lip        LipState

	// filters
	bore            [maxDelaySamples]float32
	borePos         int
	bellLPDC        float32 // 1-pole LP state used for bell/flare highpass
	bellLP          float32
	bellLP2         float32 // 2nd pole for natural 12 dB/oct bell rolloff
	edgeLP          float32
	edgeLP2         float32
	prevSteep       float32
	cuivreLP        float32
	chiffHP         float32
	chiffLP         float32
	dcPrevIn        float64
	dcPrevOut       float64
	formantY        [3][2]float32
	formantInPrev1  float32
	formantInPrev2  float32
	boreLP          float32
	apertureNoiseLP float32
}

// NewVoice builds a voice for a profile at a sample rate. Invalid
// sample rates fall back to 48000 and invalid profiles to trumpet, so
// construction never fails; use SpecFor to inspect the chosen spec.
func NewVoice(sampleRate int, profile Profile) *Voice {
	sr := sampleRate
	if sr <= 0 {
		sr = 48000
	}
	if profile >= TotalProfileCount {
		profile = ProfileTrumpet
	}
	spec := SpecFor(profile)
	v := &Voice{
		profile:    profile,
		spec:       spec,
		sampleRate: float64(sr),
		dynamic:    DynamicMF,
		pressure:   DynamicMF.Pressure(),
		edge:       0.6,
		edgeRiseMS: spec.EdgeRiseMS,
		vibRateHz:  5.0,
		vibDelayMS: 250,
		formantScale: 1, bellScale: 1, attackScale: 1, releaseScale: 1, formantCenterScale: 1.0,
		slurSpeedScale: 1, lipLockScale: 1, chiffDeskScale: 1,
		dynGainSmooth: DynamicMF.Gain(), dynLagMS: 35,
		controlLagMS: 18, atkBloomInit: 0.055, phraseAttackMul: 1.0,
	}
	v.bellHPAlpha = onePoleAlpha(float64(spec.BellHighpassHz), v.sampleRate)
	if profile == ProfileSousaphone {
		v.releaseScale = 1.18 // marching bass sustain connection (+18%)
	}
	v.edgeAlpha = onePoleAlpha(1850, v.sampleRate)
	v.cuivreAlpha = onePoleAlpha(3200, v.sampleRate)
	v.controlAlpha = float32(1 - detmath.Exp(-1/(0.018*v.sampleRate)))
	v.dynGainAlpha = float32(1 - detmath.Exp(-1/(0.035*v.sampleRate)))
	v.bendAlpha = float32(1 - detmath.Exp(-1/(0.005*v.sampleRate)))
	v.chiffHPAlpha = onePoleAlpha(1500, v.sampleRate)
	v.chiffLPAlpha = onePoleAlpha(5800, v.sampleRate)
	v.chiffAttackRate = float32(1 / (0.002 * v.sampleRate))
	chiffDecaySec := 0.030 + float64(0.008*float64(profile))
	v.chiffDecayMul = float32(detmath.Exp(-1 / (chiffDecaySec * v.sampleRate)))
	// LipLockMS is the nominal catch duration; the one-pole tau is
	// 0.4*LipLockMS so the residual pitch error is <<0.5 cents by 120 ms
	// even for the longest (42 ms) sousaphone/tuba catch.
	v.lipLockDecayMul = float32(detmath.Exp(-1 / (0.4 * float64(spec.LipLockMS) * 0.001 * v.sampleRate)))
	v.recomputeReleaseDecays()
	v.releaseDecayCut = float32(detmath.Exp2(-1 / (0.016 * v.sampleRate)))
	v.releaseEdgeDecayCut = float32(detmath.Exp2(-1 / (0.008 * v.sampleRate)))
	v.releasePressDecayCut = float32(detmath.Exp2(-1 / (0.010 * v.sampleRate)))
	ceilHz := float64(spec.BellLowpassHz) * 1.50
	if ceilHz < 5800 {
		ceilHz = 5800
	} else if ceilHz > 7400 {
		ceilHz = 7400
	}
	v.ceilAlpha = onePoleAlpha(ceilHz, v.sampleRate)
	v.apertureAlpha = onePoleAlpha(900, v.sampleRate)
	v.loopAlpha = onePoleAlpha(3000, v.sampleRate)
	v.joinAlpha = 1 - detmath.Exp(-1/(0.006*v.sampleRate))
	v.slurAlpha = 1 - detmath.Exp(-1/(0.008*v.sampleRate))
	v.slurBreakDecay = float32(detmath.Exp(-1 / (0.016 * v.sampleRate)))
	v.slurBloomDecay = float32(detmath.Exp(-1 / (0.055 * v.sampleRate)))
	v.atkBloomDecayMul = float32(detmath.Exp(-1 / (0.036 * v.sampleRate)))
	v.lipFlowAlpha = onePoleAlpha(300, v.sampleRate)
	v.bellAlphaTick = onePoleAlpha(float64(spec.BellLowpassMinHz)+float64(0.35*float64(spec.BellLowpassHz-spec.BellLowpassMinHz)), v.sampleRate)
	v.lip = LipState{Amax: 1.0, omega: twoPi64 * 220, zeta: 0.08, gainK: 8000, subDt: 0.5 / v.sampleRate}
	v.lip.denom = 1
	v.updateLipCoeffs(220)
	v.dcR = detmath.Exp(-twoPi64 * 15 / v.sampleRate)
	v.driftRateA = 0.43
	v.driftRateB = 0.71
	v.setFormantScale(1.0)
	v.Reset()
	return v
}

// Profile returns the voice's profile.
func (v *Voice) Profile() Profile { return v.profile }

// Spec returns the voice's authored spec.
func (v *Voice) Spec() Spec { return v.spec }

// SampleRate returns the voice's sample rate.
func (v *Voice) SampleRate() int { return int(v.sampleRate) }

// setFormantScale computes peak-normalised 2-pole resonator poles.
// Numerator is proportional to 1 - z^-2 (see Next): the scale below
// normalises the peak gain at resonance to the former all-pole
// bank's peak (1.4*FormantGain / sqrt(1+r^2-2r*cos2w)), so timbre
// is preserved while DC/low overload is removed by the numerator
// zero at DC and bounded Q (FormantQ from spec).
func (v *Voice) setFormantScale(centerScale float64) {
	for i := 0; i < 3; i++ {
		f := float64(v.spec.FormantHz[i]) * centerScale
		if f > 0.45*v.sampleRate {
			f = 0.45 * v.sampleRate
		}
		// Pole radius from Q: R = exp(-pi*f/(Q*sr)).
		r := detmath.Exp(-pi64 * f / (float64(v.spec.FormantQ) * v.sampleRate))
		w := twoPi64 * f / v.sampleRate
		v.formantB[i] = float32(2 * r * detmath.Cos(w))
		v.formantC[i] = float32(-r * r)
		sinW := detmath.Sin(w)
		if sinW < 0.02 {
			sinW = 0.02
		} else if sinW < 0 {
			sinW = -sinW
		}
		// Peak-normalised for numerator (1-z^-2): scale = 1.4*G*(1-r)/(2|sin w|)
		v.formantCoeff[i] = v.spec.FormantGain[i] * float32(1-r) * 1.4 / float32(2*sinW)
		// Bound the raw numerator gain; peak stays bounded because
		// |1-z^-2| -> 0 away from resonance proportionally.
		if v.formantCoeff[i] > 24 {
			v.formantCoeff[i] = 24
		}
	}
}

func (v *Voice) SetSeed(seed uint32) {
	// SetSeed sets a deterministic desk/player seed: independent
	// initial phase, chiff stream and slow drift per desk.
	v.baseSeed = seed
	if v.formantScale == 0 {
		v.formantScale = 1
	}
	if seed != 0 {
		// Golden-ratio Weyl mix for well-spread drift initial phases and subtle per-desk formant variance.
		h1 := seed*0x9e3779b1 ^ 0x85ebca6b
		h2 := (seed+1)*0xc2b2ae35 ^ 0x27d4eb2f
		h3 := (seed+2)*0x9e3779b1 ^ 0x27d4eb2f
		h4 := (seed+3)*0xc2b2ae35 ^ 0x85ebca6b
		v.driftPhaseA = float64(h1&0xffff) / 65536.0
		v.driftPhaseB = float64(h2&0xffff) / 65536.0
		uFormant := (float64(h3&0xffff)/65535.0)*2.0 - 1.0
		uDrift := (float64(h4&0xffff)/65535.0)*2.0 - 1.0
		v.driftRateA = 0.43 * (1.0 + float64(0.035*uDrift))
		v.driftRateB = 0.71 * (1.0 - float64(0.035*uDrift))
		v.formantCenterScale = 1.0 + float64(0.035*uFormant)
		v.setFormantScale(v.formantCenterScale * float64(v.formantScale))
		v.rng = seed ^ 0xa5a55a5a
		if v.rng == 0 {
			v.rng = 1
		}
	} else {
		v.driftPhaseA = 0
		v.driftPhaseB = 0
		v.driftRateA = 0.43
		v.driftRateB = 0.71
		v.formantCenterScale = 1.0
		v.setFormantScale(v.formantCenterScale * float64(v.formantScale))
		v.rng = 0x12345678
	}
}

// SetTimbreVariation sets per-desk timbre scales, clamped:
// formantScale 0.85..1.15, bellScale 0.82..1.20, attackScale 0.75..1.35.
// Zero-alloc: recomputes only the formant poles.
func (v *Voice) SetTimbreVariation(formantScale, bellScale, attackScale float32) {
	v.formantScale = clamp(formantScale, 0.85, 1.15)
	v.bellScale = clamp(bellScale, 0.82, 1.20)
	v.attackScale = clamp(attackScale, 0.75, 1.35)
	if v.formantCenterScale == 0 {
		v.formantCenterScale = 1.0
	}
	v.setFormantScale(v.formantCenterScale * float64(v.formantScale))
}

// recomputeReleaseDecays refreshes the natural-release decays from
// releaseScale: the base tau is differentiated by profile
// (trumpet 56 ms .. tuba 98 ms, stratified trumpet < mellophone <
// sousaphone < trombone < french horn < tuba) and multiplied by
// the scale; edge/press decays keep their 20/48 and 26/48 ratios
// to the base, except the trumpet whose 28/48 and 34/48 ratios
// stay warm enough that a top-note (G5) release keeps its
// H1+H2 melodic identity through the final 200 ms instead of
// collapsing while lower notes linger. Cutoff decays stay tight
// and are never scaled here.
func (v *Voice) recomputeReleaseDecays() {
	scale := float64(v.releaseScale)
	if scale <= 0 {
		scale = 1
		v.releaseScale = 1
	}
	if v.sampleRate <= 0 {
		v.sampleRate = 48000
	}
	baseTau := 0.048
	edgeRatio := 20.0 / 48.0
	pressRatio := 26.0 / 48.0
	switch v.profile {
	case ProfileTrumpet:
		baseTau = 0.056
		edgeRatio = 28.0 / 48.0
		pressRatio = 34.0 / 48.0
	case ProfileMellophone:
		baseTau = 0.060
	case ProfileTrombone:
		baseTau = 0.068
	case ProfileSousaphone:
		baseTau = 0.064
	case ProfileFrenchHorn:
		baseTau = 0.080
	case ProfileTuba:
		baseTau = 0.098
	}
	v.releaseDecay = float32(detmath.Exp2(-1 / ((baseTau * scale) * v.sampleRate)))
	v.releaseEdgeDecay = float32(detmath.Exp2(-1 / (((baseTau * edgeRatio) * scale) * v.sampleRate)))
	v.releasePressDecay = float32(detmath.Exp2(-1 / (((baseTau * pressRatio) * scale) * v.sampleRate)))
}

// SetSlurProfile sets the per-player slur/tongue profile: speedScale
// 0.60..1.55 (Join glide tau), lockScale 0.50..1.60 (lip-lock depth on
// Join), chiffScale 0.60..1.50 (tongue chiff gain). Preserved across
// Reset/BeginPhrase. Zero-alloc.
func (v *Voice) SetSlurProfile(speedScale, lockScale, chiffScale float32) {
	v.slurSpeedScale = clamp(speedScale, 0.60, 1.55)
	v.lipLockScale = clamp(lockScale, 0.50, 1.60)
	v.chiffDeskScale = clamp(chiffScale, 0.60, 1.50)
}

// SetSlurArc sets the per-chair harmonic-slot slur arc: holdMS
// 0..24 (pre-glide hold), catchBias -1..1 (upward lip-lock bias),
// bloomDelayMS 0..95 (post-landing breath bloom delay). All zero
// restores the immediate solo glide. Preserved across Reset/NoteOn.
// Zero-alloc.
func (v *Voice) SetSlurArc(holdMS, catchBias, bloomDelayMS float32) {
	if holdMS != holdMS { // NaN guard
		holdMS = 0
	}
	if catchBias != catchBias { // NaN guard
		catchBias = 0
	}
	if bloomDelayMS != bloomDelayMS { // NaN guard
		bloomDelayMS = 0
	}
	v.slurHoldMS = clamp(holdMS, 0, 24)
	v.slurCatchBias = clamp(catchBias, -1.0, 1.0)
	v.slurBloomDelayMS = clamp(bloomDelayMS, 0, 95)
}

// slurSpeedScaleOr1 returns the player slur-speed scale, treating a
// zero value (zero Voice) as the neutral 1.
func (v *Voice) slurSpeedScaleOr1() float32 {
	if v.slurSpeedScale <= 0 {
		return 1
	}
	return v.slurSpeedScale
}

// lipLockScaleOr1 returns the player lip-lock scale, treating a zero
// value as the neutral 1.
func (v *Voice) lipLockScaleOr1() float32 {
	if v.lipLockScale <= 0 {
		return 1
	}
	return v.lipLockScale
}

// chiffDeskScaleOr1 returns the per-desk chiff scale, treating a zero
// value as the neutral 1.
func (v *Voice) chiffDeskScaleOr1() float32 {
	if v.chiffDeskScale <= 0 {
		return 1
	}
	return v.chiffDeskScale
}

// SetReleaseScale sets the natural-release time-constant scale,
// clamped to [0.72, 1.35]. Preserved across Reset/BeginPhrase.
// Zero-alloc: recomputes only the three natural release decays.
func (v *Voice) SetReleaseScale(scale float32) {
	v.releaseScale = clamp(scale, 0.72, 1.35)
	v.recomputeReleaseDecays()
}

// ReleaseScale returns the current natural-release scale.
func (v *Voice) ReleaseScale() float32 {
	if v.releaseScale == 0 {
		return 1
	}
	return v.releaseScale
}

// SetDetuneCents sets the fixed per-desk tuning offset in cents (-100..+100).
func (v *Voice) SetDetuneCents(cents float32) {
	v.detuneCents = clamp(cents, -100, 100)
}

// DetuneCents returns the fixed per-desk tuning offset in cents.
func (v *Voice) DetuneCents() float32 { return v.detuneCents }

// SetPitchBendCents sets an expressive pitch bend in cents (clamped to
// ±2400 cents) for rips, falls and scoops.
func (v *Voice) SetPitchBendCents(cents float32) {
	v.pitchBendCents = clamp(cents, -2400, 2400)
}

// PitchBendCents returns the requested pitch bend in cents.
func (v *Voice) PitchBendCents() float32 { return v.pitchBendCents }

// SetVibrato configures delayed sinusoidal vibrato for sustained notes.
// depthCents is peak deviation (0..100 cents), rateHz is modulation rate
// (0.5..12 Hz), and delayMS is the onset delay (0..2000 ms).
func (v *Voice) SetVibrato(depthCents, rateHz, delayMS float32) {
	v.vibDepth = clamp(depthCents, 0, 100)
	if rateHz <= 0 {
		rateHz = 5.0
	}
	v.vibRateHz = clamp(rateHz, 0.5, 12)
	v.vibDelayMS = clamp(delayMS, 0, 2000)
}

// SetDynamic sets a named dynamic: it sets both the blowing pressure
// and the gain target. A later SetPressure overrides pressure only.
func (v *Voice) SetDynamic(level DynamicLevel) {
	if level >= DynamicCount {
		level = DynamicFF
	}
	v.dynamic = level
	v.pressure = level.Pressure()
}

// SetDynamicLagMS sets the dynamic-gain lag in milliseconds, clamped
// to 15..220 ms (default 35 ms). Zero-alloc: recomputes only the
// one-pole alpha for dynGainSmooth. Cold NoteOn snaps the smoothed
// gain to target; sustained dynamic changes swell over this lag.
func (v *Voice) SetDynamicLagMS(ms float32) {
	if ms != ms { // NaN guard
		ms = 35
	}
	ms = clamp(ms, 15, 220)
	v.dynLagMS = ms
	sr := v.sampleRate
	if sr <= 0 {
		sr = 48000
	}
	v.dynGainAlpha = float32(1 - detmath.Exp(-1/(float64(ms)*0.001*sr)))
}

// DynamicLagMS returns the current dynamic-gain lag in milliseconds.
func (v *Voice) DynamicLagMS() float32 {
	if v.dynLagMS == 0 {
		return 35
	}
	return v.dynLagMS
}

// SetControlLagMS sets the per-desk control smoothing lag in
// milliseconds, clamped to 10..120 ms (default 18 ms). Zero-alloc:
// recomputes only the one-pole control alpha. Preserved across Reset.
func (v *Voice) SetControlLagMS(ms float32) {
	if ms != ms { // NaN guard
		ms = 18
	}
	ms = clamp(ms, 10, 120)
	v.controlLagMS = ms
	sr := v.sampleRate
	if sr <= 0 {
		sr = 48000
	}
	v.controlAlpha = float32(1 - detmath.Exp(-1/(float64(ms)*0.001*sr)))
}

// ControlLagMS returns the current control smoothing lag in ms.
func (v *Voice) ControlLagMS() float32 {
	if v.controlLagMS <= 0 {
		return 18
	}
	return v.controlLagMS
}

// SetAttackBloom sets the initial attack bloom, clamped to
// [0.01, 0.24] (default 0.055). Zero-alloc; preserved across Reset.
func (v *Voice) SetAttackBloom(bloom float32) {
	if bloom != bloom { // NaN guard
		bloom = 0.055
	}
	v.atkBloomInit = clamp(bloom, 0.01, 0.24)
}

// AttackBloom returns the current initial attack bloom.
func (v *Voice) AttackBloom() float32 {
	if v.atkBloomInit <= 0 {
		return 0.055
	}
	return v.atkBloomInit
}

// SetPhraseAttackScale sets the per-phrase attack-time scale,
// clamped to [0.72, 1.45] (default 1). Zero-alloc; preserved across Reset.
func (v *Voice) SetPhraseAttackScale(mul float32) {
	if mul != mul { // NaN guard
		mul = 1.0
	}
	v.phraseAttackMul = clamp(mul, 0.72, 1.45)
}

// PhraseAttackScale returns the current phrase attack scale.
func (v *Voice) PhraseAttackScale() float32 {
	if v.phraseAttackMul <= 0 {
		return 1
	}
	return v.phraseAttackMul
}

// SetPressure sets blowing pressure 0..1 (clamped). Pressure drives
// lip stiffness load and nonlinear steepening, hence brightness.
func (v *Voice) SetPressure(p float32) { v.pressure = clamp01(p) }

// Pressure returns the current blowing pressure.
func (v *Voice) Pressure() float32 { return v.pressure }

// SetEdge sets the requested edge opening 0..1 (clamped). The edge
// actually applied at any moment is edgeEnv, which opens over
// EdgeRiseMS after note-on; edge moves spectrum, not output RMS gain.
func (v *Voice) SetEdge(edge float32) { v.edge = clamp01(edge) }

// Edge returns the requested edge opening.
func (v *Voice) Edge() float32 { return v.edge }

// SetEdgeRiseMS sets the edge-opening time, clamped to 25..90 ms. It
// does not change the amplitude envelope or output gain.
func (v *Voice) SetEdgeRiseMS(ms float32) { v.edgeRiseMS = clamp(ms, 25, 90) }

// EdgeRiseMS returns the current edge-opening time in milliseconds.
func (v *Voice) EdgeRiseMS() float32 { return v.edgeRiseMS }

// EdgeEnvelope returns the current smoothed edge opening (0..1).
func (v *Voice) EdgeEnvelope() float32 { return v.edgeEnv }

func (v *Voice) nextRand() float32 {
	if v.rng == 0 {
		v.rng = 0x12345678
	}
	v.rng ^= v.rng << 13
	v.rng ^= v.rng >> 17
	v.rng ^= v.rng << 5
	// Map to [-1, +1]
	return float32(float32(int32(v.rng)) * (1.0 / 2147483648.0))
}

// updateLipCoeffs precomputes bilinear coefficients for a lip
// resonance near freqHz. Called at construction and on note changes
// (never per-sample on the allocation path).
func (v *Voice) updateLipCoeffs(freqHz float64) {
	f := freqHz
	if f < 60 {
		f = 60
	} else if f > 1400 {
		f = 1400
	}
	if v.lip.Amax == 0 {
		v.lip.Amax = 1
	}
	v.lip.omega = twoPi64 * f
	v.lip.zeta = 0.08
	v.lip.gainK = v.lip.omega * v.lip.omega * 0.9
	v.lip.subDt = 0.5 / v.sampleRate
	a := v.lip.subDt / 2
	w := v.lip.omega
	c := 2 * v.lip.zeta * w
	v.lip.denom = 1 + float64(a*c) + float64(a*a*w*w)
	v.lipFlowAlpha = onePoleAlpha(f*0.5, v.sampleRate)
}

// SetLipSolver enables/disables the research physical lip solver.
// Enabling seeds the aperture deterministically from the current
// RNG stream so the solver self-starts repeatably.
func (v *Voice) SetLipSolver(enabled bool) {
	v.lipEnabled = enabled
	if enabled {
		f := v.freq
		if f <= 0 {
			f = 220
		}
		v.updateLipCoeffs(f)
		x0 := v.lipEquilibrium()
		v.lip.X = x0 + float64(float64(v.nextRand())*0.08)
		v.lip.V = 0
		v.lip.Equilibrium = x0
		v.lip.Aperture = float64(clamp(float32(v.lip.X), 0, float32(v.lip.Amax)))
		v.lip.Flow = 0
		v.lip.flowLP = 0
		v.lip.MouthPressure = float64(v.pressureSmooth) * 0.9
		v.lip.ReturnPressure = 0
	}
}

// LipSolverEnabled reports whether the lip solver is active.
func (v *Voice) LipSolverEnabled() bool { return v.lipEnabled }

// LipState returns a copy of the current lip solver state.
func (v *Voice) LipState() LipState { return v.lip }

func (v *Voice) lipEquilibrium() float64 {
	p := float64(clamp01(v.pressureSmooth))
	if !v.gate && v.ampEnv > 0.01 {
		p = float64(clamp01(v.pressureSmooth))
	}
	duty := float64(v.spec.LipClosureDuty(v.midiNote, v.pressureSmooth))
	leak := float64(v.spec.AirLeakageCoupling(v.midiNote, v.pressureSmooth))
	// x0: mostly closed at rest, opens with pressure & leakage.
	x0 := (0.15 + float64(0.55*p)) * (0.7 + float64(0.5*leak)) * (1.15 - float64(0.4*duty))
	if x0 < 0 {
		x0 = 0
	}
	if x0 > 0.85 {
		x0 = 0.85
	}
	return x0
}

// stepLip advances the lip solver by 2 bilinear substeps for one
// audio sample. dp uses current mouth and return pressures.
func (v *Voice) stepLip(dp float64) float64 {
	l := &v.lip
	if l.Amax == 0 {
		l.Amax = 1
	}
	if l.denom <= 0 {
		v.updateLipCoeffs(v.freq)
	}
	if l.subDt <= 0 {
		l.subDt = 0.5 / v.sampleRate
	}
	a := l.subDt / 2
	w2 := l.omega * l.omega
	c := 2 * l.zeta * l.omega
	x0 := l.Equilibrium
	kdp := float64(l.gainK * dp)
	for s := 0; s < 2; s++ {
		f := float64(-c*l.V) - float64(w2*(l.X-x0)) + kdp
		rhs := l.V + float64(a*f) + float64(a*(float64(-w2*(l.X-x0))-float64(w2*a*l.V)+kdp))
		vNext := rhs / l.denom
		xNext := l.X + float64(a*(l.V+vNext))
		l.X, l.V = xNext, vNext
		// Hard bounds guarantee finite state even if driven hard.
		if l.X != l.X || l.V != l.V {
			l.X, l.V = x0, 0
		}
		if l.X < -1 {
			l.X = -1
		} else if l.X > 2 {
			l.X = 2
		}
		if l.V < -4000 {
			l.V = -4000
		} else if l.V > 4000 {
			l.V = 4000
		}
	}
	ap := l.X
	if ap < 0 {
		ap = 0
	} else if ap > l.Amax {
		ap = l.Amax
	}
	l.Aperture = ap
	flow := 0.85 * ap * detmath.Pow(dpAbs(dp), 0.5)
	if dp < 0 {
		flow = -flow
	}
	l.Flow = flow
	return flow
}

func dpAbs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// tickUpdate refreshes slow coefficients (bell cutoff, bore loop
// loss + bounded phase correction, lip flow smoothing) on a fixed
// 64-frame grid so Next does no transcendentals per sample.
func (v *Voice) tickUpdate(instFreqEst float64) {
	bellHz := (float64(v.spec.BellLowpassMinHz) + float64(float64(v.prevOpenFrac)*float64(v.spec.BellLowpassHz-v.spec.BellLowpassMinHz))) * float64(v.bellScale)
	// Pitch-tracking harmonic floor: high notes keep H2/H3/H4 ring
	// instead of collapsing into a sine whistle when the bell LP
	// (indexed by opening fraction alone) falls below the harmonics.
	minBell := instFreqEst * (3.4 + float64(2.4*float64(v.prevOpenFrac)))
	// Warm non-whistle upper register: couple the bell body to the
	// enriched H2-H4 lip wave (capped below by the spec bell ceiling).
	if v.profile == ProfileTrumpet {
		if hiT := float64(v.spec.RegisterT(v.midiNote)); hiT > 0.45 {
			minBell *= 1 + float64(0.15*float64(clamp01(float32((hiT-0.45)/0.55))))
		}
	}
	if capBell := float64(v.spec.BellLowpassHz) * 1.15 * float64(v.bellScale); minBell > capBell {
		minBell = capBell
	}
	if minBell > bellHz {
		bellHz = minBell
	}
	v.bellAlphaTick = onePoleAlpha(bellHz, v.sampleRate)
	f := instFreqEst
	if f < 24 {
		f = 24
	} else if f > 0.42*v.sampleRate {
		f = 0.42 * v.sampleRate
	}
	fc := f * 6
	if fc < 800 {
		fc = 800
	} else if fc > 8000 {
		fc = 8000
	}
	v.loopAlpha = onePoleAlpha(fc, v.sampleRate)
	// One-pole LP phase lag at f0: atan(f/fc). Shorten the bore
	// read by that many samples (bounded) so loop phase at f0,
	// hence pitch, is preserved to well under 5 cents.
	lag := detmath.Atan(f/fc) / twoPi64 * (v.sampleRate / f)
	maxLag := 0.12 * v.sampleRate / f
	if lag > maxLag {
		lag = maxLag
	}
	if lag < 0 {
		lag = 0
	}
	v.loopLagSamples = lag
	v.lipFlowAlpha = onePoleAlpha(f*0.5, v.sampleRate)
	// Pitch-tracking edge shelf: keep the HF shelf cleanly above H2
	// for high notes instead of a fixed 1850 Hz corner.
	edgeHz := 2.10 * instFreqEst
	if edgeHz < 1600 {
		edgeHz = 1600
	} else if edgeHz > 4200 {
		edgeHz = 4200
	}
	v.edgeAlpha = onePoleAlpha(edgeHz, v.sampleRate)
}

func (v *Voice) clearTransient() {
	v.bore = [maxDelaySamples]float32{}
	v.borePos = 0
	v.boreLP = 0
	v.bellLPDC, v.bellLP, v.bellLP2, v.edgeLP, v.edgeLP2 = 0, 0, 0, 0, 0
	v.prevSteep, v.cuivreLP = 0, 0
	v.chiffHP, v.chiffLP = 0, 0
	v.apertureNoiseLP = 0
	v.dcPrevIn, v.dcPrevOut = 0, 0
	v.formantY = [3][2]float32{}
	v.formantInPrev1, v.formantInPrev2 = 0, 0
	v.frameTick = 0
	v.prevOpenFrac, v.prevEdgeOpen, v.prevP2, v.prevP3, v.prevLowComp = 0, 0, 0, 0, 0
	v.lip.Flow, v.lip.flowLP, v.lip.V = 0, 0, 0
	v.lip.ReturnPressure = 0
}

// BeginPhrase starts a cold phrase: transient filters/bore are
// cleared and a fresh note begins, while player desk identity
// (profile, detune, vibrato, dynamic/pressure/edge settings) is
// kept. seed, when non-zero, reseeds the desk deterministically.
func (v *Voice) BeginPhrase(midiNote int, vel float32, seed uint32) {
	if seed != 0 {
		v.SetSeed(seed)
	}
	v.clearTransient()
	v.releaseCutoff = false
	v.NoteOn(midiNote, vel)
}

// tongueDrive couples tongue/lip catch strength cleanly to the
// attack velocity and the requested blowing pressure (0..1).
func (v *Voice) tongueDrive(vel float32) float32 {
	return clamp01(float32(0.55*clamp01(vel)) + float32(0.45*clamp01(v.pressure)))
}

// lipLockInitial is the velocity/pressure-coupled initial lip-in
// pitch offset: the full authored LipLockCents at full drive,
// shallower for soft, low-pressure attacks.
func (v *Voice) lipLockInitial(vel float32) float32 {
	return v.spec.LipLockCents * (0.75 + float32(0.25*v.tongueDrive(vel)))
}

// chiffScaleFor is the velocity/pressure-coupled tongue chiff
// amplitude scale (0.70..1.20).
func (v *Voice) chiffScaleFor(vel float32) float32 {
	return 0.70 + float32(0.50*v.tongueDrive(vel))
}

func (v *Voice) chiffGainScale() float32 {
	base := float32(1)
	if v.chiffScale > 0 {
		base = v.chiffScale
	}
	mul := v.phraseAttackMul
	if mul <= 0 {
		mul = 1.0
	}
	return base * v.chiffDeskScaleOr1() * clamp(1.0/mul, 0.72, 1.38)
}

// Retongue re-articulates with a fresh tongue/chiff and lip-lock
// without tearing down bore resonance, carrier phase, formant or
// bell state, and without an amplitude click: the envelope morphs
// continuously from its current value into the fresh attack.
func (v *Voice) Retongue(vel float32) {
	if vel <= 0 {
		vel = 1
	}
	v.velocity = clamp01(vel)
	v.gate = true
	v.releaseCutoff = false
	v.chiffAge = 0
	v.chiffEnv = 0
	v.chiffScale = v.chiffScaleFor(v.velocity)
	v.lipLockCents = v.lipLockInitial(v.velocity)
	v.ampAge = 0
	v.ampStart = v.ampEnv
	bloomInit := v.atkBloomInit
	if bloomInit <= 0 {
		bloomInit = 0.055
	}
	v.atkBloomState = bloomInit
	v.edgeAge = 0
	v.edgeStart = v.edgeEnv
	v.lip.V += float64(float64(v.nextRand()) * 12) // deterministic tongue kick for solver
}

// ContinueHold re-engages a held note smoothly after a brief release
// (e.g. a step gate gap) without clearing bore/filter state or
// re-chiffing: gate and releaseCutoff are restored, velocity is
// updated, and the amplitude/edge envelopes morph continuously from
// their current values (as in Join's re-engagement path). Zero-alloc.
func (v *Voice) ContinueHold(vel float32) {
	if vel <= 0 {
		vel = 1
	}
	wasGate := v.gate
	v.velocity = clamp01(vel)
	v.gate = true
	v.releaseCutoff = false
	if !wasGate && v.ampEnv > 0 {
		v.ampAge = 0
		v.ampStart = v.ampEnv
		v.edgeAge = 0
		v.edgeStart = v.edgeEnv
	}
}

// Join is a slurred/legato pitch transition: carrier phase, bore,
// filters and envelopes are preserved (age continues), so there is
// no re-attack transient or click. cents offsets the new pitch.
func (v *Voice) Join(midiNote int, cents float32) {
	if midiNote < 0 {
		midiNote = 0
	} else if midiNote > 127 {
		midiNote = 127
	}
	wasGate := v.gate
	prevNote := v.midiNote
	v.midiNote = midiNote
	v.joinCents = clamp(cents, -2400, 2400)
	v.freq = 440 * detmath.Exp2((float64(midiNote)-69)/12.0+float64(v.joinCents)/1200.0)
	v.lipLockCents *= 0.3
	delta := midiNote - prevNote
	absDelta := delta
	if absDelta < 0 {
		absDelta = -absDelta
	}
	if wasGate && absDelta >= 1 {
		dCap := absDelta
		if dCap > 8 {
			dCap = 8
		}
		highT := float64(v.spec.RegisterT(midiNote))
		speedScale := v.slurSpeedScaleOr1()
		lockScale := v.lipLockScaleOr1()
		speedNorm := (float64(speedScale) - 0.60) / (1.55 - 0.60)
		effSpeed := 0.48 + float64(1.48*speedNorm)
		tauMS := (13.0 + float64(2.6*float64(dCap))) * (1.0 + float64(0.35*highT)) * effSpeed
		if tauMS < 9 {
			tauMS = 9
		} else if tauMS > 88 {
			tauMS = 88
		}
		v.slurAlpha = 1 - detmath.Exp(-1/(tauMS*0.001*v.sampleRate))
		// Seeded per-player variation in the lip catch (0.82..1.18).
		rnd := float32(0.82 + float32(0.36*(0.5+float32(0.5*v.nextRand()))))
		envScale := clamp(lockScale, 0.8, 1.2) * (0.90 + float32(0.20*float32(highT)))
		v.slurBreakEnv = clamp((0.10+float32(0.025*float32(absDelta)))*envScale, 0.12, 0.24)
		v.slurBloomEnv = clamp((0.06+float32(0.015*float32(absDelta)))*envScale, 0.07, 0.14)
		if v.slurHoldMS > 0 {
			v.slurHoldRem = int(float64(v.slurHoldMS) * 0.001 * v.sampleRate)
			v.slurBreathDip = 0.14 * v.slurBreakEnv
		}
		if v.slurBloomDelayMS > 0 {
			v.slurBloomDelayRem = int(float64(v.slurBloomDelayMS) * 0.001 * v.sampleRate)
			v.slurBloomPending = v.slurBloomEnv
		}
		// Soft air push (replacing the former harsh 0.40 puff) and a
		// gentle lip settle in the direction of travel.
		if v.chiffEnv < 0.14 {
			v.chiffEnv = 0.14
		}
		if delta > 0 {
			if v.slurCatchBias != 0 {
				v.lipLockCents = (float32(-(11.0+float32(5.0*float32(highT)))*(1-float32(0.55*v.slurCatchBias))) + float32(7.5*v.slurCatchBias)) * lockScale * rnd
			} else {
				v.lipLockCents = -(10.5 + float32(5.5*float32(highT))) * lockScale * rnd
			}
		} else {
			v.lipLockCents = 4.5 * lockScale * rnd
		}
	} else if absDelta == 0 {
		v.slurAlpha = v.joinAlpha
	}
	v.gate = true
	v.releaseCutoff = false
	if !wasGate && v.ampEnv > 0 {
		v.ampAge = 0
		v.ampStart = v.ampEnv
		v.edgeAge = 0
		v.edgeStart = v.edgeEnv
	}
	if v.lipEnabled {
		v.updateLipCoeffs(v.freq)
	}
	v.frameTick = 63 // force tick refresh on next sample: pitch-accurate loop correction
}

// Release begins release. cutoff=true is a conducted cutoff
// (fast decay of amplitude, edge and pressure, lip solver mouth
// pressure starved); cutoff=false is a natural release.
func (v *Voice) Release(cutoff bool) {
	v.gate = false
	v.releaseCutoff = cutoff
}

// NoteOn starts (or retriggers) the lip oscillator at a MIDI note.
// Velocity is clamped to 0..1; zero velocity plays at full velocity.
func (v *Voice) NoteOn(midiNote int, vel float32) {
	if midiNote < 0 {
		midiNote = 0
	}
	if midiNote > 127 {
		midiNote = 127
	}
	v.noteCount++
	v.midiNote = midiNote
	v.joinCents = 0
	v.freq = 440 * detmath.Exp2((float64(midiNote)-69)/12)
	v.freqSmooth = v.freq
	v.midiSmooth = float32(midiNote)
	v.slurBreakEnv, v.slurBloomEnv = 0, 0
	v.slurHoldRem, v.slurBloomDelayRem = 0, 0
	v.slurBloomPending, v.slurBreathDip = 0, 0
	bloomInit := v.atkBloomInit
	if bloomInit <= 0 {
		bloomInit = 0.055
	}
	v.atkBloomState = bloomInit
	if vel <= 0 {
		vel = 1
	}
	v.velocity = clamp01(vel)
	v.dynGainSmooth = v.dynamic.Gain() // cold NoteOn snaps dynamic gain
	v.bore = [maxDelaySamples]float32{}
	v.borePos = 0

	if v.baseSeed != 0 {
		// Independent initial phase and subtle seed-varied noise stream per take.
		mix := v.baseSeed ^ (v.noteCount * 0x9e3779b1) ^ (uint32(midiNote) * 0x85ebca6b)
		v.phase = float64(mix&0xffff) / 65536.0
		v.rng = mix | 1
		v.vibPhase = float64((mix>>16)&0xff) / 256.0
	} else {
		v.phase = 0
		v.rng = 0x12345678
		v.vibPhase = 0
	}

	v.age = 0
	v.ampAge = 0
	v.ampStart = 0
	v.edgeAge = 0
	v.edgeStart = 0
	v.chiffAge = 0
	v.releaseCutoff = false
	v.frameTick = 0
	v.boreLP = 0
	v.apertureNoiseLP = 0
	v.formantInPrev1, v.formantInPrev2 = 0, 0
	v.ampEnv = 0
	v.edgeEnv = 0
	v.openFracHold = 0
	v.lipLockCents = v.lipLockInitial(vel)
	v.chiffScale = v.chiffScaleFor(vel)
	v.chiffEnv = 0
	v.updateLipCoeffs(v.freq)
	if v.lipEnabled {
		x0 := v.lipEquilibrium()
		v.lip.X = x0 + float64(float64(v.nextRand())*0.08*float64(0.70+float32(0.30*v.tongueDrive(vel))))
		v.lip.V = 0
		v.lip.Equilibrium = x0
		v.lip.Aperture = float64(clamp(float32(v.lip.X), 0, float32(v.lip.Amax)))
		v.lip.Flow, v.lip.flowLP = 0, 0
		v.lip.MouthPressure = 0
		v.lip.ReturnPressure = 0
	}
	v.pressureSmooth = v.pressure
	v.edgeReqSmooth = v.edge
	v.pitchBendSmooth = v.pitchBendCents
	v.gate = true
}

// NoteOff begins a natural release: amplitude and edge decay to silence.
func (v *Voice) NoteOff() { v.Release(false) }

// Reset silences the voice and clears every transient filter/note state field.
// Desk properties (seed, detune, vibrato) remain intact across notes.
func (v *Voice) Reset() {
	v.phase = 0
	v.vibPhase = 0
	v.age = 0
	v.midiNote = 0
	v.freq = 0
	v.freqSmooth = 0
	v.midiSmooth = 0
	v.slurAlpha = v.joinAlpha
	v.slurBreakEnv, v.slurBloomEnv = 0, 0
	v.slurHoldRem, v.slurBloomDelayRem = 0, 0
	v.slurBloomPending, v.slurBreathDip = 0, 0
	v.atkBloomState = 0
	v.ampEnv = 0
	v.edgeEnv = 0
	v.openFracHold = 0
	v.lipLockCents = 0
	v.chiffScale = 1
	v.chiffEnv = 0
	v.gate = false
	v.releaseCutoff = false
	v.ampAge, v.edgeAge, v.chiffAge = 0, 0, 0
	v.ampStart, v.edgeStart, v.joinCents = 0, 0, 0
	v.prevOpenFrac, v.prevEdgeOpen, v.prevP2, v.prevP3, v.prevLowComp = 0, 0, 0, 0, 0
	v.loopLagSamples = 0
	v.loopAlpha = onePoleAlpha(3000, v.sampleRate)
	v.edgeAlpha = onePoleAlpha(1850, v.sampleRate)
	v.lipFlowAlpha = onePoleAlpha(300, v.sampleRate)
	v.bellAlphaTick = onePoleAlpha(float64(v.spec.BellLowpassMinHz)+float64(0.35*float64(v.spec.BellLowpassHz-v.spec.BellLowpassMinHz)), v.sampleRate)
	v.velocity = 0
	v.bore = [maxDelaySamples]float32{}
	v.borePos = 0
	v.boreLP = 0
	v.apertureNoiseLP = 0
	v.formantInPrev1, v.formantInPrev2 = 0, 0
	v.frameTick = 0
	v.lip.X, v.lip.V, v.lip.Aperture, v.lip.Flow, v.lip.flowLP = 0, 0, 0, 0, 0
	v.lip.MouthPressure, v.lip.ReturnPressure = 0, 0
	v.bellLPDC, v.bellLP, v.bellLP2, v.edgeLP, v.edgeLP2 = 0, 0, 0, 0, 0
	v.prevSteep, v.cuivreLP = 0, 0
	v.chiffHP, v.chiffLP = 0, 0
	v.dcPrevIn, v.dcPrevOut = 0, 0
	v.formantY = [3][2]float32{}
	v.dynamic = DynamicMF
	v.dynGainSmooth = DynamicMF.Gain()
	if v.dynGainAlpha <= 0 {
		lag := v.dynLagMS
		if lag == 0 {
			lag = 35
		}
		v.SetDynamicLagMS(lag)
	}
	// Preserve per-desk control lag / bloom / phrase attack scales
	// across Reset (defaults only fill a zero value).
	if v.controlLagMS <= 0 {
		v.controlLagMS = 18
	}
	if v.controlAlpha <= 0 {
		v.SetControlLagMS(v.controlLagMS)
	}
	if v.atkBloomInit <= 0 {
		v.atkBloomInit = 0.055
	}
	if v.phraseAttackMul <= 0 {
		v.phraseAttackMul = 1
	}
	v.pressure = DynamicMF.Pressure()
	v.pressureSmooth = v.pressure
	v.edge = 0.6
	v.edgeReqSmooth = 0.6
	v.edgeRiseMS = v.spec.EdgeRiseMS
	v.pitchBendCents = 0
	v.pitchBendSmooth = 0
	if v.releaseScale == 0 {
		v.releaseScale = 1
		v.recomputeReleaseDecays()
	}
	v.SetSeed(v.baseSeed)
}

// ProcessBlock renders len(buf) samples into buf. It allocates nothing.
func (v *Voice) ProcessBlock(buf []float32) {
	for i := range buf {
		buf[i] = v.Next()
	}
}

// Next renders one sample. It allocates no heap memory.
//
// Signal flow:
//  1. Crisp smoothstep fundamental amplitude envelope (dynamic & velocity) +
//     time-varying edge envelope + decaying lip-lock pitch settle & air chiff.
//  2. Fractional-delay bore reflection + asymmetric lip-reed oscillator
//     (fundamental + 2nd-harmonic lip component for strong even harmonics).
//  3. Pressure-and-edge driven DC-compensated biased tanh steepening +
//     cuivre flare derivative.
//  4. True one-pole flare highpass -> broad body/bell formant bank ->
//     dynamic 2-pole bell lowpass (opens p->ff and with edge) ->
//     energy-normalized HF edge shelf.
//  5. Amplitude envelope -> 15 Hz post-tanh DC blocker -> soft limiter.
func (v *Voice) Next() float32 {
	if !v.gate && v.ampEnv <= 0.0001 {
		return 0
	}
	alpha := v.slurAlpha
	if alpha <= 0 {
		alpha = v.joinAlpha
	}
	stepAlpha := alpha
	if v.slurHoldRem > 0 {
		stepAlpha = alpha * 0.08
		v.slurHoldRem--
	} else if v.slurHoldMS > 0 {
		stepAlpha = alpha * 1.45
	}
	if v.freqSmooth <= 0 {
		v.freqSmooth = v.freq
	} else {
		v.freqSmooth += float64(stepAlpha * (v.freq - v.freqSmooth))
	}
	if v.midiSmooth == 0 {
		v.midiSmooth = float32(v.midiNote)
	} else {
		v.midiSmooth += float32(float32(stepAlpha) * (float32(v.midiNote) - v.midiSmooth))
	}
	v.slurBreakEnv = subnormal.Flush(v.slurBreakEnv * v.slurBreakDecay)
	v.slurBloomEnv = subnormal.Flush(v.slurBloomEnv * v.slurBloomDecay)
	v.slurBreathDip = subnormal.Flush(v.slurBreathDip * v.slurBreakDecay)
	// Effective register follows the glide, so register-indexed
	// timbre never step-jumps on Join.
	effMIDI := int(v.midiSmooth + 0.5)
	hiReg := clamp01((v.midiSmooth - 67) / 14)
	// Fixed 64-frame tick grid for slow cutoff/loop updates.
	v.frameTick++
	if v.frameTick&63 == 0 {
		v.tickUpdate(v.freqSmooth)
	}

	// Smooth control targets over ~18 ms while gate is held (pitch bend over ~5 ms).
	if v.gate {
		pressTarget := v.pressure
		if v.slurBloomDelayRem > 0 {
			v.slurBloomDelayRem--
		} else if v.slurBloomPending != 0 {
			pressTarget = clamp01(pressTarget + float32(0.08*v.slurBloomPending))
			v.slurBloomPending = subnormal.Flush(v.slurBloomPending * v.slurBloomDecay)
		}
		v.pressureSmooth += float32(v.controlAlpha * (pressTarget - v.pressureSmooth))
	}
	v.edgeReqSmooth += float32(v.controlAlpha * (v.edge - v.edgeReqSmooth))
	v.pitchBendSmooth += float32(v.bendAlpha * (v.pitchBendCents - v.pitchBendSmooth))

	// Envelopes. Amplitude depends only on gate, velocity and dynamic gain
	// (not edge), so changing edgeRiseMS moves spectrum without altering RMS.
	if v.gate {
		v.age++
		v.ampAge++
		v.edgeAge++
		v.chiffAge++
		dynTarget := v.dynamic.Gain()
		if v.dynGainAlpha <= 0 {
			v.dynGainSmooth = dynTarget
		} else {
			v.dynGainSmooth += float32(v.dynGainAlpha * (dynTarget - v.dynGainSmooth))
		}
		target := v.velocity * v.dynGainSmooth * (1 - v.slurBreathDip)
		// Crisp profile attack (register-cycle scaled, quicker at f/ff).
		phraseMul := v.phraseAttackMul
		if phraseMul <= 0 {
			phraseMul = 1.0
		}
		atkMS := float64(v.spec.RegisterAttackMS(v.midiNote, v.pressureSmooth)) * float64(v.attackScale) * float64(phraseMul)
		if atkMS < 8 {
			atkMS = 8
		}
		attackSamples := atkMS * 0.001 * v.sampleRate
		atkBloom := v.atkBloomState
		v.atkBloomState *= v.atkBloomDecayMul
		if float64(v.ampAge) < attackSamples {
			u := clamp01(float32(float64(v.ampAge) / attackSamples))
			computed := target * (u * u * (3 - 2*u)) * (1 + atkBloom)
			if v.ampStart > 0 {
				v.ampEnv = float32(v.ampStart*(1-u)) + float32(computed*u)
			} else {
				v.ampEnv = computed
			}
		} else {
			v.ampEnv = target * (1 + atkBloom)
		}

		// Edge opening: smoothstep over EdgeRiseMS from edgeAge
		// (restartable by Retongue without an amplitude click).
		rise := float64(v.edgeRiseMS) * v.sampleRate / 1000
		t := clamp01(float32(float64(v.edgeAge) / rise))
		smooth := t * t * (3 - 2*t)
		computedEdge := v.edgeReqSmooth * smooth
		if v.edgeStart > 0 {
			v.edgeEnv = float32(v.edgeStart*(1-t)) + float32(computedEdge*t)
		} else {
			v.edgeEnv = computedEdge
		}
		v.prevEdgeOpen = v.edgeEnv

		// Lip-lock attack pitch transient decays into tune.
		v.lipLockCents *= v.lipLockDecayMul

		// Tongue air chiff: 2 ms rise, ~30-50 ms exponential decay to zero.
		chiffRiseEnd := int(0.002 * v.sampleRate)
		if v.chiffAge <= chiffRiseEnd {
			v.chiffEnv += v.chiffAttackRate
			if v.chiffEnv > 1 {
				v.chiffEnv = 1
			}
		} else {
			v.chiffEnv *= v.chiffDecayMul
		}
	} else {
		if v.releaseCutoff {
			v.ampEnv *= v.releaseDecayCut
			v.pressureSmooth *= v.releasePressDecayCut
			v.edgeEnv *= v.releaseEdgeDecayCut
		} else {
			v.ampEnv *= v.releaseDecay
			v.pressureSmooth *= v.releasePressDecay
			v.edgeEnv *= v.releaseEdgeDecay
		}
		v.chiffEnv *= v.chiffDecayMul
		v.lipLockCents *= v.lipLockDecayMul
		if v.ampEnv < 0.0001 {
			v.ampEnv = 0
			return 0
		}
	}

	// Organic human pitch drift + slow breath-pressure swell (only when seeded, ramped in after attack) and delayed vibrato.
	ageMS := float32(float64(v.age) * 1000 / v.sampleRate)
	driftCents := float32(0)
	breathMod := float32(1.0)
	breathDrift := float32(0)
	if v.baseSeed != 0 {
		v.driftPhaseA += v.driftRateA / v.sampleRate
		if v.driftPhaseA >= 1 {
			v.driftPhaseA -= 1
		}
		v.driftPhaseB += v.driftRateB / v.sampleRate
		if v.driftPhaseB >= 1 {
			v.driftPhaseB -= 1
		}
		driftScale := float32(1.15)
		if v.profile == ProfileSousaphone || v.profile == ProfileTuba {
			driftScale = 0.75
		}
		dA := float32(detmath.Sin(twoPi64 * v.driftPhaseA))
		dB := float32(detmath.Sin(twoPi64 * v.driftPhaseB))
		driftCents = (float32(dA*0.65) + float32(dB*0.35)) * driftScale
		breathRamp := clamp01((ageMS - 120) / 250)
		breathMod = 1.0 + float32(0.045*dA*breathRamp)
		breathDrift = (float32(dA*0.65) + float32(dB*0.35)) * breathRamp
	}
	vibCents := float32(0)
	if v.vibDepth > 0 && v.gate {
		if ageMS > v.vibDelayMS {
			ramp := clamp01((ageMS - v.vibDelayMS) / 180)
			v.vibPhase += float64(v.vibRateHz) / v.sampleRate
			if v.vibPhase >= 1 {
				v.vibPhase -= 1
			}
			vibCents = v.vibDepth * ramp * float32(detmath.Sin(twoPi64*v.vibPhase))
		}
	}

	totalCents := v.detuneCents + v.pitchBendSmooth + v.lipLockCents + driftCents + vibCents
	if v.gate && ageMS < 26 {
		totalCents += float32((1 - ageMS/26) * 7.5 * v.nextRand())
	}
	instFreq := v.freqSmooth * detmath.Exp2(float64(totalCents)/1200.0)
	if instFreq < 24 {
		instFreq = 24
	}
	if instFreq > 0.42*v.sampleRate {
		instFreq = 0.42 * v.sampleRate
	}

	// Fractional bore delay read matching instantaneous pitch, with
	// bounded phase correction for the one-pole loop loss (tick).
	periodF := v.sampleRate / instFreq
	if periodF < 2 {
		periodF = 2
	}
	if periodF > float64(maxDelaySamples-2) {
		periodF = float64(maxDelaySamples - 2)
	}
	corrPeriod := periodF - v.loopLagSamples
	if corrPeriod < 2 {
		corrPeriod = 2
	}
	dInt := int(corrPeriod)
	dFrac := float32(corrPeriod - float64(dInt))
	idx0 := (v.borePos - dInt) & maxDelayMask
	idx1 := (idx0 - 1) & maxDelayMask
	delayedRaw := float32(v.bore[idx0]*(1-dFrac)) + float32(v.bore[idx1]*dFrac)
	// One-pole loop loss in the bore reflection path.
	v.boreLP += float32(v.loopAlpha * (delayedRaw - v.boreLP))
	delayed := float32(0.70*v.boreLP) + float32(0.30*delayedRaw)

	// Asymmetric outward-striking brass lip reed:
	// fundamental + second-harmonic lip closure component ensures rich
	// even harmonics even at piano/mezzo-forte, plus bore reflection feedback.
	v.phase += instFreq / v.sampleRate
	if v.phase >= 1 {
		v.phase -= float64(int(v.phase))
	}
	theta := float64(twoPi64 * v.phase)
	duty := v.spec.LipClosureDuty(effMIDI, v.pressureSmooth)
	leak := v.spec.AirLeakageCoupling(effMIDI, v.pressureSmooth)
	hiBoost := float64(clamp01((hiReg - 0.60) * 2.2))
	// Soft-register warm brass core (v26): at low-to-moderate
	// pressure, including the soft/fading middle of F4/Bb4
	// where pressureSmooth dips toward ~0.22..0.48, the lip
	// wave otherwise reads rounded/woodwindy with H1 taking
	// ~67% of power. A modest H2/H3 floor here drops the F4
	// H1 share toward ~52-58%. The widened pressure/register
	// windows carry that warmth through the soft middle;
	// f/ff get none, so the p<mf<f<ff brightness ladder and
	// the clean F5/G5 headroom are preserved.
	softPress := float64(clamp01((v.pressureSmooth-0.11)/0.16) * clamp01((0.74-v.pressureSmooth)/0.20))
	softReg := 1 - float64(clamp01((hiReg-0.38)/0.44))
	softCore := float64(softPress * softReg)
	// v27 mid-register Bb4 core: gentle F-window warmth centered around MIDI 70,
	// inactive below MF (leaving V26 P/MF H1 shares untouched), zero at D5 and FF.
	midPress := float64(clamp01((v.pressureSmooth-0.54)/0.16) * clamp01((0.92-v.pressureSmooth)/0.16))
	midReg := float64(clamp01((hiReg-0.06)/0.12) * (1 - clamp01((hiReg-0.28)/0.16)))
	midCore := float64(midPress * midReg)
	coreKeep := clamp01(float32(softCore + midCore))
	h2HiBoost := (1 + float64(0.16*float64(hiReg)) + float64(0.44*hiBoost)) * (1 + float64(0.44*softCore)) * (1 + float64(0.22*midCore))
	h3HiScale := (1 + float64(0.02*float64(hiReg)) + float64(0.58*hiBoost)) * (1 + float64(0.52*softCore)) * (1 + float64(0.34*midCore))
	h4Scale := 0.145 * (1 - float64(0.16*float64(hiReg))) * (1 + float64(0.30*hiBoost)) * (1 + float64(0.28*softCore)) * (1 + float64(0.10*midCore))
	h5Scale := 0.022 * (1 - float64(0.72*float64(hiReg)))
	lipWave := detmath.Sin(theta) + float64((0.58*float64(0.84+float32(0.36*duty))*h2HiBoost)*detmath.Sin(float64(2*theta)-0.22)) + float64((0.38*h3HiScale)*detmath.Sin(float64(3*theta)-0.50)) + float64(h4Scale*detmath.Sin(float64(4*theta)-0.75)) + float64(h5Scale*detmath.Sin(float64(5*theta)-1.0))
	lipCarrier := float32(float32(lipWave) * v.spec.LipStiffness)
	// Small colored aperture-gated noise injected before bore write:
	// gated by lip opening (1-duty) and leakage, so a closed lip
	// stays clean and a leaky pedal register breathes.
	apertureNoise := float32(0)
	if v.gate {
		openGate := clamp01((0.5 + float32(0.5*float32(detmath.Sin(theta-1.0)))) * (1.25 - duty) * (0.5 + leak))
		n := v.nextRand()
		v.apertureNoiseLP += float32(v.apertureAlpha * (n - v.apertureNoiseLP))
		apertureNoise = v.apertureNoiseLP * openGate * leak * v.pressureSmooth * 0.07
	}
	var lip float32
	if v.lipEnabled {
		mouthTarget := float64(v.pressureSmooth) * 1.1
		if v.gate {
			mouthTarget *= float64(clamp01(v.ampEnv * 2.4))
		} else if v.releaseCutoff {
			mouthTarget *= 0.15
		} else {
			mouthTarget *= float64(clamp01(v.ampEnv * 2.4))
		}
		v.lip.MouthPressure += float64(float64(v.controlAlpha) * (mouthTarget - v.lip.MouthPressure))
		v.lip.ReturnPressure = float64(delayed) * float64(v.spec.BoreFeedback) * 0.7
		v.lip.Equilibrium = v.lipEquilibrium()
		dp := v.lip.MouthPressure - v.lip.ReturnPressure
		flow := v.stepLip(dp)
		v.lip.flowLP += float64(float64(v.lipFlowAlpha) * (flow - v.lip.flowLP))
		flowAC := float32(flow - v.lip.flowLP)
		lip = float32(flowAC*1.35) + float32(lipCarrier*0.30) + float32(delayed*v.spec.BoreFeedback) + apertureNoise
	} else {
		lip = lipCarrier + float32(delayed*v.spec.BoreFeedback) + apertureNoise
	}
	v.bore[v.borePos] = lip * 0.72
	v.borePos = (v.borePos + 1) & maxDelayMask

	// Brilliance: pressure plus evolving edge above the profile threshold.
	brilliance := clamp01(float32(v.pressureSmooth*0.56) + float32(v.edgeEnv*0.68))
	threshold := v.spec.BrillianceEdgeThreshold
	edgeOpen := float32(0)
	if brilliance > threshold {
		edgeOpen = clamp01((brilliance - threshold) / (1 - threshold))
	}
	if ceil := v.spec.EdgeCeiling(effMIDI); edgeOpen > ceil {
		edgeOpen = ceil
	}
	edgeOpen *= 1 - float32(0.55*v.slurBreakEnv)
	v.prevEdgeOpen = edgeOpen

	// DC-compensated asymmetric shock-wave steepening:
	// Warm drive at piano preserves H2/H3/H4 brass harmonics (never flute-like) and
	// guarantees strictly monotonic p < mf < f < ff loudness on every horn, while
	// the flare branch feeds a warm, buzz-free cuivré shine at f/ff.
	invStiff := float32(1.0) / v.spec.LipStiffness
	bias := 0.22 + float32(0.20*v.pressureSmooth)
	biasTanh := detmath.Tanh(float64(bias))
	p2 := v.pressureSmooth * v.pressureSmooth
	p3 := p2 * v.pressureSmooth
	bodyDrive := (0.84 + float32(v.pressureSmooth*0.95)) * invStiff * (1 + float32(0.06*breathDrift)) * (1 - float32(0.12*hiReg*(1-float32(0.60*coreKeep)))) * float32(1+float64(0.06*softCore))
	steep := float32(detmath.Tanh(float64(float32(lip*bodyDrive)+bias)) - biasTanh)
	steep += float32(lip * 0.14 * v.pressureSmooth)

	pitchComp := float32(360.0 / instFreq)
	if pitchComp < 1.02 {
		pitchComp = 1.02
	} else if pitchComp > 4.6 {
		pitchComp = 4.6
	}
	lowComp := pitchComp - 1.35
	if lowComp < 0 {
		lowComp = 0
	} else if lowComp > 2.0 {
		lowComp = 2.0
	}
	flareDrive := (0.65 + float32(v.pressureSmooth*1.05) + float32(p2*2.80) + float32(p3*3.40) + float32(edgeOpen*3.20)) * invStiff * (1 + float32(p3*lowComp*1.65)) * (1 + float32(0.14*breathDrift))
	flareDrive *= 1 - float32(0.22*hiReg*(1-float32(0.50*coreKeep)))
	// The low-register boost drives both the steepener and the edge
	// shelf. On the long marching horns that can make a quiet low note
	// buzz as hard as an accent. Let the bore carry the note until the
	// player leans into it, then open the bell over the last quarter
	// of the pressure range. Follow continuous pitch through slurs.
	body := float32(0)
	if v.profile == ProfileSousaphone || v.profile == ProfileTrombone {
		open := clamp01((v.pressureSmooth - 0.75) * 4)
		body = clamp01((63-v.midiSmooth)/17) * (0.86 - float32(0.57*open))
		if v.profile == ProfileTrombone {
			body *= 0.68
		}
		flareDrive *= 1 - float32(0.46*body)
	}
	// Bounded flare: absolute drive capped by register cap (6..10 scaled).
	if driveCap := v.spec.FlareDriveCap(effMIDI) * 16; flareDrive > driveCap {
		flareDrive = driveCap
	}
	v.prevP2, v.prevP3, v.prevLowComp = p2, p3, lowComp
	flare := float32(detmath.Tanh(float64(float32(lip*flareDrive)+bias)) - biasTanh)
	cuspDrive := (float32(p2*0.30) + float32(p3*1.15) + float32(edgeOpen*0.72)) * (1 - float32(0.22*v.spec.Lowness(effMIDI))) * (1 - float32(0.50*hiReg*(1-float32(0.65*coreKeep))))
	if cuspDrive > 0.005 {
		flare += float32(cuspDrive * (float32(flare*flare) - 0.35) * 0.46)
	}
	dSteep := flare - v.prevSteep
	v.prevSteep = flare

	// Band-limited tongue air chiff transient plus quiet continuous breath air floor.
	chiff := float32(0)
	airLevel := float32(v.chiffEnv * v.spec.ChiffGain * v.chiffGainScale())
	if v.gate {
		airLevel += float32(0.015 * (0.4 + float32(0.6*v.pressureSmooth)))
	}
	airLevel *= 0.85 + float32(0.30*leak)
	chiffBonus := float32(clamp01(1-ageMS/22.0) * 0.35)
	airLevel *= 1 + chiffBonus
	if airLevel > 0.001 {
		n := v.nextRand()
		v.chiffLP += float32(v.chiffLPAlpha * (n - v.chiffLP))
		v.chiffHP += float32(v.chiffHPAlpha * (v.chiffLP - v.chiffHP))
		chiffHP := v.chiffLP - v.chiffHP
		chiff = chiffHP * airLevel * (0.45 + float32(0.55*v.velocity))
	}
	excited := steep + chiff

	// True one-pole flare highpass (removes sub-brass DC cleanly).
	v.bellLPDC += float32(v.bellHPAlpha * (excited - v.bellLPDC))
	hp := excited - v.bellLPDC

	// Peak-normalised 2-pole resonators, numerator (1 - z^-2):
	// input difference hp - hp[n-2] (zero at DC, bounded peak).
	inDiff := hp - v.formantInPrev2
	v.formantInPrev2 = v.formantInPrev1
	v.formantInPrev1 = hp
	formants := float32(0)
	for i := 0; i < 3; i++ {
		gs := v.spec.FormantGainScaleFor(i, effMIDI)
		y := float32(inDiff*v.formantCoeff[i]*gs) + float32(v.formantB[i]*v.formantY[i][0]) + float32(v.formantC[i]*v.formantY[i][1])
		v.formantY[i][1] = v.formantY[i][0]
		v.formantY[i][0] = y
		formants += y
	}

	// Additive HF edge shelf fed by the saturated flare branch above threshold:
	// preserves monotonic fundamental body loudness while delivering warm brass presence.
	// Scaling low-stiffness bore gain keeps sousaphone RMS matched with upper brass.
	bodyScale := float32(0.42) + float32(float32(0.34)*(v.spec.LipStiffness/1.22))
	if v.profile == ProfileSousaphone {
		bodyScale = 0.42
	} else if v.profile == ProfileTuba {
		bodyScale = 0.52 // clearer singing fundamental/low formant
	}
	bodyScale *= 1 + float32(0.34*hiReg)
	flareBlend := hp + float32(flare*(float32(edgeOpen*0.85)+float32(p2*0.55)))
	v.edgeLP += float32(v.edgeAlpha * (flareBlend - v.edgeLP))
	hf1 := flareBlend - v.edgeLP
	v.edgeLP2 += float32(v.edgeAlpha * (hf1 - v.edgeLP2))
	hf := hf1 - v.edgeLP2
	edgeGain := float32(edgeOpen*1.92) + float32(p2*0.85)
	edgeGain *= 1 - float32(0.26*hiReg)
	bodyScale *= 1 + float32(0.50*body)
	edgeGain *= 1 - float32(0.73*body)
	// Separate direct low path: at pedal pitches the direct hp path
	// is boosted while formants are register-scaled down, so F1 at
	// MIDI 29/34 never overloads through the lowest formant.
	directScale := float32(1) + float32(0.12*v.spec.Lowness(effMIDI))
	core := float32((float32(hp*directScale) + float32(formants*(0.26*(1-float32(0.22*hiReg*(1-float32(0.60*coreKeep))))))) * bodyScale)
	shelved := core + float32(hf*edgeGain)

	// Dynamic bell lowpass + gentle anti-aliasing ceiling above BellLowpassHz.
	var openFrac float32
	if v.gate {
		openFrac = clamp01(0.05 + float32(0.52*v.pressureSmooth) + float32(0.43*edgeOpen) + float32(0.035*breathDrift))
		v.openFracHold = openFrac
	} else {
		openFrac = v.openFracHold
	}
	v.prevOpenFrac = openFrac
	v.bellLP += float32(v.bellAlphaTick * (shelved - v.bellLP))

	// On-axis brass cuivré wavefront steepening + warm flare shine,
	// shaped through the bell radiation ceiling (v.bellLP2) so no
	// unfiltered >8 kHz glare leaks past the bell.
	v.cuivreLP += float32(v.cuivreAlpha * (dSteep - v.cuivreLP))
	// Bounded low-register flare terms: p^3*lowComp^2 boosts capped
	// to FlareDriveCap (6..10) instead of the former unbounded ~24x.
	flareCap := v.spec.FlareDriveCap(effMIDI)
	lowTermCuivre := p3 * lowComp * lowComp * 6.0
	if lowTermCuivre > flareCap {
		lowTermCuivre = flareCap
	}
	hiDiffNorm := float32(1)
	if instFreq > 520 {
		hiDiffNorm = float32(520 / instFreq)
	}
	cuivreAmt := (float32((float32(edgeOpen*1.55)+float32(p2*0.65)+float32(p3*1.25))*1.75) + lowTermCuivre) * (1 - float32(0.26*hiReg)) * hiDiffNorm
	cuivreScale := float32(0.55) + float32(0.45*(v.spec.BellLowpassHz/6400.0))
	lowTermEdge := p3 * lowComp * lowComp * 2.2
	if lowTermEdge > flareCap {
		lowTermEdge = flareCap
	}
	flareEdgeAmt := (float32(edgeOpen*0.60) + float32(p2*0.24) + lowTermEdge) * cuivreScale
	flareEdgeAmt *= 1 - float32(0.30*hiReg)
	shine := 1 - float32(0.78*body)
	cuivreAmt *= shine
	flareEdgeAmt *= shine
	preCeil := v.bellLP + float32(v.cuivreLP*cuivreAmt*cuivreScale*pitchComp) + float32(hf*flareEdgeAmt)
	v.bellLP2 += float32(v.ceilAlpha * (preCeil - v.bellLP2))
	sig := v.bellLP2

	// Amplitude envelope (with seeded organic breath motion) -> soft limiter -> 15 Hz DC blocker.
	// Keeping the drive within the soft-knee region preserves clean p < mf < f < ff
	// RMS headroom and prevents HF transient peak compression at ff.
	effAmp := v.ampEnv
	if v.slurBreakEnv > 0 || v.slurBloomEnv > 0 {
		slurGain := float32(1) - v.slurBreakEnv + float32(v.slurBloomEnv*(1-clamp01(v.slurBreakEnv*3)))
		effAmp *= slurGain
	}
	x := float64(sig * effAmp * breathMod * 0.16)
	limited := float64(0.90 * detmath.Tanh(x))
	dcOut64 := limited - v.dcPrevIn + float64(v.dcR*v.dcPrevOut)
	v.dcPrevIn = limited
	v.dcPrevOut = dcOut64
	dcOut := float32(dcOut64)

	if dcOut > 0.989 {
		dcOut = 0.989
	} else if dcOut < -0.989 {
		dcOut = -0.989
	}
	return dcOut
}
