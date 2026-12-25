//go:build !tinygo

// Package plucked implements Cicada's native-only Studio Plucked Bass and Guitar
// physical-modeling synthesis engine.
//
// Each polyphonic voice models a plucked string as a phase-compensated
// fractional-delay waveguide with 4-point cubic Lagrange interpolation,
// frequency-dependent one-pole loop damping, a first-order stiffness dispersion
// allpass filter, spatial pick/finger and pickup comb filtering, velocity-scaled
// tactile excitation, and realistic fret/slide/release noise cues. Voices feed
// profile-specific resonant wood-body or speaker-cabinet/pickup stages, a
// sub-140 Hz mono-coherent bass bus (or acoustic stereo mic stage on guitars),
// gentle headroom protection, and a 15 Hz DC blocker.
//
// Every audio path uses only deterministic arithmetic (detmath/fastmath,
// explicit product rounding to avoid cross-architecture FMA differences, and
// periodic subnormal flushing) with zero per-sample heap allocations.
package plucked

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

const (
	// Enabled reports whether the native studio plucked engine is compiled in.
	Enabled = true
	// MaxVoices is the maximum simultaneous polyphonic string voices.
	MaxVoices = 12

	// delaySize is a power-of-two per-voice string waveguide ring buffer.
	// 8192 samples covers fundamentals down to ~23.4 Hz even at 192 kHz,
	// comfortably below low E1 (41.2 Hz) and B0 (30.9 Hz).
	delaySize = 8192
	delayMask = delaySize - 1

	twoPi64     = 2 * math.Pi
	controlTick = 16
)

// Error is a plucked-engine configuration or validation error.
type Error string

func (e Error) Error() string { return string(e) }

// Profile selects the physical bass or guitar instrument model.
type Profile uint8

const (
	ProfilePBass Profile = iota
	ProfileJBass
	ProfileUpright
	ProfileFretless
	ProfilePickBass
	ProfileSteel
	ProfileNylon
	ProfileClean
	ProfileJazz
	ProfileMuted
	ProfileCount
)

// ProfileNames lists valid profile names in enum order.
var ProfileNames = [ProfileCount]string{
	"pbass",
	"jbass",
	"upright",
	"fretless",
	"pick_bass",
	"steel",
	"nylon",
	"clean",
	"jazz",
	"muted",
}

// ParseProfile parses a plucked instrument profile name.
func ParseProfile(name string) (Profile, bool) {
	for i, candidate := range ProfileNames {
		if candidate == name {
			return Profile(i), true
		}
	}
	return 0, false
}

// String returns the canonical profile name.
func (p Profile) String() string {
	if p < ProfileCount {
		return ProfileNames[p]
	}
	return "unknown"
}

// IsBass reports whether p is a bass instrument profile.
func (p Profile) IsBass() bool {
	return p <= ProfilePickBass
}

// Params configures the studio plucked bass and guitar synthesizer.
type Params struct {
	Profile   Profile `json:",omitempty"`
	Tone      float64 `json:",omitempty"` // 0..1 brightness / pickup & wood tone
	Body      float64 `json:",omitempty"` // 0..1 resonant wood body / cabinet presence
	Pluck     float64 `json:",omitempty"` // 0..1 pluck position (0=warm neck, 1=bright bridge)
	Damping   float64 `json:",omitempty"` // 0..1 string / palm damping
	FretNoise float64 `json:",omitempty"` // 0..1 attack click, slide scrape & release thump
	Width     float64 `json:",omitempty"` // 0..1 stereo mic width (sub-140 Hz stays mono on bass)
	GlideMs   float64 `json:",omitempty"` // 0..500 ms pitch glide time
}

// DefaultBassParams returns the default studio bass parameters.
func DefaultBassParams() Params {
	return Params{
		Profile:   ProfilePBass,
		Tone:      0.55,
		Body:      0.5,
		Pluck:     0.5,
		Damping:   0.45,
		FretNoise: 0.35,
		Width:     0.4,
		GlideMs:   0,
	}
}

// DefaultGuitarParams returns the default studio guitar parameters.
func DefaultGuitarParams() Params {
	return Params{
		Profile:   ProfileSteel,
		Tone:      0.55,
		Body:      0.5,
		Pluck:     0.5,
		Damping:   0.45,
		FretNoise: 0.35,
		Width:     0.4,
		GlideMs:   0,
	}
}

// Validate checks finiteness and bounds for all plucked engine parameters.
func (p Params) Validate() error {
	if p.Profile >= ProfileCount {
		return Error("plucked profile is invalid")
	}
	for _, x := range [...]float64{p.Tone, p.Body, p.Pluck, p.Damping, p.FretNoise, p.Width} {
		if math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x > 1 {
			return Error("plucked parameter must be finite and between 0 and 1")
		}
	}
	if math.IsNaN(p.GlideMs) || math.IsInf(p.GlideMs, 0) || p.GlideMs < 0 || p.GlideMs > 500 {
		return Error("plucked glide_ms must be finite and between 0 and 500")
	}
	return nil
}

type profileSpec struct {
	contactMs      float64    // base pick/finger contact pulse duration (ms)
	pickNoise      float64    // stochastic pluck texture share (0..1)
	excBaseHz      float64    // base excitation lowpass cutoff (Hz)
	stiffness      float64    // negative allpass coeff -> positive stiff-string partial stretch
	t60Base        float64    // open-string T60 at default Damping=0.45 (s)
	loopLPHz       float64    // base string loop damping cutoff (Hz)
	pluckMinBeta   float64    // bridge-side pluck position (at Pluck=1)
	pluckMaxBeta   float64    // neck-side pluck position (at Pluck=0)
	combDepth      float64    // pluck comb depth
	pickup2Beta    float64    // optional second pickup tap (for dual-coil J-bass)
	pickup2Mix     float64    // blend of second pickup tap
	bodyMix        float64    // base 4-mode body/cab parallel mix
	dryMix         float64    // direct string/pickup mix
	modesHz        [4]float64 // 4 body/cab mode frequencies (Hz)
	modesQ         [4]float64 // 4 mode Q factors
	modesGain      [4]float64 // 4 mode peak gains
	eqFreqHz       float64    // peaking EQ center frequency (Hz)
	eqQ            float64    // peaking EQ Q
	eqGainDB       float64    // peaking EQ gain (dB)
	cabLPHz        float64    // base 2-pole output cab/pickup lowpass cutoff (Hz)
	cabLPQ         float64    // Q of 2-pole output lowpass
	hpHz           float64    // subtle cabinet/body highpass (Hz)
	fretClickAmt   float64    // attack click/pick transient amount
	fretClickHz    float64    // attack click center frequency (Hz)
	thumpAmt       float64    // woody attack/release thump level
	thumpHz        float64    // woody thump center frequency (Hz)
	releaseMs      float64    // NoteOff T60 damping time (ms)
	stereoScale    float64    // stereo mic spread multiplier
	intrinsicGlide float64    // subtle built-in glide ms on slides / fretless
	outputTrim     float64    // calibrated level trim (single note RMS ~-18..-22 dBFS)
}

var profileSpecs = [ProfileCount]profileSpec{
	ProfilePBass: {
		contactMs: 4.8, pickNoise: 0.24, excBaseHz: 1150, stiffness: -0.14,
		t60Base: 3.3, loopLPHz: 2300, pluckMinBeta: 0.11, pluckMaxBeta: 0.40, combDepth: 0.72,
		bodyMix: 0.56, dryMix: 0.72,
		modesHz:   [4]float64{82, 185, 420, 960},
		modesQ:    [4]float64{2.8, 3.2, 3.0, 2.6},
		modesGain: [4]float64{0.58, 0.74, 0.42, 0.20},
		eqFreqHz:  165, eqQ: 1.1, eqGainDB: 3.0,
		cabLPHz: 2050, cabLPQ: 0.72, hpHz: 28,
		fretClickAmt: 0.18, fretClickHz: 2200, thumpAmt: 0.26, thumpHz: 125,
		releaseMs: 115, stereoScale: 0.26, intrinsicGlide: 0, outputTrim: 0.48,
	},
	ProfileJBass: {
		contactMs: 2.9, pickNoise: 0.42, excBaseHz: 2850, stiffness: -0.19,
		t60Base: 3.1, loopLPHz: 4600, pluckMinBeta: 0.08, pluckMaxBeta: 0.36, combDepth: 0.78,
		pickup2Beta: 0.105, pickup2Mix: 0.48,
		bodyMix: 0.52, dryMix: 0.78,
		modesHz:   [4]float64{74, 138, 1420, 2600},
		modesQ:    [4]float64{3.0, 3.2, 3.5, 3.0},
		modesGain: [4]float64{0.52, 0.48, 0.72, 0.48},
		eqFreqHz:  470, eqQ: 1.2, eqGainDB: -5.5,
		cabLPHz: 4400, cabLPQ: 0.95, hpHz: 28,
		fretClickAmt: 0.26, fretClickHz: 2900, thumpAmt: 0.20, thumpHz: 135,
		releaseMs: 105, stereoScale: 0.32, intrinsicGlide: 0, outputTrim: 0.98,
	},
	ProfileUpright: {
		contactMs: 7.4, pickNoise: 0.18, excBaseHz: 700, stiffness: -0.05,
		t60Base: 1.55, loopLPHz: 1250, pluckMinBeta: 0.14, pluckMaxBeta: 0.44, combDepth: 0.65,
		bodyMix: 0.85, dryMix: 0.44,
		modesHz:   [4]float64{64, 118, 245, 510},
		modesQ:    [4]float64{5.2, 4.8, 4.0, 3.4},
		modesGain: [4]float64{0.96, 0.92, 0.58, 0.32},
		eqFreqHz:  120, eqQ: 1.3, eqGainDB: 3.8,
		cabLPHz: 1380, cabLPQ: 0.68, hpHz: 26,
		fretClickAmt: 0.14, fretClickHz: 1450, thumpAmt: 0.42, thumpHz: 108,
		releaseMs: 135, stereoScale: 0.36, intrinsicGlide: 0, outputTrim: 0.52,
	},
	ProfileFretless: {
		contactMs: 4.5, pickNoise: 0.18, excBaseHz: 1600, stiffness: -0.10,
		t60Base: 3.8, loopLPHz: 2850, pluckMinBeta: 0.10, pluckMaxBeta: 0.38, combDepth: 0.74,
		bodyMix: 0.62, dryMix: 0.70,
		modesHz:   [4]float64{86, 225, 780, 1450},
		modesQ:    [4]float64{3.0, 3.4, 4.8, 4.2},
		modesGain: [4]float64{0.48, 0.52, 0.80, 0.52},
		eqFreqHz:  880, eqQ: 1.5, eqGainDB: 4.2,
		cabLPHz: 2900, cabLPQ: 0.86, hpHz: 28,
		fretClickAmt: 0.08, fretClickHz: 1700, thumpAmt: 0.22, thumpHz: 130,
		releaseMs: 120, stereoScale: 0.30, intrinsicGlide: 14, outputTrim: 0.52,
	},
	ProfilePickBass: {
		contactMs: 1.8, pickNoise: 0.48, excBaseHz: 3500, stiffness: -0.21,
		t60Base: 2.55, loopLPHz: 5200, pluckMinBeta: 0.08, pluckMaxBeta: 0.34, combDepth: 0.80,
		bodyMix: 0.52, dryMix: 0.80,
		modesHz:   [4]float64{80, 195, 1680, 3150},
		modesQ:    [4]float64{2.8, 3.0, 3.2, 2.8},
		modesGain: [4]float64{0.56, 0.50, 0.60, 0.48},
		eqFreqHz:  2350, eqQ: 1.2, eqGainDB: 4.0,
		cabLPHz: 5200, cabLPQ: 0.92, hpHz: 30,
		fretClickAmt: 0.42, fretClickHz: 3400, thumpAmt: 0.22, thumpHz: 140,
		releaseMs: 95, stereoScale: 0.30, intrinsicGlide: 0, outputTrim: 1.05,
	},
	ProfileSteel: {
		contactMs: 2.4, pickNoise: 0.38, excBaseHz: 4000, stiffness: -0.17,
		t60Base: 2.9, loopLPHz: 5800, pluckMinBeta: 0.08, pluckMaxBeta: 0.38, combDepth: 0.80,
		bodyMix: 0.80, dryMix: 0.58,
		modesHz:   [4]float64{110, 218, 430, 920},
		modesQ:    [4]float64{5.6, 5.8, 4.8, 4.2},
		modesGain: [4]float64{0.90, 0.98, 0.54, 0.36},
		eqFreqHz:  220, eqQ: 0.95, eqGainDB: 1.5,
		cabLPHz: 7000, cabLPQ: 0.70, hpHz: 58,
		fretClickAmt: 4.2, fretClickHz: 1900, thumpAmt: 0.14, thumpHz: 145,
		releaseMs: 90, stereoScale: 1.0, intrinsicGlide: 0, outputTrim: 0.52,
	},
	ProfileNylon: {
		contactMs: 5.2, pickNoise: 0.20, excBaseHz: 1750, stiffness: -0.03,
		t60Base: 1.95, loopLPHz: 2600, pluckMinBeta: 0.12, pluckMaxBeta: 0.44, combDepth: 0.70,
		bodyMix: 0.78, dryMix: 0.54,
		modesHz:   [4]float64{95, 188, 375, 760},
		modesQ:    [4]float64{5.8, 6.2, 4.8, 4.2},
		modesGain: [4]float64{0.84, 0.90, 0.56, 0.34},
		eqFreqHz:  240, eqQ: 1.1, eqGainDB: 2.6,
		cabLPHz: 3100, cabLPQ: 0.68, hpHz: 58,
		fretClickAmt: 0.12, fretClickHz: 1950, thumpAmt: 0.28, thumpHz: 145,
		releaseMs: 95, stereoScale: 0.88, intrinsicGlide: 0, outputTrim: 0.66,
	},
	ProfileClean: {
		contactMs: 2.2, pickNoise: 0.44, excBaseHz: 4500, stiffness: -0.15,
		t60Base: 3.3, loopLPHz: 6300, pluckMinBeta: 0.09, pluckMaxBeta: 0.38, combDepth: 0.78,
		pickup2Beta: 0.17, pickup2Mix: 0.26,
		bodyMix: 0.44, dryMix: 0.78,
		modesHz:   [4]float64{135, 315, 1080, 3050},
		modesQ:    [4]float64{3.0, 3.0, 3.2, 3.8},
		modesGain: [4]float64{0.35, 0.38, 0.36, 0.54},
		eqFreqHz:  3100, eqQ: 1.7, eqGainDB: 3.8,
		cabLPHz: 5100, cabLPQ: 1.25, hpHz: 62,
		fretClickAmt: 0.28, fretClickHz: 3300, thumpAmt: 0.16, thumpHz: 165,
		releaseMs: 85, stereoScale: 0.68, intrinsicGlide: 0, outputTrim: 0.88,
	},
	ProfileJazz: {
		contactMs: 3.9, pickNoise: 0.24, excBaseHz: 1900, stiffness: -0.11,
		t60Base: 2.55, loopLPHz: 2750, pluckMinBeta: 0.14, pluckMaxBeta: 0.44, combDepth: 0.72,
		bodyMix: 0.58, dryMix: 0.66,
		modesHz:   [4]float64{124, 255, 540, 1550},
		modesQ:    [4]float64{4.4, 4.2, 3.6, 3.0},
		modesGain: [4]float64{0.60, 0.66, 0.44, 0.34},
		eqFreqHz:  360, eqQ: 1.1, eqGainDB: 2.8,
		cabLPHz: 2500, cabLPQ: 1.08, hpHz: 60,
		fretClickAmt: 0.14, fretClickHz: 2100, thumpAmt: 0.24, thumpHz: 155,
		releaseMs: 90, stereoScale: 0.62, intrinsicGlide: 0, outputTrim: 0.66,
	},
	ProfileMuted: {
		contactMs: 1.6, pickNoise: 0.50, excBaseHz: 3800, stiffness: -0.14,
		t60Base: 0.29, loopLPHz: 2100, pluckMinBeta: 0.10, pluckMaxBeta: 0.36, combDepth: 0.76,
		bodyMix: 0.48, dryMix: 0.74,
		modesHz:   [4]float64{190, 580, 1680, 3250},
		modesQ:    [4]float64{3.2, 3.4, 3.6, 3.2},
		modesGain: [4]float64{0.48, 0.42, 0.56, 0.46},
		eqFreqHz:  1650, eqQ: 1.5, eqGainDB: 3.5,
		cabLPHz: 4400, cabLPQ: 1.15, hpHz: 70,
		fretClickAmt: 0.48, fretClickHz: 3200, thumpAmt: 0.38, thumpHz: 195,
		releaseMs: 42, stereoScale: 0.58, intrinsicGlide: 0, outputTrim: 1.45,
	},
}

// biquad is a deterministic Direct Form II Transposed second-order filter.
type biquad struct {
	b0, b1, b2 float64
	a1, a2     float64
	z1, z2     float64
}

func (b *biquad) reset() {
	b.z1, b.z2 = 0, 0
}

func (b *biquad) flush() {
	b.z1 = subnormal.Flush64(b.z1)
	b.z2 = subnormal.Flush64(b.z2)
}

func (b *biquad) process(x float64) float64 {
	y := float64(b.b0*x) + b.z1
	b.z1 = float64(b.b1*x) - float64(b.a1*y) + b.z2
	b.z2 = float64(b.b2*x) - float64(b.a2*y)
	return y
}

func (b *biquad) setLowpass(fc, q, fs float64) {
	if fc < 20 {
		fc = 20
	} else if fc > 0.45*fs {
		fc = 0.45 * fs
	}
	if q < 0.25 {
		q = 0.25
	}
	w0 := twoPi64 * fc / fs
	sinW, cosW := detmath.Sincos(w0)
	alpha := sinW / (2 * q)
	invA0 := 1.0 / (1.0 + alpha)
	oneMinusCos := 1.0 - cosW
	b.b0 = oneMinusCos * 0.5 * invA0
	b.b1 = oneMinusCos * invA0
	b.b2 = b.b0
	b.a1 = -2.0 * cosW * invA0
	b.a2 = (1.0 - alpha) * invA0
}

func (b *biquad) setHighpass(fc, q, fs float64) {
	if fc < 10 {
		fc = 10
	} else if fc > 0.45*fs {
		fc = 0.45 * fs
	}
	if q < 0.25 {
		q = 0.25
	}
	w0 := twoPi64 * fc / fs
	sinW, cosW := detmath.Sincos(w0)
	alpha := sinW / (2 * q)
	invA0 := 1.0 / (1.0 + alpha)
	onePlusCos := 1.0 + cosW
	b.b0 = onePlusCos * 0.5 * invA0
	b.b1 = -onePlusCos * invA0
	b.b2 = b.b0
	b.a1 = -2.0 * cosW * invA0
	b.a2 = (1.0 - alpha) * invA0
}

func (b *biquad) setPeaking(fc, q, gainDB, fs float64) {
	if fc < 20 {
		fc = 20
	} else if fc > 0.45*fs {
		fc = 0.45 * fs
	}
	if q < 0.25 {
		q = 0.25
	}
	a := detmath.Exp10(gainDB / 40.0)
	w0 := twoPi64 * fc / fs
	sinW, cosW := detmath.Sincos(w0)
	alpha := sinW / (2 * q)
	a0 := 1.0 + alpha/a
	invA0 := 1.0 / a0
	b.b0 = (1.0 + float64(alpha*a)) * invA0
	b.b1 = -2.0 * cosW * invA0
	b.b2 = (1.0 - float64(alpha*a)) * invA0
	b.a1 = b.b1
	b.a2 = (1.0 - alpha/a) * invA0
}

// bodyMode is a peak-normalized 2-pole resonator with zeros at DC and Nyquist.
type bodyMode struct {
	b1    float64 // 2*r*cos(w)
	b2    float64 // -r^2
	scale float64 // peak-normalized numerator gain for (x[n] - x[n-2])
	y1    float64
	y2    float64
}

func (m *bodyMode) configure(freqHz, q, peakGain, fs float64) {
	if freqHz < 20 {
		freqHz = 20
	} else if freqHz > 0.44*fs {
		freqHz = 0.44 * fs
	}
	if q < 0.7 {
		q = 0.7
	}
	r := detmath.Exp(-math.Pi * freqHz / (q * fs))
	if r > 0.9992 {
		r = 0.9992
	}
	w := twoPi64 * freqHz / fs
	sinW, cosW := detmath.Sincos(w)
	cos2W := detmath.Cos(2 * w)
	m.b1 = 2.0 * r * cosW
	m.b2 = -float64(r * r)
	// Exact magnitude of denominator at e^{j*w} is (1-r)*sqrt(1+r^2-2r*cos(2w)),
	// and numerator |1 - e^{-j*2w}| = 2*|sin(w)|.
	rad := 1.0 + float64(r*r) - float64(float64(2.0*r)*cos2W)
	if rad < 1e-12 {
		rad = 1e-12
	}
	denMag := (1.0 - r) * math.Sqrt(rad)
	numMag := 2.0 * math.Abs(sinW)
	if numMag < 1e-4 {
		numMag = 1e-4
	}
	m.scale = peakGain * denMag / numMag
	if m.scale > 12.0 {
		m.scale = 12.0
	}
}

func (m *bodyMode) process(diffX float64) float64 {
	y := float64(m.scale*diffX) + float64(m.b1*m.y1) + float64(m.b2*m.y2)
	m.y2 = m.y1
	m.y1 = y
	return y
}

func (m *bodyMode) reset() {
	m.y1, m.y2 = 0, 0
}

func (m *bodyMode) flush() {
	m.y1 = subnormal.Flush64(m.y1)
	m.y2 = subnormal.Flush64(m.y2)
}

type voice struct {
	active  bool
	held    bool
	midi    int
	trigSeq uint64
	age     int
	relAge  int

	// Pitch & glide state.
	curMidi    float64
	targetMidi float64
	glideAlpha float64
	freq       float64
	period     float64

	// Waveguide string ring buffer and loop filters.
	buf       [delaySize]float32
	pos       int
	delayLen  float64
	delayStep float64
	tickRem   int

	loopPole float64
	loopGain float64
	loopLP   float64
	stiffC   float64
	apX1     float64
	apY1     float64

	// Excitation burst state (injected over contact period for click-free realism).
	excTotal    int
	excPos      int
	excAmp      float64
	excNoiseMix float64
	excLPAlpha  float64
	excLP1      float64
	excLP2      float64
	excPrev     float64
	rng         uint32
	cueRng      uint32

	// Tactile fret click, slide scrape, and woody release thump cues.
	clickEnv   float64
	clickDecay float64
	clickHP    float64
	clickLP    float64
	clickHPAlp float64
	clickLPAlp float64

	slideEnv   float64
	slideDecay float64
	slideHP    float64
	slideLP    float64

	thumpQ float64
	thumpP float64
	thumpC float64
	thumpS float64
	thumpR float64

	// Output smoothing & stereo pan.
	pan     float64 // -1..+1 nominal voice pan
	vel     float64
	envPeak float64
	lastL   float64
	lastR   float64
}

// Synth is Cicada's native studio plucked bass and guitar physical-modeling engine.
// All voice state and delay storage live inline so audio rendering allocates zero memory.
type Synth struct {
	sr     float64
	seed   uint32
	params Params
	spec   profileSpec

	voices   [MaxVoices]voice
	hitSeq   uint64
	lastMidi int
	hasLast  bool
	frames   uint64

	// Smoothed continuous controls.
	ctrlAlpha   float64
	bendAlpha   float64
	toneSmooth  float64
	bodySmooth  float64
	pluckSmooth float64
	dampSmooth  float64
	fretSmooth  float64
	widthSmooth float64
	bendTarget  float64 // cents
	bendSmooth  float64 // cents
	toneApplied float64
	ctrlTick    int

	// Click-free voice-stealing fadeout tail.
	tailL     float64
	tailR     float64
	tailDecay float64

	// Stereo body resonator banks (slightly decorrelated L/R acoustic mic modes).
	bodyL        [4]bodyMode
	bodyR        [4]bodyMode
	bodyPrevIn1L float64
	bodyPrevIn2L float64
	bodyPrevIn1R float64
	bodyPrevIn2R float64

	// Profile tone / pickup / cabinet filters (L and R).
	eqL, eqR       biquad
	cabLPL, cabLPR biquad
	bodyHPL        biquad
	bodyHPR        biquad

	// Sub-140 Hz mono-coherence side highpass for bass profiles (2-pole 180 Hz + 1-pole 160 Hz).
	bassSideHP  biquad
	bassSideLP1 float64
	bassSideAlp float64

	// Subtle acoustic mic stereo width decorrelation allpass for guitars.
	micAllpassZ1 float64
	micAllpassX1 float64
	micSideHP    biquad

	// 15 Hz DC blockers.
	dcPole  float64
	dcInL   float64
	dcInR   float64
	dcOutL  float64
	dcOutR  float64
	outNorm float64

	// Fixed noise filter coefficients for slide scrape.
	slideHPAlpha float64
	slideLPAlpha float64
}

// New constructs a studio plucked bass/guitar synthesizer.
func New(sampleRate int, seed uint32, p Params) (*Synth, error) {
	if sampleRate < 8000 || sampleRate > 192000 {
		return nil, Error("plucked sample rate must be between 8000 and 192000")
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	s := &Synth{
		sr:     float64(sampleRate),
		seed:   seed,
		params: p,
	}
	s.initFixed()
	s.applyProfile(p.Profile)
	s.Reset()
	return s, nil
}

func (s *Synth) initFixed() {
	s.ctrlAlpha = 1.0 - detmath.Exp(-1.0/(0.010*s.sr))
	s.bendAlpha = 1.0 - detmath.Exp(-1.0/(0.005*s.sr))
	s.tailDecay = detmath.Exp(-1.0 / (0.006 * s.sr))
	s.dcPole = detmath.Exp(-twoPi64 * 15.0 / s.sr)
	s.outNorm = 0.88
	s.slideHPAlpha = onePoleAlpha64(1800, s.sr)
	s.slideLPAlpha = onePoleAlpha64(4200, s.sr)
	// Sub-140 Hz mono enforcement for bass: 3rd-order (~18 dB/oct) HPF on the side
	// channel above 180 Hz guarantees < 140 Hz stays phase-coherent mono.
	s.bassSideHP.setHighpass(190, 0.70710678, s.sr)
	s.bassSideAlp = onePoleAlpha64(175, s.sr)
	// Guitar stereo mic width highpass keeps low body centered & solid.
	s.micSideHP.setHighpass(165, 0.70710678, s.sr)
}

func onePoleAlpha64(fc, fs float64) float64 {
	if fc <= 0 || fs <= 0 {
		return 0
	}
	if fc > 0.45*fs {
		fc = 0.45 * fs
	}
	return 1.0 - detmath.Exp(-twoPi64*fc/fs)
}

func (s *Synth) applyProfile(prof Profile) {
	s.spec = profileSpecs[prof]
	// Configure slightly decorrelated stereo body/cab modes (body-mic L vs neck-mic R).
	lTilt := [4]float64{1.06, 1.04, 0.94, 0.90}
	rTilt := [4]float64{0.94, 0.96, 1.06, 1.10}
	for i := range 4 {
		fL := s.spec.modesHz[i]
		fR := fL * 1.036
		s.bodyL[i].configure(fL, s.spec.modesQ[i], s.spec.modesGain[i]*lTilt[i], s.sr)
		s.bodyR[i].configure(fR, s.spec.modesQ[i], s.spec.modesGain[i]*rTilt[i], s.sr)
	}
	s.eqL.setPeaking(s.spec.eqFreqHz, s.spec.eqQ, s.spec.eqGainDB, s.sr)
	s.eqR.setPeaking(s.spec.eqFreqHz, s.spec.eqQ, s.spec.eqGainDB, s.sr)
	s.bodyHPL.setHighpass(s.spec.hpHz, 0.70710678, s.sr)
	s.bodyHPR.setHighpass(s.spec.hpHz, 0.70710678, s.sr)
	s.updateToneFilters(s.toneSmooth)
}

func (s *Synth) updateToneFilters(tone float64) {
	// Tone smoothly tilts the cabinet/pickup/body lowpass from dark (-1.8 oct)
	// to bright (+1.25 oct) around the profile's nominal cutoff.
	toneScale := detmath.Exp2((tone - 0.55) * 2.55)
	fc := s.spec.cabLPHz * toneScale
	if fc < 380 {
		fc = 380
	} else if fc > 0.43*s.sr {
		fc = 0.43 * s.sr
	}
	s.cabLPL.setLowpass(fc, s.spec.cabLPQ, s.sr)
	s.cabLPR.setLowpass(fc, s.spec.cabLPQ, s.sr)
	s.toneApplied = tone
}

// SetParams updates synthesizer parameters with validation.
// Continuous controls smooth cleanly with zero clicks.
func (s *Synth) SetParams(p Params) error {
	if err := p.Validate(); err != nil {
		return err
	}
	profileChanged := p.Profile != s.params.Profile
	s.params = p
	if profileChanged {
		s.applyProfile(p.Profile)
	}
	return nil
}

// Reset clears all active voices, delay lines, filters, and performance state,
// restoring the synth to its deterministic post-construction state while
// keeping its sample rate, seed, and current Params.
func (s *Synth) Reset() {
	for i := range s.voices {
		s.voices[i] = voice{}
	}
	s.hitSeq = 0
	s.lastMidi = 0
	s.hasLast = false
	s.frames = 0
	s.ctrlTick = 0

	s.toneSmooth = s.params.Tone
	s.bodySmooth = s.params.Body
	s.pluckSmooth = s.params.Pluck
	s.dampSmooth = s.params.Damping
	s.fretSmooth = s.params.FretNoise
	s.widthSmooth = s.params.Width
	s.bendTarget = 0
	s.bendSmooth = 0

	s.tailL, s.tailR = 0, 0
	for i := range 4 {
		s.bodyL[i].reset()
		s.bodyR[i].reset()
	}
	s.bodyPrevIn1L, s.bodyPrevIn2L = 0, 0
	s.bodyPrevIn1R, s.bodyPrevIn2R = 0, 0
	s.eqL.reset()
	s.eqR.reset()
	s.cabLPL.reset()
	s.cabLPR.reset()
	s.bodyHPL.reset()
	s.bodyHPR.reset()
	s.bassSideHP.reset()
	s.bassSideLP1 = 0
	s.micAllpassZ1 = 0
	s.micAllpassX1 = 0
	s.micSideHP.reset()
	s.dcInL, s.dcInR, s.dcOutL, s.dcOutR = 0, 0, 0, 0

	s.applyProfile(s.params.Profile)
}

// SetPitchBend sets global pitch bend in cents (clamped to [-2400, 2400]).
func (s *Synth) SetPitchBend(cents float64) {
	if math.IsNaN(cents) || math.IsInf(cents, 0) {
		return
	}
	if cents < -2400 {
		cents = -2400
	} else if cents > 2400 {
		cents = 2400
	}
	s.bendTarget = cents
}

// NoteOn triggers a plucked string voice (or glides an active voice when slide is true).
// Velocity 0 is treated as NoteOff(midiNote).
func (s *Synth) NoteOn(midiNote int, velocity uint8, slide, accent bool) {
	if velocity == 0 {
		s.NoteOff(midiNote)
		return
	}
	if midiNote < 16 {
		midiNote = 16
	} else if midiNote > 108 {
		midiNote = 108
	}
	if velocity > 127 {
		velocity = 127
	}

	vel := float64(velocity) / 127.0
	if accent {
		vel = min(1.22, vel*1.22)
	}

	// Legato slide reuses the most recently triggered active voice so the string
	// glides smoothly to the new pitch without clicking or restarting from silence.
	if slide {
		idx := s.mostRecentActiveVoice()
		if idx >= 0 {
			s.slideVoice(&s.voices[idx], midiNote, vel, accent)
			s.lastMidi = midiNote
			s.hasLast = true
			return
		}
	}

	idx := s.allocateVoice(midiNote)
	v := &s.voices[idx]
	if v.active {
		// Transfer existing output sample into short exponential de-click tail.
		s.tailL += v.lastL
		s.tailR += v.lastR
	}

	s.hitSeq++
	*v = voice{}
	v.active = true
	v.held = true
	v.midi = midiNote
	v.trigSeq = s.hitSeq
	v.vel = vel

	// Deterministic per-hit RNG seed.
	rng := s.seed ^ 0x6d2b79f5 ^ uint32(s.hitSeq)*0x9e3779b1 ^ uint32(midiNote)*0x85ebca6b
	if rng == 0 {
		rng = 0x12345678
	}
	v.rng = rng
	cueRng := rng ^ 0xa5a5a5a5
	if cueRng == 0 {
		cueRng = 0x87654321
	}
	v.cueRng = cueRng

	// Pitch glide setup.
	v.targetMidi = float64(midiNote)
	glideMs := s.params.GlideMs
	if glideMs > 0 && s.hasLast {
		v.curMidi = float64(s.lastMidi)
		v.glideAlpha = 1.0 - detmath.Exp(-1.0/(max(2.0, glideMs*0.33)*0.001*s.sr))
	} else if s.spec.intrinsicGlide > 0 {
		// Subtle fretless micro-scoop from ~12 cents flat, settling well within 35 ms.
		v.curMidi = float64(midiNote) - 0.12
		v.glideAlpha = 1.0 - detmath.Exp(-1.0/(s.spec.intrinsicGlide*0.35*0.001*s.sr))
	} else {
		v.curMidi = float64(midiNote)
		v.glideAlpha = 1.0
	}

	// Subtle register-based natural stereo pan for acoustic guitar mic perspective,
	// with gentle alternating voice micro-spread so chords open across the image.
	normPan := (float64(midiNote) - 55.0) / 18.0
	slotAlt := -0.22
	if idx%2 == 1 {
		slotAlt = 0.22
	}
	normPan += slotAlt
	if normPan < -1 {
		normPan = -1
	} else if normPan > 1 {
		normPan = 1
	}
	v.pan = normPan

	// Initialize waveguide delay & filters immediately at the starting pitch.
	s.updateVoiceWaveguide(v, true)

	// Tactile velocity-scaled pluck excitation pulse.
	s.initExcitation(v, vel, accent, 1.0)

	// Attack fret/pick click & woody fingerboard thump cues.
	s.initAttackCues(v, vel, accent)

	s.lastMidi = midiNote
	s.hasLast = true
}

func (s *Synth) slideVoice(v *voice, midiNote int, vel float64, accent bool) {
	s.hitSeq++
	v.midi = midiNote
	v.targetMidi = float64(midiNote)
	v.held = true
	v.relAge = 0
	v.trigSeq = s.hitSeq
	v.vel = vel

	glideMs := s.params.GlideMs
	if glideMs < 25 {
		if s.params.Profile.IsBass() {
			glideMs = 52
		} else {
			glideMs = 38
		}
	}
	v.glideAlpha = 1.0 - detmath.Exp(-1.0/(glideMs*0.34*0.001*s.sr))
	v.tickRem = 0

	// Gentle hammer-on / slide energy refresh so sustained slides carry through.
	if v.envPeak < 0.18*vel {
		s.initExcitation(v, vel, accent, 0.35)
	}

	// Subtle finger-on-wound-string slide scrape scaled by FretNoise.
	if s.fretSmooth > 1e-4 {
		dist := math.Abs(v.targetMidi - v.curMidi)
		if dist > 0.25 {
			scale := min(1.0, dist/7.0)
			v.slideEnv = 0.085 * s.fretSmooth * scale * (0.4 + float64(0.6*min(1.0, vel)))
			scrapeMs := min(70.0, max(22.0, glideMs*0.75))
			v.slideDecay = detmath.Exp(-1.0 / (scrapeMs * 0.001 * s.sr))
		}
	}
}

func (s *Synth) initExcitation(v *voice, vel float64, accent bool, gainScale float64) {
	spec := &s.spec
	velClamp := min(1.0, vel)
	// Harder plucks and bridge-side plucks have crisper, shorter contact duration.
	pluckDurScale := 1.18 - float64(0.36*s.pluckSmooth)
	contactMs := spec.contactMs * (1.22 - float64(0.42*velClamp)) * pluckDurScale
	if accent {
		contactMs *= 0.85
	}
	contactSamples := int(contactMs * 0.001 * s.sr)
	maxContact := int(v.period * 0.78)
	if maxContact < 8 {
		maxContact = 8
	}
	if contactSamples > maxContact {
		contactSamples = maxContact
	}
	if contactSamples < 8 {
		contactSamples = 8
	}
	v.excTotal = contactSamples
	v.excPos = 0

	// Normalize injected energy by sqrt(period / excTotal) so low bass strings
	// and high guitar frets achieve consistent acoustic headroom.
	periodComp := math.Sqrt(v.period / float64(contactSamples))
	if periodComp > 8.5 {
		periodComp = 8.5
	}
	// Expressive musical dynamic curve (soft pp to authoritative ff).
	velGain := (0.16 + float64(0.84*detmath.Pow(vel, 1.45))) * gainScale
	// Subtle register balance: bass strings need slightly less raw drive due to
	// stronger low-mode body coupling; upper frets get slight lift.
	regScale := 1.0
	if s.params.Profile.IsBass() {
		regScale = 0.86 + float64(0.18*clamp01((float64(v.midi)-28.0)/24.0))
	} else {
		regScale = 0.92 + float64(0.18*clamp01((float64(v.midi)-40.0)/32.0))
	}
	v.excAmp = 0.92 * velGain * periodComp * regScale

	// Velocity, Tone, and bridge-side Pluck position open up excitation brightness.
	toneFactor := detmath.Exp2((s.toneSmooth - 0.55) * 2.4)
	pluckBright := detmath.Exp2((s.pluckSmooth - 0.5) * 1.15)
	velBright := 0.42 + float64(1.45*detmath.Pow(velClamp, 1.5))
	if accent {
		velBright *= 1.25
	}
	excCut := spec.excBaseHz * toneFactor * pluckBright * velBright
	// Keep excitation cutoff musical relative to fundamental.
	minCut := v.freq * 2.2
	if excCut < minCut {
		excCut = minCut
	}
	if excCut > 0.40*s.sr {
		excCut = 0.40 * s.sr
	}
	v.excLPAlpha = onePoleAlpha64(excCut, s.sr)
	v.excNoiseMix = clamp01(spec.pickNoise * (0.45 + float64(0.85*velClamp)) * (0.65 + float64(0.70*s.toneSmooth)) * (0.75 + float64(0.50*s.pluckSmooth)))
	v.excLP1 = 0
	v.excLP2 = 0
	v.excPrev = 0
}

func (s *Synth) initAttackCues(v *voice, vel float64, accent bool) {
	spec := &s.spec
	velClamp := min(1.0, vel)
	fret := s.fretSmooth

	// Attack fret/plectrum click bandpass burst.
	clickAmt := spec.fretClickAmt * fret * (0.25 + float64(0.95*detmath.Pow(velClamp, 1.3)))
	if accent {
		clickAmt *= 1.35
	}
	if clickAmt > 1e-5 {
		v.clickEnv = clickAmt * 0.42
		v.clickDecay = detmath.Exp(-1.0 / (0.0045 * s.sr))
		hpHz := spec.fretClickHz * 0.65
		lpHz := spec.fretClickHz * 1.55
		v.clickHPAlp = onePoleAlpha64(hpHz, s.sr)
		v.clickLPAlp = onePoleAlpha64(lpHz, s.sr)
	}

	// Subtle woody fingerboard/body attack thump.
	thumpAmt := spec.thumpAmt * (0.35 + float64(0.65*fret)) * (0.3 + float64(0.7*velClamp))
	if thumpAmt > 1e-5 {
		thumpHz := spec.thumpHz * (0.90 + float64(0.20*clamp01((float64(v.midi)-28.0)/48.0)))
		w := twoPi64 * thumpHz / s.sr
		sinW, cosW := detmath.Sincos(w)
		v.thumpC = cosW
		v.thumpS = sinW
		v.thumpR = detmath.Exp(-1.0 / (0.013 * s.sr))
		v.thumpQ = 0
		v.thumpP = thumpAmt * 0.12
	}
}

// NoteOff releases matching active voices; midiNote < 0 releases all active voices.
func (s *Synth) NoteOff(midiNote int) {
	if midiNote < 0 {
		s.AllNotesOff()
		return
	}
	for i := range s.voices {
		v := &s.voices[i]
		if v.active && v.held && v.midi == midiNote {
			s.releaseVoice(v)
		}
	}
}

// AllNotesOff releases every active voice smoothly.
func (s *Synth) AllNotesOff() {
	for i := range s.voices {
		v := &s.voices[i]
		if v.active && v.held {
			s.releaseVoice(v)
		}
	}
}

func (s *Synth) releaseVoice(v *voice) {
	v.held = false
	v.relAge = 0
	v.tickRem = 0 // immediately engage release damping on next sample

	// Soft finger/palm damp thump on release of a ringing note.
	if s.fretSmooth > 1e-4 && v.age > int(0.020*s.sr) && v.envPeak > 0.015 {
		dampAmp := float64(s.spec.thumpAmt * s.fretSmooth * min(1.0, v.envPeak*2.5) * 0.085)
		thumpHz := s.spec.thumpHz * 1.15
		w := twoPi64 * thumpHz / s.sr
		sinW, cosW := detmath.Sincos(w)
		v.thumpC = cosW
		v.thumpS = sinW
		v.thumpR = detmath.Exp(-1.0 / (0.010 * s.sr))
		v.thumpP += dampAmp
	}
}

func (s *Synth) mostRecentActiveVoice() int {
	best := -1
	var bestSeq uint64
	for i := range s.voices {
		if s.voices[i].active && s.voices[i].trigSeq >= bestSeq {
			bestSeq = s.voices[i].trigSeq
			best = i
		}
	}
	return best
}

func (s *Synth) allocateVoice(midiNote int) int {
	// Retrigger matching active pitch first so chords don't accumulate duplicate strings.
	for i := range s.voices {
		if s.voices[i].active && s.voices[i].midi == midiNote {
			return i
		}
	}
	// Prefer any free slot.
	for i := range s.voices {
		if !s.voices[i].active {
			return i
		}
	}
	// Steal quietest released voice; if all held, steal oldest voice.
	best := 0
	for i := 1; i < MaxVoices; i++ {
		cand, cur := &s.voices[i], &s.voices[best]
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

// updateVoiceWaveguide computes phase-compensated delay length, loop lowpass
// damping, stiffness dispersion allpass, and per-cycle loop gain for voice v.
func (s *Synth) updateVoiceWaveguide(v *voice, snap bool) {
	spec := &s.spec
	pitchMidi := v.curMidi + s.bendSmooth/100.0
	freq := 440.0 * detmath.Exp2((pitchMidi-69.0)/12.0)
	if freq < 22.0 {
		freq = 22.0
	} else if maxF := 0.22 * s.sr; freq > maxF {
		freq = maxF
	}
	v.freq = freq
	period := s.sr / freq
	v.period = period

	// Pitch-tracked loop lowpass cutoff shaped by Tone and Damping.
	// Keeping cutoff well above fundamental prevents excessive fundamental loss
	// while giving natural frequency-dependent upper-partial decay.
	toneMul := detmath.Exp2((s.toneSmooth - 0.55) * 1.9)
	dampLPScale := 1.45 - float64(0.95*s.dampSmooth)
	if !v.held {
		// Finger/palm release absorbs high harmonics rapidly.
		dampLPScale *= 0.36
	}
	loopHz := (spec.loopLPHz + float64(3.2*freq)) * toneMul * dampLPScale
	minLoopHz := freq * 4.2
	if loopHz < minLoopHz {
		loopHz = minLoopHz
	}
	if loopHz > 0.42*s.sr {
		loopHz = 0.42 * s.sr
	}
	pole := detmath.Exp(-twoPi64 * loopHz / s.sr)
	if pole > 0.96 {
		pole = 0.96
	}
	v.loopPole = pole

	// Stiffness dispersion allpass coefficient (negative -> slight positive partial stretch).
	// Taper gently at very high pitches so upper frets stay musical and buzz-free.
	stiffScale := 1.0 / (1.0 + freq/550.0)
	stiffC := spec.stiffness * stiffScale
	if stiffC < -0.28 {
		stiffC = -0.28
	} else if stiffC > 0 {
		stiffC = 0
	}
	v.stiffC = stiffC

	// Exact analytical phase delay at fundamental w = 2*pi*f0/fs:
	//   1) 1-pole loop LP: tauLP = atan(pole*sin(w)/(1 - pole*cos(w))) / w
	//   2) 1st-order allpass H(z)=(c+z^-1)/(1+c*z^-1):
	//      tauAP = 1 - (2/w)*atan(c*sin(w)/(1 + c*cos(w)))
	w := twoPi64 * freq / s.sr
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
	apTerm := float64((2.0 / w) * detmath.Atan(float64(stiffC*sinW)/apDen))
	tauAP := 1.0 - apTerm

	targetDelay := period - tauLP - tauAP
	if targetDelay < 2.0 {
		targetDelay = 2.0
	} else if targetDelay > delaySize-4 {
		targetDelay = delaySize - 4
	}
	if snap {
		v.delayLen = targetDelay
		v.delayStep = 0
	} else {
		v.delayStep = (targetDelay - v.delayLen) / float64(controlTick)
	}

	// Fundamental sustain T60 shaped by Damping, register, and release state.
	var t60 float64
	if v.held {
		// Damping=0 -> ~2.0x sustain; Damping=0.45 -> 1.0x; Damping=1.0 -> ~0.16x tight palm-mute.
		dampCurve := detmath.Exp2((0.45 - s.dampSmooth) * 3.6)
		// Higher notes naturally decay slightly faster than open low strings.
		refMidi := 52.0
		if s.params.Profile.IsBass() {
			refMidi = 36.0
		}
		regDecay := detmath.Exp2((refMidi - pitchMidi) / 36.0)
		if regDecay > 1.5 {
			regDecay = 1.5
		} else if regDecay < 0.35 {
			regDecay = 0.35
		}
		t60 = spec.t60Base * dampCurve * regDecay
		if t60 < 0.07 {
			t60 = 0.07
		} else if t60 > 12.0 {
			t60 = 12.0
		}
	} else {
		t60 = spec.releaseMs * 0.001
		if t60 < 0.025 {
			t60 = 0.025
		}
	}

	// Compensate for the tiny fundamental attenuation of the loop LP so T60 stays
	// accurate at f0, while strictly capping loop gain < 0.9996 for unconditional stability.
	lpMag2 := (1.0 - pole) * (1.0 - pole) / (1.0 + float64(pole*pole) - float64(float64(2.0*pole)*cosW))
	lpMag := math.Sqrt(lpMag2)
	if lpMag < 0.7 {
		lpMag = 0.7
	}
	targetCycleGain := detmath.Exp(-6.907755 / (freq * t60))
	g := targetCycleGain / lpMag
	if g > 0.9995 {
		g = 0.9995
	} else if g < 0.1 {
		g = 0.1
	}
	v.loopGain = g
}

func readDelayCubic(buf *[delaySize]float32, writePos int, d float64) float64 {
	if d < 2.0 {
		d = 2.0
	} else if d > delaySize-4 {
		d = delaySize - 4
	}
	intD := int(d)
	f := d - float64(intD)
	xM1 := float64(buf[(writePos-(intD-1))&delayMask])
	x0 := float64(buf[(writePos-intD)&delayMask])
	x1 := float64(buf[(writePos-(intD+1))&delayMask])
	x2 := float64(buf[(writePos-(intD+2))&delayMask])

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

func voiceRand(rng *uint32) float64 {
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

func clamp01(x float64) float64 {
	if x < 0 {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x
}

// NextStereo renders one deterministic stereo frame.
func (s *Synth) NextStereo() (float32, float32) {
	// Smooth continuous controls toward targets.
	ca := s.ctrlAlpha
	s.toneSmooth += float64(ca * (s.params.Tone - s.toneSmooth))
	s.bodySmooth += float64(ca * (s.params.Body - s.bodySmooth))
	s.pluckSmooth += float64(ca * (s.params.Pluck - s.pluckSmooth))
	s.dampSmooth += float64(ca * (s.params.Damping - s.dampSmooth))
	s.fretSmooth += float64(ca * (s.params.FretNoise - s.fretSmooth))
	s.widthSmooth += float64(ca * (s.params.Width - s.widthSmooth))
	s.bendSmooth += float64(s.bendAlpha * (s.bendTarget - s.bendSmooth))

	if s.ctrlTick == 0 {
		if math.Abs(s.toneSmooth-s.toneApplied) > 1e-4 {
			s.updateToneFilters(s.toneSmooth)
		}
		s.ctrlTick = 64
	}
	s.ctrlTick--

	spec := &s.spec
	// Pluck position beta: 0 -> warm neck (pluckMaxBeta), 1 -> bright bridge (pluckMinBeta).
	beta := spec.pluckMaxBeta + float64((spec.pluckMinBeta-spec.pluckMaxBeta)*s.pluckSmooth)
	// Gentle comb gain compensation so bridge plucks keep solid level alongside neck plucks.
	combNorm := 0.78 + float64(0.36*s.pluckSmooth)

	isBass := s.params.Profile.IsBass()
	voiceSpread := 0.0
	if !isBass {
		voiceSpread = 0.56 * spec.stereoScale * s.widthSmooth
	}

	var dryL, dryR float64
	for i := range s.voices {
		v := &s.voices[i]
		if !v.active {
			continue
		}

		// Advance pitch glide smoothly per sample.
		if v.glideAlpha < 1.0 && math.Abs(v.targetMidi-v.curMidi) > 1e-5 {
			v.curMidi += float64(v.glideAlpha * (v.targetMidi - v.curMidi))
		} else {
			v.curMidi = v.targetMidi
		}

		if v.tickRem <= 0 {
			s.updateVoiceWaveguide(v, false)
			v.tickRem = controlTick
		}
		v.tickRem--
		v.delayLen += v.delayStep

		// Read phase-compensated fractional delay from waveguide string.
		delayed := readDelayCubic(&v.buf, v.pos, v.delayLen)

		// One-pole frequency-dependent loop damping filter.
		lpOut := float64((1.0-v.loopPole)*delayed) + float64(v.loopPole*v.loopLP)
		v.loopLP = lpOut

		// First-order stiffness dispersion allpass filter.
		apOut := float64(v.stiffC*lpOut) + v.apX1 - float64(v.stiffC*v.apY1)
		v.apX1 = lpOut
		v.apY1 = apOut

		// Apply loop feedback gain.
		feedback := float64(v.loopGain * apOut)

		// Inject shaped tactile pluck excitation during contact window.
		if v.excPos < v.excTotal {
			u := (float64(v.excPos) + 0.5) / float64(v.excTotal)
			// Smooth unipolar Hann force impulse gives full acoustic fundamental
			// and clean 1/k^3 rolloff; pluck comb + output HPF/DC blocker remove DC.
			sinHalf := detmath.Sin(math.Pi * u)
			win := float64(sinHalf * sinHalf)
			pulse := win

			// Velocity/Tone-shaped filtered stochastic pluck texture (differentiated to remove DC).
			nRaw := voiceRand(&v.rng)
			v.excLP1 += float64(v.excLPAlpha * (nRaw - v.excLP1))
			v.excLP2 += float64(v.excLPAlpha * (v.excLP1 - v.excLP2))
			nTex := float64((v.excLP2 - float64(0.85*v.excPrev)) * win)
			v.excPrev = v.excLP2

			excSum := float64((1.0-v.excNoiseMix)*pulse) + float64(v.excNoiseMix*float64(nTex*2.6))
			exc := float64(excSum * v.excAmp)
			feedback += exc
			v.excPos++
		}

		// Write updated wave into the string ring buffer.
		v.buf[v.pos] = float32(feedback)

		// Pick/finger position comb filter on string output tap (zero effect on loop pitch).
		combDelay := v.period * beta
		if combDelay < 2.0 {
			combDelay = 2.0
		} else if combDelay > delaySize-4 {
			combDelay = delaySize - 4
		}
		combTap := readDelayCubic(&v.buf, v.pos, combDelay)
		strOut := (feedback - float64(spec.combDepth*combTap)) * combNorm

		// Optional second magnetic pickup tap (classic dual-coil J-bass / clean guitar scoop & chime).
		if spec.pickup2Mix > 0 {
			p2Delay := v.period * spec.pickup2Beta
			if p2Delay < 2.0 {
				p2Delay = 2.0
			} else if p2Delay > delaySize-4 {
				p2Delay = delaySize - 4
			}
			p2Tap := readDelayCubic(&v.buf, v.pos, p2Delay)
			p2Out := feedback - float64(0.75*p2Tap)
			strOut = float64((1.0-spec.pickup2Mix)*strOut) + float64(spec.pickup2Mix*p2Out)
		}

		v.pos = (v.pos + 1) & delayMask

		// Tactile attack click, slide scrape, and woody thump cues.
		var cue float64
		if v.clickEnv > 1e-6 {
			cn := float64(voiceRand(&v.cueRng) * v.clickEnv)
			v.clickHP += float64(v.clickHPAlp * (cn - v.clickHP))
			hp := cn - v.clickHP
			v.clickLP += float64(v.clickLPAlp * (hp - v.clickLP))
			// Smooth 4-sample attack ramp prevents sample-0 transient step on voice steal.
			cGain := 1.0
			if v.age < 4 {
				cGain = float64(v.age+1) * 0.25
			}
			cue += float64(v.clickLP * cGain)
			v.clickEnv = float64(v.clickEnv * v.clickDecay)
		} else {
			v.clickEnv = 0
		}

		if v.slideEnv > 1e-6 {
			sn := float64(voiceRand(&v.cueRng) * v.slideEnv)
			v.slideHP += float64(s.slideHPAlpha * (sn - v.slideHP))
			hp := sn - v.slideHP
			v.slideLP += float64(s.slideLPAlpha * (hp - v.slideLP))
			cue += v.slideLP
			v.slideEnv = float64(v.slideEnv * v.slideDecay)
		} else {
			v.slideEnv = 0
		}

		if v.thumpP != 0 || v.thumpQ != 0 {
			tq := float64(v.thumpC*v.thumpQ) + float64(v.thumpS*v.thumpP)
			tp := float64(v.thumpC*v.thumpP) - float64(v.thumpS*v.thumpQ)
			v.thumpQ = float64(tq * v.thumpR)
			v.thumpP = float64(tp * v.thumpR)
			if math.Abs(v.thumpQ)+math.Abs(v.thumpP) < 1e-6 {
				v.thumpQ, v.thumpP = 0, 0
			}
			cue += v.thumpQ
		}

		voiceOut := strOut + cue

		// Track voice energy for clean voice-stealing decisions and idle shutdown.
		absOut := math.Abs(voiceOut)
		if absOut > v.envPeak {
			v.envPeak = absOut
		} else {
			v.envPeak = float64(v.envPeak * 0.9992)
		}

		// Per-voice stereo panning (pure mono on bass; subtle acoustic spread on guitar).
		var vl, vr float64
		if voiceSpread > 1e-5 {
			pAmt := v.pan * voiceSpread
			gL := 1.0 - float64(0.35*pAmt)
			gR := 1.0 + float64(0.35*pAmt)
			vl = float64(voiceOut * gL)
			vr = float64(voiceOut * gR)
		} else {
			vl = voiceOut
			vr = voiceOut
		}

		v.lastL = vl
		v.lastR = vr
		dryL += vl
		dryR += vr

		v.age++
		if !v.held {
			v.relAge++
		}
		// Automatically retire voices once completely decayed so idle CPU stays low.
		if v.excPos >= v.excTotal && v.envPeak < 2e-5 && v.clickEnv == 0 && v.slideEnv == 0 && v.thumpP == 0 && v.thumpQ == 0 {
			if (!v.held && v.relAge > int(0.08*s.sr)) || v.age > int(14.0*s.sr) {
				v.active = false
				v.lastL, v.lastR = 0, 0
			}
		}
	}

	// Add click-free voice-steal exponential tail.
	if math.Abs(s.tailL)+math.Abs(s.tailR) > 1e-7 {
		dryL += s.tailL
		dryR += s.tailR
		s.tailL = float64(s.tailL * s.tailDecay)
		s.tailR = float64(s.tailR * s.tailDecay)
	} else {
		s.tailL, s.tailR = 0, 0
	}

	// 4-mode resonant wood body / cabinet bank (slightly decorrelated L/R mics).
	diffL := dryL - s.bodyPrevIn2L
	s.bodyPrevIn2L = s.bodyPrevIn1L
	s.bodyPrevIn1L = dryL
	diffR := dryR - s.bodyPrevIn2R
	s.bodyPrevIn2R = s.bodyPrevIn1R
	s.bodyPrevIn1R = dryR

	var bodyOutL, bodyOutR float64
	for i := range 4 {
		bodyOutL += s.bodyL[i].process(diffL)
		bodyOutR += s.bodyR[i].process(diffR)
	}

	// Blend direct string/pickup with resonant wood body / cabinet scaled by Body.
	bodyScale := 0.20 + float64(1.60*s.bodySmooth)
	bMix := spec.bodyMix * bodyScale
	dMix := spec.dryMix * (1.12 - float64(0.24*s.bodySmooth))

	mixL := float64(dryL*dMix) + float64(bodyOutL*bMix)
	mixR := float64(dryR*dMix) + float64(bodyOutR*bMix)

	// Apply profile EQ, cabinet/pickup 2-pole lowpass, and subsonic body HPF.
	mixL = s.bodyHPL.process(s.cabLPL.process(s.eqL.process(mixL)))
	mixR = s.bodyHPR.process(s.cabLPR.process(s.eqR.process(mixR)))

	// Stereo width management:
	// - Bass profiles: keep sub-140 Hz strictly mono/phase-coherent by highpassing
	//   the side channel above 180 Hz (3rd-order rolloff) and keeping width subtle.
	// - Guitar profiles: musical stereo acoustic mic width with centered low body.
	mid := float64((mixL + mixR) * 0.5)
	side := float64((mixL - mixR) * 0.5)
	widthScale := float64(spec.stereoScale * s.widthSmooth)
	if isBass {
		sideHP := s.bassSideHP.process(side)
		s.bassSideLP1 += float64(s.bassSideAlp * (sideHP - s.bassSideLP1))
		sideClean := float64((sideHP - s.bassSideLP1) * widthScale)
		mixL = mid + sideClean
		mixR = mid - sideClean
	} else {
		// Add gentle mid/high-frequency acoustic mic decorrelation scaled by Width.
		const apC = 0.84
		apY := float64(apC*mid) + s.micAllpassX1 - float64(apC*s.micAllpassZ1)
		s.micAllpassX1 = mid
		s.micAllpassZ1 = apY
		micAir := s.micSideHP.process(apY - mid)
		sideW := float64((side + float64(0.55*micAir)) * widthScale)
		mixL = mid + sideW
		mixR = mid - sideW
	}

	// Calibrated output trim + transparent soft-knee headroom limiter (chord peaks < 0.98).
	trimL := float64(mixL * spec.outputTrim)
	trimR := float64(mixR * spec.outputTrim)
	limL := float64(s.outNorm * fastmath.Tanh(trimL/s.outNorm))
	limR := float64(s.outNorm * fastmath.Tanh(trimR/s.outNorm))

	// 15 Hz DC blocker.
	dcL := (limL - s.dcInL) + float64(s.dcPole*s.dcOutL)
	dcR := (limR - s.dcInR) + float64(s.dcPole*s.dcOutR)
	s.dcInL, s.dcInR = limL, limR
	s.dcOutL, s.dcOutR = dcL, dcR

	s.frames++
	if s.frames%subnormal.SweepFrames == 0 {
		s.flushSubnormals()
	}

	return subnormal.Flush(float32(dcL)), subnormal.Flush(float32(dcR))
}

func (s *Synth) flushSubnormals() {
	s.toneSmooth = subnormal.Flush64(s.toneSmooth)
	s.bodySmooth = subnormal.Flush64(s.bodySmooth)
	s.pluckSmooth = subnormal.Flush64(s.pluckSmooth)
	s.dampSmooth = subnormal.Flush64(s.dampSmooth)
	s.fretSmooth = subnormal.Flush64(s.fretSmooth)
	s.widthSmooth = subnormal.Flush64(s.widthSmooth)
	s.bendSmooth = subnormal.Flush64(s.bendSmooth)
	s.tailL = subnormal.Flush64(s.tailL)
	s.tailR = subnormal.Flush64(s.tailR)

	for i := range 4 {
		s.bodyL[i].flush()
		s.bodyR[i].flush()
	}
	s.bodyPrevIn1L = subnormal.Flush64(s.bodyPrevIn1L)
	s.bodyPrevIn2L = subnormal.Flush64(s.bodyPrevIn2L)
	s.bodyPrevIn1R = subnormal.Flush64(s.bodyPrevIn1R)
	s.bodyPrevIn2R = subnormal.Flush64(s.bodyPrevIn2R)

	s.eqL.flush()
	s.eqR.flush()
	s.cabLPL.flush()
	s.cabLPR.flush()
	s.bodyHPL.flush()
	s.bodyHPR.flush()
	s.bassSideHP.flush()
	s.bassSideLP1 = subnormal.Flush64(s.bassSideLP1)
	s.micAllpassZ1 = subnormal.Flush64(s.micAllpassZ1)
	s.micAllpassX1 = subnormal.Flush64(s.micAllpassX1)
	s.micSideHP.flush()
	s.dcInL = subnormal.Flush64(s.dcInL)
	s.dcInR = subnormal.Flush64(s.dcInR)
	s.dcOutL = subnormal.Flush64(s.dcOutL)
	s.dcOutR = subnormal.Flush64(s.dcOutR)

	for i := range s.voices {
		v := &s.voices[i]
		if !v.active {
			continue
		}
		v.loopLP = subnormal.Flush64(v.loopLP)
		v.apX1 = subnormal.Flush64(v.apX1)
		v.apY1 = subnormal.Flush64(v.apY1)
		v.excLP1 = subnormal.Flush64(v.excLP1)
		v.excLP2 = subnormal.Flush64(v.excLP2)
		v.excPrev = subnormal.Flush64(v.excPrev)
		v.clickEnv = subnormal.Flush64(v.clickEnv)
		v.clickHP = subnormal.Flush64(v.clickHP)
		v.clickLP = subnormal.Flush64(v.clickLP)
		v.slideEnv = subnormal.Flush64(v.slideEnv)
		v.slideHP = subnormal.Flush64(v.slideHP)
		v.slideLP = subnormal.Flush64(v.slideLP)
		v.thumpQ = subnormal.Flush64(v.thumpQ)
		v.thumpP = subnormal.Flush64(v.thumpP)
		v.envPeak = subnormal.Flush64(v.envPeak)
		v.lastL = subnormal.Flush64(v.lastL)
		v.lastR = subnormal.Flush64(v.lastR)
		// Sweep delay slots written since the previous flush.
		for k := range subnormal.SweepFrames {
			idx := (v.pos - 1 - k) & delayMask
			v.buf[idx] = subnormal.Flush(v.buf[idx])
		}
	}
}
