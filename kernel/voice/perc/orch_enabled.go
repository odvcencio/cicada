//go:build !tinygo

// Package perc implements Cicada's native-only Studio Orchestral Tuned
// Percussion / Harp (Orch) and Studio Acoustic Hand Percussion (HandPerc)
// synthesis engines.
//
// Orch models five distinct acoustic orchestral tuned percussion instruments:
//   - harp: concert pedal harp with phase-compensated fractional-delay
//     gut/nylon string waveguide, finger-flesh pluck transient, 4-mode spruce
//     soundboard resonance, register stereo width, and soft natural NoteOff ring
//   - celesta: felt-hammered steel bar over wooden resonator box with warm
//     fundamental, soft felt thump, and delicate 2.756x / 5.404x bell shimmer
//   - timpani: concert kettle drum with tuned calfskin membrane harmonic modal
//     series (1.0, 1.50, 1.99, 2.44, 2.90), copper kettle cavity resonance,
//     velocity-responsive felt-to-wood mallet thud, and sub-140 Hz mono coherence
//   - kalimba: acoustic thumb piano with warm woody fundamental, thumb-nail
//     pluck click, hollow wooden box cavity modes, and metallic upper tine overtones
//   - glockenspiel: concert steel bells with strictly bandlimited crystalline
//     bar partials (1.0, 2.756, 5.404, < 0.40*fs), crisp hard-mallet attack,
//     and long sparkling shimmer
//
// All audio paths use strictly deterministic arithmetic (detmath/fastmath,
// explicit product rounding for zero cross-architecture FMAs, periodic
// subnormal flushing, and zero per-sample heap allocations).
package perc

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// Enabled reports whether the native studio percussion and harp DSP engines are
// compiled in.
const (
	Enabled       = true
	OrchMaxVoices = 12

	minSampleRate = 8000
	maxSampleRate = 192000

	// harpDelaySize is a power-of-two string waveguide ring buffer covering down
	// to ~23.4 Hz even at 192 kHz (comfortably below C1 / C2 concert harp range).
	harpDelaySize = 8192
	harpDelayMask = harpDelaySize - 1

	orchMaxModes = 7
	twoPi64      = 2 * math.Pi
	ctrlInterval = 32
)

type validationError string

func (e validationError) Error() string { return string(e) }

// OrchModel selects the orchestral tuned percussion or harp instrument model.
type OrchModel uint8

const (
	OrchHarp OrchModel = iota
	OrchCelesta
	OrchTimpani
	OrchKalimba
	OrchGlockenspiel
	OrchModelCount
)

// OrchModelNames lists valid orchestral percussion model names in enum order.
var OrchModelNames = [OrchModelCount]string{
	"harp",
	"celesta",
	"timpani",
	"kalimba",
	"glockenspiel",
}

// ParseOrchModel parses an orchestral percussion model name.
func ParseOrchModel(name string) (OrchModel, bool) {
	for i, candidate := range OrchModelNames {
		if candidate == name {
			return OrchModel(i), true
		}
	}
	return 0, false
}

// String returns the canonical orchestral percussion model name.
func (m OrchModel) String() string {
	if m < OrchModelCount {
		return OrchModelNames[m]
	}
	return "unknown"
}

// OrchParams configures the native orchestral tuned percussion and harp engine.
type OrchParams struct {
	Model OrchModel `json:",omitempty"`
	Tone  float64   `json:",omitempty"` // 0..1 brightness / mallet hardness
	Body  float64   `json:",omitempty"` // 0..1 soundboard / kettle / box resonance
	Decay float64   `json:",omitempty"` // 0..1 sustain tail length
	Width float64   `json:",omitempty"` // 0..1 natural stereo register & room spread
}

// DefaultOrchParams returns the default studio orchestral percussion parameters.
func DefaultOrchParams() OrchParams {
	return OrchParams{
		Model: OrchHarp,
		Tone:  0.55,
		Body:  0.55,
		Decay: 0.55,
		Width: 0.6,
	}
}

// Validate checks finiteness and range bounds for all orchestral percussion controls.
func (p OrchParams) Validate() error {
	if p.Model >= OrchModelCount {
		return validationError("orch model is invalid")
	}
	for _, x := range [...]float64{p.Tone, p.Body, p.Decay, p.Width} {
		if math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x > 1 {
			return validationError("orch parameter must be finite and between 0 and 1")
		}
	}
	return nil
}

// percBiquad is a deterministic Direct Form II Transposed biquad filter with
// explicit product rounding for zero cross-architecture FMA differences.
type percBiquad struct {
	b0, b1, b2 float64
	a1, a2     float64
	z1, z2     float64
}

func (b *percBiquad) reset() {
	b.z1 = 0
	b.z2 = 0
}

func (b *percBiquad) flush() {
	b.z1 = subnormal.Flush64(b.z1)
	b.z2 = subnormal.Flush64(b.z2)
}

func (b *percBiquad) setLowpass(fc, q, sr float64) {
	fc = clampFreq(fc, 20, 0.42*sr)
	if q < 0.25 {
		q = 0.25
	}
	w0 := twoPi64 * (fc / sr)
	sn, cs := detmath.Sincos(w0)
	alpha := sn / float64(2*q)
	invA0 := 1.0 / (1.0 + alpha)
	oneMinusCs := 1.0 - cs
	b.b0 = float64(float64(oneMinusCs*0.5) * invA0)
	b.b1 = float64(oneMinusCs * invA0)
	b.b2 = b.b0
	b.a1 = float64(float64(-2*cs) * invA0)
	b.a2 = float64((1.0 - alpha) * invA0)
}

func (b *percBiquad) setHighpass(fc, q, sr float64) {
	fc = clampFreq(fc, 15, 0.42*sr)
	if q < 0.25 {
		q = 0.25
	}
	w0 := twoPi64 * (fc / sr)
	sn, cs := detmath.Sincos(w0)
	alpha := sn / float64(2*q)
	invA0 := 1.0 / (1.0 + alpha)
	onePlusCs := 1.0 + cs
	b.b0 = float64(float64(onePlusCs*0.5) * invA0)
	b.b1 = float64((-onePlusCs) * invA0)
	b.b2 = b.b0
	b.a1 = float64(float64(-2*cs) * invA0)
	b.a2 = float64((1.0 - alpha) * invA0)
}

func (b *percBiquad) setBandpass(fc, q, sr float64) {
	fc = clampFreq(fc, 20, 0.42*sr)
	if q < 0.25 {
		q = 0.25
	}
	w0 := twoPi64 * (fc / sr)
	sn, cs := detmath.Sincos(w0)
	alpha := sn / float64(2*q)
	invA0 := 1.0 / (1.0 + alpha)
	b.b0 = float64(alpha * invA0)
	b.b1 = 0
	b.b2 = -b.b0
	b.a1 = float64(float64(-2*cs) * invA0)
	b.a2 = float64((1.0 - alpha) * invA0)
}

func (b *percBiquad) setHighShelf(fc, gainDB, sr float64) {
	fc = clampFreq(fc, 40, 0.42*sr)
	A := detmath.Pow(10.0, gainDB/40.0)
	w0 := twoPi64 * (fc / sr)
	sn, cs := detmath.Sincos(w0)
	twoSqrtAAlpha := float64(float64(2*math.Sqrt(A)) * (sn / math.Sqrt2))
	aPlus := A + 1.0
	aMinus := A - 1.0
	aPlusCs := float64(aPlus * cs)
	aMinusCs := float64(aMinus * cs)
	a0 := aPlus - aMinusCs + twoSqrtAAlpha
	invA0 := 1.0 / a0
	b.b0 = float64(float64(A*(aPlus+aMinusCs+twoSqrtAAlpha)) * invA0)
	b.b1 = float64(float64(-2*A*(aMinus+aPlusCs)) * invA0)
	b.b2 = float64(float64(A*(aPlus+aMinusCs-twoSqrtAAlpha)) * invA0)
	b.a1 = float64(float64(2*(aMinus-aPlusCs)) * invA0)
	b.a2 = float64((aPlus - aMinusCs - twoSqrtAAlpha) * invA0)
}

func (b *percBiquad) process(x float64) float64 {
	y := float64(b.b0*x) + b.z1
	b.z1 = float64(b.b1*x) - float64(b.a1*y) + b.z2
	b.z2 = float64(b.b2*x) - float64(b.a2*y)
	return y
}

// bodyMode is a constant-peak resonant bandpass mode for soundboard/box/kettle bodies.
type bodyMode struct {
	b0     float64
	a1, a2 float64
	z1, z2 float64
}

func (m *bodyMode) configure(fc, q, gain, sr float64) {
	fc = clampFreq(fc, 30, 0.40*sr)
	if q < 0.5 {
		q = 0.5
	}
	r := detmath.Exp(-math.Pi * fc / float64(q*sr))
	if r > 0.9985 {
		r = 0.9985
	}
	w0 := twoPi64 * (fc / sr)
	cs := detmath.Cos(w0)
	m.b0 = float64(gain * float64((1.0-r)*0.5))
	m.a1 = float64(-2.0 * float64(r*cs))
	m.a2 = float64(r * r)
}

func (m *bodyMode) reset() {
	m.z1 = 0
	m.z2 = 0
}

func (m *bodyMode) flush() {
	m.z1 = subnormal.Flush64(m.z1)
	m.z2 = subnormal.Flush64(m.z2)
}

func (m *bodyMode) process(diffIn float64) float64 {
	y := float64(m.b0*diffIn) - float64(m.a1*m.z1) - float64(m.a2*m.z2)
	m.z2 = m.z1
	m.z1 = y
	return y
}

// modalOsc is an exact 2D coupled-form rotation oscillator with independent
// sustain and release damping rates, providing zero pitch drift and exact tuning.
type modalOsc struct {
	x, y      float64 // quadrature state
	c, s      float64 // cos(w), sin(w)
	rHold     float64 // per-sample decay while held
	rRel      float64 // per-sample decay when released
	gain      float64 // modal mix gain
	panOffset float64 // subtle stereo shimmer offset (-1..+1)
	active    bool
}

type orchModelSpec struct {
	modesHz     [4]float64
	modesQ      [4]float64
	modesGain   [4]float64
	bodyMixBase float64
	dryMixBase  float64
	lpBaseHz    float64
	lpQ         float64
	hpHz        float64
	stereoScale float64
	monoLow     bool // true on timpani: strict sub-140 Hz mono coherence
	outputTrim  float64
}

var orchModelSpecs = [OrchModelCount]orchModelSpec{
	OrchHarp: {
		// Concert pedal harp spruce soundboard & cavity resonances.
		modesHz:     [4]float64{118, 224, 412, 790},
		modesQ:      [4]float64{5.2, 5.0, 4.4, 3.8},
		modesGain:   [4]float64{0.82, 0.90, 0.62, 0.36},
		bodyMixBase: 0.68,
		dryMixBase:  0.68,
		lpBaseHz:    6400,
		lpQ:         0.70,
		hpHz:        32,
		stereoScale: 0.78,
		monoLow:     false,
		outputTrim:  0.84,
	},
	OrchCelesta: {
		// Warm wooden resonator chamber + delicate studio presence.
		modesHz:     [4]float64{195, 390, 820, 1720},
		modesQ:      [4]float64{4.2, 4.0, 3.4, 2.8},
		modesGain:   [4]float64{0.58, 0.62, 0.44, 0.32},
		bodyMixBase: 0.36,
		dryMixBase:  0.90,
		lpBaseHz:    11500,
		lpQ:         0.70,
		hpHz:        55,
		stereoScale: 0.82,
		monoLow:     false,
		outputTrim:  0.34,
	},
	OrchTimpani: {
		// Deep parabolic copper kettle resonance + warm low-mid shell.
		modesHz:     [4]float64{84, 146, 268, 460},
		modesQ:      [4]float64{4.6, 4.2, 3.4, 2.8},
		modesGain:   [4]float64{0.92, 0.74, 0.44, 0.22},
		bodyMixBase: 0.52,
		dryMixBase:  0.84,
		lpBaseHz:    1450,
		lpQ:         0.72,
		hpHz:        28,
		stereoScale: 0.42,
		monoLow:     true,
		outputTrim:  0.41,
	},
	OrchKalimba: {
		// Hollow wooden box cavity soundhole resonances.
		modesHz:     [4]float64{235, 445, 760, 1280},
		modesQ:      [4]float64{6.0, 5.4, 4.6, 3.8},
		modesGain:   [4]float64{0.84, 0.92, 0.64, 0.42},
		bodyMixBase: 0.62,
		dryMixBase:  0.76,
		lpBaseHz:    7800,
		lpQ:         0.74,
		hpHz:        62,
		stereoScale: 0.76,
		monoLow:     false,
		outputTrim:  0.68,
	},
	OrchGlockenspiel: {
		// Minimal steel-frame air coupling; crystalline direct bar clarity.
		modesHz:     [4]float64{480, 1180, 2650, 5200},
		modesQ:      [4]float64{3.2, 3.0, 2.8, 2.6},
		modesGain:   [4]float64{0.24, 0.28, 0.36, 0.40},
		bodyMixBase: 0.18,
		dryMixBase:  0.96,
		lpBaseHz:    16500,
		lpQ:         0.70,
		hpHz:        90,
		stereoScale: 0.88,
		monoLow:     false,
		outputTrim:  0.27,
	},
}

type orchVoice struct {
	active  bool
	held    bool
	model   OrchModel
	midi    int
	trigSeq uint64
	age     int
	relAge  int
	vel     float64
	pan     float64
	rng     uint32

	// Pitch & legato glide (used by harp waveguide and slide).
	curMidi    float64
	targetMidi float64
	glideAlpha float64
	freq       float64
	period     float64

	// Concert harp phase-compensated string waveguide.
	buf         [harpDelaySize]float32
	pos         int
	delayLen    float64
	delayStep   float64
	tickRem     int
	loopPole    float64
	loopLP      float64
	stiffC      float64
	apX1        float64
	apY1        float64
	loopGain    float64
	excPos      int
	excTotal    int
	excAmp      float64
	excNoiseMix float64
	excLPAlpha  float64
	excLP1      float64
	excLP2      float64
	excPrev     float64
	pluckBeta   float64

	// Modal resonator bank (celesta, timpani, kalimba, glockenspiel).
	modes     [orchMaxModes]modalOsc
	modeCount int
	attackLen int // smooth attack ramp samples

	// Timpani calfskin initial pitch deflection (settles within ~25 ms).
	bendEnv float64
	bendDec float64

	// Timpani copper kettle air-column bloom / kalimba box knock / felt thump.
	thumpX, thumpY float64
	thumpC, thumpS float64
	thumpR         float64
	thumpGain      float64

	// Mallet / finger-flesh / thumb-nail contact transient noise filter.
	clickEnv   float64
	clickDec   float64
	clickHP    float64
	clickHPAlp float64
	clickLP    float64
	clickLPAlp float64
	clickGain  float64

	// Voice energy tracker and last stereo sample for click-free voice stealing.
	envPeak float64
	lastL   float64
	lastR   float64
}

// Orch is Cicada's native studio orchestral tuned percussion and concert harp engine.
type Orch struct {
	sr     float64
	seed   uint32
	params OrchParams
	spec   orchModelSpec

	voices [OrchMaxVoices]orchVoice
	hitSeq uint64
	frames uint64

	// Smoothed continuous controls (~12 ms one-pole).
	ctrlAlpha   float64
	toneSmooth  float64
	bodySmooth  float64
	decaySmooth float64
	widthSmooth float64
	toneApplied float64
	ctrlTick    int

	// Click-free voice steal exponential tail.
	tailL, tailR float64
	tailDecay    float64

	// 4-mode parallel soundboard / kettle / wooden box resonator bank (L/R mics).
	bodyL        [4]bodyMode
	bodyR        [4]bodyMode
	bodyPrevIn1L float64
	bodyPrevIn2L float64
	bodyPrevIn1R float64
	bodyPrevIn2R float64

	// Output tone shaping lowpass and subsonic HPF.
	lpL, lpR percBiquad
	hpL, hpR percBiquad

	// Sub-140 Hz mono-coherence side highpass (for timpani) & stereo air allpass.
	monoSideHP  percBiquad
	monoSideLP1 float64
	monoSideAlp float64
	airAPX1     float64
	airAPZ1     float64
	airSideHP   percBiquad

	// Headroom limiter norm & 15 Hz DC blocker.
	outNorm      float64
	dcPole       float64
	dcInL, dcInR float64
	dcOutL       float64
	dcOutR       float64
}

// NewOrch constructs a deterministic studio orchestral percussion / harp engine.
func NewOrch(sampleRate int, seed uint32, p OrchParams) (*Orch, error) {
	if sampleRate < minSampleRate || sampleRate > maxSampleRate {
		return nil, validationError("orch sample rate must be between 8000 and 192000")
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	o := &Orch{
		sr:     float64(sampleRate),
		seed:   seed,
		params: p,
	}
	o.initFixed()
	o.Reset()
	return o, nil
}

func (o *Orch) initFixed() {
	o.ctrlAlpha = onePoleAlpha64(13.5, o.sr) // ~12 ms smoothing
	o.tailDecay = detmath.Exp(-1.0 / float64(0.0045*o.sr))
	o.monoSideHP.setHighpass(175.0, 0.70710678, o.sr)
	o.monoSideAlp = onePoleAlpha64(175.0, o.sr)
	o.airSideHP.setHighpass(340.0, 0.70710678, o.sr)
	o.outNorm = 0.92
	o.dcPole = detmath.Exp(-twoPi64 * 15.0 / o.sr)
}

func (o *Orch) applyModel(m OrchModel) {
	o.spec = orchModelSpecs[m]
	lTilt := [4]float64{1.05, 1.03, 0.95, 0.92}
	rTilt := [4]float64{0.95, 0.97, 1.05, 1.08}
	for i := range 4 {
		fL := o.spec.modesHz[i]
		fR := float64(fL * 1.032)
		o.bodyL[i].configure(fL, o.spec.modesQ[i], float64(o.spec.modesGain[i]*lTilt[i]), o.sr)
		o.bodyR[i].configure(fR, o.spec.modesQ[i], float64(o.spec.modesGain[i]*rTilt[i]), o.sr)
	}
	o.hpL.setHighpass(o.spec.hpHz, 0.70710678, o.sr)
	o.hpR.setHighpass(o.spec.hpHz, 0.70710678, o.sr)
	o.updateToneLP(o.toneSmooth)
}

func (o *Orch) updateToneLP(tone float64) {
	toneScale := detmath.Exp2(float64((tone - 0.55) * 2.3))
	fc := float64(o.spec.lpBaseHz * toneScale)
	if fc < 420 {
		fc = 420
	} else if maxF := float64(0.42 * o.sr); fc > maxF {
		fc = maxF
	}
	o.lpL.setLowpass(fc, o.spec.lpQ, o.sr)
	o.lpR.setLowpass(fc, o.spec.lpQ, o.sr)
	o.toneApplied = tone
}

// SetParams updates orchestral percussion parameters with validation.
// Continuous controls smooth cleanly without clicks.
func (o *Orch) SetParams(p OrchParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	modelChanged := p.Model != o.params.Model
	o.params = p
	if modelChanged {
		o.applyModel(p.Model)
	}
	return nil
}

// Reset clears all active voices, delay lines, filters, and performance state,
// restoring bit-identical post-construction state while keeping sampleRate,
// seed, and current Params.
func (o *Orch) Reset() {
	for i := range o.voices {
		o.voices[i] = orchVoice{}
	}
	o.hitSeq = 0
	o.frames = 0
	o.ctrlTick = 0

	o.toneSmooth = o.params.Tone
	o.bodySmooth = o.params.Body
	o.decaySmooth = o.params.Decay
	o.widthSmooth = o.params.Width

	o.tailL, o.tailR = 0, 0
	for i := range 4 {
		o.bodyL[i].reset()
		o.bodyR[i].reset()
	}
	o.bodyPrevIn1L, o.bodyPrevIn2L = 0, 0
	o.bodyPrevIn1R, o.bodyPrevIn2R = 0, 0
	o.lpL.reset()
	o.lpR.reset()
	o.hpL.reset()
	o.hpR.reset()
	o.monoSideHP.reset()
	o.monoSideLP1 = 0
	o.airAPX1, o.airAPZ1 = 0, 0
	o.airSideHP.reset()
	o.dcInL, o.dcInR = 0, 0
	o.dcOutL, o.dcOutR = 0, 0

	o.applyModel(o.params.Model)
}

// NoteOn triggers an orchestral tuned percussion or harp voice.
// Velocity 0 is treated as NoteOff(midiNote).
func (o *Orch) NoteOn(midiNote int, vel uint8, slide, accent bool) {
	if vel == 0 {
		o.NoteOff(midiNote)
		return
	}
	if midiNote < 24 {
		midiNote = 24
	} else if midiNote > 108 {
		midiNote = 108
	}
	if vel > 127 {
		vel = 127
	}

	vNorm := float64(vel) / 127.0
	if accent {
		vNorm = min(1.22, float64(vNorm*1.22))
	}

	// Legato slide on concert harp smoothly glides the most recent held harp voice.
	if slide && o.params.Model == OrchHarp {
		idx := o.mostRecentHeldHarp()
		if idx >= 0 {
			v := &o.voices[idx]
			o.hitSeq++
			v.midi = midiNote
			v.targetMidi = float64(midiNote)
			v.trigSeq = o.hitSeq
			v.vel = vNorm
			v.glideAlpha = 1.0 - detmath.Exp(-1.0/float64(0.018*o.sr))
			v.tickRem = 0
			return
		}
	}

	idx := o.allocateVoice(midiNote)
	v := &o.voices[idx]
	if v.active {
		o.tailL += v.lastL
		o.tailR += v.lastR
	}

	o.hitSeq++
	*v = orchVoice{}
	v.active = true
	v.held = true
	v.model = o.params.Model
	v.midi = midiNote
	v.trigSeq = o.hitSeq
	v.vel = vNorm

	rng := o.seed ^ 0x6d2b79f5 ^ uint32(o.hitSeq)*0x9e3779b1 ^ uint32(midiNote)*0x85ebca6b
	if rng == 0 {
		rng = 0x13579bdf
	}
	v.rng = rng

	v.curMidi = float64(midiNote)
	v.targetMidi = float64(midiNote)
	v.glideAlpha = 1.0
	freq := float64(440.0 * detmath.Exp2((float64(midiNote)-69.0)/12.0))
	if freq < 26.0 {
		freq = 26.0
	} else if maxF := float64(0.36 * o.sr); freq > maxF {
		freq = maxF
	}
	v.freq = freq
	v.period = o.sr / freq

	// Stereo register mapping tailored to each instrument's physical layout.
	var pan float64
	switch v.model {
	case OrchKalimba:
		// Real kalimba tines alternate left/right as pitch ascends!
		alt := -0.52
		if midiNote&1 == 1 {
			alt = 0.52
		}
		reg := (float64(midiNote) - 64.0) / 30.0
		pan = float64(alt*0.72) + float64(reg*0.28)
	case OrchTimpani:
		// Orchestral timpani arc: low drums left-center, high drums right-center.
		pan = (float64(midiNote) - 47.0) / 14.0
	default:
		// Harp, celesta, glockenspiel: natural bass-left to treble-right stage width.
		pan = (float64(midiNote) - 60.0) / 22.0
		slotAlt := -0.14
		if idx&1 == 1 {
			slotAlt = 0.14
		}
		pan += slotAlt
	}
	if pan < -0.92 {
		pan = -0.92
	} else if pan > 0.92 {
		pan = 0.92
	}
	v.pan = pan

	switch v.model {
	case OrchHarp:
		o.initHarpVoice(v, vNorm, accent)
	case OrchCelesta:
		o.initCelestaVoice(v, vNorm, accent)
	case OrchTimpani:
		o.initTimpaniVoice(v, vNorm, accent)
	case OrchKalimba:
		o.initKalimbaVoice(v, vNorm, accent)
	case OrchGlockenspiel:
		o.initGlockVoice(v, vNorm, accent)
	}
}

func (o *Orch) initHarpVoice(v *orchVoice, vel float64, accent bool) {
	v.pluckBeta = 0.28 - float64(0.08*o.toneSmooth)
	o.updateHarpWaveguide(v, true)

	velClamp := min(1.0, vel)
	// Finger-flesh pluck contact window: soft plush finger pull (2.8..5.0 ms).
	contactMs := 4.8 - float64(1.6*velClamp) - float64(0.8*o.toneSmooth)
	if accent {
		contactMs = float64(contactMs * 0.88)
	}
	if contactMs < 2.0 {
		contactMs = 2.0
	}
	contactSamp := int(float64(contactMs*0.001) * o.sr)
	maxContact := int(float64(v.period * 0.72))
	if maxContact < 8 {
		maxContact = 8
	}
	if contactSamp > maxContact {
		contactSamp = maxContact
	}
	if contactSamp < 8 {
		contactSamp = 8
	}
	v.excTotal = contactSamp
	v.excPos = 0

	periodComp := math.Sqrt(v.period / float64(contactSamp))
	if periodComp > 8.0 {
		periodComp = 8.0
	}
	velGain := 0.16 + float64(0.84*detmath.Pow(vel, 1.38))
	// Register compensation keeps bass C2 and treble C6 well-balanced.
	regScale := 0.88 + float64(0.24*clamp01((float64(v.midi)-36.0)/48.0))
	v.excAmp = float64(float64(0.76*velGain) * float64(periodComp*regScale))

	toneFactor := detmath.Exp2(float64((o.toneSmooth - 0.55) * 2.1))
	velBright := 0.48 + float64(1.18*detmath.Pow(velClamp, 1.4))
	excCut := float64(float64(2150.0*toneFactor) * velBright)
	minCut := float64(v.freq * 2.5)
	if excCut < minCut {
		excCut = minCut
	}
	if maxCut := float64(0.38 * o.sr); excCut > maxCut {
		excCut = maxCut
	}
	v.excLPAlpha = onePoleAlpha64(excCut, o.sr)
	v.excNoiseMix = clamp01(float64(0.22*(0.55+float64(0.65*velClamp))) * (0.7 + float64(0.6*o.toneSmooth)))

	// Gentle finger-flesh pluck transient (warm 900..2800 Hz burst, ~6 ms).
	v.clickEnv = float64(0.16 * float64((0.35+float64(0.65*velClamp))*(0.5+float64(0.7*o.toneSmooth))))
	v.clickDec = detmath.Exp(-1.0 / float64(0.0055*o.sr))
	v.clickHPAlp = onePoleAlpha64(750.0, o.sr)
	v.clickLPAlp = onePoleAlpha64(2600.0+float64(1400.0*o.toneSmooth), o.sr)
	v.clickGain = 0.58
}

func (o *Orch) updateHarpWaveguide(v *orchVoice, snap bool) {
	freq := float64(440.0 * detmath.Exp2((v.curMidi-69.0)/12.0))
	if freq < 26.0 {
		freq = 26.0
	} else if maxF := float64(0.22 * o.sr); freq > maxF {
		freq = maxF
	}
	v.freq = freq
	period := o.sr / freq
	v.period = period

	// Gut/nylon harp loop lowpass: smooth, singing upper-partial rolloff.
	toneMul := detmath.Exp2(float64((o.toneSmooth - 0.55) * 1.85))
	loopHz := float64((3250.0 + float64(3.4*freq)) * toneMul)
	if !v.held {
		// Soft natural harp damping on NoteOff gently darkens upper harmonics.
		loopHz = float64(loopHz * 0.52)
	}
	minLoop := float64(freq * 4.4)
	if loopHz < minLoop {
		loopHz = minLoop
	}
	if maxLoop := float64(0.41 * o.sr); loopHz > maxLoop {
		loopHz = maxLoop
	}
	pole := detmath.Exp(-twoPi64 * loopHz / o.sr)
	if pole > 0.955 {
		pole = 0.955
	}
	v.loopPole = pole

	// Very subtle gut-string stiffness dispersion.
	stiffC := float64(-0.025 / (1.0 + freq/650.0))
	v.stiffC = stiffC

	// Exact analytical phase-delay compensation for 1-pole loop LP + 1st-order allpass.
	w := twoPi64 * freq / o.sr
	sinW, cosW := detmath.Sincos(w)
	lpDen := 1.0 - float64(pole*cosW)
	if lpDen < 1e-9 {
		lpDen = 1e-9
	}
	tauLP := detmath.Atan(float64(pole*sinW)/lpDen) / w

	apDen := 1.0 + float64(stiffC*cosW)
	if apDen < 1e-9 {
		apDen = 1e-9
	}
	tauAP := 1.0 - float64((2.0/w)*detmath.Atan(float64(stiffC*sinW)/apDen))

	targetDelay := period - tauLP - tauAP
	if targetDelay < 2.0 {
		targetDelay = 2.0
	} else if targetDelay > harpDelaySize-4 {
		targetDelay = harpDelaySize - 4
	}
	if snap {
		v.delayLen = targetDelay
		v.delayStep = 0
	} else {
		v.delayStep = (targetDelay - v.delayLen) / float64(ctrlInterval)
	}

	// Sustain T60 shaped by Decay and register; NoteOff applies soft natural harp damping.
	decayScale := detmath.Exp2(float64((o.decaySmooth - 0.55) * 2.2))
	regDecay := detmath.Exp2((60.0 - v.curMidi) / 42.0)
	if regDecay > 1.45 {
		regDecay = 1.45
	} else if regDecay < 0.42 {
		regDecay = 0.42
	}
	var t60 float64
	if v.held {
		t60 = float64(float64(2.85*decayScale) * regDecay)
		if t60 < 0.45 {
			t60 = 0.45
		} else if t60 > 7.5 {
			t60 = 7.5
		}
	} else {
		// Smooth ring through NoteOff with soft natural damping (dies cleanly well before 4 s).
		t60 = float64(0.46 * (0.65 + float64(0.70*o.decaySmooth)))
		if t60 < 0.20 {
			t60 = 0.20
		} else if t60 > 0.72 {
			t60 = 0.72
		}
	}

	lpMag2 := float64((1.0-pole)*(1.0-pole)) / (1.0 + float64(pole*pole) - float64(float64(2.0*pole)*cosW))
	lpMag := math.Sqrt(lpMag2)
	if lpMag < 0.72 {
		lpMag = 0.72
	}
	cycleGain := detmath.Exp(-6.907755 / float64(freq*t60))
	g := cycleGain / lpMag
	if g > 0.9994 {
		g = 0.9994
	} else if g < 0.1 {
		g = 0.1
	}
	v.loopGain = g
}

// addModal configures a single bandlimited 2D rotation partial strictly below 0.40*fs.
func (o *Orch) addModal(v *orchVoice, freqHz, amp, holdT60, relT60, panOffset float64) {
	if v.modeCount >= orchMaxModes || amp <= 1e-6 {
		return
	}
	maxHz := float64(0.40 * o.sr)
	if freqHz <= 18.0 || freqHz >= maxHz {
		return
	}
	// Smooth bandlimit taper from 0.33*fs to 0.40*fs prevents abrupt drops or aliasing.
	taperStart := float64(0.33 * o.sr)
	if freqHz > taperStart {
		t := (maxHz - freqHz) / (maxHz - taperStart)
		amp = float64(amp * t)
	}
	if holdT60 < 0.025 {
		holdT60 = 0.025
	}
	if relT60 < 0.020 {
		relT60 = 0.020
	}
	if relT60 > holdT60 {
		relT60 = holdT60
	}
	w := twoPi64 * (freqHz / o.sr)
	sn, cs := detmath.Sincos(w)
	rHold := detmath.Exp(-6.907755 / float64(holdT60*o.sr))
	rRel := detmath.Exp(-6.907755 / float64(relT60*o.sr))

	v.modes[v.modeCount] = modalOsc{
		x:         0,
		y:         1.0, // starts at 0 phase (x=0 -> sin(0)=0, click-free)
		c:         cs,
		s:         sn,
		rHold:     rHold,
		rRel:      rRel,
		gain:      amp,
		panOffset: panOffset,
		active:    true,
	}
	v.modeCount++
}

func (o *Orch) initCelestaVoice(v *orchVoice, vel float64, accent bool) {
	velClamp := min(1.0, vel)
	velGain := 0.22 + float64(0.78*detmath.Pow(vel, 1.32))
	decayScale := detmath.Exp2(float64((o.decaySmooth - 0.55) * 2.1))
	regDecay := detmath.Exp2((66.0 - float64(v.midi)) / 38.0)
	if regDecay > 1.45 {
		regDecay = 1.45
	} else if regDecay < 0.45 {
		regDecay = 0.45
	}
	baseT60 := float64(float64(2.45*decayScale) * regDecay)
	relT60 := float64(0.28 * (0.65 + float64(0.65*o.decaySmooth)))

	// Felt hammer hardness scales upper free-free steel bar partials gently.
	feltBright := float64((0.55 + float64(0.95*o.toneSmooth)) * (0.65 + float64(0.55*velClamp)))
	if accent {
		feltBright = float64(feltBright * 1.15)
	}
	boxWarmth := 0.85 + float64(0.32*o.bodySmooth)

	f0 := v.freq
	// Fundamental + subtle resonator shimmer pair.
	o.addModal(v, f0, float64(0.66*float64(velGain*boxWarmth)), baseT60, relT60, -0.18)
	o.addModal(v, float64(f0*1.0011), float64(0.18*float64(velGain*boxWarmth)), float64(baseT60*0.92), relT60, 0.22)
	// Gentle wooden box octave warmth.
	o.addModal(v, float64(f0*2.000), float64(0.11*velGain), float64(baseT60*0.56), float64(relT60*0.85), 0.08)
	// Iconic free-free steel bar overtones (2.756x, 5.404x) softly rolled off by felt.
	o.addModal(v, float64(f0*2.756), float64(0.42*float64(velGain*feltBright)), float64(baseT60*0.62), float64(relT60*0.80), 0.35)
	o.addModal(v, float64(f0*5.404), float64(0.25*float64(velGain*float64(feltBright*feltBright))), float64(baseT60*0.36), float64(relT60*0.65), -0.35)
	// Delicate upper steel sparkle on bright/loud hits (strictly < 0.40*fs).
	o.addModal(v, float64(f0*8.933), float64(0.055*float64(velGain*feltBright)), float64(baseT60*0.14), float64(relT60*0.50), 0.25)

	// Soft felt hammer thump (warm low-mid impulse ~240 Hz, ~11 ms).
	thumpHz := 210.0 + float64(140.0*clamp01((float64(v.midi)-48.0)/36.0))
	tw := twoPi64 * (thumpHz / o.sr)
	v.thumpS, v.thumpC = detmath.Sincos(tw)
	v.thumpR = detmath.Exp(-1.0 / float64(0.009*o.sr))
	v.thumpX = 0
	v.thumpY = 1.0
	v.thumpGain = float64(0.11 * float64(velGain*(0.65+float64(0.55*o.bodySmooth))))

	// Subtle brushed-felt contact texture (~450..1800 Hz, ~5 ms).
	v.clickEnv = float64(0.12 * velGain)
	v.clickDec = detmath.Exp(-1.0 / float64(0.0045*o.sr))
	v.clickHPAlp = onePoleAlpha64(380.0, o.sr)
	v.clickLPAlp = onePoleAlpha64(1500.0+float64(1200.0*o.toneSmooth), o.sr)
	v.clickGain = 0.48

	v.attackLen = max(12, int(float64(0.0018*o.sr)))
}

func (o *Orch) initTimpaniVoice(v *orchVoice, vel float64, accent bool) {
	velClamp := min(1.0, vel)
	velGain := 0.24 + float64(0.76*detmath.Pow(vel, 1.28))
	decayScale := detmath.Exp2(float64((o.decaySmooth - 0.55) * 2.1))
	regDecay := detmath.Exp2((45.0 - float64(v.midi)) / 30.0)
	if regDecay > 1.4 {
		regDecay = 1.4
	} else if regDecay < 0.5 {
		regDecay = 0.5
	}
	baseT60 := float64(float64(1.85*decayScale) * regDecay)
	relT60 := float64(0.20 * (0.70 + float64(0.60*o.decaySmooth)))

	// Velocity-responsive felt-to-wood mallet hardness opens upper membrane modes.
	hardness := float64((0.35 + float64(0.95*o.toneSmooth)) * (0.45 + float64(0.85*detmath.Pow(velClamp, 1.25))))
	if accent {
		hardness = float64(hardness * 1.22)
	}

	f0 := v.freq
	// Exact concert timpani calfskin membrane modal series: 1.0, 1.50, 1.99, 2.44, 2.90!
	o.addModal(v, f0, float64(0.88*velGain), baseT60, relT60, 0.0)
	o.addModal(v, float64(f0*1.50), float64(0.32*float64(velGain*hardness)), float64(baseT60*0.62), float64(relT60*0.85), -0.14)
	o.addModal(v, float64(f0*1.99), float64(0.18*float64(velGain*hardness)), float64(baseT60*0.44), float64(relT60*0.75), 0.16)
	o.addModal(v, float64(f0*2.44), float64(0.095*float64(velGain*float64(hardness*hardness))), float64(baseT60*0.30), float64(relT60*0.65), -0.18)
	o.addModal(v, float64(f0*2.90), float64(0.052*float64(velGain*float64(hardness*hardness))), float64(baseT60*0.21), float64(relT60*0.55), 0.18)

	// Authentic subtle calfskin strike deflection: tiny ~1.2% initial upward tension
	// settling within ~18 ms so sustained pitch locks to exact f0 (< 1 cent error).
	v.bendEnv = float64(0.014 * float64(velClamp*(0.6+float64(0.5*o.toneSmooth))))
	v.bendDec = detmath.Exp(-1.0 / float64(0.005*o.sr))

	// Deep copper kettle cavity air-bloom (heavily damped ~45 ms so it enriches
	// the initial boom without pulling the steady fundamental pitch).
	kettleHz := clampFreq(float64(f0*0.84), 38.0, 260.0)
	tw := twoPi64 * (kettleHz / o.sr)
	v.thumpS, v.thumpC = detmath.Sincos(tw)
	v.thumpR = detmath.Exp(-1.0 / float64(0.036*o.sr))
	v.thumpX = 0
	v.thumpY = 1.0
	v.thumpGain = float64(0.28 * float64(velGain*(0.40+float64(0.95*o.bodySmooth))))

	// Velocity-responsive felt-to-wood mallet thud.
	// Soft velocity / low Tone -> dark soft wool-felt thump; high velocity / Tone -> firmer wood-core strike.
	malletLP := 280.0 + float64(920.0*clamp01(float64(hardness*0.75)))
	v.clickEnv = float64(0.32 * float64(velGain*(0.45+float64(0.85*hardness))))
	v.clickDec = detmath.Exp(-1.0 / float64((0.009-float64(0.004*velClamp))*o.sr))
	v.clickHPAlp = onePoleAlpha64(90.0, o.sr)
	v.clickLPAlp = onePoleAlpha64(malletLP, o.sr)
	v.clickGain = 0.72

	// Soft mallet contact rise: ~3.5 ms soft felt down to ~1.4 ms hard mallet.
	atkMs := 3.4 - float64(1.8*velClamp) - float64(0.6*o.toneSmooth)
	if atkMs < 1.0 {
		atkMs = 1.0
	}
	v.attackLen = max(12, int(float64(atkMs*0.001)*o.sr))
}

func (o *Orch) initKalimbaVoice(v *orchVoice, vel float64, accent bool) {
	velClamp := min(1.0, vel)
	velGain := 0.22 + float64(0.78*detmath.Pow(vel, 1.32))
	decayScale := detmath.Exp2(float64((o.decaySmooth - 0.55) * 1.95))
	regDecay := detmath.Exp2((64.0 - float64(v.midi)) / 32.0)
	if regDecay > 1.35 {
		regDecay = 1.35
	} else if regDecay < 0.45 {
		regDecay = 0.45
	}
	baseT60 := float64(float64(1.18*decayScale) * regDecay)
	relT60 := float64(0.20 * (0.65 + float64(0.60*o.decaySmooth)))

	tineBright := float64((0.55 + float64(0.95*o.toneSmooth)) * (0.55 + float64(0.65*velClamp)))
	if accent {
		tineBright = float64(tineBright * 1.18)
	}

	f0 := v.freq
	// Warm woody fundamental coupled into hollow wooden resonator box.
	o.addModal(v, f0, float64(0.76*velGain), baseT60, relT60, 0.0)
	// Gentle wooden bridge octave warmth.
	o.addModal(v, float64(f0*2.000), float64(0.14*velGain), float64(baseT60*0.50), float64(relT60*0.80), -0.15)
	// Clamped-free spring-steel tine metallic overtones (~2.92x, ~5.86x, ~6.22x).
	o.addModal(v, float64(f0*2.92), float64(0.31*float64(velGain*tineBright)), float64(baseT60*0.38), float64(relT60*0.70), 0.28)
	o.addModal(v, float64(f0*5.86), float64(0.18*float64(velGain*tineBright)), float64(baseT60*0.18), float64(relT60*0.50), -0.32)
	o.addModal(v, float64(f0*6.22), float64(0.11*float64(velGain*tineBright)), float64(baseT60*0.14), float64(relT60*0.45), 0.32)

	// Hollow wooden box thumb-knock impulse (~315 Hz, ~13 ms).
	tw := twoPi64 * (315.0 / o.sr)
	v.thumpS, v.thumpC = detmath.Sincos(tw)
	v.thumpR = detmath.Exp(-1.0 / float64(0.012*o.sr))
	v.thumpX = 0
	v.thumpY = 1.0
	v.thumpGain = float64(0.16 * float64(velGain*(0.35+float64(0.95*o.bodySmooth))))

	// Crisp thumb-nail pluck click (2.2..5.8 kHz tight burst, ~3.5 ms).
	v.clickEnv = float64(0.42 * float64(velGain*(0.45+float64(0.85*tineBright))))
	v.clickDec = detmath.Exp(-1.0 / float64(0.0032*o.sr))
	v.clickHPAlp = onePoleAlpha64(2100.0, o.sr)
	v.clickLPAlp = onePoleAlpha64(min(float64(0.38*o.sr), 4600.0+float64(2400.0*o.toneSmooth)), o.sr)
	v.clickGain = 0.85

	v.attackLen = max(8, int(float64(0.0009*o.sr)))
}

func (o *Orch) initGlockVoice(v *orchVoice, vel float64, accent bool) {
	velClamp := min(1.0, vel)
	velGain := 0.24 + float64(0.76*detmath.Pow(vel, 1.25))
	decayScale := detmath.Exp2(float64((o.decaySmooth - 0.55) * 2.1))
	regDecay := detmath.Exp2((76.0 - float64(v.midi)) / 44.0)
	if regDecay > 1.4 {
		regDecay = 1.4
	} else if regDecay < 0.5 {
		regDecay = 0.5
	}
	baseT60 := float64(float64(3.40*decayScale) * regDecay)
	relT60 := float64(0.38 * (0.65 + float64(0.65*o.decaySmooth)))

	bright := float64((0.68 + float64(0.88*o.toneSmooth)) * (0.68 + float64(0.50*velClamp)))
	if accent {
		bright = float64(bright * 1.16)
	}

	f0 := v.freq
	// Concert steel bar crystalline partials: 1.0, 2.756, 5.404 (+ subtle shimmer pair & 8.933 attack ping).
	// Every partial is strictly bandlimited below 0.40*fs inside addModal.
	o.addModal(v, f0, float64(0.58*velGain), baseT60, relT60, -0.15)
	o.addModal(v, float64(f0*1.0008), float64(0.16*velGain), float64(baseT60*0.92), relT60, 0.22)
	o.addModal(v, float64(f0*2.756), float64(0.56*float64(velGain*bright)), float64(baseT60*0.70), float64(relT60*0.85), 0.32)
	o.addModal(v, float64(f0*2.7582), float64(0.16*float64(velGain*bright)), float64(baseT60*0.60), float64(relT60*0.80), -0.32)
	o.addModal(v, float64(f0*5.404), float64(0.38*float64(velGain*bright)), float64(baseT60*0.46), float64(relT60*0.72), -0.38)
	o.addModal(v, float64(f0*8.933), float64(0.15*float64(velGain*bright)), float64(baseT60*0.20), float64(relT60*0.55), 0.38)

	// Crisp hard-mallet strike contact ping (strictly < 0.38*fs).
	pingHz := clampFreq(float64(f0*4.1), 2400.0, float64(0.36*o.sr))
	tw := twoPi64 * (pingHz / o.sr)
	v.thumpS, v.thumpC = detmath.Sincos(tw)
	v.thumpR = detmath.Exp(-1.0 / float64(0.0024*o.sr))
	v.thumpX = 0
	v.thumpY = 1.0
	v.thumpGain = float64(0.24 * float64(velGain*bright))

	// Crisp phenolic/brass mallet transient burst (strictly bandlimited < 0.38*fs).
	v.clickEnv = float64(0.34 * float64(velGain*bright))
	v.clickDec = detmath.Exp(-1.0 / float64(0.0018*o.sr))
	v.clickHPAlp = onePoleAlpha64(min(float64(0.30*o.sr), 3200.0), o.sr)
	v.clickLPAlp = onePoleAlpha64(min(float64(0.38*o.sr), 9500.0+float64(4500.0*o.toneSmooth)), o.sr)
	v.clickGain = 0.78

	v.attackLen = max(6, int(float64(0.0005*o.sr)))
}

// NoteOff releases matching active voices; midiNote < 0 releases all active voices.
func (o *Orch) NoteOff(midiNote int) {
	if midiNote < 0 {
		o.AllNotesOff()
		return
	}
	for i := range o.voices {
		v := &o.voices[i]
		if v.active && v.held && v.midi == midiNote {
			v.held = false
			v.relAge = 0
			v.tickRem = 0
		}
	}
}

// AllNotesOff smoothly releases every active orchestral voice.
func (o *Orch) AllNotesOff() {
	for i := range o.voices {
		v := &o.voices[i]
		if v.active && v.held {
			v.held = false
			v.relAge = 0
			v.tickRem = 0
		}
	}
}

func (o *Orch) mostRecentHeldHarp() int {
	best := -1
	var bestSeq uint64
	for i := range o.voices {
		v := &o.voices[i]
		if v.active && v.held && v.model == OrchHarp && v.trigSeq >= bestSeq {
			bestSeq = v.trigSeq
			best = i
		}
	}
	return best
}

func (o *Orch) allocateVoice(midiNote int) int {
	// Retrigger matching active pitch first so chords stay clean.
	for i := range o.voices {
		if o.voices[i].active && o.voices[i].midi == midiNote && o.voices[i].model == o.params.Model {
			return i
		}
	}
	for i := range o.voices {
		if !o.voices[i].active {
			return i
		}
	}
	// Steal quietest released voice; if all held, steal oldest.
	best := 0
	for i := 1; i < OrchMaxVoices; i++ {
		cand, cur := &o.voices[i], &o.voices[best]
		if !cand.held && cur.held {
			best = i
			continue
		}
		if cand.held == cur.held {
			if !cand.held {
				if cand.envPeak < cur.envPeak {
					best = i
				}
			} else if cand.trigSeq < cur.trigSeq {
				best = i
			}
		}
	}
	return best
}

// NextStereo renders one deterministic stereo frame.
func (o *Orch) NextStereo() (float32, float32) {
	ca := o.ctrlAlpha
	o.toneSmooth += float64(ca * (o.params.Tone - o.toneSmooth))
	o.bodySmooth += float64(ca * (o.params.Body - o.bodySmooth))
	o.decaySmooth += float64(ca * (o.params.Decay - o.decaySmooth))
	o.widthSmooth += float64(ca * (o.params.Width - o.widthSmooth))

	if o.ctrlTick == 0 {
		if math.Abs(o.toneSmooth-o.toneApplied) > 1e-4 {
			o.updateToneLP(o.toneSmooth)
		}
		o.ctrlTick = 64
	}
	o.ctrlTick--

	spec := &o.spec
	spreadAmt := float64(0.58 * float64(spec.stereoScale*o.widthSmooth))

	var dryL, dryR float64
	for i := range o.voices {
		v := &o.voices[i]
		if !v.active {
			continue
		}

		var vl, vr float64
		if v.model == OrchHarp {
			vl, vr = o.stepHarpVoice(v, spreadAmt)
		} else {
			vl, vr = o.stepModalVoice(v, spreadAmt)
		}

		v.lastL = vl
		v.lastR = vr
		dryL += vl
		dryR += vr

		absSig := max(math.Abs(vl), math.Abs(vr))
		if absSig > v.envPeak {
			v.envPeak = absSig
		} else {
			v.envPeak = float64(v.envPeak * 0.9992)
		}

		v.age++
		if !v.held {
			v.relAge++
		}
		// Cleanly retire silent voices so idle CPU and subnormal exposure stay minimal.
		if v.envPeak < 1.5e-6 && v.clickEnv == 0 && v.thumpGain == 0 {
			if (v.model != OrchHarp || v.excPos >= v.excTotal) && ((!v.held && v.relAge > int(float64(0.06*o.sr))) || v.age > int(float64(10.0*o.sr))) {
				v.active = false
				v.lastL, v.lastR = 0, 0
			}
		}
	}

	// Click-free voice-steal exponential tail.
	if math.Abs(o.tailL)+math.Abs(o.tailR) > 1e-8 {
		dryL += o.tailL
		dryR += o.tailR
		o.tailL = float64(o.tailL * o.tailDecay)
		o.tailR = float64(o.tailR * o.tailDecay)
	} else {
		o.tailL, o.tailR = 0, 0
	}

	// 4-mode parallel soundboard / kettle / wooden box resonance (L/R stereo mics).
	diffL := dryL - o.bodyPrevIn2L
	o.bodyPrevIn2L = o.bodyPrevIn1L
	o.bodyPrevIn1L = dryL
	diffR := dryR - o.bodyPrevIn2R
	o.bodyPrevIn2R = o.bodyPrevIn1R
	o.bodyPrevIn1R = dryR

	var bodyOutL, bodyOutR float64
	for i := range 4 {
		bodyOutL += o.bodyL[i].process(diffL)
		bodyOutR += o.bodyR[i].process(diffR)
	}

	bodyScale := 0.20 + float64(1.55*o.bodySmooth)
	bMix := float64(spec.bodyMixBase * bodyScale)
	dMix := float64(spec.dryMixBase * (1.10 - float64(0.20*o.bodySmooth)))

	mixL := float64(dryL*dMix) + float64(bodyOutL*bMix)
	mixR := float64(dryR*dMix) + float64(bodyOutR*bMix)

	// Output tone lowpass & subsonic HPF.
	mixL = o.hpL.process(o.lpL.process(mixL))
	mixR = o.hpR.process(o.lpR.process(mixR))

	// Stereo width & room air imaging.
	mid := float64((mixL + mixR) * 0.5)
	side := float64((mixL - mixR) * 0.5)
	widthScale := float64(spec.stereoScale * o.widthSmooth)

	if spec.monoLow {
		// Timpani: strict mono coherence below 140 Hz (3rd-order side HPF at 175 Hz).
		sideHP := o.monoSideHP.process(side)
		o.monoSideLP1 += float64(o.monoSideAlp * (sideHP - o.monoSideLP1))
		sideClean := float64((sideHP - o.monoSideLP1) * widthScale)
		mixL = mid + sideClean
		mixR = mid - sideClean
	} else {
		const apC = 0.82
		apY := float64(apC*mid) + o.airAPX1 - float64(apC*o.airAPZ1)
		o.airAPX1 = mid
		o.airAPZ1 = apY
		airSide := o.airSideHP.process(apY - mid)
		sideW := float64((side + float64(0.36*airSide)) * widthScale)
		mixL = mid + sideW
		mixR = mid - sideW
	}

	// Calibrated trim -> 15 Hz DC blocker -> transparent piecewise soft-knee limiter.
	// Keeping the limiter linear below 0.68 preserves 0 IMD / 0 aliasing on single
	// bell/harp notes while guaranteeing dense 12-voice chord peaks strictly < 0.92.
	trimL := float64(mixL * spec.outputTrim)
	trimR := float64(mixR * spec.outputTrim)
	dcL := (trimL - o.dcInL) + float64(o.dcPole*o.dcOutL)
	dcR := (trimR - o.dcInR) + float64(o.dcPole*o.dcOutR)
	o.dcInL, o.dcInR = trimL, trimR
	o.dcOutL, o.dcOutR = dcL, dcR

	limL := softLimit64(dcL, 0.68, o.outNorm)
	limR := softLimit64(dcR, 0.68, o.outNorm)

	o.frames++
	if o.frames%subnormal.SweepFrames == 0 {
		o.flushSubnormals()
	}

	return subnormal.Flush(float32(limL)), subnormal.Flush(float32(limR))
}

func (o *Orch) stepHarpVoice(v *orchVoice, spreadAmt float64) (float64, float64) {
	if v.glideAlpha < 1.0 && math.Abs(v.targetMidi-v.curMidi) > 1e-5 {
		v.curMidi += float64(v.glideAlpha * (v.targetMidi - v.curMidi))
	} else {
		v.curMidi = v.targetMidi
	}

	if v.tickRem <= 0 {
		o.updateHarpWaveguide(v, false)
		v.tickRem = ctrlInterval
	}
	v.tickRem--
	v.delayLen += v.delayStep

	delayed := readHarpDelayCubic(&v.buf, v.pos, v.delayLen)

	// One-pole frequency-dependent gut string loop damping.
	lpOut := float64((1.0-v.loopPole)*delayed) + float64(v.loopPole*v.loopLP)
	v.loopLP = lpOut

	// Gentle stiffness dispersion allpass.
	apOut := float64(v.stiffC*lpOut) + v.apX1 - float64(v.stiffC*v.apY1)
	v.apX1 = lpOut
	v.apY1 = apOut

	feedback := float64(v.loopGain * apOut)

	// Shaped finger-pluck excitation window.
	if v.excPos < v.excTotal {
		u := (float64(v.excPos) + 0.5) / float64(v.excTotal)
		sinHalf := detmath.Sin(float64(math.Pi * u))
		win := float64(sinHalf * sinHalf)

		nRaw := percRand(&v.rng)
		v.excLP1 += float64(v.excLPAlpha * (nRaw - v.excLP1))
		v.excLP2 += float64(v.excLPAlpha * (v.excLP1 - v.excLP2))
		nTex := float64((v.excLP2 - float64(0.82*v.excPrev)) * win)
		v.excPrev = v.excLP2

		excSum := float64((1.0-v.excNoiseMix)*win) + float64(v.excNoiseMix*float64(nTex*2.4))
		feedback += float64(excSum * v.excAmp)
		v.excPos++
	}

	v.buf[v.pos] = float32(feedback)

	// Pluck-position comb tap (near 1/3 string length for round concert harp tone).
	combDelay := float64(v.period * v.pluckBeta)
	if combDelay < 2.0 {
		combDelay = 2.0
	} else if combDelay > harpDelaySize-4 {
		combDelay = harpDelaySize - 4
	}
	combTap := readHarpDelayCubic(&v.buf, v.pos, combDelay)
	strOut := float64((feedback - float64(0.64*combTap)) * 0.92)
	v.pos = (v.pos + 1) & harpDelayMask

	// Finger-flesh pluck transient.
	var cue float64
	if v.clickEnv > 1e-6 {
		cn := float64(percRand(&v.rng) * v.clickEnv)
		v.clickHP += float64(v.clickHPAlp * (cn - v.clickHP))
		hp := cn - v.clickHP
		v.clickLP += float64(v.clickLPAlp * (hp - v.clickLP))
		ramp := 1.0
		if v.age < 6 {
			ramp = float64(v.age+1) / 6.0
		}
		cue = float64(float64(v.clickLP*v.clickGain) * ramp)
		v.clickEnv = float64(v.clickEnv * v.clickDec)
	} else {
		v.clickEnv = 0
	}

	sig := strOut + cue
	if spreadAmt > 1e-5 {
		pAmt := float64(v.pan * spreadAmt)
		return float64(sig * (1.0 - float64(0.42*pAmt))), float64(sig * (1.0 + float64(0.42*pAmt)))
	}
	return sig, sig
}

func (o *Orch) stepModalVoice(v *orchVoice, spreadAmt float64) (float64, float64) {
	// Subtle timpani calfskin tension deflection during initial ~20 ms.
	bend := 1.0
	if v.bendEnv > 1e-5 {
		bend = 1.0 + v.bendEnv
		v.bendEnv = float64(v.bendEnv * v.bendDec)
	} else {
		v.bendEnv = 0
	}

	var sumL, sumR float64
	for i := 0; i < v.modeCount; i++ {
		m := &v.modes[i]
		if !m.active {
			continue
		}
		r := m.rHold
		if !v.held {
			r = m.rRel
		}
		c := m.c
		sn := m.s
		if bend > 1.0001 {
			snB := min(0.995, float64(sn*bend))
			cB := math.Sqrt(max(0.0, 1.0-float64(snB*snB)))
			if c < 0 {
				cB = -cB
			}
			c, sn = cB, snB
		}
		nx := float64(c*m.x) + float64(sn*m.y)
		ny := float64(c*m.y) - float64(sn*m.x)
		m.x = float64(nx * r)
		m.y = float64(ny * r)

		if math.Abs(m.x)+math.Abs(m.y) < 1e-9 {
			m.x, m.y = 0, 0
			m.active = false
			continue
		}
		sVal := float64(m.x * m.gain)
		if spreadAmt > 1e-5 && m.panOffset != 0 {
			off := float64(float64(m.panOffset*0.24) * spreadAmt)
			sumL += float64(sVal * (1.0 - off))
			sumR += float64(sVal * (1.0 + off))
		} else {
			sumL += sVal
			sumR += sVal
		}
	}

	// Kettle air bloom / wooden box knock / hard mallet contact ping.
	var thump float64
	if v.thumpGain > 0 {
		nx := float64(v.thumpC*v.thumpX) + float64(v.thumpS*v.thumpY)
		ny := float64(v.thumpC*v.thumpY) - float64(v.thumpS*v.thumpX)
		v.thumpX = float64(nx * v.thumpR)
		v.thumpY = float64(ny * v.thumpR)
		if math.Abs(v.thumpX)+math.Abs(v.thumpY) < 1e-7 {
			v.thumpX, v.thumpY = 0, 0
			v.thumpGain = 0
		} else {
			thump = float64(v.thumpX * v.thumpGain)
		}
	}

	// Mallet / thumb-nail contact noise burst.
	var click float64
	if v.clickEnv > 1e-6 {
		cn := float64(percRand(&v.rng) * v.clickEnv)
		v.clickHP += float64(v.clickHPAlp * (cn - v.clickHP))
		hp := cn - v.clickHP
		v.clickLP += float64(v.clickLPAlp * (hp - v.clickLP))
		click = float64(v.clickLP * v.clickGain)
		v.clickEnv = float64(v.clickEnv * v.clickDec)
	} else {
		v.clickEnv = 0
	}

	// Smooth cosine attack ramp eliminates sample-0 clicks.
	atkGain := 1.0
	if v.age < v.attackLen {
		u := float64(v.age+1) / float64(v.attackLen)
		atkGain = float64(0.5 * (1.0 - detmath.Cos(float64(math.Pi*u))))
	}

	cues := thump + click
	sigL := float64((sumL + cues) * atkGain)
	sigR := float64((sumR + cues) * atkGain)

	if spreadAmt > 1e-5 {
		pAmt := float64(v.pan * spreadAmt)
		gL := 1.0 - float64(0.40*pAmt)
		gR := 1.0 + float64(0.40*pAmt)
		return float64(sigL * gL), float64(sigR * gR)
	}
	mono := float64((sigL + sigR) * 0.5)
	return mono, mono
}

func (o *Orch) flushSubnormals() {
	o.toneSmooth = subnormal.Flush64(o.toneSmooth)
	o.bodySmooth = subnormal.Flush64(o.bodySmooth)
	o.decaySmooth = subnormal.Flush64(o.decaySmooth)
	o.widthSmooth = subnormal.Flush64(o.widthSmooth)
	o.tailL = subnormal.Flush64(o.tailL)
	o.tailR = subnormal.Flush64(o.tailR)

	for i := range 4 {
		o.bodyL[i].flush()
		o.bodyR[i].flush()
	}
	o.bodyPrevIn1L = subnormal.Flush64(o.bodyPrevIn1L)
	o.bodyPrevIn2L = subnormal.Flush64(o.bodyPrevIn2L)
	o.bodyPrevIn1R = subnormal.Flush64(o.bodyPrevIn1R)
	o.bodyPrevIn2R = subnormal.Flush64(o.bodyPrevIn2R)

	o.lpL.flush()
	o.lpR.flush()
	o.hpL.flush()
	o.hpR.flush()
	o.monoSideHP.flush()
	o.monoSideLP1 = subnormal.Flush64(o.monoSideLP1)
	o.airAPX1 = subnormal.Flush64(o.airAPX1)
	o.airAPZ1 = subnormal.Flush64(o.airAPZ1)
	o.airSideHP.flush()
	o.dcInL = subnormal.Flush64(o.dcInL)
	o.dcInR = subnormal.Flush64(o.dcInR)
	o.dcOutL = subnormal.Flush64(o.dcOutL)
	o.dcOutR = subnormal.Flush64(o.dcOutR)

	for i := range o.voices {
		v := &o.voices[i]
		if !v.active {
			continue
		}
		v.loopLP = subnormal.Flush64(v.loopLP)
		v.apX1 = subnormal.Flush64(v.apX1)
		v.apY1 = subnormal.Flush64(v.apY1)
		v.excLP1 = subnormal.Flush64(v.excLP1)
		v.excLP2 = subnormal.Flush64(v.excLP2)
		v.excPrev = subnormal.Flush64(v.excPrev)
		v.bendEnv = subnormal.Flush64(v.bendEnv)
		v.thumpX = subnormal.Flush64(v.thumpX)
		v.thumpY = subnormal.Flush64(v.thumpY)
		v.clickEnv = subnormal.Flush64(v.clickEnv)
		v.clickHP = subnormal.Flush64(v.clickHP)
		v.clickLP = subnormal.Flush64(v.clickLP)
		v.envPeak = subnormal.Flush64(v.envPeak)
		v.lastL = subnormal.Flush64(v.lastL)
		v.lastR = subnormal.Flush64(v.lastR)
		for j := 0; j < v.modeCount; j++ {
			v.modes[j].x = subnormal.Flush64(v.modes[j].x)
			v.modes[j].y = subnormal.Flush64(v.modes[j].y)
		}
		if v.model == OrchHarp {
			for k := range subnormal.SweepFrames {
				idx := (v.pos - 1 - k) & harpDelayMask
				v.buf[idx] = subnormal.Flush(v.buf[idx])
			}
		}
	}
}

func readHarpDelayCubic(buf *[harpDelaySize]float32, writePos int, d float64) float64 {
	if d < 2.0 {
		d = 2.0
	} else if d > harpDelaySize-4 {
		d = harpDelaySize - 4
	}
	intD := int(d)
	f := d - float64(intD)
	xM1 := float64(buf[(writePos-(intD-1))&harpDelayMask])
	x0 := float64(buf[(writePos-intD)&harpDelayMask])
	x1 := float64(buf[(writePos-(intD+1))&harpDelayMask])
	x2 := float64(buf[(writePos-(intD+2))&harpDelayMask])

	fm1 := f - 1.0
	fm2 := f - 2.0
	fp1 := f + 1.0
	cM1 := float64(float64(-f*fm1)*fm2) * (1.0 / 6.0)
	c0 := float64(float64(fp1*fm1)*fm2) * 0.5
	c1 := float64(float64(-fp1*f)*fm2) * 0.5
	c2 := float64(float64(fp1*f)*fm1) * (1.0 / 6.0)

	s0 := float64(cM1*xM1) + float64(c0*x0)
	s1 := float64(c1*x1) + float64(c2*x2)
	return s0 + s1
}

func onePoleAlpha64(fc, sr float64) float64 {
	fc = clampFreq(fc, 1.0, float64(0.45*sr))
	return 1.0 - detmath.Exp(-twoPi64*(fc/sr))
}

func clampFreq(fc, lo, hi float64) float64 {
	if fc < lo {
		return lo
	}
	if fc > hi {
		return hi
	}
	return fc
}

func clamp01(x float64) float64 {
	if x < 0 {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x
}

func percRand(rng *uint32) float64 {
	x := *rng
	if x == 0 {
		x = 0x6d2b79f5
	}
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	*rng = x
	return float64(float64(int32(x)) * (1.0 / 2147483648.0))
}

// softLimit64 is a C1-smooth piecewise headroom limiter: strictly linear for
// |x| <= knee (zero IMD/aliasing on single notes) and asymptotically bounded
// below ceiling for dense chords or simultaneous multi-lane hits.
func softLimit64(x, knee, ceiling float64) float64 {
	ax := math.Abs(x)
	if ax <= knee {
		return x
	}
	span := ceiling - knee
	y := knee + float64(span*fastmath.Tanh((ax-knee)/span))
	if x < 0 {
		return -y
	}
	return y
}
