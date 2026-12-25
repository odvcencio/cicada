//go:build !tinygo

package piano

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

const (
	// StudioEnabled reports whether the native studio piano voicing engine is compiled in.
	StudioEnabled      = true
	pianoStudioEnabled = StudioEnabled
	MaxStudioVoices    = 24
)

// Voicing selects the acoustic piano model voicing.
type Voicing uint8

const (
	VoicingLegacy Voicing = iota
	VoicingConcert
	VoicingFelt
	VoicingBright
	VoicingUpright
	VoicingCount
)

var VoicingNames = [VoicingCount]string{"legacy", "concert", "felt", "bright", "upright"}

// ParseVoicing parses a piano voicing name.
func ParseVoicing(name string) (Voicing, bool) {
	for i, candidate := range VoicingNames {
		if candidate == name {
			return Voicing(i), true
		}
	}
	return 0, false
}

func (v Voicing) String() string {
	if v < VoicingCount {
		return VoicingNames[v]
	}
	return "unknown"
}

// Params configures the native-only studio acoustic piano voicing.
type Params struct {
	Voicing    Voicing `json:",omitempty"`
	Brightness float64 `json:",omitempty"` // 0..1 hammer and soundboard brightness
	Felt       float64 `json:",omitempty"` // 0..1 felt softness / intimacy
	Body       float64 `json:",omitempty"` // 0..1 spruce body and sympathetic resonance
	Width      float64 `json:",omitempty"` // 0..1 stereo keyboard width
	Voices     int     `json:",omitempty"` // 8..24 simultaneous struck keys
}

// DefaultParams returns the neutral defaults matching the legacy piano.
func DefaultParams() Params {
	return Params{
		Voicing:    VoicingLegacy,
		Brightness: 0.5,
		Felt:       0.5,
		Body:       0.5,
		Width:      0.5,
		Voices:     MaxVoices,
	}
}

// IsLegacy reports whether p matches the default legacy piano configuration.
func (p Params) IsLegacy() bool {
	return p == DefaultParams()
}

// Validate checks finiteness and bounds for all studio piano controls.
func (p Params) Validate() error {
	if p.Voicing >= VoicingCount {
		return Error("piano voicing is invalid")
	}
	for _, x := range [...]float64{p.Brightness, p.Felt, p.Body, p.Width} {
		if math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x > 1 {
			return Error("piano parameter must be finite and between 0 and 1")
		}
	}
	if p.Voices < MaxVoices || p.Voices > MaxStudioVoices {
		return Error("piano voices must be between 8 and 24")
	}
	return nil
}

type voicingProfile struct {
	stiffnessScale float64 // bends partial dispersion (upright > concert > felt)
	detuneCents    float64 // unison string detuning spread
	t60Scale       float64 // base sustain T60 multiplier
	hammerBright   float64 // felt contact cutoff multiplier
	boardLPHz      float64 // warm wood output lowpass base cutoff
	bodyMix        float64 // spruce body resonator share
	thumpLevel     float64 // woody keybed thump level
	feltNoise      float64 // soft felt contact puff level
	damperNoise    float64 // soft damper release contact level
	spread         float64 // base stereo keyboard pan spread
	outputTrim     float64 // calibrated to sit near legacy piano loudness
}

var voicingProfiles = [VoicingCount]voicingProfile{
	VoicingLegacy: {
		stiffnessScale: 1.0, detuneCents: 1.2, t60Scale: 1.0, hammerBright: 0.95,
		boardLPHz: 5800, bodyMix: 0.45, thumpLevel: 0.12, feltNoise: 0.06,
		damperNoise: 0.03, spread: 0.55, outputTrim: 0.042,
	},
	VoicingConcert: {
		stiffnessScale: 1.0, detuneCents: 1.15, t60Scale: 1.12, hammerBright: 0.92,
		boardLPHz: 6200, bodyMix: 0.48, thumpLevel: 0.13, feltNoise: 0.065,
		damperNoise: 0.035, spread: 0.68, outputTrim: 0.042,
	},
	VoicingFelt: {
		stiffnessScale: 0.88, detuneCents: 0.85, t60Scale: 0.88, hammerBright: 0.38,
		boardLPHz: 2950, bodyMix: 0.58, thumpLevel: 0.24, feltNoise: 0.15,
		damperNoise: 0.075, spread: 0.52, outputTrim: 0.056,
	},
	VoicingBright: {
		stiffnessScale: 1.08, detuneCents: 1.35, t60Scale: 1.05, hammerBright: 1.75,
		boardLPHz: 8800, bodyMix: 0.38, thumpLevel: 0.10, feltNoise: 0.055,
		damperNoise: 0.030, spread: 0.74, outputTrim: 0.037,
	},
	VoicingUpright: {
		stiffnessScale: 1.48, detuneCents: 2.95, t60Scale: 0.78, hammerBright: 0.78,
		boardLPHz: 4600, bodyMix: 0.60, thumpLevel: 0.20, feltNoise: 0.10,
		damperNoise: 0.055, spread: 0.42, outputTrim: 0.046,
	},
}

type studioModeCoeff struct {
	c, s, decay float32
	hz          float32
	partial     float32
	bridge      float32
}

type studioKey struct {
	modes       [MaxModes]studioModeCoeff
	count       int
	panL, panR  float32
	damper      float32
	damperAlpha float32
	lifetime    int
	fundHz      float32
}

type studioVoice struct {
	state      [MaxModes]modeState
	key        *studioKey
	note       uint8
	held       bool
	age        int
	damping    float32
	attack     float32
	attackStep float32
	ampVel     float32
	lastL      float32
	lastR      float32
	// Subtle woody action cues (thump oscillator + felt puff).
	thumpQ, thumpP, thumpC, thumpS, thumpR float32
	feltEnv, feltR, feltLP                 float32
	rng                                    uint32
}

type studioState struct {
	active      bool
	params      Params
	profile     voicingProfile
	keys        [keyCount]studioKey
	voices      [MaxStudioVoices]studioVoice
	voiceLimit  int
	boardL      [6]resonator
	boardR      [6]resonator
	lp1L, lp1R  float32
	lp2L, lp2R  float32
	lpAlpha     float32
	dampEnv     float32
	dampR       float32
	dampLP      float32
	dampRNG     uint32
	feltLPAlpha float32
	bodyGain    float32
	sympGain    float32
	dryMix      float32
	hitSeq      uint32
	outTrim     float32
	// Dynamic drive compensation: keep subtle wood saturation smooth.
	satDrive float32
	satNorm  float32
}

// NewWithParams creates a modeled piano with optional studio voicing settings.
// DefaultParams produces the exact legacy piano bit-for-bit.
func NewWithParams(sampleRate int, params Params) (*Instrument, error) {
	if err := params.Validate(); err != nil {
		return nil, err
	}
	if params.IsLegacy() {
		return New(sampleRate)
	}
	p, err := New(sampleRate)
	if err != nil {
		return nil, err
	}
	p.initStudio(params)
	return p, nil
}

func (p *Instrument) initStudio(params Params) {
	s := &p.studio
	s.active = true
	s.params = params
	s.profile = voicingProfiles[params.Voicing]
	s.voiceLimit = params.Voices
	if s.voiceLimit < MaxVoices {
		s.voiceLimit = MaxVoices
	}
	if s.voiceLimit > MaxStudioVoices {
		s.voiceLimit = MaxStudioVoices
	}
	fs := float64(p.rate)

	// Brightness & felt jointly shape both the hammer contact spectrum and
	// the warm spruce soundboard output filter.
	brightFactor := detmath.Exp2((params.Brightness - 0.5) * 1.4)
	feltFactor := detmath.Exp2((0.5 - params.Felt) * 1.15)
	boardCut := min(0.38*fs, max(1200.0, float64(s.profile.boardLPHz*float64(brightFactor*feltFactor))))
	s.lpAlpha = float32(1 - detmath.Exp(-2*math.Pi*boardCut/fs))
	s.feltLPAlpha = float32(1 - detmath.Exp(-2*math.Pi*950/fs))
	s.dampR = float32(detmath.Exp(-1 / (0.011 * fs)))
	s.dampRNG = 0x5f3759df

	bodyScale := 0.35 + float64(1.3*params.Body)
	s.bodyGain = float32(s.profile.bodyMix * bodyScale)
	s.dryMix = float32(max(0.28, 1.0-float64(0.58*s.profile.bodyMix*float64(0.5+float64(0.5*params.Body)))))
	s.sympGain = float32(0.055 * bodyScale)
	s.outTrim = float32(s.profile.outputTrim)
	s.satDrive = float32(1.35)
	s.satNorm = float32(1.0 / detmath.Tanh(float64(s.satDrive)))

	// Re-tune sympathetic harp strings slightly warmer for studio voicing.
	for i := range p.sympathetic {
		f := noteFrequency(i + MinNote)
		p.sympathetic[i] = newResonator(f, (2.2+2.6/(1+f/400))*s.profile.t60Scale, fs, 0.00005)
		p.sympathetic[i].damped = float32(detmath.Exp(-1 / (0.032 * fs)))
	}

	// Six slightly decorrelated stereo spruce soundboard/cabinet modes.
	// Gain values account for the resonator's peak response (~gain * tau * fs).
	freqL := [6]float64{94, 185, 340, 640, 1280, 2450}
	freqR := [6]float64{99, 196, 358, 675, 1345, 2580}
	gains := [6]float64{0.0028, 0.0048, 0.0068, 0.0072, 0.0062, 0.0046}
	for i := range 6 {
		tauL := 1 / (math.Pi * (22 + float64(0.08*freqL[i])))
		tauR := 1 / (math.Pi * (22 + float64(0.08*freqR[i])))
		s.boardL[i] = newResonator(freqL[i], tauL, fs, gains[i])
		s.boardR[i] = newResonator(freqR[i], tauR, fs, gains[i])
	}

	// Prepare all 88 studio keys with stiff-string dispersion, double-decay
	// polarization pairs, register-balanced bridge coupling, and stereo pan.
	for i := range s.keys {
		p.prepareStudioKey(i)
	}
}

func (p *Instrument) prepareStudioKey(index int) {
	s := &p.studio
	prof := &s.profile
	note := index + MinNote
	f := noteFrequency(note)
	fs := float64(p.rate)
	k := &s.keys[index]
	k.fundHz = float32(f)
	k.count = 0

	strings := 3
	if note < 33 {
		strings = 1
	} else if note < 48 {
		strings = 2
	}

	// Hammer strike position ~1/7.8..1/8.4 suppresses harsh 7th/8th partials.
	strikePos := 0.118 + float64(0.017*float64(MaxNote-note)/float64(keyCount-1))
	// Register-graded stereo width: bass left, treble right, scaled by Width knob.
	width := prof.spread * (0.25 + float64(1.35*s.params.Width))
	if width > 0.92 {
		width = 0.92
	}
	pan := width * float64(note-64) / 44.0
	if pan < -0.9 {
		pan = -0.9
	} else if pan > 0.9 {
		pan = 0.9
	}
	angle := (pan + 1) * math.Pi * 0.25
	// Equal-power pan blended subtly with center so bass retains coherent body.
	rawL := detmath.Cos(angle)
	rawR := detmath.Sin(angle)
	k.panL = float32(float64(0.72*rawL) + float64(0.28*0.70710678))
	k.panR = float32(float64(0.72*rawR) + float64(0.28*0.70710678))

	// Realistic sustain T60 curve: long singing bass, singing mid, crisper treble.
	baseT60 := 7.2 * detmath.Exp2(float64(60-note)/26.0) * prof.t60Scale
	if baseT60 > 18.0 {
		baseT60 = 18.0
	} else if baseT60 < 0.7 {
		baseT60 = 0.7
	}
	// Bass dampers catch more slowly than treble dampers.
	dampSec := 0.085 + float64(0.115*float64(max(0, 88-note))/float64(88-MinNote))
	k.damper = float32(detmath.Exp(-6.907755 / (dampSec * fs)))
	k.damperAlpha = float32(1 - detmath.Exp(-1/(0.008*fs)))
	k.lifetime = int(min(26.0, baseT60*1.65) * fs)

	b := float64(Stiffness(uint8(note)) * prof.stiffnessScale)
	maxPartials := MaxModes / strings
	for partial := 1; partial <= maxPartials; partial++ {
		pf := float64(partial)
		dispHz := f * pf * math.Sqrt((1+float64(b*float64(partial*partial)))/(1+b))
		if dispHz >= 0.40*fs {
			continue
		}
		sinComb := math.Abs(detmath.Sin(math.Pi * pf * strikePos))
		var comb float64
		if partial <= 3 {
			comb = 0.62 + float64(0.38*sinComb)
		} else {
			comb = 0.14 + float64(0.86*sinComb)
		}
		if partial == 1 {
			comb = float64(comb * 1.35)
		} else if partial == 2 {
			comb = float64(comb * 1.12)
		}
		hp := float64(dispHz*dispHz) / (float64(dispHz*dispHz) + float64(65.0*65.0))
		pKnee := 2.6 + float64(0.035*float64(max(0, 72-note)))
		rolloff := 1.0 / detmath.Pow(1.0+float64(pf/pKnee), 1.45)
		sign := 1.0
		if partial%2 == 0 {
			sign = -1.0
		}
		for stringIndex := 0; stringIndex < strings; stringIndex++ {
			detune := 0.0
			if strings > 1 {
				offset := float64(stringIndex) - float64(float64(strings-1)*0.5)
				detune = offset * prof.detuneCents
				// Subtle asymmetry keeps 3-string chorusing organic, never cyclic.
				if stringIndex == 2 {
					detune *= 1.18
				}
			}
			hz := dispHz * detmath.Exp2(detune/1200.0)
			if hz >= 0.40*fs {
				continue
			}
			// True double decay: string 0 carries the focused prompt sound;
			// strings 1..2 carry the longer singing aftersound.
			var t60 float64
			var strWeight float64
			if strings > 1 && stringIndex == 0 {
				t60 = baseT60 * 0.56 / (1 + float64(0.048*pf*pf) + hz/6500.0)
				strWeight = 1.25 / float64(strings)
			} else {
				t60 = baseT60 / (1 + float64(0.020*pf*pf) + hz/11500.0)
				strWeight = 0.92 / float64(strings)
			}
			if t60 < 0.025 {
				t60 = 0.025
			}
			rho := detmath.Exp(-6.907755 / (t60 * fs))
			w := 2 * math.Pi * hz / fs
			k.modes[k.count] = studioModeCoeff{
				c:       float32(detmath.Cos(w)),
				s:       float32(detmath.Sin(w)),
				decay:   float32(rho),
				hz:      float32(hz),
				partial: float32(partial),
				bridge:  float32(sign * comb * hp * rolloff * strWeight),
			}
			k.count++
		}
	}
}

func (p *Instrument) studioActive() bool {
	return p.studio.active
}

func (p *Instrument) studioNoteOn(note, velocity uint8) error {
	if note < MinNote || note > MaxNote || velocity > 127 {
		return Error("piano note or velocity is out of range")
	}
	if velocity == 0 {
		p.studioNoteOff(note)
		return nil
	}
	s := &p.studio
	prof := &s.profile
	p.excited = true

	index := -1
	// Retrigger existing key slot to preserve vibrating string resonance.
	for i := range s.voiceLimit {
		if s.voices[i].key != nil && s.voices[i].note == note {
			index = i
			break
		}
	}
	if index < 0 {
		for i := range s.voiceLimit {
			if s.voices[i].key == nil {
				index = i
				break
			}
		}
	}
	if index < 0 {
		index = 0
		for i := 1; i < s.voiceLimit; i++ {
			v, best := &s.voices[i], &s.voices[index]
			if !v.held && best.held || v.held == best.held && v.age > best.age {
				index = i
			}
		}
	}

	v := &s.voices[index]
	retrigger := v.key != nil && v.note == note
	if v.key != nil && !retrigger {
		p.tailL += v.lastL
		p.tailR += v.lastR
		p.tailFrames = p.stealFrames
		if v.held {
			p.held[v.note-MinNote] = 0
		}
		*v = studioVoice{}
	}

	k := &s.keys[note-MinNote]
	v.key = k
	v.note = note
	v.held = true
	v.age = 0
	v.damping = 1
	p.held[note-MinNote] = 1
	s.hitSeq++
	v.rng = 0x9e3779b9 ^ uint32(note)*7919 ^ s.hitSeq*2654435761
	if v.rng == 0 {
		v.rng = 1
	}

	x := float64(velocity) / 127.0
	// Expressive dynamic amplitude curve with soft piano pp and powerful ff.
	ampVel := 0.14 + float64(0.96*detmath.Pow(x, 1.55))
	v.ampVel = float32(ampVel)

	// Velocity-driven felt hammer contact cutoff:
	// pp strikes excite almost purely fundamental & 2nd partial;
	// ff strikes bloom cleanly into singing upper harmonics.
	brightKnob := detmath.Exp2((s.params.Brightness - 0.5) * 1.9)
	feltKnob := detmath.Exp2((0.5 - s.params.Felt) * 1.5)
	f0 := float64(k.fundHz)
	velCutMult := 1.05 + float64(13.5*detmath.Pow(x, 1.85))
	fContact := f0 * velCutMult * prof.hammerBright * brightKnob * feltKnob
	if fContact < f0*0.95 {
		fContact = f0 * 0.95
	}
	if fContact > 12500 {
		fContact = 12500
	}

	// Soft attack ramp: slower & rounder for soft strikes and felt voicing.
	attackSec := (0.0018 + float64(0.0048*float64(1-x)*float64(0.5+s.params.Felt)))
	if s.params.Voicing == VoicingFelt {
		attackSec *= 1.45
	}
	attackFrames := max(4.0, attackSec*float64(p.rate))
	v.attack = 0
	if retrigger {
		v.attack = 0.55
	}
	v.attackStep = float32((1.0 - float64(v.attack)) / attackFrames)

	// Excite each modal oscillator using the felt contact lowpass curve.
	for i := range k.count {
		m := &k.modes[i]
		ratio := float64(m.hz) / fContact
		r2 := float64(ratio * ratio)
		// Smooth ~2.4-order felt rolloff: 1 / (1 + (hz/fc)^2.4).
		feltLP := 1.0 / (1.0 + float64(r2*math.Sqrt(ratio)))
		excite := float32(ampVel * feltLP)
		if retrigger {
			// Retain existing motion while adding fresh hammer impulse.
			v.state[i].p = float32(v.state[i].p*0.42) + excite
		} else {
			v.state[i].q = 0
			v.state[i].p = excite
		}
	}

	// Subtle woody keybed thump + felt contact puff.
	thumpScale := prof.thumpLevel * (0.4 + float64(1.2*s.params.Felt)) * (0.25 + float64(0.75*x))
	thumpHz := 96.0 + float64(48.0*float64(note-MinNote)/float64(keyCount-1))
	ang := 2 * math.Pi * thumpHz / float64(p.rate)
	v.thumpC = float32(detmath.Cos(ang))
	v.thumpS = float32(detmath.Sin(ang))
	v.thumpR = float32(detmath.Exp(-1 / (0.017 * float64(p.rate))))
	v.thumpQ = 0
	v.thumpP = float32(thumpScale)

	feltScale := prof.feltNoise * (0.35 + float64(1.3*s.params.Felt)) * (0.2 + float64(0.8*x))
	v.feltEnv = float32(feltScale)
	v.feltR = float32(detmath.Exp(-1 / (0.0065 * float64(p.rate))))
	return nil
}

func (p *Instrument) studioNoteOff(note uint8) {
	if note < MinNote || note > MaxNote {
		return
	}
	s := &p.studio
	p.held[note-MinNote] = 0
	for i := range s.voiceLimit {
		v := &s.voices[i]
		if v.key != nil && v.note == note && v.held {
			v.held = false
			// Tiny soft damper-felt release cue when pedal is up on damped strings.
			if note < 89 && p.pedal < 0.5 && v.age > p.rate/30 {
				cue := float32(s.profile.damperNoise * float64(0.4+s.params.Felt) * float64(v.ampVel) * (1 - float64(p.pedal)))
				if cue > s.dampEnv {
					s.dampEnv = cue
				}
			}
		}
	}
}

func (p *Instrument) studioAllNotesOff() {
	clear(p.held[:])
	s := &p.studio
	for i := range s.voiceLimit {
		s.voices[i].held = false
	}
}

func (p *Instrument) studioSetSustain(value float32) error {
	if value != value || value < 0 || value > 1 {
		return Error("piano sustain must be between zero and one")
	}
	p.pedalTarget = value
	return nil
}

func (p *Instrument) studioActiveVoices() int {
	n := 0
	for i := range p.studio.voiceLimit {
		if p.studio.voices[i].key != nil {
			n++
		}
	}
	return n
}

func studioRand(seed *uint32) float32 {
	x := *seed
	if x == 0 {
		x = 0x6d2b79f5
	}
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	*seed = x
	return float32(int32(x)) / 2147483648
}

func (p *Instrument) studioNextStereo() (float32, float32) {
	p.pedal += float32((p.pedalTarget - p.pedal) * p.pedalAlpha)
	if !p.excited {
		return 0, 0
	}
	s := &p.studio
	var dryL, dryR float32
	for i := range s.voiceLimit {
		v := &s.voices[i]
		k := v.key
		if k == nil {
			continue
		}
		var bridge float32
		rhoDamper := v.damping
		for j := range k.count {
			m := &k.modes[j]
			st := &v.state[j]
			q := float32(m.c*st.q) + float32(m.s*st.p)
			a := float32(m.c*st.p) - float32(m.s*st.q)
			rho := float32(m.decay * rhoDamper)
			st.q = float32(q * rho)
			st.p = float32(a * rho)
			bridge += float32(st.q * m.bridge)
		}

		// Woody keybed thump + soft felt contact puff.
		var cue float32
		if v.thumpP != 0 || v.thumpQ != 0 {
			tq := float32(v.thumpC*v.thumpQ) + float32(v.thumpS*v.thumpP)
			tp := float32(v.thumpC*v.thumpP) - float32(v.thumpS*v.thumpQ)
			v.thumpQ = float32(tq * v.thumpR)
			v.thumpP = float32(tp * v.thumpR)
			if math.Abs(float64(v.thumpQ))+math.Abs(float64(v.thumpP)) < 1e-6 {
				v.thumpQ, v.thumpP = 0, 0
			}
			cue += v.thumpQ
		}
		if v.feltEnv > 1e-6 {
			noise := float32(studioRand(&v.rng) * v.feltEnv)
			v.feltLP += float32(s.feltLPAlpha * (noise - v.feltLP))
			cue += v.feltLP
			v.feltEnv = float32(v.feltEnv * v.feltR)
		} else {
			v.feltEnv = 0
			v.feltLP = float32(v.feltLP * 0.9)
		}

		if v.attack < 1 {
			v.attack += v.attackStep
			if v.attack > 1 {
				v.attack = 1
			}
		}

		voiceOut := float32(bridge*v.attack) + cue
		vl := float32(voiceOut * k.panL)
		vr := float32(voiceOut * k.panR)
		v.lastL = vl
		v.lastR = vr
		dryL += vl
		dryR += vr

		damping := float32(1)
		if !v.held && v.note < 89 {
			damping = k.damper + float32((1-k.damper)*p.pedal)
		}
		v.damping += float32((damping - v.damping) * k.damperAlpha)
		v.age++
		if v.age > k.lifetime || (!v.held && v.note < 89 && p.pedal < 0.001 && v.age > p.rate/2 && abs(bridge) < 1e-6) {
			for j := range k.count {
				s.voices[i].state[j].q = 0
				s.voices[i].state[j].p = 0
			}
			v.key = nil
		}
	}

	if p.tailFrames > 0 {
		dryL += p.tailL
		dryR += p.tailR
		p.tailL = float32(p.tailL * p.tailDecay)
		p.tailR = float32(p.tailR * p.tailDecay)
		p.tailFrames--
	}

	bridgeMono := float32((dryL + dryR) * 0.5)

	// Shared 88-string sympathetic harp resonance.
	var resonance float32
	for i := range p.sympathetic {
		r := &p.sympathetic[i]
		lift := p.pedal
		if p.held[i] != 0 || i+MinNote >= 89 {
			lift = 1
		}
		damp := r.damped + float32((r.decay-r.damped)*lift)
		resonance += r.next(bridgeMono, damp)
	}

	// Decorrelated stereo spruce soundboard/cabinet resonator bank.
	var plateL, plateR float32
	for i := range 6 {
		plateL += s.boardL[i].next(dryL, s.boardL[i].decay)
		plateR += s.boardR[i].next(dryR, s.boardR[i].decay)
	}

	// Subtle damper felt release cue.
	var dampCue float32
	if s.dampEnv > 1e-6 {
		dn := float32(studioRand(&s.dampRNG) * s.dampEnv)
		s.dampLP += float32(s.feltLPAlpha * (dn - s.dampLP))
		dampCue = s.dampLP
		s.dampEnv = float32(s.dampEnv * s.dampR)
	} else {
		s.dampEnv = 0
		s.dampLP = float32(s.dampLP * 0.9)
	}

	left := float32(dryL*s.dryMix) + float32(plateL*s.bodyGain) + float32(resonance*s.sympGain) + dampCue
	right := float32(dryR*s.dryMix) + float32(plateR*s.bodyGain) + float32(resonance*float32(s.sympGain*1.08)) + dampCue

	// Cascaded 2-pole warm wooden soundboard lowpass.
	s.lp1L += float32(s.lpAlpha * (left - s.lp1L))
	s.lp2L += float32(s.lpAlpha * (s.lp1L - s.lp2L))
	s.lp1R += float32(s.lpAlpha * (right - s.lp1R))
	s.lp2R += float32(s.lpAlpha * (s.lp1R - s.lp2R))

	// Calibrated trim + gentle soft-knee wood headroom saturation.
	outL := float32(s.lp2L * s.outTrim)
	outR := float32(s.lp2R * s.outTrim)
	outL = float32(fastmath.Tanh(float64(outL*s.satDrive)) * float64(s.satNorm))
	outR = float32(fastmath.Tanh(float64(outR*s.satDrive)) * float64(s.satNorm))

	// 12 Hz DC blocker.
	dcL := outL - p.dcInL + float32(p.dcPole*p.dcOutL)
	dcR := outR - p.dcInR + float32(p.dcPole*p.dcOutR)
	p.dcInL, p.dcInR, p.dcOutL, p.dcOutR = outL, outR, dcL, dcR

	p.frames++
	if p.frames%flushFrames == 0 {
		p.flushStudioSubnormals()
	}
	return dcL, dcR
}

func (p *Instrument) flushStudioSubnormals() {
	s := &p.studio
	p.pedal = subnormal.Flush(p.pedal)
	for i := range s.voiceLimit {
		v := &s.voices[i]
		if v.key == nil {
			continue
		}
		for j := range v.key.count {
			st := &v.state[j]
			st.q, st.p = subnormal.Flush(st.q), subnormal.Flush(st.p)
		}
		v.thumpQ, v.thumpP = subnormal.Flush(v.thumpQ), subnormal.Flush(v.thumpP)
		v.feltEnv, v.feltLP = subnormal.Flush(v.feltEnv), subnormal.Flush(v.feltLP)
	}
	for i := range p.sympathetic {
		r := &p.sympathetic[i]
		r.q, r.p = subnormal.Flush(r.q), subnormal.Flush(r.p)
	}
	for i := range 6 {
		s.boardL[i].q, s.boardL[i].p = subnormal.Flush(s.boardL[i].q), subnormal.Flush(s.boardL[i].p)
		s.boardR[i].q, s.boardR[i].p = subnormal.Flush(s.boardR[i].q), subnormal.Flush(s.boardR[i].p)
	}
	s.lp1L, s.lp2L = subnormal.Flush(s.lp1L), subnormal.Flush(s.lp2L)
	s.lp1R, s.lp2R = subnormal.Flush(s.lp1R), subnormal.Flush(s.lp2R)
	s.dampEnv, s.dampLP = subnormal.Flush(s.dampEnv), subnormal.Flush(s.dampLP)
	p.tailL, p.tailR = subnormal.Flush(p.tailL), subnormal.Flush(p.tailR)
	p.dcInL, p.dcInR = subnormal.Flush(p.dcInL), subnormal.Flush(p.dcInR)
	p.dcOutL, p.dcOutR = subnormal.Flush(p.dcOutL), subnormal.Flush(p.dcOutR)
}

func (p *Instrument) studioReset() {
	s := &p.studio
	for i := range s.voices {
		s.voices[i] = studioVoice{}
	}
	for i := range 6 {
		s.boardL[i].q, s.boardL[i].p = 0, 0
		s.boardR[i].q, s.boardR[i].p = 0, 0
	}
	s.lp1L, s.lp1R, s.lp2L, s.lp2R = 0, 0, 0, 0
	s.dampEnv, s.dampLP = 0, 0
	s.hitSeq = 0
}
