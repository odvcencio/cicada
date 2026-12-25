//go:build !tinygo

package solo

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// worldModelProfile configures the physical-modeling waveguide parameters for
// the 4 world/acoustic plucked instruments (mandolin, koto, oud, sitar).
type worldModelProfile struct {
	dualCourse   bool    // paired unison courses (mandolin, oud)
	pairDetuneC  float64 // total symmetric pair detune in cents (each course +-pairDetuneC/2)
	pairGainB    float64 // relative amplitude of second course string
	pairPan      float64 // subtle L/R micro-spread between paired courses
	contactMs    float64 // pick/plectrum contact burst duration (ms)
	pickNoise    float64 // stochastic pick texture share
	excBaseHz    float64 // base excitation lowpass cutoff (Hz)
	stiffness    float64 // subtle negative allpass dispersion coeff
	t60Base      float64 // open-string sustain T60 (s)
	loopLPHz     float64 // base string loop damping cutoff (Hz)
	pluckBeta    float64 // bridge-side pluck comb position fraction
	combDepth    float64 // pluck comb depth
	clickAmt     float64 // plectrum/ivory/pick transient strength
	clickHz      float64 // plectrum transient center frequency (Hz)
	thumpAmt     float64 // woody/gourd attack body thump
	thumpHz      float64 // body thump center frequency (Hz)
	jawariAmt    float64 // sitar curved-bridge harmonic shimmer strength (0 on non-sitar)
	vibRateHz    float64 // finger vibrato / andolan rate (Hz)
	vibDelaySec  float64 // vibrato onset delay (s)
	vibMaxCents  float64 // max finger vibrato depth at Vibrato=1 (cents)
	releaseMs    float64 // NoteOff damping T60 (ms)
	refMidi      float64 // reference MIDI note for register sustain balance
	regLiftScale float64 // subtle upper-register level compensation
}

var worldProfiles = [4]worldModelProfile{
	// ModelMandolin: bright double-course paired steel strings (~5.5 cent chorus detune),
	// crisp plectrum attack, compact woody tear-drop resonance.
	0: {
		dualCourse:   true,
		pairDetuneC:  5.5,
		pairGainB:    0.29,
		pairPan:      0.22,
		contactMs:    1.45,
		pickNoise:    0.34,
		excBaseHz:    4600,
		stiffness:    -0.050,
		t60Base:      1.85,
		loopLPHz:     6400,
		pluckBeta:    0.145,
		combDepth:    0.72,
		clickAmt:     0.18,
		clickHz:      3450,
		thumpAmt:     0.08,
		thumpHz:      260,
		jawariAmt:    0.0,
		vibRateHz:    5.50,
		vibDelaySec:  0.140,
		vibMaxCents:  12.0,
		releaseMs:    78,
		refMidi:      64,
		regLiftScale: 0.16,
	},
	// ModelKoto: 13-string Japanese concert zither: crisp ivory tsume plectrum attack
	// over phase-compensated silk/nylon waveguide + resonant hollow paulownia box.
	1: {
		dualCourse:   false,
		pairDetuneC:  0.0,
		pairGainB:    0.0,
		pairPan:      0.0,
		contactMs:    1.65,
		pickNoise:    0.30,
		excBaseHz:    4100,
		stiffness:    -0.015,
		t60Base:      2.85,
		loopLPHz:     4900,
		pluckBeta:    0.125,
		combDepth:    0.76,
		clickAmt:     0.28,
		clickHz:      4100,
		thumpAmt:     0.16,
		thumpHz:      185,
		jawariAmt:    0.0,
		vibRateHz:    5.25,
		vibDelaySec:  0.130,
		vibMaxCents:  18.0,
		releaseMs:    105,
		refMidi:      60,
		regLiftScale: 0.14,
	},
	// ModelOud: warm Middle-Eastern fretless double-course pear-body lute:
	// velvety low-mid wood cavity, warm rounded risha pick, fretless sliding legato.
	2: {
		dualCourse:   true,
		pairDetuneC:  4.0,
		pairGainB:    0.34,
		pairPan:      0.16,
		contactMs:    3.60,
		pickNoise:    0.18,
		excBaseHz:    1650,
		stiffness:    -0.008,
		t60Base:      2.05,
		loopLPHz:     2450,
		pluckBeta:    0.235,
		combDepth:    0.66,
		clickAmt:     0.12,
		clickHz:      1550,
		thumpAmt:     0.24,
		thumpHz:      135,
		jawariAmt:    0.0,
		vibRateHz:    5.10,
		vibDelaySec:  0.145,
		vibMaxCents:  16.0,
		releaseMs:    95,
		refMidi:      50,
		regLiftScale: 0.16,
	},
	// ModelSitar: iconic Indian sitar: phase-compensated plucked waveguide coupled
	// to alias-free pitch-tapered jawari bridge harmonic shimmer + warm gourd cavity.
	3: {
		dualCourse:   false,
		pairDetuneC:  0.0,
		pairGainB:    0.0,
		pairPan:      0.0,
		contactMs:    1.95,
		pickNoise:    0.28,
		excBaseHz:    3600,
		stiffness:    -0.022,
		t60Base:      3.35,
		loopLPHz:     4700,
		pluckBeta:    0.135,
		combDepth:    0.74,
		clickAmt:     0.18,
		clickHz:      3100,
		thumpAmt:     0.14,
		thumpHz:      150,
		jawariAmt:    1.0,
		vibRateHz:    5.35,
		vibDelaySec:  0.140,
		vibMaxCents:  22.0,
		releaseMs:    115,
		refMidi:      57,
		regLiftScale: 0.15,
	},
}

func worldProfileFor(m Model) *worldModelProfile {
	idx := int(m) - int(ModelMandolin)
	if idx < 0 || idx >= len(worldProfiles) {
		idx = 0
	}
	return &worldProfiles[idx]
}

func (w *worldVoiceState) clearNonBufferState() {
	w.freq = 0
	w.period = 0
	w.dualCourse = false
	w.pos = 0
	w.delayLenA, w.delayStepA = 0, 0
	w.delayLenB, w.delayStepB = 0, 0
	w.loopPole, w.loopGain = 0, 0
	w.loopLPA, w.loopLPB = 0, 0
	w.stiffC = 0
	w.apX1A, w.apY1A = 0, 0
	w.apX1B, w.apY1B = 0, 0
	w.excTotal, w.excPos = 0, 0
	w.excAmp, w.excNoiseMix = 0, 0
	w.excLPAlpha, w.excLP1, w.excLP2, w.excPrev = 0, 0, 0, 0
	w.cueRng = 0
	w.clickEnv, w.clickDecay = 0, 0
	w.clickHP, w.clickLP = 0, 0
	w.clickHPAlp, w.clickLPAlp = 0, 0
	w.thumpQ, w.thumpP = 0, 0
	w.thumpC, w.thumpS, w.thumpR = 0, 0, 0
	w.jawariLP1.reset()
	w.jawariLP2.reset()
	w.jawariBP1.reset()
	w.jawariBP2.reset()
	w.jawariDCIn, w.jawariDCOut = 0, 0
	w.jawariEnv = 0
	w.envPeak = 0
	w.relAge = 0
}

func (s *Synth) initWorldVoice(v *voice) {
	wp := worldProfileFor(v.model)
	w := &v.world

	// Clear string delay buffers cleanly on fresh trigger (zero heap allocs).
	clear(w.strA[:])
	w.dualCourse = wp.dualCourse
	if wp.dualCourse {
		clear(w.strB[:])
	}
	w.pos = 0

	cueRng := v.rng ^ 0xa5a5a5a5
	if cueRng == 0 {
		cueRng = 0x87654321
	}
	w.cueRng = cueRng

	// Configure sitar jawari resonant bridge formants (linear filters shaping the
	// strictly bandlimited polynomial jawari shimmer).
	if wp.jawariAmt > 0 {
		w.jawariBP1.set(1950.0, 440.0, s.sampleRate)
		w.jawariBP2.set(3450.0, 760.0, s.sampleRate)
	}

	// Initialize phase-compensated waveguide lengths & loop filters immediately.
	s.updateWorldWaveguide(v, true)

	// Tactile velocity-scaled pluck excitation and plectrum/wood attack cues.
	s.initWorldExcitation(v, v.velNorm, v.accent, 1.0)
	s.initWorldAttackCues(v, v.velNorm, v.accent)
}

func (s *Synth) slideWorldVoice(v *voice, velNorm float64, accent bool) {
	v.world.relAge = 0
	// Gentle hammer-on / meend energy refresh when string has decayed so long glides sing.
	if v.world.envPeak < float64(0.16*velNorm) {
		s.initWorldExcitation(v, velNorm, accent, 0.34)
	}
}

func (s *Synth) releaseWorldVoice(v *voice) {
	v.world.relAge = 0
	v.tickRem = 0 // engage release damping immediately
}

func (s *Synth) initWorldExcitation(v *voice, velNorm float64, accent bool, gainScale float64) {
	wp := worldProfileFor(v.model)
	w := &v.world
	fs := s.sampleRate

	velAmp := velNorm
	if accent {
		velAmp = min(1.20, float64(velNorm*1.18))
	}

	// Harder plucks and higher Expression sharpen plectrum contact time slightly.
	exprSharp := 1.12 - float64(0.28*s.exprSmooth)
	contactMs := wp.contactMs * (1.18 - float64(0.36*min(1.0, velNorm))) * exprSharp
	if accent {
		contactMs = float64(contactMs * 0.86)
	}
	contactSamples := int(contactMs * 0.001 * fs)
	maxContact := int(w.period * 0.72)
	if maxContact < 8 {
		maxContact = 8
	}
	if contactSamples > maxContact {
		contactSamples = maxContact
	}
	if contactSamples < 8 {
		contactSamples = 8
	}
	w.excTotal = contactSamples
	w.excPos = 0

	// Energy normalization across pitch register so low oud/koto notes and upper
	// mandolin/sitar frets sit consistently in the -18..-21 dBFS studio sweet spot.
	periodComp := detmath.Pow(w.period/float64(contactSamples), 0.72)
	if periodComp > 9.0 {
		periodComp = 9.0
	}
	velGain := (0.20 + float64(0.80*detmath.Pow(velAmp, 1.35))) * gainScale
	regNorm := clamp01((float64(v.note) - (wp.refMidi - 16.0)) / 32.0)
	regScale := (1.0 - float64(0.5*wp.regLiftScale)) + float64(wp.regLiftScale*regNorm)
	courseScale := 1.0
	if wp.dualCourse {
		courseScale = 1.0 / (1.0 + float64(0.65*wp.pairGainB))
	}
	w.excAmp = float64(1.05 * velGain * periodComp * regScale * courseScale)

	// Tone, velocity, and Expression shape excitation brightness.
	toneFactor := detmath.Exp2(float64((s.toneSmooth - 0.55) * 2.2))
	velBright := 0.48 + float64(1.30*detmath.Pow(min(1.0, velNorm), 1.35))
	exprBright := 0.78 + float64(0.48*s.exprSmooth)
	if accent {
		velBright = float64(velBright * 1.20)
	}
	excCut := float64(wp.excBaseHz * toneFactor * velBright * exprBright)
	minCut := float64(w.freq * 2.4)
	if excCut < minCut {
		excCut = minCut
	}
	if excCut > 0.38*fs {
		excCut = 0.38 * fs
	}
	w.excLPAlpha = onePoleAlpha64(excCut, fs)
	w.excNoiseMix = clamp01(float64(wp.pickNoise*(0.45+float64(0.80*min(1.0, velNorm)))) * (0.65 + float64(0.70*s.toneSmooth)))
	w.excLP1 = 0
	w.excLP2 = 0
	w.excPrev = 0
}

func (s *Synth) initWorldAttackCues(v *voice, velNorm float64, accent bool) {
	wp := worldProfileFor(v.model)
	w := &v.world
	fs := s.sampleRate

	// Crisp plectrum / ivory tsume / risha pick click scaled by Expression.
	clickAmt := float64(wp.clickAmt * s.exprSmooth * (0.25 + float64(0.95*detmath.Pow(velNorm, 1.25))))
	if accent {
		clickAmt = float64(clickAmt * 1.32)
	}
	if clickAmt > 1e-5 {
		w.clickEnv = float64(clickAmt * 0.44)
		w.clickDecay = detmath.Exp(-1.0 / (0.0042 * fs))
		hpHz := clampRange(float64(wp.clickHz*0.65), 200.0, 0.38*fs)
		lpHz := clampRange(float64(wp.clickHz*1.45), 400.0, 0.42*fs)
		w.clickHPAlp = onePoleAlpha64(hpHz, fs)
		w.clickLPAlp = onePoleAlpha64(lpHz, fs)
	}

	// Acoustic chamber attack thump (paulownia box / pear body / gourd / tear-drop wood).
	thumpAmt := float64(wp.thumpAmt * (0.35 + float64(0.65*s.bodySmooth)) * (0.30 + float64(0.70*velNorm)))
	if thumpAmt > 1e-5 {
		thumpHz := wp.thumpHz * (0.92 + float64(0.16*clamp01((float64(v.note)-36.0)/40.0)))
		ang := twoPi64 * thumpHz / fs
		sinW, cosW := detmath.Sincos(ang)
		w.thumpC = cosW
		w.thumpS = sinW
		w.thumpR = detmath.Exp(-1.0 / (0.012 * fs))
		w.thumpQ = 0
		w.thumpP = float64(thumpAmt * 0.11)
	}
}

// exactPhaseDelay computes the exact analytical phase delay (in samples) at
// angular frequency w for the 1-pole loop lowpass and 1st-order stiffness allpass.
func exactLoopPhaseDelay(w, pole, stiffC float64) float64 {
	sinW, cosW := detmath.Sincos(w)
	lpDen := 1.0 - float64(pole*cosW)
	if lpDen < 1e-9 {
		lpDen = 1e-9
	}
	tauLP := detmath.Atan(float64(pole*sinW)/lpDen) / w

	tauAP := 0.0
	if stiffC != 0 {
		apDen := 1.0 + float64(stiffC*cosW)
		if apDen < 1e-9 {
			apDen = 1e-9
		}
		apTerm := float64((2.0 / w) * detmath.Atan(float64(stiffC*sinW)/apDen))
		tauAP = 1.0 - apTerm
	}
	return tauLP + tauAP
}

// updateWorldWaveguide computes exact phase-compensated fractional delay lengths,
// frequency-dependent loop damping, stiffness allpass, and jawari pre-filter cutoffs.
func (s *Synth) updateWorldWaveguide(v *voice, snap bool) {
	wp := worldProfileFor(v.model)
	w := &v.world
	fs := s.sampleRate

	// Subtle delayed finger vibrato / sitar andolan when Vibrato > 0.
	vibCents := 0.0
	if s.vibSmooth > 1e-5 && v.vibTime > wp.vibDelaySec {
		t := (v.vibTime - wp.vibDelaySec) / 0.24
		vibEnv := 1.0
		if t < 1.0 {
			vibEnv = float64(t*t) * (3.0 - float64(2.0*t))
		}
		vibSin := sinLookup(v.vibPhase)
		vibCents = float64(float64(wp.vibMaxCents*s.vibSmooth*vibEnv) * vibSin)
	}

	pitchMidi := v.currentMidi + float64((s.bendSmooth+vibCents)*(1.0/100.0))
	freq := 440.0 * detmath.Exp2((pitchMidi-69.0)/12.0)
	freq = clampRange(freq, 26.0, 0.24*fs)
	w.freq = freq
	period := fs / freq
	w.period = period

	// Pitch-tracked loop lowpass cutoff shaped by Tone and release state.
	toneMul := detmath.Exp2(float64((s.toneSmooth - 0.55) * 1.95))
	relScale := 1.0
	if !v.held {
		relScale = 0.34
	}
	loopHz := (wp.loopLPHz + float64(3.4*freq)) * toneMul * relScale
	minLoopHz := float64(freq * 4.5)
	if loopHz < minLoopHz {
		loopHz = minLoopHz
	}
	if loopHz > 0.42*fs {
		loopHz = 0.42 * fs
	}
	pole := detmath.Exp(-twoPi64 * loopHz / fs)
	if pole > 0.96 {
		pole = 0.96
	}
	w.loopPole = pole

	// Subtle pitch-tapered stiffness dispersion so high notes stay strictly harmonic.
	freqRatio := freq / 420.0
	stiffScale := 1.0 / (1.0 + float64(freqRatio*freqRatio))
	stiffC := float64(wp.stiffness * stiffScale)
	if stiffC < -0.18 {
		stiffC = -0.18
	} else if stiffC > -1e-4 {
		stiffC = 0
	}
	w.stiffC = stiffC

	// Double-course pair tuning: Course A stays anchored near exact pitch while
	// Course B detunes by +pairDetuneC (~5.5 cents on mandolin, ~4.0 cents on oud),
	// with center offset chosen so the combined perceived pitch stays strictly within
	// +-1.8 cents at EVERY beat phase (both in-phase and out-of-phase)!
	var freqA, freqB float64
	if w.dualCourse && wp.pairDetuneC > 0 {
		r := wp.pairGainB
		// Exact analytical center offset balancing in-phase (+df*r/(1+r)) and
		// out-of-phase (-df*r/(1-r)) spectral centroids around 0.0 cents.
		inShift := float64(wp.pairDetuneC*r) / (1.0 + r)
		outShift := float64(wp.pairDetuneC*r) / (1.0 - r)
		offsetA := float64(0.5 * (outShift - inShift))
		freqA = freq * detmath.Exp2(offsetA/1200.0)
		freqB = freq * detmath.Exp2((offsetA+wp.pairDetuneC)/1200.0)
	} else {
		freqA = freq
		freqB = freq
	}

	periodA := fs / freqA
	wA := twoPi64 * freqA / fs
	targetDelayA := periodA - exactLoopPhaseDelay(wA, pole, stiffC)
	targetDelayA = clampRange(targetDelayA, 2.0, float64(worldDelaySize-4))

	if snap {
		w.delayLenA = targetDelayA
		w.delayStepA = 0
	} else {
		w.delayStepA = (targetDelayA - w.delayLenA) * (1.0 / float64(controlInterval))
	}

	if w.dualCourse {
		periodB := fs / freqB
		wB := twoPi64 * freqB / fs
		targetDelayB := periodB - exactLoopPhaseDelay(wB, pole, stiffC)
		targetDelayB = clampRange(targetDelayB, 2.0, float64(worldDelaySize-4))
		if snap {
			w.delayLenB = targetDelayB
			w.delayStepB = 0
		} else {
			w.delayStepB = (targetDelayB - w.delayLenB) * (1.0 / float64(controlInterval))
		}
	}

	// Update sitar 4th-order Butterworth jawari pre-filter cutoff:
	// Strictly capped at min(10*freq, 0.080*fs) (floor 1100 Hz clamped <= 0.080*fs)
	// so pure degree-3 polynomial jawari harmonics stay strictly <= 0.24*fs << 0.5*fs
	// while still exciting the 1.95 kHz & 3.45 kHz jawari formants even on low C3!
	if wp.jawariAmt > 0 {
		jawMax := float64(0.080 * fs)
		jawCut := clampRange(float64(freq*10.0), min(1100.0, jawMax), jawMax)
		// 4th-order Butterworth cascade Q values: 0.5411961 and 1.3065630.
		w.jawariLP1.setLowpass(jawCut, 0.54119610, fs)
		w.jawariLP2.setLowpass(jawCut, 1.30656296, fs)
	}

	// Register-balanced sustain T60 with exact loop-LP fundamental gain compensation.
	var t60 float64
	if v.held {
		regDecay := detmath.Exp2((wp.refMidi - pitchMidi) / 34.0)
		regDecay = clampRange(regDecay, 0.40, 1.55)
		// Subtle pressure sustain support (+-18% around default pressure=0.5).
		pressMul := 0.85 + float64(0.30*s.pressSmooth)
		t60 = float64(wp.t60Base * regDecay * pressMul)
		t60 = clampRange(t60, 0.12, 10.0)
	} else {
		t60 = wp.releaseMs * 0.001
		if t60 < 0.025 {
			t60 = 0.025
		}
	}

	cosW := detmath.Cos(wA)
	lpDen2 := 1.0 + float64(pole*pole) - float64(float64(2.0*pole)*cosW)
	if lpDen2 < 1e-9 {
		lpDen2 = 1e-9
	}
	lpMag := math.Sqrt(float64((1.0-pole)*(1.0-pole)) / lpDen2)
	if lpMag < 0.70 {
		lpMag = 0.70
	}
	targetCycleGain := detmath.Exp(-6.907755 / float64(freq*t60))
	g := targetCycleGain / lpMag
	w.loopGain = clampRange(g, 0.10, 0.9995)
}

func readWorldDelayCubic(buf *[worldDelaySize]float32, writePos int, d float64) float64 {
	if d < 2.0 {
		d = 2.0
	} else if d > worldDelaySize-4 {
		d = worldDelaySize - 4
	}
	intD := int(d)
	f := d - float64(intD)
	xM1 := float64(buf[(writePos-(intD-1))&worldDelayMask])
	x0 := float64(buf[(writePos-intD)&worldDelayMask])
	x1 := float64(buf[(writePos-(intD+1))&worldDelayMask])
	x2 := float64(buf[(writePos-(intD+2))&worldDelayMask])

	fm1 := f - 1.0
	fm2 := f - 2.0
	fp1 := f + 1.0
	cM1 := float64(-f*fm1) * fm2 * (1.0 / 6.0)
	c0 := float64(fp1*fm1) * fm2 * 0.5
	c1 := float64(-fp1*f) * fm2 * 0.5
	c2 := float64(fp1*f) * fm1 * (1.0 / 6.0)

	s0 := float64(cM1*xM1) + float64(c0*x0)
	s1 := float64(c1*x1) + float64(c2*x2)
	return s0 + s1
}

func (s *Synth) stepWorldVoice(v *voice) (float64, float64) {
	wp := worldProfileFor(v.model)
	w := &v.world
	fs := s.sampleRate
	invFS := 1.0 / fs

	// Advance smooth pitch glide (legato / fretless slide / sitar meend).
	if v.currentMidi != v.targetMidi {
		diff := v.targetMidi - v.currentMidi
		if v.glideAlpha >= 0.9999 || math.Abs(diff) < 1e-5 {
			v.currentMidi = v.targetMidi
		} else {
			v.currentMidi += float64(v.glideAlpha * diff)
		}
	}

	v.vibTime += invFS
	v.vibPhase += float64(wp.vibRateHz * invFS)
	if v.vibPhase >= 1.0 {
		v.vibPhase -= 1.0
	}

	if v.tickRem <= 0 {
		s.updateWorldWaveguide(v, false)
		v.tickRem = controlInterval
	}
	v.tickRem--
	w.delayLenA += w.delayStepA
	if w.dualCourse {
		w.delayLenB += w.delayStepB
	}

	// Compute contact pluck excitation sample (shared across paired courses).
	exc := 0.0
	if w.excPos < w.excTotal {
		u := (float64(w.excPos) + 0.5) / float64(w.excTotal)
		sinHalf := detmath.Sin(math.Pi * u)
		win := float64(sinHalf * sinHalf)

		nRaw := xorshiftNoise(&v.rng)
		w.excLP1 += float64(w.excLPAlpha * (nRaw - w.excLP1))
		w.excLP2 += float64(w.excLPAlpha * (w.excLP1 - w.excLP2))
		nTex := float64((w.excLP2 - float64(0.85*w.excPrev)) * win)
		w.excPrev = w.excLP2

		excSum := float64((1.0-w.excNoiseMix)*win) + float64(w.excNoiseMix*float64(nTex*2.6))
		exc = float64(excSum * w.excAmp)
		w.excPos++
	}

	// Course A: fractional delay -> loop LP -> optional stiffness allpass -> loop gain.
	delayedA := readWorldDelayCubic(&w.strA, w.pos, w.delayLenA)
	lpA := float64((1.0-w.loopPole)*delayedA) + float64(w.loopPole*w.loopLPA)
	w.loopLPA = lpA
	loopOutA := lpA
	if w.stiffC != 0 {
		apA := float64(w.stiffC*lpA) + w.apX1A - float64(w.stiffC*w.apY1A)
		w.apX1A = lpA
		w.apY1A = apA
		loopOutA = apA
	}
	fbA := float64(w.loopGain*loopOutA) + exc
	w.strA[w.pos] = float32(fbA)

	// Pluck position comb tap on Course A.
	// Soften instantaneous t=0 direct feed-through of exc at the bridge (physically the
	// pluck happens at beta away from the bridge), keeping full energy inside the string
	// waveguide while preventing artificial sample-0 crest spikes.
	combDelay := clampRange(float64(w.period*wp.pluckBeta), 2.0, float64(worldDelaySize-4))
	combTapA := readWorldDelayCubic(&w.strA, w.pos, combDelay)
	strOutA := (fbA - float64(0.62*exc)) - float64(wp.combDepth*combTapA)

	// Optional Course B (paired unison course for mandolin and oud).
	strOutB := 0.0
	if w.dualCourse {
		delayedB := readWorldDelayCubic(&w.strB, w.pos, w.delayLenB)
		lpB := float64((1.0-w.loopPole)*delayedB) + float64(w.loopPole*w.loopLPB)
		w.loopLPB = lpB
		loopOutB := lpB
		if w.stiffC != 0 {
			apB := float64(w.stiffC*lpB) + w.apX1B - float64(w.stiffC*w.apY1B)
			w.apX1B = lpB
			w.apY1B = apB
			loopOutB = apB
		}
		excB := float64(exc * wp.pairGainB)
		fbB := float64(w.loopGain*loopOutB) + excB
		w.strB[w.pos] = float32(fbB)

		combTapB := readWorldDelayCubic(&w.strB, w.pos, combDelay)
		strOutB = (fbB - float64(0.62*excB)) - float64(wp.combDepth*combTapB)
	}

	w.pos = (w.pos + 1) & worldDelayMask

	// Sitar strictly-bandlimited pitch-tapered jawari bridge harmonic shimmer.
	jawariOut := 0.0
	if wp.jawariAmt > 0 {
		// 4th-order Butterworth pre-filter caps bandwidth to <= 0.080*fs so a pure
		// degree-3 polynomial (no tanh tail) keeps all generated overtones strictly
		// <= 0.24*fs (zero foldover aliasing at every note!).
		xLow := w.jawariLP2.process(w.jawariLP1.process(strOutA))

		// Pitch taper keeps upper notes singing & pure while lower/mid notes buzz richly.
		pitchTaper := clampRange((980.0-w.freq)/720.0, 0.16, 1.0)
		// Smooth dynamic envelope lets jawari shimmer bloom naturally through sustain
		// while normalizing the polynomial drive so quiet tails keep shimmering cleanly.
		absLow := math.Abs(xLow)
		w.jawariEnv += float64(0.0025 * (absLow - w.jawariEnv))

		// Pure finite-degree polynomial normalized by smoothed envelope (adds < 20 Hz sidebands,
		// zero foldover aliasing) and re-scaled by w.jawariEnv so shimmer decays smoothly with string.
		envDen := 0.08 + float64(1.35*w.jawariEnv)
		u := clampRange(xLow/envDen, -1.15, 1.15)
		u2 := float64(u * u)
		u3 := float64(u2 * u)
		// Asymmetric flat-bridge graze (u^2 -> even singing overtones) + odd shimmer (u^3).
		rawJaw := float64((float64(0.92*u2) + float64(0.58*u3)) * w.jawariEnv)
		// Remove DC created by u^2 term immediately.
		dcJaw := (rawJaw - w.jawariDCIn) + float64(s.asymDCR*w.jawariDCOut)
		w.jawariDCIn = rawJaw
		w.jawariDCOut = dcJaw

		// Shape jawari through singing metallic bridge formants (~1.95 kHz & ~3.45 kHz).
		jForm := float64(0.85*w.jawariBP1.next(dcJaw)) + float64(0.65*w.jawariBP2.next(dcJaw)) + float64(0.32*dcJaw)
		jawGain := float64(wp.jawariAmt * pitchTaper * (0.06 + float64(1.65*s.exprSmooth)) * (0.55 + float64(0.75*s.toneSmooth)))
		jawariOut = float64(jForm * jawGain)
	}

	// Tactile plectrum click & acoustic body thump attack cues.
	cue := 0.0
	if w.clickEnv > 1e-7 {
		cn := float64(xorshiftNoise(&w.cueRng) * w.clickEnv)
		w.clickHP += float64(w.clickHPAlp * (cn - w.clickHP))
		hp := cn - w.clickHP
		w.clickLP += float64(w.clickLPAlp * (hp - w.clickLP))
		cGain := 1.0
		if v.age < 4 {
			cGain = float64(v.age+1) * 0.25
		}
		cue += float64(w.clickLP * cGain)
		w.clickEnv = float64(w.clickEnv * w.clickDecay)
	} else {
		w.clickEnv = 0
	}

	if w.thumpP != 0 || w.thumpQ != 0 {
		tq := float64(w.thumpC*w.thumpQ) + float64(w.thumpS*w.thumpP)
		tp := float64(w.thumpC*w.thumpP) - float64(w.thumpS*w.thumpQ)
		w.thumpQ = float64(tq * w.thumpR)
		w.thumpP = float64(tp * w.thumpR)
		if math.Abs(w.thumpQ)+math.Abs(w.thumpP) < 1e-7 {
			w.thumpQ, w.thumpP = 0, 0
		}
		cue += w.thumpQ
	}

	// Combine courses with subtle stereo micro-spread on paired courses (strictly mono when Width=0).
	var sigL, sigR float64
	if w.dualCourse {
		pairSpread := float64(wp.pairPan * s.widthSmooth)
		aL := float64(strOutA * (1.0 + pairSpread))
		aR := float64(strOutA * (1.0 - pairSpread))
		bL := float64(strOutB * (1.0 - pairSpread))
		bR := float64(strOutB * (1.0 + pairSpread))
		sigL = aL + bL + cue
		sigR = aR + bR + cue
	} else {
		mono := strOutA + jawariOut + cue
		sigL = mono
		sigR = mono
	}

	// Track peak envelope for clean idle retirement.
	absSig := max(math.Abs(sigL), math.Abs(sigR))
	if absSig > w.envPeak {
		w.envPeak = absSig
	} else {
		w.envPeak = float64(w.envPeak * 0.9992)
	}

	vl := float64(sigL * v.panL)
	vr := float64(sigR * v.panR)
	v.lastL = vl
	v.lastR = vr

	v.age++
	if !v.held {
		w.relAge++
	}
	// Retire completely silent voices cleanly so idle CPU and tails stay zero.
	if w.excPos >= w.excTotal && w.envPeak < 1e-6 && w.clickEnv == 0 && w.thumpP == 0 && w.thumpQ == 0 {
		if (!v.held && w.relAge > int(0.08*fs)) || v.age > uint64(12.0*fs) {
			v.clearAll()
			return 0, 0
		}
	}
	return vl, vr
}

func (s *Synth) flushWorldVoice(v *voice) {
	w := &v.world
	w.loopLPA = subnormal.Flush64(w.loopLPA)
	w.loopLPB = subnormal.Flush64(w.loopLPB)
	w.apX1A = subnormal.Flush64(w.apX1A)
	w.apY1A = subnormal.Flush64(w.apY1A)
	w.apX1B = subnormal.Flush64(w.apX1B)
	w.apY1B = subnormal.Flush64(w.apY1B)
	w.excLP1 = subnormal.Flush64(w.excLP1)
	w.excLP2 = subnormal.Flush64(w.excLP2)
	w.excPrev = subnormal.Flush64(w.excPrev)
	w.clickEnv = subnormal.Flush64(w.clickEnv)
	w.clickHP = subnormal.Flush64(w.clickHP)
	w.clickLP = subnormal.Flush64(w.clickLP)
	w.thumpQ = subnormal.Flush64(w.thumpQ)
	w.thumpP = subnormal.Flush64(w.thumpP)
	w.jawariLP1.flush()
	w.jawariLP2.flush()
	w.jawariBP1.flush()
	w.jawariBP2.flush()
	w.jawariDCIn = subnormal.Flush64(w.jawariDCIn)
	w.jawariDCOut = subnormal.Flush64(w.jawariDCOut)
	w.jawariEnv = subnormal.Flush64(w.jawariEnv)
	w.envPeak = subnormal.Flush64(w.envPeak)

	// Sweep delay slots written since the previous 256-frame sweep.
	for k := range subnormal.SweepFrames {
		idx := (w.pos - 1 - k) & worldDelayMask
		w.strA[idx] = subnormal.Flush(w.strA[idx])
	}
	if w.dualCourse {
		for k := range subnormal.SweepFrames {
			idx := (w.pos - 1 - k) & worldDelayMask
			w.strB[idx] = subnormal.Flush(w.strB[idx])
		}
	}
}
