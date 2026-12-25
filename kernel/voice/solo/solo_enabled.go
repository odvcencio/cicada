//go:build !tinygo

// Package solo implements Cicada's native-only Expressive Solo Strings and
// World Plucked/Bowed Instruments synthesis engine.
//
// Bowed solo models (violin, cello, erhu) combine strictly bandlimited
// Helmholtz bow-string harmonic synthesis, rosin bow-bite articulation,
// delayed lyrical vibrato, singing portamento legato, dynamic bow-pressure
// swells, and multi-mode Cremonese wood or python-skin body resonators.
//
// World plucked models (mandolin, koto, oud, sitar) share the same Synth API
// over phase-compensated fractional-delay waveguides with cubic Lagrange
// interpolation, double-course paired detune, bandlimited pitch-tapered jawari
// bridge shimmer, paulownia/pear/gourd/teardrop cavity resonators, and smooth
// meend/fretless pitch glides.
//
// Every audio path is 100% cross-architecture deterministic (exact detmath,
// fastmath, and subnormal flushing; zero fusable multiply-adds; zero heap
// allocations after construction).
package solo

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

const (
	// Enabled reports whether the native studio solo/world engine is compiled in.
	Enabled = true
	// MaxVoices is the maximum number of simultaneous polyphonic voices.
	MaxVoices = 8

	bowMaxHarmonics = 48
	bodyModeCount   = 5
	controlInterval = 16
	waveTableSize   = 2048
	roomDelaySize   = 128
	roomDelayMask   = roomDelaySize - 1

	worldDelaySize = 4096
	worldDelayMask = worldDelaySize - 1

	defaultPressure = 0.50
	minSampleRate   = 8000
	maxSampleRate   = 192000
	twoPi64         = 2 * math.Pi
)

type validationError string

func (e validationError) Error() string { return string(e) }

// Model selects the expressive solo bowed or world plucked instrument model.
type Model uint8

const (
	ModelViolin Model = iota
	ModelCello
	ModelErhu
	ModelMandolin
	ModelKoto
	ModelOud
	ModelSitar
	ModelCount
)

// ModelNames lists valid solo/world instrument model names in enum order.
var ModelNames = [ModelCount]string{
	"violin",
	"cello",
	"erhu",
	"mandolin",
	"koto",
	"oud",
	"sitar",
}

// ParseModel parses a solo/world instrument model name.
func ParseModel(name string) (Model, bool) {
	for i, candidate := range ModelNames {
		if candidate == name {
			return Model(i), true
		}
	}
	return 0, false
}

// String returns the canonical model name, or "unknown" if out of range.
func (m Model) String() string {
	if m < ModelCount {
		return ModelNames[m]
	}
	return "unknown"
}

func (m Model) isBowed() bool {
	return m <= ModelErhu
}

// Params configures the native solo strings and world instruments engine.
type Params struct {
	Model      Model   `json:",omitempty"`
	Tone       float64 `json:",omitempty"` // 0..1 bow brilliance / pluck brightness
	Body       float64 `json:",omitempty"` // 0..1 acoustic wooden/gourd/snakeskin body resonance
	Vibrato    float64 `json:",omitempty"` // 0..1 delayed human vibrato depth
	Expression float64 `json:",omitempty"` // 0..1 bow bite/rosin or jawari/pick articulation strength
	Width      float64 `json:",omitempty"` // 0..1 intimate stereo chamber mic/room air
	PitchBend  float64 `json:",omitempty"` // -24..24 semitones, additive with played bend
	GlideMs    float64 `json:",omitempty"` // 0..400 ms smooth legato/meend/portamento slide time
}

// DefaultParams returns the default solo/world synthesizer parameters.
func DefaultParams() Params {
	return Params{
		Model:      ModelViolin,
		Tone:       0.55,
		Body:       0.55,
		Vibrato:    0.45,
		Expression: 0.5,
		Width:      0.35,
		GlideMs:    35,
	}
}

// Validate checks bounds and finiteness for all solo/world parameters.
func (p Params) Validate() error {
	if p.Model >= ModelCount {
		return validationError("solo model is invalid")
	}
	for _, x := range [...]float64{p.Tone, p.Body, p.Vibrato, p.Expression, p.Width} {
		if math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x > 1 {
			return validationError("solo parameter must be finite and between 0 and 1")
		}
	}
	if !(p.PitchBend >= -24 && p.PitchBend <= 24) {
		return validationError("solo pitch_bend must be between -24 and 24 semitones")
	}
	if math.IsNaN(p.GlideMs) || math.IsInf(p.GlideMs, 0) || p.GlideMs < 0 || p.GlideMs > 400 {
		return validationError("solo glide_ms must be finite and between 0 and 400")
	}
	return nil
}

// Deterministic 2048-point sine lookup table (~-118 dB linear-interpolation purity).
var sinTable [waveTableSize + 1]float64

func init() {
	for i := range waveTableSize {
		ang := twoPi64 * float64(i) / float64(waveTableSize)
		sinTable[i] = detmath.Sin(ang)
	}
	sinTable[waveTableSize] = sinTable[0]
}

func sinLookup(phase float64) float64 {
	pos := float64(phase * float64(waveTableSize))
	idx := int(pos)
	frac := pos - float64(idx)
	idx &= waveTableSize - 1
	a := sinTable[idx]
	b := sinTable[idx+1]
	return a + float64(frac*(b-a))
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

func clampRange(x, lo, hi float64) float64 {
	if x < lo {
		return lo
	}
	if x > hi {
		return hi
	}
	return x
}

func onePoleAlpha64(freqHz, sampleRate float64) float64 {
	if freqHz <= 0 || sampleRate <= 0 {
		return 0
	}
	u := freqHz / sampleRate
	if u > 0.45 {
		u = 0.45
	}
	return 1.0 - detmath.Exp(-twoPi64*u)
}

func timeConstAlpha64(tauSec, sampleRate float64) float64 {
	if tauSec <= 1e-6 || sampleRate <= 0 {
		return 1.0
	}
	return 1.0 - detmath.Exp(-1.0/(tauSec*sampleRate))
}

func xorshiftNoise(state *uint32) float64 {
	x := *state
	if x == 0 {
		x = 0x6d2b79f5
	}
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	*state = x
	return float64(float64(int32(x)) * (1.0 / 2147483648.0))
}

// softCeiling is strictly linear inside [-0.80, +0.80] (zero solo harmonic
// distortion or aliasing) and smoothly limits polyphonic chord peaks below 0.94 (< 0.96).
func softCeiling(x float64) float64 {
	const knee = 0.80
	const headroom = 0.14
	const invHeadroom = 1.0 / headroom
	if x > knee {
		return knee + float64(headroom*fastmath.Tanh(float64((x-knee)*invHeadroom)))
	}
	if x < -knee {
		return -knee + float64(headroom*fastmath.Tanh(float64((x+knee)*invHeadroom)))
	}
	return x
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
	fc = clampRange(fc, 20.0, 0.44*fs)
	if q < 0.25 {
		q = 0.25
	}
	w0 := twoPi64 * fc / fs
	sinW, cosW := detmath.Sincos(w0)
	alpha := sinW / float64(2.0*q)
	invA0 := 1.0 / (1.0 + alpha)
	oneMinusCos := 1.0 - cosW
	b.b0 = oneMinusCos * 0.5 * invA0
	b.b1 = oneMinusCos * invA0
	b.b2 = b.b0
	b.a1 = -2.0 * cosW * invA0
	b.a2 = (1.0 - alpha) * invA0
}

func (b *biquad) setHighpass(fc, q, fs float64) {
	fc = clampRange(fc, 10.0, 0.44*fs)
	if q < 0.25 {
		q = 0.25
	}
	w0 := twoPi64 * fc / fs
	sinW, cosW := detmath.Sincos(w0)
	alpha := sinW / float64(2.0*q)
	invA0 := 1.0 / (1.0 + alpha)
	onePlusCos := 1.0 + cosW
	b.b0 = onePlusCos * 0.5 * invA0
	b.b1 = -onePlusCos * invA0
	b.b2 = b.b0
	b.a1 = -2.0 * cosW * invA0
	b.a2 = (1.0 - alpha) * invA0
}

// formantBandpass is a peak-normalized 2-pole resonator with zeros at z = +-1.
type formantBandpass struct {
	b0, a1, a2 float64
	x1, x2     float64
	y1, y2     float64
}

func (f *formantBandpass) set(fcHz, bwHz, sampleRate float64) {
	fcHz = clampRange(fcHz, 55.0, 0.43*sampleRate)
	bwHz = clampRange(bwHz, 24.0, 0.35*sampleRate)
	r := detmath.Exp(-math.Pi * bwHz / sampleRate)
	w := twoPi64 * fcHz / sampleRate
	sinW, cosW := detmath.Sincos(w)
	oneMinusR := 1.0 - r
	denom := float64(2.0 * sinW)
	if denom < 1e-6 {
		denom = 1e-6
	}
	rad := float64(oneMinusR*oneMinusR) + float64(float64(4.0*r)*float64(sinW*sinW))
	f.b0 = oneMinusR * math.Sqrt(rad) / denom
	f.a1 = float64(2.0 * r * cosW)
	f.a2 = -float64(r * r)
}

func (f *formantBandpass) next(x float64) float64 {
	y := float64(f.b0*(x-f.x2)) + float64(f.a1*f.y1) + float64(f.a2*f.y2)
	f.x2 = f.x1
	f.x1 = x
	f.y2 = f.y1
	f.y1 = y
	return y
}

func (f *formantBandpass) reset() {
	f.x1, f.x2, f.y1, f.y2 = 0, 0, 0, 0
}

func (f *formantBandpass) flush() {
	f.x1 = subnormal.Flush64(f.x1)
	f.x2 = subnormal.Flush64(f.x2)
	f.y1 = subnormal.Flush64(f.y1)
	f.y2 = subnormal.Flush64(f.y2)
}

// bodyMode is a peak-normalized 2-pole acoustic chamber mode (zeros at DC and Nyquist).
type bodyMode struct {
	b1    float64
	b2    float64
	scale float64
	y1    float64
	y2    float64
}

func (m *bodyMode) configure(freqHz, q, peakGain, fs float64) {
	freqHz = clampRange(freqHz, 28.0, 0.43*fs)
	if q < 0.7 {
		q = 0.7
	}
	r := detmath.Exp(-math.Pi * freqHz / float64(q*fs))
	if r > 0.9990 {
		r = 0.9990
	}
	w := twoPi64 * freqHz / fs
	sinW, cosW := detmath.Sincos(w)
	cos2W := detmath.Cos(2.0 * w)
	m.b1 = float64(2.0 * r * cosW)
	m.b2 = -float64(r * r)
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

// dcBlocker15 is a deterministic 15 Hz DC blocker for stereo output.
type dcBlocker15 struct {
	r    float64
	inL  float64
	inR  float64
	outL float64
	outR float64
}

func newDCBlocker15(sampleRate float64) dcBlocker15 {
	return dcBlocker15{r: detmath.Exp(-twoPi64 * 15.0 / sampleRate)}
}

func (d *dcBlocker15) process(l, r float64) (float64, float64) {
	yL := (l - d.inL) + float64(d.r*d.outL)
	yR := (r - d.inR) + float64(d.r*d.outR)
	d.inL, d.inR = l, r
	d.outL, d.outR = yL, yR
	return yL, yR
}

func (d *dcBlocker15) reset() {
	d.inL, d.inR, d.outL, d.outR = 0, 0, 0, 0
}

func (d *dcBlocker15) flush() {
	d.inL = subnormal.Flush64(d.inL)
	d.inR = subnormal.Flush64(d.inR)
	d.outL = subnormal.Flush64(d.outL)
	d.outR = subnormal.Flush64(d.outR)
}

// bodyProfile defines the shared stereo acoustic chamber, output tone polish,
// and level calibration for every instrument model.
type bodyProfile struct {
	modesHz     [bodyModeCount]float64
	modesQ      [bodyModeCount]float64
	modesGain   [bodyModeCount]float64
	directMix   float64
	bodyMix     float64
	hpHz        float64
	outLPBaseHz float64
	stereoScale float64
	outTrim     float64
}

var bodyProfiles = [ModelCount]bodyProfile{
	ModelViolin: {
		// Authentic Cremonese A0 (~278 Hz), B1- (~465 Hz), B1+ (~538 Hz),
		// Stradivarius bridge hill (~2550 Hz), and upper spruce air (~4200 Hz).
		modesHz:     [bodyModeCount]float64{278, 465, 538, 2550, 4200},
		modesQ:      [bodyModeCount]float64{5.2, 5.4, 5.2, 2.8, 2.4},
		modesGain:   [bodyModeCount]float64{0.62, 0.54, 0.56, 0.92, 0.34},
		directMix:   0.62,
		bodyMix:     0.58,
		hpHz:        115,
		outLPBaseHz: 8800,
		stereoScale: 0.78,
		outTrim:     0.295,
	},
	ModelCello: {
		// Deep emotional cello chesty warmth: A0 (~108 Hz), B1 (~218 Hz),
		// mid-wood warmth (~475 Hz), vocal bridge hill (~1420 Hz), soft upper sheen (~2750 Hz).
		modesHz:     [bodyModeCount]float64{108, 218, 475, 1420, 2750},
		modesQ:      [bodyModeCount]float64{4.8, 4.6, 3.8, 2.6, 2.2},
		modesGain:   [bodyModeCount]float64{0.88, 0.78, 0.62, 0.44, 0.16},
		directMix:   0.56,
		bodyMix:     0.68,
		hpHz:        44,
		outLPBaseHz: 4900,
		stereoScale: 0.72,
		outTrim:     0.320,
	},
	ModelErhu: {
		// Iconic Chinese two-string spike fiddle: compact wooden tube (~430 Hz) +
		// strong distinctive python-snakeskin vocal formants at ~850 Hz & ~2200 Hz.
		modesHz:     [bodyModeCount]float64{310, 430, 850, 2200, 3850},
		modesQ:      [bodyModeCount]float64{3.2, 4.2, 5.6, 5.2, 3.2},
		modesGain:   [bodyModeCount]float64{0.18, 0.34, 1.48, 1.24, 0.32},
		directMix:   0.18,
		bodyMix:     0.98,
		hpHz:        165,
		outLPBaseHz: 8200,
		stereoScale: 0.74,
		outTrim:     0.290,
	},
	ModelMandolin: {
		// Compact tear-drop spruce/maple acoustic mandolin chamber.
		modesHz:     [bodyModeCount]float64{315, 560, 940, 2150, 4100},
		modesQ:      [bodyModeCount]float64{5.2, 5.0, 4.2, 3.2, 2.6},
		modesGain:   [bodyModeCount]float64{0.78, 0.84, 0.58, 0.72, 0.42},
		directMix:   0.58,
		bodyMix:     0.66,
		hpHz:        135,
		outLPBaseHz: 9600,
		stereoScale: 0.92,
		outTrim:     1.650,
	},
	ModelKoto: {
		// 13-string Japanese concert zither hollow paulownia (kiri) box resonances.
		modesHz:     [bodyModeCount]float64{185, 370, 740, 1850, 3700},
		modesQ:      [bodyModeCount]float64{5.6, 5.8, 4.8, 3.4, 2.8},
		modesGain:   [bodyModeCount]float64{0.82, 0.92, 0.72, 0.56, 0.34},
		directMix:   0.56,
		bodyMix:     0.72,
		hpHz:        72,
		outLPBaseHz: 9200,
		stereoScale: 0.88,
		outTrim:     0.980,
	},
	ModelOud: {
		// Velvety Middle-Eastern pear-body fretless lute wood cavity resonances.
		modesHz:     [bodyModeCount]float64{118, 245, 510, 1120, 2350},
		modesQ:      [bodyModeCount]float64{5.4, 5.2, 4.4, 3.2, 2.5},
		modesGain:   [bodyModeCount]float64{0.96, 1.02, 0.74, 0.40, 0.16},
		directMix:   0.46,
		bodyMix:     0.82,
		hpHz:        48,
		outLPBaseHz: 4200,
		stereoScale: 0.80,
		outTrim:     0.740,
	},
	ModelSitar: {
		// Hollow calabash gourd (tumba) warmth + resonant teak/jawari bridge shimmer.
		modesHz:     [bodyModeCount]float64{145, 310, 920, 2050, 3550},
		modesQ:      [bodyModeCount]float64{5.2, 4.8, 4.2, 4.6, 3.8},
		modesGain:   [bodyModeCount]float64{0.80, 0.72, 0.64, 0.94, 0.68},
		directMix:   0.50,
		bodyMix:     0.78,
		hpHz:        62,
		outLPBaseHz: 9800,
		stereoScale: 0.86,
		outTrim:     0.960,
	},
}

// bowModelProfile holds bowed-string synthesis parameters for violin, cello, and erhu.
type bowModelProfile struct {
	attackSec    float64
	releaseSec   float64
	vibRateHz    float64
	vibDelaySec  float64
	vibRampSec   float64
	vibMaxCents  float64
	vibTremDepth float64
	bowBetaNom   float64 // nominal bow-bridge distance fraction
	bowBetaSpan  float64 // how far beta moves toward bridge with effort/tone
	kCutBase     float64
	kCutSpan     float64
	rollPow      float64
	fundWeight   float64
	h2Boost      float64
	biteDecayS   float64
	biteGain     float64
	biteFreqHz   float64
	biteBWHz     float64
	rosinGain    float64
	rosinFreqHz  float64
	rosinBWHz    float64
	scoopCents   float64
	scoopDecayS  float64
	satDrive     float64 // gentle pitch-tapered low-register Helmholtz warmth
}

var bowProfiles = [3]bowModelProfile{
	ModelViolin: {
		attackSec: 0.052, releaseSec: 0.145,
		vibRateHz: 5.75, vibDelaySec: 0.165, vibRampSec: 0.250,
		vibMaxCents: 26.0, vibTremDepth: 0.075,
		bowBetaNom: 0.112, bowBetaSpan: 0.036,
		kCutBase: 1.65, kCutSpan: 9.2, rollPow: 1.65,
		fundWeight: 0.96, h2Boost: 0.20,
		biteDecayS: 0.032, biteGain: 0.78, biteFreqHz: 2650, biteBWHz: 1250,
		rosinGain: 0.0024, rosinFreqHz: 3200, rosinBWHz: 1800,
		scoopCents: -5.5, scoopDecayS: 0.013,
		satDrive: 0.16,
	},
	ModelCello: {
		attackSec: 0.078, releaseSec: 0.195,
		vibRateHz: 5.15, vibDelaySec: 0.185, vibRampSec: 0.285,
		vibMaxCents: 28.0, vibTremDepth: 0.068,
		bowBetaNom: 0.136, bowBetaSpan: 0.034,
		kCutBase: 1.35, kCutSpan: 5.8, rollPow: 1.90,
		fundWeight: 1.08, h2Boost: 0.24,
		biteDecayS: 0.042, biteGain: 0.64, biteFreqHz: 1450, biteBWHz: 740,
		rosinGain: 0.0020, rosinFreqHz: 1850, rosinBWHz: 1100,
		scoopCents: -4.5, scoopDecayS: 0.016,
		satDrive: 0.24,
	},
	ModelErhu: {
		attackSec: 0.044, releaseSec: 0.125,
		vibRateHz: 5.95, vibDelaySec: 0.130, vibRampSec: 0.230,
		vibMaxCents: 32.0, vibTremDepth: 0.088,
		bowBetaNom: 0.118, bowBetaSpan: 0.028,
		kCutBase: 2.2, kCutSpan: 7.8, rollPow: 1.52,
		fundWeight: 0.72, h2Boost: 0.32,
		biteDecayS: 0.028, biteGain: 0.68, biteFreqHz: 2150, biteBWHz: 1050,
		rosinGain: 0.0022, rosinFreqHz: 2650, rosinBWHz: 1500,
		scoopCents: -13.0, scoopDecayS: 0.016,
		satDrive: 0.14,
	},
}

// Voice seating keeps solo voice 0 dead-center and fans polyphonic chords subtly.
var voicePanTable = [MaxVoices]float64{0.0, +0.24, -0.24, +0.42, -0.42, +0.56, -0.56, +0.16}

type bowedVoiceState struct {
	env          float64
	biteEnv      float64
	scoopCents   float64
	phase        float64
	driftPhase   float64
	driftTarget  float64
	driftVal     float64
	velAmp       float64
	velAmpTarget float64
	maxHarm      int
	harmGain     [bowMaxHarmonics + 1]float64
	harmStep     [bowMaxHarmonics + 1]float64
	biteBP       formantBandpass
	rosinBP      formantBandpass
	asymDCIn     float64
	asymDCOut    float64
}

type worldVoiceState struct {
	freq       float64
	period     float64
	dualCourse bool

	// Primary string waveguide (and paired course B for mandolin/oud).
	strA       [worldDelaySize]float32
	strB       [worldDelaySize]float32
	pos        int
	delayLenA  float64
	delayStepA float64
	delayLenB  float64
	delayStepB float64

	loopPole float64
	loopGain float64
	loopLPA  float64
	loopLPB  float64
	stiffC   float64
	apX1A    float64
	apY1A    float64
	apX1B    float64
	apY1B    float64

	// Contact pluck excitation state.
	excTotal    int
	excPos      int
	excAmp      float64
	excNoiseMix float64
	excLPAlpha  float64
	excLP1      float64
	excLP2      float64
	excPrev     float64
	cueRng      uint32

	// Tactile pick/plectrum click and woody body thump cues.
	clickEnv   float64
	clickDecay float64
	clickHP    float64
	clickLP    float64
	clickHPAlp float64
	clickLPAlp float64

	thumpQ float64
	thumpP float64
	thumpC float64
	thumpS float64
	thumpR float64

	// Strictly bandlimited 4th-order-filtered sitar jawari bridge shimmer.
	jawariLP1   biquad
	jawariLP2   biquad
	jawariBP1   formantBandpass
	jawariBP2   formantBandpass
	jawariDCIn  float64
	jawariDCOut float64
	jawariEnv   float64

	envPeak float64
	relAge  int
}

type voice struct {
	active  bool
	held    bool
	bowed   bool
	model   Model
	note    int
	age     uint64
	order   uint64
	velNorm float64
	accent  bool

	currentMidi float64
	targetMidi  float64
	glideAlpha  float64
	vibPhase    float64
	vibTime     float64
	tickRem     int

	panL       float64
	panR       float64
	panTargetL float64
	panTargetR float64
	lastL      float64
	lastR      float64
	rng        uint32

	bow   bowedVoiceState
	world worldVoiceState
}

func (v *voice) clearScalarState() {
	v.active = false
	v.held = false
	v.bowed = false
	v.model = 0
	v.note = 0
	v.age = 0
	v.order = 0
	v.velNorm = 0
	v.accent = false
	v.currentMidi = 0
	v.targetMidi = 0
	v.glideAlpha = 1
	v.vibPhase = 0
	v.vibTime = 0
	v.tickRem = 0
	v.panL, v.panR = 0, 0
	v.panTargetL, v.panTargetR = 0, 0
	v.lastL, v.lastR = 0, 0
	v.rng = 0

	v.bow = bowedVoiceState{}
	v.world.clearNonBufferState()
}

func (v *voice) clearAll() {
	v.clearScalarState()
	clear(v.world.strA[:])
	clear(v.world.strB[:])
}

// Synth is Cicada's native Expressive Solo Strings and World Plucked/Bowed
// Instruments synthesizer. All voice buffers live inline for zero heap
// allocations on audio rendering and control methods.
type Synth struct {
	sampleRate float64
	seed       uint32
	params     Params

	// Smoothed continuous controls (~12 ms one-pole for click-free automation).
	paramAlpha  float64
	pressAlpha  float64
	bendAlpha   float64
	toneSmooth  float64
	bodySmooth  float64
	vibSmooth   float64
	exprSmooth  float64
	widthSmooth float64
	pressTarget float64
	pressSmooth float64
	bendTarget  float64
	bendSmooth  float64

	// Bowed envelope & dynamics coefficients.
	glideAlpha   float64
	attackAlpha  float64
	releaseAlpha float64
	biteDecay    float64
	scoopDecay   float64
	asymDCR      float64

	// Stereo resonant acoustic chamber (5-mode wood/gourd/snakeskin resonator bank).
	bodyL      [bodyModeCount]bodyMode
	bodyR      [bodyModeCount]bodyMode
	bodyPrev1L float64
	bodyPrev2L float64
	bodyPrev1R float64
	bodyPrev2R float64
	bodyHPL    biquad
	bodyHPR    biquad
	outLPAlpha float64
	outLPL     float64
	outLPR     float64

	// Subtle intimate chamber mic stereo air diffuser (strictly mono at Width=0).
	sideHPAlpha   float64
	sideHPPrev    float64
	sideHPOut     float64
	roomBuf       [roomDelaySize]float64
	roomIdx       int
	roomDelaySamp int
	roomActive    bool

	// Click-free voice stealing tail.
	tailL     float64
	tailR     float64
	tailDecay float64

	dc      dcBlocker15
	voices  [MaxVoices]voice
	noteSeq uint64
	frames  uint64
	rng     uint32
}

// New constructs a deterministic native solo strings and world instruments synthesizer.
func New(sampleRate int, seed uint32, p Params) (*Synth, error) {
	if sampleRate < minSampleRate || sampleRate > maxSampleRate {
		return nil, validationError("solo sample rate must be between 8000 and 192000")
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	fs := float64(sampleRate)
	delaySamp := int(0.00085 * fs)
	if delaySamp < 8 {
		delaySamp = 8
	} else if delaySamp >= roomDelaySize-1 {
		delaySamp = roomDelaySize - 2
	}
	s := &Synth{
		sampleRate:    fs,
		seed:          seed,
		params:        p,
		paramAlpha:    timeConstAlpha64(0.012, fs),
		pressAlpha:    timeConstAlpha64(0.014, fs),
		bendAlpha:     timeConstAlpha64(0.006, fs),
		asymDCR:       detmath.Exp(-twoPi64 * 25.0 / fs),
		sideHPAlpha:   detmath.Exp(-twoPi64 * 280.0 / fs),
		roomDelaySamp: delaySamp,
		tailDecay:     detmath.Exp(-1.0 / (0.006 * fs)),
		dc:            newDCBlocker15(fs),
	}
	s.Reset()
	return s, nil
}

// SetParams validates and smoothly updates the synthesizer parameters.
func (s *Synth) SetParams(p Params) error {
	if err := p.Validate(); err != nil {
		return err
	}
	glideChanged := p.GlideMs != s.params.GlideMs
	modelChanged := p.Model != s.params.Model
	s.params = p
	s.applyDerivedParams(modelChanged)
	for i := range s.voices {
		v := &s.voices[i]
		if v.active {
			if glideChanged {
				v.glideAlpha = s.effectiveSlideAlpha()
			}
			s.configureVoicePan(v, i, false)
			v.tickRem = 0
		}
	}
	return nil
}

func (s *Synth) applyDerivedParams(reconfigBody bool) {
	fs := s.sampleRate
	if s.params.GlideMs <= 0.1 {
		s.glideAlpha = 1.0
	} else {
		// Smooth exponential glide reaching ~98% in GlideMs.
		s.glideAlpha = timeConstAlpha64(s.params.GlideMs*0.001*0.25, fs)
	}
	if s.params.Model.isBowed() {
		bp := &bowProfiles[s.params.Model]
		s.attackAlpha = timeConstAlpha64(bp.attackSec*0.42, fs)
		s.releaseAlpha = timeConstAlpha64(bp.releaseSec*0.36, fs)
		s.biteDecay = detmath.Exp(-1.0 / (bp.biteDecayS * fs))
		s.scoopDecay = detmath.Exp(-1.0 / (bp.scoopDecayS * fs))
	}
	if reconfigBody {
		s.configureBody(s.params.Model)
	}
	s.updateOutLPAlpha()
}

func (s *Synth) configureBody(m Model) {
	bp := &bodyProfiles[m]
	lTilt := [bodyModeCount]float64{1.04, 1.03, 0.97, 0.95, 0.93}
	rTilt := [bodyModeCount]float64{0.96, 0.97, 1.03, 1.05, 1.07}
	for i := range bodyModeCount {
		fL := bp.modesHz[i]
		fR := float64(fL * 1.028)
		s.bodyL[i].configure(fL, bp.modesQ[i], float64(bp.modesGain[i]*lTilt[i]), s.sampleRate)
		s.bodyR[i].configure(fR, bp.modesQ[i], float64(bp.modesGain[i]*rTilt[i]), s.sampleRate)
	}
	s.bodyHPL.setHighpass(bp.hpHz, 0.70710678, s.sampleRate)
	s.bodyHPR.setHighpass(bp.hpHz, 0.70710678, s.sampleRate)
}

func (s *Synth) updateOutLPAlpha() {
	bp := &bodyProfiles[s.params.Model]
	pressTilt := 0.0
	if s.params.Model.isBowed() {
		pressTilt = float64(1.35 * (s.pressSmooth - 0.5))
	}
	dynCut := bp.outLPBaseHz * detmath.Exp2(float64(1.35*(s.toneSmooth-0.55))+pressTilt)
	dynCut = clampRange(dynCut, 950.0, 0.43*s.sampleRate)
	s.outLPAlpha = onePoleAlpha64(dynCut, s.sampleRate)
}

// Reset clears all active voices, delay lines, filters, and performance state
// deterministically while preserving sample rate, seed, and Params.
func (s *Synth) Reset() {
	rng := s.seed
	if rng == 0 {
		rng = 0x85ebca6b
	}
	s.rng = rng
	s.toneSmooth = s.params.Tone
	s.bodySmooth = s.params.Body
	s.vibSmooth = s.params.Vibrato
	s.exprSmooth = s.params.Expression
	s.widthSmooth = s.params.Width
	s.pressTarget = defaultPressure
	s.pressSmooth = defaultPressure
	s.bendTarget = 0
	s.bendSmooth = float64(100 * s.params.PitchBend)

	for i := range bodyModeCount {
		s.bodyL[i].reset()
		s.bodyR[i].reset()
	}
	s.bodyPrev1L, s.bodyPrev2L = 0, 0
	s.bodyPrev1R, s.bodyPrev2R = 0, 0
	s.bodyHPL.reset()
	s.bodyHPR.reset()
	s.outLPL, s.outLPR = 0, 0
	s.sideHPPrev, s.sideHPOut = 0, 0
	clear(s.roomBuf[:])
	s.roomIdx = 0
	s.roomActive = false
	s.tailL, s.tailR = 0, 0
	s.dc.reset()
	s.noteSeq = 0
	s.frames = 0

	for i := range s.voices {
		s.voices[i].clearAll()
	}
	s.applyDerivedParams(true)
}

// SetPressure sets expressive bow pressure / sustain expression in [0, 1].
func (s *Synth) SetPressure(p float64) {
	if math.IsNaN(p) || math.IsInf(p, 0) {
		return
	}
	s.pressTarget = clamp01(p)
}

// SetPitchBend sets global pitch bend in cents, clamped to [-2400, 2400].
func (s *Synth) SetPitchBend(cents float64) {
	if math.IsNaN(cents) || math.IsInf(cents, 0) {
		return
	}
	s.bendTarget = clampRange(cents, -2400.0, 2400.0)
}

// AllNotesOff smoothly releases every held voice.
func (s *Synth) AllNotesOff() {
	for i := range s.voices {
		v := &s.voices[i]
		if v.active && v.held {
			v.held = false
			if !v.bowed {
				s.releaseWorldVoice(v)
			}
		}
	}
}

// NoteOff smoothly releases held voices matching midiNote, or all voices when midiNote < 0.
func (s *Synth) NoteOff(midiNote int) {
	if midiNote < 0 {
		s.AllNotesOff()
		return
	}
	for i := range s.voices {
		v := &s.voices[i]
		if v.active && v.held && v.note == midiNote {
			v.held = false
			if !v.bowed {
				s.releaseWorldVoice(v)
			}
		}
	}
}

// NoteOn triggers a solo bowed or world plucked voice, or glides an active voice when slide is true.
func (s *Synth) NoteOn(midiNote int, vel uint8, slide, accent bool) {
	if vel == 0 {
		s.NoteOff(midiNote)
		return
	}
	if midiNote < 16 {
		midiNote = 16
	} else if midiNote > 108 {
		midiNote = 108
	}
	if vel > 127 {
		vel = 127
	}
	velNorm := float64(vel) / 127.0
	s.noteSeq++

	wantBowed := s.params.Model.isBowed()

	// Smooth legato portamento / meend slide on slide=true when an active voice of the same family exists.
	if slide {
		bestIdx := s.findSlideVoice(wantBowed)
		if bestIdx >= 0 {
			v := &s.voices[bestIdx]
			v.note = midiNote
			v.targetMidi = float64(midiNote)
			v.velNorm = velNorm
			v.accent = accent
			v.held = true
			v.order = s.noteSeq
			v.glideAlpha = s.effectiveSlideAlpha()
			v.tickRem = 0
			if v.bowed {
				v.bow.velAmpTarget = bowVelAmp(velNorm, accent)
				// Subtle legato bow-change texture without hard scratch.
				v.bow.biteEnv = max(v.bow.biteEnv, float64(0.12*velNorm))
			} else {
				s.slideWorldVoice(v, velNorm, accent)
			}
			return
		}
	}

	idx := s.allocateVoice(midiNote)
	v := &s.voices[idx]

	retriggerBowed := wantBowed && v.active && v.bowed && v.model == s.params.Model && v.note == midiNote
	if v.active && !retriggerBowed {
		// Transfer current output sample into short exponential de-click tail.
		s.tailL += v.lastL
		s.tailR += v.lastR
		v.clearScalarState()
	}

	v.active = true
	v.held = true
	v.bowed = wantBowed
	v.model = s.params.Model
	v.note = midiNote
	v.age = 0
	v.order = s.noteSeq
	v.targetMidi = float64(midiNote)
	v.velNorm = velNorm
	v.accent = accent
	v.glideAlpha = s.glideAlpha

	if !retriggerBowed {
		v.currentMidi = float64(midiNote)
		v.vibTime = 0
		seed := s.rng ^ uint32(midiNote*1315423911) ^ uint32((idx+1)*2654435761) ^ uint32(s.noteSeq*2246822519)
		if seed == 0 {
			seed = 0x27d4eb2d ^ uint32(idx+1)
		}
		v.rng = seed
		_ = xorshiftNoise(&s.rng)
		v.vibPhase = 0.5 + float64(0.5*xorshiftNoise(&v.rng))
	}

	s.configureVoicePan(v, idx, !retriggerBowed)
	v.tickRem = 0

	if wantBowed {
		s.initBowedVoice(v, retriggerBowed)
	} else {
		s.initWorldVoice(v)
	}
}

func (s *Synth) effectiveSlideAlpha() float64 {
	glideMs := s.params.GlideMs
	if glideMs < 4.0 {
		glideMs = 4.0
	}
	return timeConstAlpha64(glideMs*0.001*0.28, s.sampleRate)
}

func (s *Synth) findSlideVoice(wantBowed bool) int {
	bestIdx := -1
	var bestOrder uint64
	for i := range s.voices {
		v := &s.voices[i]
		if v.active && v.held && v.bowed == wantBowed && v.order >= bestOrder {
			bestOrder = v.order
			bestIdx = i
		}
	}
	if bestIdx >= 0 {
		return bestIdx
	}
	for i := range s.voices {
		v := &s.voices[i]
		if v.active && v.bowed == wantBowed && v.order >= bestOrder {
			bestOrder = v.order
			bestIdx = i
		}
	}
	return bestIdx
}

func (s *Synth) allocateVoice(midiNote int) int {
	for i := range s.voices {
		if s.voices[i].active && s.voices[i].note == midiNote {
			return i
		}
	}
	for i := range s.voices {
		if !s.voices[i].active {
			return i
		}
	}
	// Prefer stealing oldest released voice, then oldest held voice.
	idx := 0
	for i := 1; i < MaxVoices; i++ {
		cand, best := &s.voices[i], &s.voices[idx]
		if (!cand.held && best.held) || (cand.held == best.held && cand.age > best.age) {
			idx = i
		}
	}
	return idx
}

func (s *Synth) configureVoicePan(v *voice, idx int, snap bool) {
	bp := &bodyProfiles[v.model]
	pan := float64(voicePanTable[idx] * s.params.Width * bp.stereoScale * 0.85)
	if pan == 0 {
		const invSqrt2 = 0.7071067811865476
		v.panTargetL = invSqrt2
		v.panTargetR = invSqrt2
	} else {
		angle := float64((pan + 1.0) * (math.Pi * 0.25))
		v.panTargetL = detmath.Cos(angle)
		v.panTargetR = detmath.Sin(angle)
	}
	if snap {
		v.panL = v.panTargetL
		v.panR = v.panTargetR
	}
}

func bowVelAmp(velNorm float64, accent bool) float64 {
	a := 0.28 + float64(0.74*detmath.Pow(velNorm, 1.15))
	if accent {
		a = float64(a * 1.14)
	}
	return a
}

func (s *Synth) initBowedVoice(v *voice, retrigger bool) {
	bp := &bowProfiles[v.model]
	v.bow.velAmpTarget = bowVelAmp(v.velNorm, v.accent)
	if !retrigger {
		v.bow.env = 0
		v.bow.phase = 0
		v.bow.velAmp = v.bow.velAmpTarget
		v.bow.asymDCIn, v.bow.asymDCOut = 0, 0
		v.bow.driftPhase = 0.5 + float64(0.5*xorshiftNoise(&v.rng))
		v.bow.driftVal = 0
		v.bow.driftTarget = xorshiftNoise(&v.rng)
		v.bow.biteBP.reset()
		v.bow.biteBP.set(bp.biteFreqHz, bp.biteBWHz, s.sampleRate)
		v.bow.rosinBP.reset()
		v.bow.rosinBP.set(bp.rosinFreqHz, bp.rosinBWHz, s.sampleRate)
	}
	bite := 0.32 + float64(0.68*v.velNorm)
	if v.accent {
		bite = float64(bite * 1.40)
	}
	v.bow.biteEnv = bite
	// Brief expressive pitch catch scaled by Expression; settles cleanly well before 80 ms.
	scoopScale := float64(s.exprSmooth * (0.35 + float64(0.65*v.velNorm)))
	if v.accent {
		scoopScale = float64(scoopScale * 1.25)
	}
	v.bow.scoopCents = float64(bp.scoopCents * scoopScale)
	s.updateBowedHarmonics(v, !retrigger)
}

func (s *Synth) updateBowedHarmonics(v *voice, snap bool) {
	bp := &bowProfiles[v.model]
	fs := s.sampleRate
	midiEff := v.currentMidi + float64(s.bendSmooth*(1.0/100.0))
	freq := 440.0 * fastmath.Exp2((midiEff-69.0)/12.0)
	freq = clampRange(freq, 24.0, 0.40*fs)

	// Combined bow effort from velocity, bow pressure, accent, and Expression.
	effort := clamp01(float64(0.24*v.velNorm) + float64(0.86*s.pressSmooth) - 0.08)
	if v.accent {
		effort = clamp01(effort + 0.10)
	}
	brightEff := clamp01(float64(0.62*effort) + float64(0.42*s.toneSmooth) + float64(0.14*(s.exprSmooth-0.5)) - 0.06)

	// Strictly bandlimited upper harmonic limit (zero foldover aliasing).
	maxK := int(0.40 * fs / freq)
	if maxK > bowMaxHarmonics {
		maxK = bowMaxHarmonics
	}
	if maxK < 1 {
		maxK = 1
	}
	v.bow.maxHarm = maxK

	// Bow-bridge contact fraction shifts slightly toward bridge (sul ponticello)
	// with rising pressure/Tone for authentic dynamic brightness bloom.
	beta := bp.bowBetaNom - float64(bp.bowBetaSpan*(brightEff-0.5))
	beta = clampRange(beta, 0.065, 0.175)

	// Slight transient upper-harmonic bloom during bow-bite catch.
	biteBoost := float64(0.35 * v.bow.biteEnv * s.exprSmooth)
	kCut := bp.kCutBase + float64(bp.kCutSpan*(brightEff+biteBoost))

	var target [bowMaxHarmonics + 1]float64
	nyqFadeStart := float64(0.33 * fs)
	nyqFadeSpan := float64(0.07 * fs)

	for k := 1; k <= maxK; k++ {
		kf := float64(k)
		hkHz := float64(freq * kf)
		nyqW := 1.0
		if hkHz > nyqFadeStart {
			u := (hkHz - nyqFadeStart) / nyqFadeSpan
			if u >= 1.0 {
				nyqW = 0.0
			} else {
				nyqW = float64(0.5 * (1.0 + detmath.Cos(math.Pi*u)))
			}
		}

		// Helmholtz bowed string spectrum: 1/k sawtooth envelope softened by finite
		// bow-hair width comb + frequency-dependent string torsional rolloff.
		combArg := float64(math.Pi * kf * beta)
		combSin := math.Abs(detmath.Sin(combArg))
		comb := 0.44 + float64(0.56*combSin)
		rolloff := 1.0 / (1.0 + detmath.Pow(kf/kCut, bp.rollPow))

		var a float64
		switch k {
		case 1:
			a = bp.fundWeight
		case 2:
			a = (0.56 + float64(bp.h2Boost*(0.4+float64(0.6*brightEff)))) * comb * rolloff
		default:
			a = (1.0 / detmath.Pow(kf, 0.96)) * comb * rolloff
		}

		// Alternating signs keep waveform crest factor low and natural.
		if k%2 == 0 {
			a = -a
		}
		target[k] = float64(a * nyqW)
	}

	// Keep peak crest factor well inside linear headroom across all pitches/dynamics.
	sumAbs := 0.0
	for k := 1; k <= maxK; k++ {
		sumAbs += math.Abs(target[k])
	}
	if sumAbs > 3.1 {
		scale := 3.1 / sumAbs
		for k := 1; k <= maxK; k++ {
			target[k] = float64(target[k] * scale)
		}
	}

	invTick := 1.0 / float64(controlInterval)
	for k := 1; k <= bowMaxHarmonics; k++ {
		if snap {
			v.bow.harmGain[k] = target[k]
			v.bow.harmStep[k] = 0
		} else {
			v.bow.harmStep[k] = float64((target[k] - v.bow.harmGain[k]) * invTick)
		}
	}
}

func (s *Synth) stepBowedVoice(v *voice, pressAmp float64) (float64, float64, bool) {
	bp := &bowProfiles[v.model]
	fs := s.sampleRate
	invFS := 1.0 / fs

	// Smooth velocity ramp on legato slides.
	v.bow.velAmp += float64(s.paramAlpha * (v.bow.velAmpTarget - v.bow.velAmp))

	// Smooth log-pitch portamento glide.
	if v.currentMidi != v.targetMidi {
		diff := v.targetMidi - v.currentMidi
		if v.glideAlpha >= 0.9999 || math.Abs(diff) < 1e-4 {
			v.currentMidi = v.targetMidi
		} else {
			v.currentMidi += float64(v.glideAlpha * diff)
		}
	}

	// Expressive bow attack / release envelope.
	if v.held {
		att := s.attackAlpha
		if v.accent {
			att = min(1.0, float64(att*1.55))
		}
		v.bow.env += float64(att * (1.0 - v.bow.env))
	} else {
		v.bow.env += float64(s.releaseAlpha * (0.0 - v.bow.env))
	}

	v.bow.biteEnv = float64(v.bow.biteEnv * s.biteDecay)
	if v.bow.biteEnv < 1e-7 {
		v.bow.biteEnv = 0
	}
	v.bow.scoopCents = float64(v.bow.scoopCents * s.scoopDecay)
	if math.Abs(v.bow.scoopCents) < 1e-4 {
		v.bow.scoopCents = 0
	}

	v.vibTime += invFS
	v.age++

	if !v.held && v.bow.env < 1e-6 && v.bow.biteEnv == 0 {
		v.clearScalarState()
		return 0, 0, false
	}

	if v.tickRem <= 0 {
		s.updateBowedHarmonics(v, false)
		v.tickRem = controlInterval
	}
	v.tickRem--

	// Delayed human lyrical vibrato with smooth cubic onset ramp.
	vibEnv := 0.0
	if v.vibTime > bp.vibDelaySec {
		t := (v.vibTime - bp.vibDelaySec) / bp.vibRampSec
		if t >= 1.0 {
			vibEnv = 1.0
		} else {
			vibEnv = float64(t*t) * (3.0 - float64(2.0*t))
		}
	}
	// Subtle organic vibrato rate breathing (~+-2.5%).
	v.bow.driftPhase += float64(0.42 * invFS)
	if v.bow.driftPhase >= 1.0 {
		v.bow.driftPhase -= 1.0
		v.bow.driftTarget = xorshiftNoise(&v.rng)
	}
	v.bow.driftVal += float64(0.0004 * (v.bow.driftTarget - v.bow.driftVal))

	vibRate := bp.vibRateHz * (1.0 + float64(0.025*v.bow.driftVal))
	v.vibPhase += float64(vibRate * invFS)
	if v.vibPhase >= 1.0 {
		v.vibPhase -= 1.0
	}
	vibSin := sinLookup(v.vibPhase)

	vibDepthCents := float64(bp.vibMaxCents * s.vibSmooth)
	// Pitch drift scales gently with Vibrato so static tuning (Vibrato=0) is razor-exact.
	microDrift := float64(0.65 * s.vibSmooth * v.bow.driftVal)
	cents := float64(float64(vibDepthCents*vibEnv)*vibSin) + v.bow.scoopCents + microDrift + s.bendSmooth
	midiEff := v.currentMidi + float64(cents*(1.0/100.0))
	freq := 440.0 * fastmath.Exp2((midiEff-69.0)/12.0)
	if freq > 0.40*fs {
		freq = 0.40 * fs
	} else if freq < 20.0 {
		freq = 20.0
	}

	v.bow.phase += float64(freq * invFS)
	if v.bow.phase >= 1.0 {
		v.bow.phase -= 1.0
	}

	// Bandlimited Helmholtz harmonic summation.
	// Low harmonics strictly below 0.036*fs pass through gentle pitch-tapered stick-slip
	// warmth; all upper harmonics remain strictly bandlimited (0 aliasing at any register).
	lowTone, hiTone := 0.0, 0.0
	lowCutHz := float64(0.036 * fs)
	for k := 1; k <= v.bow.maxHarm; k++ {
		v.bow.harmGain[k] += v.bow.harmStep[k]
		g := v.bow.harmGain[k]
		if g == 0 {
			continue
		}
		p := float64(v.bow.phase * float64(k))
		p -= float64(int(p))
		sVal := float64(g * sinLookup(p))
		if k <= 3 && float64(freq*float64(k)) <= lowCutHz {
			lowTone += sVal
		} else {
			hiTone += sVal
		}
	}

	tone := lowTone + hiTone
	if bp.satDrive > 0 && lowTone != 0 {
		// Smoothly taper warmth to zero well before upper registers (C5+) for alias purity.
		satTaper := clamp01((float64(0.014*fs) - freq) / float64(0.008*fs))
		if satTaper > 0 {
			effort := clamp01(float64(0.35*v.velNorm) + float64(0.75*s.pressSmooth) - 0.10)
			drive := 1.0 + float64(float64(0.45*bp.satDrive*satTaper)*effort)
			inSat := float64(0.50 * lowTone)
			shaped := float64((fastmath.Tanh(float64(inSat*drive)) / drive) * 2.0)
			dcFree := (shaped - v.bow.asymDCIn) + float64(s.asymDCR*v.bow.asymDCOut)
			v.bow.asymDCIn = shaped
			v.bow.asymDCOut = dcFree
			tone = dcFree + hiTone
		} else {
			v.bow.asymDCIn = float64(v.bow.asymDCIn * s.asymDCR)
			v.bow.asymDCOut = float64(v.bow.asymDCOut * s.asymDCR)
		}
	}

	// Rosin bow-bite attack transient + subtle silky sustained horsehair air.
	// Sustained rosin stays below ~-56 dBFS so steady-state spectral purity stays ultra-clean.
	nRaw := xorshiftNoise(&v.rng)
	bite := 0.0
	if v.bow.biteEnv > 0 {
		biteScale := float64(bp.biteGain * (0.08 + float64(1.35*s.exprSmooth)))
		bite = float64(float64(v.bow.biteBP.next(nRaw)*v.bow.biteEnv) * biteScale)
	}
	rosinLevel := float64(bp.rosinGain * s.exprSmooth * (0.45 + float64(0.75*s.pressSmooth)))
	rosin := float64(v.bow.rosinBP.next(nRaw) * rosinLevel)

	// Coupled vibrato AM shimmer + velocity & expressive bow-pressure crescendo.
	vibTrem := 1.0 + float64(float64(bp.vibTremDepth*s.vibSmooth*vibEnv)*vibSin)
	sig := (float64(tone*v.bow.env) + float64(rosin*v.bow.env) + bite) * v.bow.velAmp * pressAmp * vibTrem

	vl := float64(sig * v.panL)
	vr := float64(sig * v.panR)
	v.lastL = vl
	v.lastR = vr
	return vl, vr, true
}

// NextStereo renders one deterministic stereo audio frame.
func (s *Synth) NextStereo() (float32, float32) {
	// Smooth all continuous controls (~12 ms one-pole) for click-free live automation.
	pa := s.paramAlpha
	s.toneSmooth += float64(pa * (s.params.Tone - s.toneSmooth))
	s.bodySmooth += float64(pa * (s.params.Body - s.bodySmooth))
	s.vibSmooth += float64(pa * (s.params.Vibrato - s.vibSmooth))
	s.exprSmooth += float64(pa * (s.params.Expression - s.exprSmooth))
	s.widthSmooth += float64(pa * (s.params.Width - s.widthSmooth))
	s.pressSmooth += float64(s.pressAlpha * (s.pressTarget - s.pressSmooth))
	// Keep the scored offset independent of per-note and live wheel resets.
	bend := clampRange(s.bendTarget+float64(100*s.params.PitchBend), -2400, 2400)
	s.bendSmooth += float64(s.bendAlpha * (bend - s.bendSmooth))

	if s.frames&(controlInterval-1) == 0 {
		s.updateOutLPAlpha()
	}

	// Expressive pressure dynamic curve for bowed crescendo (~13 dB range from 0.05..1.0).
	pressAmp := 0.34 + float64(1.32*s.pressSmooth)

	var dryL, dryR float64
	for i := range s.voices {
		v := &s.voices[i]
		if !v.active {
			continue
		}
		v.panL += float64(pa * (v.panTargetL - v.panL))
		v.panR += float64(pa * (v.panTargetR - v.panR))

		var vl, vr float64
		if v.bowed {
			vl, vr, _ = s.stepBowedVoice(v, pressAmp)
		} else {
			vl, vr = s.stepWorldVoice(v)
		}
		dryL += vl
		dryR += vr
	}

	// Click-free voice-stealing fadeout tail.
	if math.Abs(s.tailL)+math.Abs(s.tailR) > 1e-8 {
		dryL += s.tailL
		dryR += s.tailR
		s.tailL = float64(s.tailL * s.tailDecay)
		s.tailR = float64(s.tailR * s.tailDecay)
	} else {
		s.tailL, s.tailR = 0, 0
	}

	// 5-mode resonant acoustic body chamber (Cremonese wood / snakeskin / box / pear / gourd).
	diffL := dryL - s.bodyPrev2L
	s.bodyPrev2L = s.bodyPrev1L
	s.bodyPrev1L = dryL
	diffR := dryR - s.bodyPrev2R
	s.bodyPrev2R = s.bodyPrev1R
	s.bodyPrev1R = dryR

	var bodyOutL, bodyOutR float64
	for i := range bodyModeCount {
		bodyOutL += s.bodyL[i].process(diffL)
		bodyOutR += s.bodyR[i].process(diffR)
	}

	bp := &bodyProfiles[s.params.Model]
	bodyScale := 0.15 + float64(1.55*s.bodySmooth)
	bMix := float64(bp.bodyMix * bodyScale)
	dMix := float64(bp.directMix * (1.14 - float64(0.26*s.bodySmooth)))

	mixL := float64(dryL*dMix) + float64(bodyOutL*bMix)
	mixR := float64(dryR*dMix) + float64(bodyOutR*bMix)

	// Subsonic chamber highpass removes sub-fundamental thump cleanly.
	mixL = s.bodyHPL.process(mixL)
	mixR = s.bodyHPR.process(mixR)

	// Intimate stereo chamber mic width & room air.
	// Strictly mono (L == R bit-identically) when Width == 0; smooth crossfade on live changes.
	// Once widthSmooth settles below 1e-7 with target Width==0, clear the diffuser state once
	// and snap widthSmooth=0 so re-raising Width during later silence emits zero ghost audio.
	mid := float64(0.5 * (mixL + mixR))
	side := float64(0.5 * (mixL - mixR))

	var roomSide float64
	if s.widthSmooth > 1e-7 || s.params.Width > 0 {
		hp := (mid - s.sideHPPrev) + float64(s.sideHPAlpha*s.sideHPOut)
		s.sideHPPrev = mid
		s.sideHPOut = hp
		readIdx := (s.roomIdx - s.roomDelaySamp) & roomDelayMask
		delayed := s.roomBuf[readIdx]
		const apG = 0.42
		apIn := hp - float64(apG*delayed)
		apOut := delayed + float64(apG*apIn)
		s.roomBuf[s.roomIdx] = apIn
		s.roomIdx = (s.roomIdx + 1) & roomDelayMask
		roomSide = float64(0.26 * apOut)
		s.roomActive = true
	} else if s.roomActive {
		clear(s.roomBuf[:])
		s.sideHPPrev = 0
		s.sideHPOut = 0
		s.roomIdx = 0
		s.widthSmooth = 0
		s.roomActive = false
	}
	widthAmt := float64(s.widthSmooth * bp.stereoScale)
	totalSide := float64((side + roomSide) * widthAmt)
	outL := float64((mid + totalSide) * bp.outTrim)
	outR := float64((mid - totalSide) * bp.outTrim)

	// Dynamic tone polish lowpass, 15 Hz DC blocker, then strictly-bounded soft-ceiling limiter
	// (putting DC block before softCeiling ensures chord peaks strictly stay < 0.94 < 0.96).
	s.outLPL += float64(s.outLPAlpha * (outL - s.outLPL))
	s.outLPR += float64(s.outLPAlpha * (outR - s.outLPR))
	dcL, dcR := s.dc.process(s.outLPL, s.outLPR)
	limL := softCeiling(dcL)
	limR := softCeiling(dcR)

	s.frames++
	if s.frames%subnormal.SweepFrames == 0 {
		s.flushSubnormals()
	}
	return subnormal.Flush(float32(limL)), subnormal.Flush(float32(limR))
}

func (s *Synth) flushSubnormals() {
	s.toneSmooth = subnormal.Flush64(s.toneSmooth)
	s.bodySmooth = subnormal.Flush64(s.bodySmooth)
	s.vibSmooth = subnormal.Flush64(s.vibSmooth)
	s.exprSmooth = subnormal.Flush64(s.exprSmooth)
	s.widthSmooth = subnormal.Flush64(s.widthSmooth)
	s.pressSmooth = subnormal.Flush64(s.pressSmooth)
	s.bendSmooth = subnormal.Flush64(s.bendSmooth)

	for i := range bodyModeCount {
		s.bodyL[i].flush()
		s.bodyR[i].flush()
	}
	s.bodyPrev1L = subnormal.Flush64(s.bodyPrev1L)
	s.bodyPrev2L = subnormal.Flush64(s.bodyPrev2L)
	s.bodyPrev1R = subnormal.Flush64(s.bodyPrev1R)
	s.bodyPrev2R = subnormal.Flush64(s.bodyPrev2R)
	s.bodyHPL.flush()
	s.bodyHPR.flush()
	s.outLPL = subnormal.Flush64(s.outLPL)
	s.outLPR = subnormal.Flush64(s.outLPR)
	s.sideHPPrev = subnormal.Flush64(s.sideHPPrev)
	s.sideHPOut = subnormal.Flush64(s.sideHPOut)
	for i := range s.roomBuf {
		s.roomBuf[i] = subnormal.Flush64(s.roomBuf[i])
	}
	s.tailL = subnormal.Flush64(s.tailL)
	s.tailR = subnormal.Flush64(s.tailR)
	s.dc.flush()

	for i := range s.voices {
		v := &s.voices[i]
		if !v.active {
			continue
		}
		v.panL = subnormal.Flush64(v.panL)
		v.panR = subnormal.Flush64(v.panR)
		v.lastL = subnormal.Flush64(v.lastL)
		v.lastR = subnormal.Flush64(v.lastR)
		if v.bowed {
			v.bow.env = subnormal.Flush64(v.bow.env)
			v.bow.biteEnv = subnormal.Flush64(v.bow.biteEnv)
			v.bow.scoopCents = subnormal.Flush64(v.bow.scoopCents)
			v.bow.driftVal = subnormal.Flush64(v.bow.driftVal)
			v.bow.velAmp = subnormal.Flush64(v.bow.velAmp)
			v.bow.asymDCIn = subnormal.Flush64(v.bow.asymDCIn)
			v.bow.asymDCOut = subnormal.Flush64(v.bow.asymDCOut)
			v.bow.biteBP.flush()
			v.bow.rosinBP.flush()
		} else {
			s.flushWorldVoice(v)
		}
	}
}
