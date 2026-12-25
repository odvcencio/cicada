//go:build !tinygo

package analog

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
)

// Hammond B3 9 drawbar semitone offsets:
// 16', 5 1/3', 8', 4', 2 2/3', 2', 1 3/5', 1 1/3', 1'.
var b3DrawbarOffsets = [9]int{-12, 7, 0, 12, 19, 24, 28, 31, 36}

// initB3Wheels precomputes equal-temperament phase increments and gentle HF
// generator rolloff across all 91 Hammond B3 tonewheels (MIDI 24..114).
func (s *Synth) initB3Wheels() {
	for i := 0; i < wheelCount; i++ {
		midi := i + wheelMin
		hz := float64(440.0 * detmath.Exp2(float64(midi-69)/12.0))
		if hz > float64(0.41*s.fs) {
			s.wheelInc[i] = 0
			s.wheelGain[i] = 0
			continue
		}
		s.wheelInc[i] = hz / s.fs
		// Authentic Hammond generator pickup rolloff above ~4.2 kHz keeps upper
		// drawbars warm and smooth instead of shrill.
		x := hz / 4200.0
		s.wheelGain[i] = 1.0 / math.Sqrt(1.0+float64(x*x))
	}
}

func (s *Synth) resetB3State() {
	for i := 0; i < wheelCount; i++ {
		// Deterministic staggered starting phase per wheel so chords lock
		// organically without artificial initial peak alignment.
		h := uint32(i+1) * 2654435761
		s.wheelPhase[i] = float64(h&0x00ffffff) / 16777216.0
		s.wheelVal[i] = 0
	}
	s.b3PercEnv = 0
	s.b3HeldCount = 0
	s.b3PrePrev = 0
	s.b3HighPrev = 0
	s.b3SatLP = 0
	s.b3PreHB.reset()

	s.leslieLP1, s.leslieLP2 = 0, 0
	s.hornRing = [leslieBufSize]float64{}
	s.drumRing = [leslieBufSize]float64{}
	s.leslieHead = 0
	s.leslieSweepAt = 0
	s.hornPhase = 0.17
	s.drumPhase = 0.53
	s.hornSpeed = 0.78
	s.drumSpeed = 0.66
	s.hornToneL, s.hornToneR = 0, 0
}

func foldB3Wheel(midi int) int {
	for midi > wheelMax {
		midi -= 12
	}
	for midi < wheelMin {
		midi += 12
	}
	return midi - wheelMin
}

func (s *Synth) stepB3Wheels() {
	for i := 0; i < wheelCount; i++ {
		inc := s.wheelInc[i]
		if inc == 0 {
			s.wheelVal[i] = 0
			continue
		}
		p := s.wheelPhase[i] + inc
		if p >= 1.0 {
			p -= 1.0
		}
		s.wheelPhase[i] = p
		s.wheelVal[i] = float64(sinLookup(p) * s.wheelGain[i])
	}
	s.b3PercEnv = float64(s.b3PercEnv * s.b3PercDecay)
	if s.b3PercEnv < 1e-6 {
		s.b3PercEnv = 0
	}
}

func (s *Synth) triggerKeysVoice(v *voice, midiNote int, velNorm float64, accent bool) {
	v.hb.reset()
	v.epMidPeak.reset()
	v.epToneLP, v.epToneLP2 = 0, 0
	v.epPickupDCIn, v.epPickupDCOut = 0, 0

	switch v.model {
	case ModelRhodes:
		// Fender Rhodes Mk I: pure warm singing tine + bell strike transient +
		// velocity-responsive asymmetric suitcase bark.
		v.epPhase = 0
		v.epSymPhase = float64(0.25 * s.nextRandBipolar())
		v.epBellPhase = 0
		v.epThumpPhase = 0
		v.env = 0
		v.envStage = 0

		// Pitch-scaled natural tine decay: long warm bass, singing mid, crisp treble.
		pitchScale := detmath.Exp2(float64(60-midiNote) / 28.0)
		fundTau := math.Max(0.85, math.Min(7.5, float64(3.8*pitchScale)))
		h2Tau := math.Max(0.18, math.Min(1.4, float64(0.62*pitchScale)))
		h3Tau := math.Max(0.08, math.Min(0.65, float64(0.24*pitchScale)))
		bellTau := math.Max(0.014, math.Min(0.042, float64(0.026*pitchScale)))
		barkTau := math.Max(0.06, math.Min(0.32, float64(0.17*pitchScale)))

		v.epFundEnv = 1.0
		v.epFundDecay = detmath.Exp(-1.0 / (fundTau * s.fs))
		v.epH2Env = 1.0
		v.epH2Decay = detmath.Exp(-1.0 / (h2Tau * s.fs))
		v.epH3Env = 1.0
		v.epH3Decay = detmath.Exp(-1.0 / (h3Tau * s.fs))
		v.epBellEnv = 1.0
		v.epBellDecay = detmath.Exp(-1.0 / (bellTau * s.fs))
		v.epThumpEnv = 1.0
		v.epThumpDecay = detmath.Exp(-1.0 / (0.011 * s.fs))
		v.epBarkEnv = 1.0
		v.epBarkDecay = detmath.Exp(-1.0 / (barkTau * s.fs))

		// Subtle pickup presence peak around ~1.9 kHz blended live by Res.
		v.epMidPeak.setPeaking(1900.0, 1.4, 5.5, s.fs)

	case ModelWurli:
		// Wurlitzer 200A electric reed piano: woody clamped-reed overtones,
		// tighter punchier decay, and crunchy electrostatic midrange bark.
		v.epPhase = 0
		v.epSymPhase = 0
		v.epBellPhase = 0
		v.epThumpPhase = 0
		v.env = 0
		v.envStage = 0

		pitchScale := detmath.Exp2(float64(60-midiNote) / 30.0)
		fundTau := math.Max(0.45, math.Min(3.8, float64(1.65*pitchScale)))
		h2Tau := math.Max(0.16, math.Min(1.3, float64(0.68*pitchScale)))
		h3Tau := math.Max(0.09, math.Min(0.75, float64(0.38*pitchScale)))
		bellTau := math.Max(0.008, math.Min(0.022, float64(0.013*pitchScale)))
		barkTau := math.Max(0.07, math.Min(0.34, float64(0.20*pitchScale)))

		v.epFundEnv = 1.0
		v.epFundDecay = detmath.Exp(-1.0 / (fundTau * s.fs))
		v.epH2Env = 1.0
		v.epH2Decay = detmath.Exp(-1.0 / (h2Tau * s.fs))
		v.epH3Env = 1.0
		v.epH3Decay = detmath.Exp(-1.0 / (h3Tau * s.fs))
		v.epBellEnv = 1.0
		v.epBellDecay = detmath.Exp(-1.0 / (bellTau * s.fs))
		v.epThumpEnv = 1.0
		v.epThumpDecay = detmath.Exp(-1.0 / (0.009 * s.fs))
		v.epBarkEnv = 1.0
		v.epBarkDecay = detmath.Exp(-1.0 / (barkTau * s.fs))

		// Iconic Wurlitzer 200A twin-speaker woody midrange cabinet emphasis (~1.05 kHz).
		v.epMidPeak.setPeaking(1050.0, 1.35, 8.2, s.fs)

	case ModelB3:
		// Hammond B3 tonewheel organ: fast key contact, authentic short
		// multi-contact key-click, and classic single-trigger percussion.
		v.env = 1.0
		v.envStage = 0
		v.b3Gate = 0
		v.b3ClickEnv = 0.55 + float64(0.45*velNorm)
		if accent {
			v.b3ClickEnv = float64(v.b3ClickEnv * 1.25)
		}
		v.b3ClickState = 0
		v.b3ClickLP = 0
		v.b3Noise = s.nextRandU32() | 1
		v.b3ContactAge = 0

		// Single-trigger Hammond percussion fires when the first key is struck
		// from silence, or refreshes on an explicit accent.
		if s.b3HeldCount == 0 || accent {
			s.b3PercEnv = 0.65 + float64(0.35*velNorm)
		}
		s.b3HeldCount++
	}
}

// renderRhodesVoice synthesizes one stereo frame of the Studio Fender Rhodes Mk I.
func (s *Synth) renderRhodesVoice(v *voice, slot int) (float64, float64) {
	// Smooth V/oct pitch glide if slid.
	if v.currNote != v.targetNote {
		v.currNote += float64(v.glideAlpha * (v.targetNote - v.currNote))
		if math.Abs(v.targetNote-v.currNote) < 1e-5 {
			v.currNote = v.targetNote
		}
	}

	// Mechanical hammer attack (crisp ~2.5 ms at default AttackMs <= 20 ms,
	// gently softens into a dreamy Rhodes pad swell if user raises AttackMs).
	atkA := s.epRhodesAtkA
	if s.params.AttackMs > 20.0 {
		atkA = s.atkAlpha
	}
	switch v.envStage {
	case 0:
		v.env += float64(atkA * (1.06 - v.env))
		if v.env >= 1.0 {
			v.env = 1.0
			v.envStage = 1
		}
	case 1:
		// Natural tine decay governs sustain while held.
		if v.epFundEnv < 1e-5 {
			v.env = 0
			v.active = false
			v.lastL, v.lastR = 0, 0
			return 0, 0
		}
	default:
		v.env = float64(v.env * s.relMul)
		if v.env < 1e-6 {
			v.env = 0
			v.active = false
			v.lastL, v.lastR = 0, 0
			return 0, 0
		}
	}

	f0 := float64(440.0 * fastmath.Exp2Finite((v.currNote-69.0)/12.0))
	taper := upperTaper(f0)
	maxFreq := float64(0.40 * s.fs)

	// Decay tine mode envelopes.
	v.epFundEnv = float64(v.epFundEnv * v.epFundDecay)
	v.epH2Env = float64(v.epH2Env * v.epH2Decay)
	v.epH3Env = float64(v.epH3Env * v.epH3Decay)
	v.epBellEnv = float64(v.epBellEnv * v.epBellDecay)
	v.epThumpEnv = float64(v.epThumpEnv * v.epThumpDecay)
	v.epBarkEnv = float64(v.epBarkEnv * v.epBarkDecay)

	// Velocity-curved Rhodes response: soft vel (55 -> 0.43) stays glassy pure,
	// strong vel (115 -> 0.91) opens soulful asymmetric suitcase bark!
	vel := v.vel
	velBark := math.Max(0.0, (vel-0.38)/0.62)
	velBark = float64(velBark * velBark)
	if v.accent {
		velBark = math.Min(1.35, velBark+0.35)
	}

	// Harmonic partial amplitudes (strictly gated below 0.40 * fs).
	// Soft velocity stays glassy-pure tine; strong velocity opens warm bark harmonics.
	h2Amp := 0.0
	if float64(2.0*f0) < maxFreq {
		h2Amp = float64((0.025 + float64(0.22*velBark) + float64(0.06*s.toneS)) * v.epH2Env)
	}
	h3Amp := 0.0
	if float64(3.0*f0) < maxFreq {
		h3Amp = float64((0.008 + float64(0.14*velBark) + float64(0.03*s.toneS)) * v.epH3Env)
	}
	h4Amp := 0.0
	if float64(4.0*f0) < maxFreq {
		h4Amp = float64(float64(0.065*velBark) * float64(v.epH3Env*(0.4+float64(0.6*s.toneS))))
	}

	// Classic Rhodes Mk I cantilever bell-tine strike overtone (~6.27x
	// decaying rapidly in ~26 ms so attack shimmers with iconic Mk I bell chime
	// while sustain rings pure harmonic).
	bellRatio := 6.27
	bellAmp := 0.0
	if float64(bellRatio*f0) < maxFreq {
		bellAmp = float64(float64(0.075+float64(0.15*vel)+float64(0.09*s.resS)) * float64(v.epBellEnv*(0.35+float64(0.65*s.toneS))))
	}

	// Asymmetric magnetic pickup bark drive (2x oversampled + pitch-tapered for
	// zero upper-register aliasing on C5/E5/A5!).
	barkAmt := float64((0.04 + float64(1.65*velBark) + float64(0.45*s.pressureS)) * float64((0.35+float64(0.95*s.warmthS))*taper))
	barkDyn := float64(barkAmt * (0.30 + float64(0.70*v.epBarkEnv)))
	drive := 1.0 + float64(2.25*barkDyn)
	bias := float64(0.42 * math.Min(1.25, barkDyn))
	tanhBias := fastmath.Tanh(bias)

	// 2x oversampled tine + asymmetric pickup stage.
	inc := f0 / s.fs2
	incBell := float64(bellRatio*f0) / s.fs2
	incThump := 118.0 / s.fs2
	var sub0, sub1 float64
	for step := 0; step < 2; step++ {
		v.epPhase = wrap01(v.epPhase + inc)
		v.epBellPhase = wrap01(v.epBellPhase + incBell)
		v.epThumpPhase = wrap01(v.epThumpPhase + incThump)

		// Pure singing tine fundamental + harmonic overtones.
		// Phase-align h2 with cosine (0.25 offset) so tine 2nd harmonic reinforces
		// asymmetric magnetic pickup even-harmonic bark constructively.
		p1 := sinLookup(v.epPhase)
		tine := float64(p1 * v.epFundEnv)
		if h2Amp > 0 {
			tine += float64(h2Amp * sinLookup(float64(2.0*v.epPhase)+0.25))
		}
		if h3Amp > 0 {
			tine += float64(h3Amp * sinLookup(float64(3.0*v.epPhase)))
		}
		if h4Amp > 0 {
			tine += float64(h4Amp * sinLookup(float64(4.0*v.epPhase)))
		}

		// Asymmetric suitcase magnetic pickup saturation (pure & clean at low vel,
		// soulful 2nd+3rd harmonic bark on strong hits).
		var pickup float64
		if drive > 1.01 {
			z := float64(tine*drive) + bias
			pickup = (fastmath.Tanh(z) - tanhBias) / drive
		} else {
			pickup = tine
		}

		// Add crisp tine bell transient & soft neoprene hammer thump post-bark
		// so bell shimmer never intermodulates into aliases.
		if bellAmp > 0 {
			pickup += float64(bellAmp * sinLookup(v.epBellPhase))
		}
		thump := float64(float64(0.055*vel) * float64(v.epThumpEnv*sinLookup(v.epThumpPhase)))
		pickup += thump

		if step == 0 {
			sub0 = pickup
		} else {
			sub1 = pickup
		}
	}

	sig := v.hb.downsample(sub0, sub1)

	// Per-voice DC removal after asymmetric pickup bias.
	dcY := (sig - v.epPickupDCIn) + float64(s.epDcPole*v.epPickupDCOut)
	v.epPickupDCIn = sig
	v.epPickupDCOut = dcY
	sig = dcY

	// Pickup tone filter (dark warm neo-soul -> sparkling Dyno bell).
	cutHz := float64(680.0 * fastmath.Exp2Finite(float64(3.9*s.toneS)+float64(0.8*vel)))
	cutMax := math.Min(11500.0, float64(0.40*s.fs))
	if cutHz > cutMax {
		cutHz = cutMax
	}
	lpA := 1.0 - fastmath.Exp2Finite(-1.4426950408889634*2.0*math.Pi*cutHz/s.fs)
	v.epToneLP += float64(lpA * (sig - v.epToneLP))
	sig = v.epToneLP

	// Subtle presence shelf / bell emphasis smoothly controlled by Res.
	peakSig := v.epMidPeak.process(sig)
	sig = sig + float64(float64(0.65*s.resS)*(peakSig-sig))

	// Velocity amplitude curve + headroom calibration (~-19.5 dBFS single note).
	velAmp := 0.24 + float64(0.76*vel)
	if v.accent {
		velAmp = float64(velAmp * 1.10)
	}
	amp := float64(float64(v.env*velAmp) * float64(0.295*(1.0+float64(0.12*s.pressureS))))
	sig = float64(sig * amp)

	// Subtle key-position stereo width (bass slightly left, treble slightly right)
	// scaled by Width, leaving space for stereo suitcase pan-tremolo.
	keyPan := math.Max(-0.55, math.Min(0.55, (v.currNote-60.0)/36.0))
	pan := float64(keyPan * float64(0.42*s.widthS))
	angle := float64(0.25 * (pan + 1.0))
	gL := float64(math.Sqrt2 * sinLookup(0.25-float64(0.5*angle)))
	gR := float64(math.Sqrt2 * sinLookup(float64(0.5*angle)))

	l := float64(sig * gL)
	r := float64(sig * gR)
	v.lastL, v.lastR = l, r
	return l, r
}

// renderWurliVoice synthesizes one stereo frame of the Vintage Wurlitzer 200A.
func (s *Synth) renderWurliVoice(v *voice, slot int) (float64, float64) {
	if v.currNote != v.targetNote {
		v.currNote += float64(v.glideAlpha * (v.targetNote - v.currNote))
		if math.Abs(v.targetNote-v.currNote) < 1e-5 {
			v.currNote = v.targetNote
		}
	}

	// Crisp percussive reed strike (softens if AttackMs > 20 ms).
	atkA := s.epWurliAtkA
	if s.params.AttackMs > 20.0 {
		atkA = s.atkAlpha
	}
	switch v.envStage {
	case 0:
		v.env += float64(atkA * (1.06 - v.env))
		if v.env >= 1.0 {
			v.env = 1.0
			v.envStage = 1
		}
	case 1:
		if v.epFundEnv < 1e-5 {
			v.env = 0
			v.active = false
			v.lastL, v.lastR = 0, 0
			return 0, 0
		}
	default:
		v.env = float64(v.env * s.relMul)
		if v.env < 1e-6 {
			v.env = 0
			v.active = false
			v.lastL, v.lastR = 0, 0
			return 0, 0
		}
	}

	f0 := float64(440.0 * fastmath.Exp2Finite((v.currNote-69.0)/12.0))
	// Subtle classic Wurlitzer reed vibrato micro-pitch shimmer when Chorus > 0.
	if s.chorusS > 0.0001 {
		vibCents := float64(float64(3.2*s.chorusS) * sinLookup(s.vibPhase))
		f0 = float64(f0 * fastmath.Exp2Finite(vibCents/1200.0))
	}

	taper := upperTaper(f0)
	maxFreq := float64(0.40 * s.fs)

	v.epFundEnv = float64(v.epFundEnv * v.epFundDecay)
	v.epH2Env = float64(v.epH2Env * v.epH2Decay)
	v.epH3Env = float64(v.epH3Env * v.epH3Decay)
	v.epBellEnv = float64(v.epBellEnv * v.epBellDecay)
	v.epThumpEnv = float64(v.epThumpEnv * v.epThumpDecay)
	v.epBarkEnv = float64(v.epBarkEnv * v.epBarkDecay)

	vel := v.vel
	velBark := math.Max(0.0, (vel-0.25)/0.75)
	if v.accent {
		velBark = math.Min(1.35, velBark+0.35)
	}

	// Distinctive Wurlitzer 200A woody clamped-reed harmonic balance: much
	// stronger 2nd, 3rd, 4th, and 5th reed partials than Rhodes's pure bell!
	toneBright := 0.45 + float64(0.75*s.toneS)
	h2Amp := 0.0
	if float64(2.0*f0) < maxFreq {
		h2Amp = float64((0.34 + float64(0.24*vel)) * float64(v.epH2Env*toneBright))
	}
	h3Amp := 0.0
	if float64(3.0*f0) < maxFreq {
		h3Amp = float64((0.22 + float64(0.24*velBark) + float64(0.14*s.resS)) * float64(v.epH3Env*toneBright))
	}
	h4Amp := 0.0
	if float64(4.0*f0) < maxFreq {
		h4Amp = float64((0.10 + float64(0.18*velBark)) * float64(v.epH3Env*toneBright))
	}
	h5Amp := 0.0
	if float64(5.0*f0) < maxFreq {
		h5Amp = float64((0.04 + float64(0.13*velBark)) * float64(v.epH3Env*toneBright))
	}

	// Electrostatic comb pickup crunchy asymmetric bark (2x oversampled +
	// pitch-tapered above 300..500 Hz for alias-free high register).
	barkAmt := float64((0.25 + float64(1.45*velBark) + float64(0.55*s.resS) + float64(0.45*s.pressureS)) * float64((0.40+float64(0.95*s.warmthS))*taper))
	barkDyn := float64(barkAmt * (0.35 + float64(0.65*v.epBarkEnv)))
	elecGain := 0.35 + float64(0.65*math.Min(1.3, barkDyn))

	inc := f0 / s.fs2
	incKnock := 880.0 / s.fs2
	var sub0, sub1 float64
	for step := 0; step < 2; step++ {
		v.epPhase = wrap01(v.epPhase + inc)
		v.epThumpPhase = wrap01(v.epThumpPhase + incKnock)

		reed := float64(sinLookup(v.epPhase) * v.epFundEnv)
		if h2Amp > 0 {
			reed += float64(h2Amp * sinLookup(float64(2.0*v.epPhase)))
		}
		if h3Amp > 0 {
			reed += float64(h3Amp * sinLookup(float64(3.0*v.epPhase)))
		}
		if h4Amp > 0 {
			reed += float64(h4Amp * sinLookup(float64(4.0*v.epPhase)))
		}
		if h5Amp > 0 {
			reed += float64(h5Amp * sinLookup(float64(5.0*v.epPhase)))
		}

		// Electrostatic 1/(1 - k*q) reed crunch (bounded & smooth).
		var pickup float64
		if barkDyn > 0.01 {
			scaled := float64(reed * elecGain)
			q := float64(0.55 * fastmath.Tanh(scaled/0.55))
			// 1/(1 - 0.56*q) - 1 has unity slope around 0 when divided by 0.56.
			elec := q / (1.0 - float64(0.56*q))
			pickup = elec / elecGain
		} else {
			pickup = reed
		}

		// Subtle woody reed-hammer knock (midrange ~880 Hz, 9 ms, NOT glassy Rhodes bell).
		knock := float64(float64(0.06*vel) * float64(v.epThumpEnv*sinLookup(v.epThumpPhase)))
		pickup += knock

		if step == 0 {
			sub0 = pickup
		} else {
			sub1 = pickup
		}
	}

	sig := v.hb.downsample(sub0, sub1)

	// Per-voice DC removal after asymmetric electrostatic pickup.
	dcY := (sig - v.epPickupDCIn) + float64(s.epDcPole*v.epPickupDCOut)
	v.epPickupDCIn = sig
	v.epPickupDCOut = dcY
	sig = dcY

	// Wurlitzer 200A twin-speaker cabinet voicing: warm ~1.05 kHz midrange bite
	// (boosted further by Res) + woody ~3.8..6.2 kHz speaker rolloff.
	peakSig := v.epMidPeak.process(sig)
	midMix := 0.58 + float64(0.42*s.resS)
	sig = sig + float64(midMix*(peakSig-sig))
	cabCut := float64(1300.0 * fastmath.Exp2Finite(float64(2.35*s.toneS)+float64(0.45*vel)))
	cabMax := math.Min(7200.0, float64(0.36*s.fs))
	if cabCut > cabMax {
		cabCut = cabMax
	}
	lpA := 1.0 - fastmath.Exp2Finite(-1.4426950408889634*2.0*math.Pi*cabCut/s.fs)
	v.epToneLP += float64(lpA * (sig - v.epToneLP))
	v.epToneLP2 += float64(lpA * (v.epToneLP - v.epToneLP2))
	sig = float64(0.40*v.epToneLP) + float64(0.60*v.epToneLP2)

	// Headroom calibration (~-19.5 dBFS single note).
	velAmp := 0.28 + float64(0.72*vel)
	if v.accent {
		velAmp = float64(velAmp * 1.12)
	}
	amp := float64(float64(v.env*velAmp) * float64(0.240*(1.0+float64(0.14*s.pressureS))))
	sig = float64(sig * amp)

	// Focused vintage stereo room image (narrower than Rhodes's wide suitcase pan).
	keyPan := math.Max(-0.45, math.Min(0.45, (v.currNote-60.0)/42.0))
	pan := float64(keyPan * float64(0.32*s.widthS))
	angle := float64(0.25 * (pan + 1.0))
	gL := float64(math.Sqrt2 * sinLookup(0.25-float64(0.5*angle)))
	gR := float64(math.Sqrt2 * sinLookup(float64(0.5*angle)))

	l := float64(sig * gL)
	r := float64(sig * gR)
	v.lastL, v.lastR = l, r
	return l, r
}

// processRhodesTremolo applies the Fender Rhodes Suitcase 73's silky stereo
// auto-pan tremolo controlled by Chorus and Width.
func (s *Synth) processRhodesTremolo(inL, inR float64) (float64, float64) {
	// Classic Suitcase pan rate (~3.6 Hz .. 6.2 Hz).
	rateHz := 3.6 + float64(2.6*s.chorusS)
	s.tremPhase = wrap01(s.tremPhase + rateHz/s.fs)

	if s.chorusS <= 1e-6 {
		return inL, inR
	}

	// Anti-phase stereo auto-pan as Width rises; classic mono tremolo at Width=0.
	lfoL := sinLookup(s.tremPhase)
	lfoR := sinLookup(s.tremPhase + float64(0.5*s.widthS))

	depth := float64(0.78 * s.chorusS)
	gL := 1.0 - float64(depth*float64(0.44-float64(0.44*lfoL)))
	gR := 1.0 - float64(depth*float64(0.44-float64(0.44*lfoR)))
	// Level compensation so average RMS remains rock-steady as depth opens.
	comp := 1.0 + float64(0.32*depth)
	return float64(inL * float64(gL*comp)), float64(inR * float64(gR*comp))
}

// processWurliVibrato applies the Wurlitzer 200A's iconic ~5.8 Hz reed tremolo/vibrato.
func (s *Synth) processWurliVibrato(inL, inR float64) (float64, float64) {
	const rateHz = 5.8
	s.vibPhase = wrap01(s.vibPhase + rateHz/s.fs)

	if s.chorusS <= 1e-6 {
		return inL, inR
	}

	// Primarily mono reed tremolo (authentic 200A!) with subtle phase offset
	// when Width > 0 for studio stereo air.
	lfoL := sinLookup(s.vibPhase)
	lfoR := sinLookup(s.vibPhase + float64(0.14*s.widthS))

	depth := float64(0.72 * s.chorusS)
	gL := 1.0 - float64(depth*float64(0.42-float64(0.42*lfoL)))
	gR := 1.0 - float64(depth*float64(0.42-float64(0.42*lfoR)))
	comp := 1.0 + float64(0.28*depth)
	return float64(inL * float64(gL*comp)), float64(inR * float64(gR*comp))
}

// renderB3Voice synthesizes one mono frame of a Hammond B3 voice from the
// continuous shared 91-tonewheel bank with 9 drawbars, key-click, and percussion.
func (s *Synth) renderB3Voice(v *voice) float64 {
	// Organ key-contact gate envelope.
	if v.held {
		v.b3Gate += float64(s.b3AtkAlpha * (1.0 - v.b3Gate))
	} else {
		v.b3Gate = float64(v.b3Gate * s.b3RelMul)
		if v.b3Gate < 1e-6 && v.b3ClickEnv < 1e-6 {
			v.b3Gate = 0
			v.b3ClickEnv = 0
			v.env = 0
			v.active = false
			v.lastL, v.lastR = 0, 0
			return 0
		}
	}
	v.env = v.b3Gate

	// Smooth 9-drawbar jazz -> soul/gospel -> full-rock registration controlled by Tone.
	// 8' fundamental remains strong across the entire sweep for locked tuning.
	t := s.toneS
	t2 := float64(t * t)
	var db [9]float64
	db[0] = 0.52 + float64(0.10*t)          // 16'  (-12 st)
	db[1] = 0.24 + float64(0.32*t)          // 5 1/3' (+7 st)
	db[2] = 1.00                            // 8'   (0 st, primary pitch anchor)
	db[3] = 0.22 + float64(0.64*t)          // 4'   (+12 st)
	db[4] = float64(0.06 + float64(0.46*t)) // 2 2/3' (+19 st)
	db[5] = float64(0.04 + float64(0.48*t)) // 2'   (+24 st)
	db[6] = float64(0.24 * t2)              // 1 3/5' (+28 st)
	db[7] = float64(0.36 * t2)              // 1 1/3' (+31 st)
	db[8] = float64(0.46 * t2)              // 1'   (+36 st)

	note := v.midiNote
	if v.currNote != v.targetNote {
		v.currNote += float64(v.glideAlpha * (v.targetNote - v.currNote))
		if math.Abs(v.targetNote-v.currNote) < 1e-5 {
			v.currNote = v.targetNote
		}
		note = int(math.Round(v.currNote))
	}

	tone := 0.0
	for d := 0; d < 9; d++ {
		if db[d] <= 0.001 {
			continue
		}
		// Authentic Hammond: when percussion is prominent, 1' drawbar yields gently.
		wLvl := db[d]
		if d == 8 && s.resS > 0.3 {
			wLvl = float64(wLvl * (1.0 - float64(0.45*s.resS)))
		}
		wIdx := foldB3Wheel(note + b3DrawbarOffsets[d])
		tone += float64(wLvl * s.wheelVal[wIdx])
	}

	// Classic 2nd (4') + 3rd (2 2/3') Hammond single-trigger percussion via Res.
	if s.resS > 0.005 && s.b3PercEnv > 1e-5 {
		p2Idx := foldB3Wheel(note + 12)
		p3Idx := foldB3Wheel(note + 19)
		pGain := float64(float64(0.85*s.resS) * s.b3PercEnv)
		percSig := float64(0.55*s.wheelVal[p2Idx]) + float64(0.65*s.wheelVal[p3Idx])
		tone += float64(pGain * percSig)
	}

	// Normalize registration level across Tone so RMS stays balanced (-17..-21 dBFS).
	regNorm := 1.0 / (1.0 + float64(0.45*t))
	velScale := 0.72 + float64(0.28*v.vel)
	if v.accent {
		velScale = float64(velScale * 1.12)
	}
	sig := float64(float64(tone*regNorm) * float64(v.b3Gate*float64(0.222*velScale)))

	// Authentic Hammond multi-contact key-click transient (~2.4 ms crisp bandpass snap).
	if v.b3ClickEnv > 1e-5 {
		x := v.b3Noise
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		v.b3Noise = x
		n := float64(float64(int32(x)) / 2147483648.0)
		// Bandpass ~1.4..3.5 kHz via LP minus slower LP.
		v.b3ClickState += float64(s.b3ClickAlpha * (n - v.b3ClickState))
		v.b3ClickLP += float64(float64(0.40*s.b3ClickAlpha) * (v.b3ClickState - v.b3ClickLP))
		clickBP := v.b3ClickState - v.b3ClickLP
		clickGain := float64(1.05 * (0.65 + float64(0.35*s.toneS)))
		sig += float64(float64(v.b3ClickEnv*clickGain) * clickBP)
		v.b3ClickEnv = float64(v.b3ClickEnv * s.b3ClickDecay)
	}

	v.lastL, v.lastR = sig, sig
	return sig
}

func b3TubeSat(x, drive float64) float64 {
	u := float64(x * drive)
	y := fastmath.Tanh(u + float64(0.06*float64(u*u)))
	return y / drive
}

func readLeslieDelay(buf *[leslieBufSize]float64, head int, delaySamples float64) float64 {
	if delaySamples < 1.0 {
		delaySamples = 1.0
	} else if delaySamples > float64(leslieBufSize-3) {
		delaySamples = float64(leslieBufSize - 3)
	}
	n := int(delaySamples)
	frac := delaySamples - float64(n)
	i0 := (head - n) & leslieBufMask
	i1 := (i0 - 1) & leslieBufMask
	s0 := buf[i0]
	return s0 + float64(frac*(buf[i1]-s0))
}

// processB3Master runs the B3 swell expression, 2x-oversampled warm tube
// preamp grit (Warmth), and dual-band stereo Leslie 122 rotary speaker (Chorus).
func (s *Synth) processB3Master(mono float64) (float64, float64) {
	// Swell pedal (pressure adds warm expressive level & preamp push).
	swell := 1.0 + float64(0.25*s.pressureS)
	in := float64(mono * swell)

	// 2x-oversampled warm AO-28 / Leslie 122 tube & transformer preamp drive.
	// Output-transformer flux scales as 1/f: low/mid body (<1.1 kHz) drives the
	// 2x-oversampled tube core warmly while upper-register shimmer stays clean
	// and free of intermodulation aliasing. Both bands pass through the same
	// 15-tap halfband FIR for exact matched group delay (zero crossover comb).
	s.b3SatLP += float64(s.b3SatA * (in - s.b3SatLP))
	satLow := s.b3SatLP
	satHigh := in - satLow

	midLow := float64(0.5 * (s.b3PrePrev + satLow))
	s.b3PrePrev = satLow
	midHigh := float64(0.5 * (s.b3HighPrev + satHigh))
	s.b3HighPrev = satHigh

	tubeDrive := 1.0 + float64(2.4*s.warmthS)
	var pre0, pre1 float64
	if tubeDrive > 1.01 {
		pre0 = b3TubeSat(midLow, tubeDrive) + midHigh
		pre1 = b3TubeSat(satLow, tubeDrive) + satHigh
	} else {
		pre0 = midLow + midHigh
		pre1 = satLow + satHigh
	}
	driven := s.b3PreHB.downsample(pre0, pre1)

	// Dual-band 800 Hz Linkwitz-Riley-style crossover into Treble Horn & Bass Drum.
	s.leslieLP1 += float64(s.leslieCrossA * (driven - s.leslieLP1))
	s.leslieLP2 += float64(s.leslieCrossA * (s.leslieLP1 - s.leslieLP2))
	drumIn := s.leslieLP2
	hornIn := driven - drumIn

	// Always feed Leslie delay rings so sweeping Chorus live never pops.
	s.hornRing[s.leslieHead] = hornIn
	s.drumRing[s.leslieHead] = drumIn

	// Smoothly map Chorus (0..1) -> Leslie rotary speed (Chorale -> Tremolo) & depth.
	// Chorus 0.0 -> 0.25 ramps wet depth 0 -> 1 at Chorale speed (~0.8 Hz).
	// Chorus 0.35 -> 1.0 accelerates smoothly with realistic motor inertia up to ~6.6 Hz!
	speedFrac := math.Max(0.0, (s.chorusS-0.30)/0.70)
	hTarget := 0.80 + float64(5.85*speedFrac)
	dTarget := 0.68 + float64(5.15*speedFrac)

	hAlpha := s.hornFallA
	if hTarget > s.hornSpeed {
		hAlpha = s.hornRiseA
	}
	dAlpha := s.drumFallA
	if dTarget > s.drumSpeed {
		dAlpha = s.drumRiseA
	}
	s.hornSpeed += float64(hAlpha * (hTarget - s.hornSpeed))
	s.drumSpeed += float64(dAlpha * (dTarget - s.drumSpeed))

	// Horn and drum rotate in opposite directions for authentic Leslie 3D swirl!
	s.hornPhase = wrap01(s.hornPhase + s.hornSpeed/s.fs)
	s.drumPhase = wrap01(s.drumPhase - s.drumSpeed/s.fs)

	// Smooth wet mix (exact 0 at Chorus=0 -> 1.0 by Chorus >= 0.33).
	rotaryMix := math.Min(1.0, float64(3.0*s.chorusS))
	// Stereo microphone angular spread (~±65 deg at Width=1.0, exact mono at Width=0).
	micSpread := float64(0.18 * s.widthS)

	var wet [2]float64
	offsets := [2]float64{-micSpread, micSpread}
	for ch := 0; ch < 2; ch++ {
		off := offsets[ch]
		hSin := sinLookup(s.hornPhase + off)
		hCos := sinLookup(s.hornPhase + off + 0.25)
		dSin := sinLookup(s.drumPhase - off)
		dCos := sinLookup(s.drumPhase - off + 0.25)

		hDel := s.leslieHornDelay + float64(s.leslieHornSwing*hSin)
		dDel := s.leslieDrumDelay + float64(s.leslieDrumSwing*dSin)

		hTap := readLeslieDelay(&s.hornRing, s.leslieHead, hDel)
		dTap := readLeslieDelay(&s.drumRing, s.leslieHead, dDel)

		// Directional horn baffle shading: brighter when horn faces mic (hCos > 0),
		// warmer when pointing away (hCos < 0) — unmistakable 3D Leslie horn realism!
		shadeA := 0.42 + float64(0.38*(0.5+float64(0.5*hCos)))
		if ch == 0 {
			s.hornToneL += float64(shadeA * (hTap - s.hornToneL))
			hTap = float64(0.55*hTap) + float64(0.45*s.hornToneL)
		} else {
			s.hornToneR += float64(shadeA * (hTap - s.hornToneR))
			hTap = float64(0.55*hTap) + float64(0.45*s.hornToneR)
		}

		// Directional AM modulation on horn (stronger) and bass drum (warmer).
		hAM := 0.72 + float64(0.32*hCos)
		dAM := 0.86 + float64(0.16*dCos)
		wet[ch] = float64(hTap*hAM) + float64(dTap*dAM)
	}
	s.leslieHead = (s.leslieHead + 1) & leslieBufMask

	outL := driven + float64(rotaryMix*(wet[0]-driven))
	outR := driven + float64(rotaryMix*(wet[1]-driven))
	return outL, outR
}
