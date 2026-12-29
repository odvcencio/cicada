//go:build !tinygo

package vocalwind

import (
	"math"
	"sync"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// Enabled reports whether the native studio choir and woodwind DSP engine is
// compiled in.
const (
	Enabled        = true
	ChoirMaxVoices = 12
	choirMaxDesks  = 8
	choirFormants  = 5

	choirControlInterval = 32
	waveTableSize        = 1024
	lfBandCount          = 10
	defaultPressure      = 0.50
	minSampleRate        = 8000
	maxSampleRate        = 384000
)

type validationError string

func (e validationError) Error() string { return string(e) }

// ChoirSection selects the vocal ensemble section voicing.
type ChoirSection uint8

const (
	ChoirMixed ChoirSection = iota
	ChoirSoprano
	ChoirAlto
	ChoirTenor
	ChoirBass
	ChoirAir
	ChoirSectionCount
)

// ChoirSectionNames lists valid choir section names in enum order.
var ChoirSectionNames = [ChoirSectionCount]string{
	"mixed", "soprano", "alto", "tenor", "bass", "air",
}

// ParseChoirSection parses a choir section name.
func ParseChoirSection(name string) (ChoirSection, bool) {
	for i, candidate := range ChoirSectionNames {
		if candidate == name {
			return ChoirSection(i), true
		}
	}
	return 0, false
}

func (s ChoirSection) String() string {
	if s < ChoirSectionCount {
		return ChoirSectionNames[s]
	}
	return "unknown"
}

// ChoirVowel selects the vocal tract vowel resonance shape.
type ChoirVowel uint8

const (
	VowelAah ChoirVowel = iota
	VowelOoh
	VowelMmm
	VowelEeh
	VowelSwell
	ChoirVowelCount
)

// ChoirVowelNames lists valid choir vowel names in enum order.
var ChoirVowelNames = [ChoirVowelCount]string{
	"aah", "ooh", "mmm", "eeh", "swell",
}

// ParseChoirVowel parses a choir vowel name.
func ParseChoirVowel(name string) (ChoirVowel, bool) {
	for i, candidate := range ChoirVowelNames {
		if candidate == name {
			return ChoirVowel(i), true
		}
	}
	return 0, false
}

func (v ChoirVowel) String() string {
	if v < ChoirVowelCount {
		return ChoirVowelNames[v]
	}
	return "unknown"
}

// ChoirParams configures the native studio choir and vocal pad engine.
type ChoirParams struct {
	Section   ChoirSection `json:",omitempty"`
	Vowel     ChoirVowel   `json:",omitempty"`
	Desks     int          `json:",omitempty"` // 1..8 singers per voice
	Breath    float64      `json:",omitempty"` // 0..1 aspirated breath noise
	Vibrato   float64      `json:",omitempty"` // 0..1 staggered human vibrato depth
	Warmth    float64      `json:",omitempty"` // 0..1 vocal warmth and spectral rolloff
	Spread    float64      `json:",omitempty"` // 0..1 stereo ensemble spread
	AttackMs  float64      `json:",omitempty"` // 10..1500 ms vocal onset
	ReleaseMs float64      `json:",omitempty"` // 30..2500 ms vocal release
}

// DefaultChoirParams returns the default studio choir parameters.
func DefaultChoirParams() ChoirParams {
	return ChoirParams{
		Section:   ChoirMixed,
		Vowel:     VowelAah,
		Desks:     4,
		Breath:    0.32,
		Vibrato:   0.45,
		Warmth:    0.55,
		Spread:    0.75,
		AttackMs:  140,
		ReleaseMs: 320,
	}
}

// Validate checks bounds and finiteness for all choir parameters.
func (p ChoirParams) Validate() error {
	if p.Section >= ChoirSectionCount {
		return validationError("choir section is invalid")
	}
	if p.Vowel >= ChoirVowelCount {
		return validationError("choir vowel is invalid")
	}
	if p.Desks < 1 || p.Desks > choirMaxDesks {
		return validationError("choir desks must be between 1 and 8")
	}
	for _, x := range [...]float64{p.Breath, p.Vibrato, p.Warmth, p.Spread} {
		if math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x > 1 {
			return validationError("choir parameter must be finite and between 0 and 1")
		}
	}
	if math.IsNaN(p.AttackMs) || math.IsInf(p.AttackMs, 0) || p.AttackMs < 10 || p.AttackMs > 1500 {
		return validationError("choir attack_ms must be finite and between 10 and 1500")
	}
	if math.IsNaN(p.ReleaseMs) || math.IsInf(p.ReleaseMs, 0) || p.ReleaseMs < 30 || p.ReleaseMs > 2500 {
		return validationError("choir release_ms must be finite and between 30 and 2500")
	}
	return nil
}

// Shared deterministic sine table and bandlimited LF glottal mipmap tables.
var (
	sinTable     [waveTableSize + 1]float64
	lfGlottalTbl [lfBandCount][waveTableSize + 1]float64
	lfBandMaxK   = [lfBandCount]int{64, 45, 32, 22, 16, 11, 8, 5, 3, 2}
)

// prepareTables fills the tables above when the first choir or woodwind is
// made. They take milliseconds to compute, and the package is linked into every
// cicada command, so an init function would delay each one.
var prepareTables = sync.OnceFunc(buildTables)

func buildTables() {
	const twoPi = 2 * math.Pi
	for i := 0; i < waveTableSize; i++ {
		ang := twoPi * float64(i) / float64(waveTableSize)
		sinTable[i] = detmath.Sin(ang)
	}
	sinTable[waveTableSize] = sinTable[0]

	// Build a smooth Liljencrants-Fant / Rosenberg-C glottal flow derivative
	// spectrum on a 512-point grid, apply soft return-phase rolloff so harmonics
	// decay smoothly (~-12 dB/oct, never a harsh buzzy sawtooth), and synthesize
	// 10 strictly bandlimited mipmap tables with raised-cosine anti-Gibbs taper.
	const gridN = 512
	const openQ = 0.62
	const peakT = 0.44
	var pulse [gridN]float64
	for n := 0; n < gridN; n++ {
		t := float64(float64(n) / float64(gridN))
		if t < peakT {
			u := t / peakT
			pulse[n] = (math.Pi / (2 * peakT)) * detmath.Sin(math.Pi*u)
		} else if t < openQ {
			u := (t - peakT) / (openQ - peakT)
			pulse[n] = -(math.Pi / (2 * (openQ - peakT))) * detmath.Sin(float64(0.5*math.Pi)*u)
		} else {
			pulse[n] = 0
		}
	}

	const maxK = 64
	var re [maxK + 1]float64
	var im [maxK + 1]float64
	invN := 2.0 / float64(gridN)
	for k := 1; k <= maxK; k++ {
		sr, si := 0.0, 0.0
		for n := 0; n < gridN; n++ {
			idx := (k * n * (waveTableSize / gridN)) & (waveTableSize - 1)
			cIdx := (idx + waveTableSize/4) & (waveTableSize - 1)
			s := sinTable[idx]
			c := sinTable[cIdx]
			sr += float64(pulse[n] * c)
			si -= float64(pulse[n] * s)
		}
		// Soft LF return-phase spectral rolloff (~-12 dB/oct above k~4.5).
		r := float64(k) / 4.5
		tilt := 1.0 / detmath.Pow(1.0+float64(r*r), 0.58)
		scale := invN * tilt
		re[k] = sr * scale
		im[k] = si * scale
	}

	var refRMS float64
	for b := 0; b < lfBandCount; b++ {
		kLim := lfBandMaxK[b]
		taperStart := float64(float64(kLim) * 0.72)
		sumSq := 0.0
		for i := 0; i < waveTableSize; i++ {
			v := 0.0
			for k := 1; k <= kLim; k++ {
				w := 1.0
				if kLim > 3 && float64(k) > taperStart {
					u := (float64(k) - taperStart) / (float64(kLim) - taperStart + 1.0)
					w = float64(0.5 * (1.0 + detmath.Cos(math.Pi*u)))
				}
				idx := (k * i) & (waveTableSize - 1)
				cIdx := (idx + waveTableSize/4) & (waveTableSize - 1)
				c := sinTable[cIdx]
				s := sinTable[idx]
				term := float64(re[k]*c) - float64(im[k]*s)
				v += float64(w * term)
			}
			lfGlottalTbl[b][i] = v
			sumSq += float64(v * v)
		}
		if b == 0 {
			refRMS = math.Sqrt(sumSq / float64(waveTableSize))
			if refRMS < 1e-9 {
				refRMS = 1.0
			}
		}
		invRef := 1.0 / refRMS
		for i := 0; i < waveTableSize; i++ {
			lfGlottalTbl[b][i] = lfGlottalTbl[b][i] * invRef
		}
		lfGlottalTbl[b][waveTableSize] = lfGlottalTbl[b][0]
	}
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

func lfGlottalLookup(band int, phase float64) float64 {
	pos := float64(phase * float64(waveTableSize))
	idx := int(pos)
	frac := pos - float64(idx)
	idx &= waveTableSize - 1
	a := lfGlottalTbl[band][idx]
	b := lfGlottalTbl[band][idx+1]
	return a + float64(frac*(b-a))
}

func selectLFBand(freqHz, sampleRate float64) int {
	if freqHz <= 1.0 {
		return 0
	}
	maxHarm := int(0.42 * sampleRate / freqHz)
	for b := 0; b < lfBandCount; b++ {
		if lfBandMaxK[b] <= maxHarm {
			return b
		}
	}
	return lfBandCount - 1
}

// Shared helper functions used by both choir_enabled.go and wind_enabled.go.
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
	return 1.0 - detmath.Exp(-2*math.Pi*u)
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

func softCeiling(x float64) float64 {
	// Strictly linear up to +-0.82 (zero intermodulation aliasing on hot solo notes),
	// smooth C2 soft knee asymptotic to +-0.95 (< 0.98) on loud polyphonic peaks.
	const knee = 0.82
	const headroom = 0.13
	const invHeadroom = 1.0 / headroom
	if x > knee {
		return knee + float64(headroom*fastmath.Tanh(float64((x-knee)*invHeadroom)))
	}
	if x < -knee {
		return -knee + float64(headroom*fastmath.Tanh(float64((x+knee)*invHeadroom)))
	}
	return x
}

// formantBandpass is an exact peak-normalized 2-pole resonator with zeros at z = +-1.
// Its magnitude response is strictly 1.0 at center frequency fc, 0 at DC and Nyquist.
type formantBandpass struct {
	b0, a1, a2 float64
	x1, x2     float64
	y1, y2     float64
}

func (f *formantBandpass) set(fcHz, bwHz, sampleRate float64) {
	maxFc := 0.43 * sampleRate
	if fcHz < 55 {
		fcHz = 55
	} else if fcHz > maxFc {
		fcHz = maxFc
	}
	maxBW := 0.35 * sampleRate
	if bwHz < 24 {
		bwHz = 24
	} else if bwHz > maxBW {
		bwHz = maxBW
	}
	r := detmath.Exp(-math.Pi * bwHz / sampleRate)
	w := 2 * math.Pi * fcHz / sampleRate
	sinW, cosW := detmath.Sincos(w)
	oneMinusR := 1.0 - r
	denom := 2.0 * sinW
	if denom < 1e-6 {
		denom = 1e-6
	}
	rad := float64(oneMinusR*oneMinusR) + float64(4.0*r*float64(sinW*sinW))
	f.b0 = oneMinusR * math.Sqrt(rad) / denom
	f.a1 = 2.0 * r * cosW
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

// dcBlocker15 is a deterministic 15 Hz DC blocker for stereo output.
type dcBlocker15 struct {
	r    float64
	inL  float64
	inR  float64
	outL float64
	outR float64
}

func newDCBlocker15(sampleRate float64) dcBlocker15 {
	return dcBlocker15{r: detmath.Exp(-2 * math.Pi * 15.0 / sampleRate)}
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

// Vocal formant specifications (Sundberg / Fant singing formants, 5 parallel bands).
type vowelSpec struct {
	freq [choirFormants]float64
	bw   [choirFormants]float64
	gain [choirFormants]float64
	trim float64 // per-vowel loudness normalization
}

// Male vocal tract vowel tables (base tenor/baritone; scaled per section/desk).
// Ensemble formant bandwidths are slightly broadened relative to a solo speaker
// so chords and vowel swells stay smooth across pitch registers without harmonic-valley dips.
var maleVowels = [4]vowelSpec{
	// VowelAah (/a/)
	{
		freq: [5]float64{690, 1170, 2520, 3050, 3750},
		bw:   [5]float64{130, 165, 200, 235, 290},
		gain: [5]float64{1.00, 0.95, 0.58, 0.38, 0.18},
		trim: 0.86,
	},
	// VowelOoh (/u/)
	{
		freq: [5]float64{300, 660, 2280, 2850, 3450},
		bw:   [5]float64{88, 105, 175, 220, 280},
		gain: [5]float64{0.96, 0.28, 0.08, 0.045, 0.020},
		trim: 0.72,
	},
	// VowelMmm (closed-lip nasal hum)
	{
		freq: [5]float64{265, 920, 2120, 2820, 3450},
		bw:   [5]float64{115, 185, 225, 260, 310},
		gain: [5]float64{0.96, 0.15, 0.05, 0.025, 0.012},
		trim: 0.56,
	},
	// VowelEeh (/i/)
	{
		freq: [5]float64{305, 2260, 2960, 3520, 4200},
		bw:   [5]float64{105, 175, 210, 255, 310},
		gain: [5]float64{0.21, 3.85, 3.20, 1.95, 0.85},
		trim: 1.42,
	},
}

// Female vocal tract vowel tables (base alto/soprano; scaled per section/desk).
var femaleVowels = [4]vowelSpec{
	// VowelAah (/a/)
	{
		freq: [5]float64{770, 1300, 2780, 3360, 4150},
		bw:   [5]float64{140, 175, 215, 250, 310},
		gain: [5]float64{1.00, 0.95, 0.60, 0.40, 0.19},
		trim: 0.86,
	},
	// VowelOoh (/u/)
	{
		freq: [5]float64{335, 750, 2550, 3150, 3850},
		bw:   [5]float64{94, 115, 185, 230, 290},
		gain: [5]float64{0.96, 0.30, 0.09, 0.05, 0.022},
		trim: 0.80,
	},
	// VowelMmm (closed-lip nasal hum)
	{
		freq: [5]float64{295, 1040, 2400, 3120, 3820},
		bw:   [5]float64{120, 195, 235, 270, 320},
		gain: [5]float64{0.96, 0.16, 0.055, 0.03, 0.014},
		trim: 0.65,
	},
	// VowelEeh (/i/)
	{
		freq: [5]float64{345, 2540, 3240, 3860, 4550},
		bw:   [5]float64{110, 185, 225, 270, 330},
		gain: [5]float64{0.21, 4.05, 3.35, 2.05, 0.90},
		trim: 1.56,
	},
}

// Polarity signs (+ - + - +) mimic cascade vocal-tract inter-formant phase.
var formantSign = [choirFormants]float64{1, -1, 1, -1, 1}

type choirSectionProfile struct {
	femaleMix   float64 // 0=male, 1=female, <0=pitch-adaptive mixed SATB
	tractScale  float64 // overall vocal-tract formant frequency multiplier
	tiltBaseHz  float64 // base glottal spectral-tilt lowpass cutoff
	breathMult  float64 // aspirated breath multiplier
	airHalo     float64 // separate airy sheen halo multiplier
	chestWarmth float64 // subtle warm sub-chest blend
	vibRateBase float64 // center human vibrato Hz
	vibDepthMul float64 // section vibrato depth multiplier
	outTrim     float64 // calibrated section output trim
}

var choirSections = [ChoirSectionCount]choirSectionProfile{
	ChoirMixed: {
		femaleMix: -1, tractScale: 1.00, tiltBaseHz: 2650, breathMult: 1.00,
		airHalo: 0.15, chestWarmth: 0.080, vibRateBase: 5.35, vibDepthMul: 1.00, outTrim: 0.60,
	},
	ChoirSoprano: {
		femaleMix: 1.0, tractScale: 1.06, tiltBaseHz: 3250, breathMult: 1.05,
		airHalo: 0.22, chestWarmth: 0.04, vibRateBase: 5.60, vibDepthMul: 1.08, outTrim: 0.62,
	},
	ChoirAlto: {
		femaleMix: 1.0, tractScale: 0.95, tiltBaseHz: 2450, breathMult: 1.00,
		airHalo: 0.14, chestWarmth: 0.080, vibRateBase: 5.30, vibDepthMul: 1.00, outTrim: 0.58,
	},
	ChoirTenor: {
		femaleMix: 0.0, tractScale: 1.00, tiltBaseHz: 2550, breathMult: 0.95,
		airHalo: 0.14, chestWarmth: 0.090, vibRateBase: 5.25, vibDepthMul: 0.98, outTrim: 0.60,
	},
	ChoirBass: {
		femaleMix: 0.0, tractScale: 0.89, tiltBaseHz: 1950, breathMult: 0.88,
		airHalo: 0.09, chestWarmth: 0.13, vibRateBase: 5.05, vibDepthMul: 0.86, outTrim: 0.54,
	},
	ChoirAir: {
		femaleMix: 0.72, tractScale: 1.03, tiltBaseHz: 1750, breathMult: 2.10,
		airHalo: 0.42, chestWarmth: 0.055, vibRateBase: 5.15, vibDepthMul: 0.72, outTrim: 0.60,
	},
}

// Balanced, zero-mean per-desk detune pattern (in cents) so the ensemble sounds
// lush while average perceived pitch stays tight and accurate (< 3 cents).
var deskDetunePattern = [choirMaxDesks]float64{
	-3.0, +3.0, -1.3, +1.3, -4.2, +4.2, -2.1, +2.1,
}

// Balanced vocal-tract length spread across desks (~+-5.5%).
var deskTractPattern = [choirMaxDesks]float64{
	0.962, 1.038, 0.982, 1.018, 0.946, 1.054, 0.972, 1.028,
}

// Staggered vibrato rate offsets (Hz) and onset delays (seconds).
var deskVibRateOffset = [choirMaxDesks]float64{
	-0.28, +0.24, +0.11, -0.17, +0.34, -0.35, -0.06, +0.18,
}

var deskVibDelaySec = [choirMaxDesks]float64{
	0.195, 0.235, 0.210, 0.250, 0.185, 0.265, 0.220, 0.245,
}

// Alternating stereo-seat order so low/high detunes distribute evenly across L/R.
var deskPanOrder = [choirMaxDesks]float64{
	-0.85, +0.85, -0.35, +0.35, -1.00, +1.00, -0.60, +0.60,
}

// Non-cancelling initial phase offsets across desks (vector sum ~ sqrt(D))
// so ensemble voices avoid comb cancellation while remaining organically decorrelated.
var deskPhasePattern = [choirMaxDesks]float64{
	0.00, 0.13, 0.27, 0.81, 0.07, 0.42, 0.64, 0.91,
}

type choirDesk struct {
	phase        float64
	vibPhase     float64
	driftPhase   float64
	driftRate    float64
	driftTarget  float64
	driftVal     float64
	tiltLP       float64
	chestLP      float64
	breathHPPrev float64
	breathHPOut  float64
	breathLP     float64
	airLP        float64
	rng          uint32
	formants     [choirFormants]formantBandpass
	fGain        [choirFormants]float64
	band         int
	panL, panR   float64
	panTargetL   float64
	panTargetR   float64
	detuneCents  float64
	tractScale   float64
	vibRateHz    float64
	vibDelaySec  float64
	genderBias   float64
}

type choirVoice struct {
	active       bool
	held         bool
	note         int
	age          uint64
	order        uint64
	currentMidi  float64
	targetMidi   float64
	velNorm      float64
	velAmp       float64
	accent       bool
	env          float64
	breathPuff   float64
	vibTime      float64
	tickRem      int
	vowelTrim    float64
	lastL, lastR float64
	desks        [choirMaxDesks]choirDesk
}

// Choir is Cicada's native studio choral and vocal ensemble synthesizer.
type Choir struct {
	sampleRate     float64
	seed           uint32
	params         ChoirParams
	pressureTarget float64
	pressureSmooth float64
	breathSmooth   float64
	vibratoSmooth  float64
	warmthSmooth   float64
	spreadSmooth   float64
	paramAlpha     float64
	pressAlpha     float64
	glideAlpha     float64
	attackAlpha    float64
	releaseAlpha   float64
	puffDecay      float64
	breathHPAlpha  float64
	breathLPAlpha  float64
	airLPAlpha     float64
	chestLPAlpha   float64
	tiltAlpha      float64
	outLPAlpha     float64
	outLP1L        float64
	outLP1R        float64
	tailL, tailR   float64
	tailDecay      float64
	tailFrames     int
	stealFrames    int
	deskNorm       float64
	dc             dcBlocker15
	voices         [ChoirMaxVoices]choirVoice
	noteSeq        uint64
	frames         uint64
	rng            uint32
}

// NewChoir constructs a deterministic native studio choir synthesizer.
func NewChoir(sampleRate int, seed uint32, p ChoirParams) (*Choir, error) {
	if sampleRate < minSampleRate || sampleRate > maxSampleRate {
		return nil, validationError("choir sample rate is out of range")
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	prepareTables()
	fs := float64(sampleRate)
	c := &Choir{
		sampleRate:    fs,
		seed:          seed,
		params:        p,
		paramAlpha:    timeConstAlpha64(0.012, fs),
		pressAlpha:    timeConstAlpha64(0.018, fs),
		glideAlpha:    timeConstAlpha64(0.022, fs),
		puffDecay:     detmath.Exp(-1.0 / (0.065 * fs)),
		breathHPAlpha: detmath.Exp(-2 * math.Pi * 520.0 / fs),
		breathLPAlpha: onePoleAlpha64(5200.0, fs),
		airLPAlpha:    onePoleAlpha64(7400.0, fs),
		chestLPAlpha:  onePoleAlpha64(360.0, fs),
		stealFrames:   max(32, int(0.008*fs)),
		tailDecay:     detmath.Exp(-5.5 / max(32.0, 0.008*fs)),
		dc:            newDCBlocker15(fs),
	}
	c.Reset()
	c.applyDerivedParams()
	return c, nil
}

// SetParams validates and smoothly updates the choir parameters.
func (c *Choir) SetParams(p ChoirParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	c.params = p
	c.applyDerivedParams()
	for i := range c.voices {
		v := &c.voices[i]
		if v.active {
			c.configureVoiceDesks(v, false)
			v.tickRem = 0
		}
	}
	return nil
}

func (c *Choir) applyDerivedParams() {
	fs := c.sampleRate
	attSec := c.params.AttackMs * 0.001
	relSec := c.params.ReleaseMs * 0.001
	// Time constants chosen so ~90% attack completes in AttackMs and smooth release in ReleaseMs.
	c.attackAlpha = timeConstAlpha64(attSec*0.42, fs)
	c.releaseAlpha = timeConstAlpha64(relSec*0.32, fs)
	c.deskNorm = 1.0 / math.Sqrt(float64(c.params.Desks))
	c.updateToneAlphas()
}

func (c *Choir) updateToneAlphas() {
	prof := &choirSections[c.params.Section]
	vowelLift := 0.0
	if c.params.Vowel == VowelEeh {
		vowelLift = 0.45
	}
	tiltHz := prof.tiltBaseHz * detmath.Exp2(float64(1.30*(0.5-c.warmthSmooth))+float64(0.55*(c.pressureSmooth-0.5))+vowelLift)
	tiltHz = clampRange(tiltHz, 650.0, 0.38*c.sampleRate)
	c.tiltAlpha = onePoleAlpha64(tiltHz, c.sampleRate)
	// Warmth shapes final smooth vocal-air lowpass polish (11.8 kHz down to 6.8 kHz).
	outCut := 11800.0 - float64(5000.0*c.warmthSmooth)
	c.outLPAlpha = onePoleAlpha64(outCut, c.sampleRate)
}

// Reset clears all active voices, filters, and RNG state to initial deterministic state.
func (c *Choir) Reset() {
	s := c.seed
	if s == 0 {
		s = 0x9e3779b9
	}
	c.rng = s
	c.pressureTarget = defaultPressure
	c.pressureSmooth = defaultPressure
	c.breathSmooth = c.params.Breath
	c.vibratoSmooth = c.params.Vibrato
	c.warmthSmooth = c.params.Warmth
	c.spreadSmooth = c.params.Spread
	c.outLP1L, c.outLP1R = 0, 0
	c.tailL, c.tailR = 0, 0
	c.tailFrames = 0
	c.noteSeq = 0
	c.frames = 0
	c.updateToneAlphas()
	c.dc.reset()
	for i := range c.voices {
		c.voices[i] = choirVoice{}
	}
}

// SetPressure sets expressive vocal breath pressure in [0, 1].
func (c *Choir) SetPressure(p float64) {
	if math.IsNaN(p) || math.IsInf(p, 0) {
		return
	}
	c.pressureTarget = clamp01(p)
}

// AllNotesOff releases all held choir voices smoothly.
func (c *Choir) AllNotesOff() {
	for i := range c.voices {
		c.voices[i].held = false
	}
}

// NoteOff releases held choir voices matching midiNote, or all voices when midiNote < 0.
func (c *Choir) NoteOff(midiNote int) {
	if midiNote < 0 {
		c.AllNotesOff()
		return
	}
	for i := range c.voices {
		if c.voices[i].active && c.voices[i].note == midiNote {
			c.voices[i].held = false
		}
	}
}

// NoteOn triggers or glides a choir voice.
func (c *Choir) NoteOn(midiNote int, vel uint8, slide, accent bool) {
	if vel == 0 {
		c.NoteOff(midiNote)
		return
	}
	if midiNote < 0 {
		midiNote = 0
	} else if midiNote > 127 {
		midiNote = 127
	}
	if vel > 127 {
		vel = 127
	}
	velNorm := float64(vel) / 127.0
	c.noteSeq++

	// Legato slide: glide most recently triggered held voice smoothly without re-attack.
	if slide {
		bestIdx := -1
		var bestOrder uint64
		for i := range c.voices {
			v := &c.voices[i]
			if v.active && v.held && v.order >= bestOrder {
				bestOrder = v.order
				bestIdx = i
			}
		}
		if bestIdx >= 0 {
			v := &c.voices[bestIdx]
			v.note = midiNote
			v.targetMidi = float64(midiNote)
			v.velNorm = velNorm
			v.accent = accent
			v.velAmp = choirVelAmp(velNorm, accent)
			v.order = c.noteSeq
			v.tickRem = 0
			return
		}
	}

	// Prefer retriggering an existing voice on the same pitch, else free slot,
	// else steal oldest released voice, else oldest active voice.
	idx := -1
	for i := range c.voices {
		if c.voices[i].active && c.voices[i].note == midiNote {
			idx = i
			break
		}
	}
	if idx < 0 {
		for i := range c.voices {
			if !c.voices[i].active {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		idx = 0
		for i := 1; i < ChoirMaxVoices; i++ {
			cand, best := &c.voices[i], &c.voices[idx]
			if (!cand.held && best.held) || (cand.held == best.held && cand.age > best.age) {
				idx = i
			}
		}
	}

	v := &c.voices[idx]
	retrigger := v.active && v.note == midiNote
	if v.active && !retrigger {
		c.tailL += v.lastL
		c.tailR += v.lastR
		c.tailFrames = c.stealFrames
		*v = choirVoice{}
	}

	v.active = true
	v.held = true
	v.note = midiNote
	v.age = 0
	v.order = c.noteSeq
	v.targetMidi = float64(midiNote)
	if !retrigger {
		v.currentMidi = float64(midiNote)
		v.env = 0
		v.vibTime = 0
	}
	v.velNorm = velNorm
	v.accent = accent
	v.velAmp = choirVelAmp(velNorm, accent)
	v.breathPuff = 0.25 + float64(0.55*velNorm)
	if accent {
		v.breathPuff = float64(v.breathPuff * 1.35)
	}
	c.configureVoiceDesks(v, !retrigger)
	v.tickRem = 0
	c.updateVoiceTick(v)
}

func choirVelAmp(velNorm float64, accent bool) float64 {
	a := 0.28 + float64(0.76*detmath.Pow(velNorm, 1.15))
	if accent {
		a = float64(a * 1.14)
	}
	return a
}

func (c *Choir) configureVoiceDesks(v *choirVoice, fresh bool) {
	prof := &choirSections[c.params.Section]
	nDesks := c.params.Desks

	// Compute mean detune of the active desk slice so average pitch is exact 0 cents.
	meanDetune := 0.0
	if nDesks > 1 {
		for d := 0; d < nDesks; d++ {
			meanDetune += deskDetunePattern[d]
		}
		meanDetune /= float64(nDesks)
	}

	// Compute symmetric stereo positions across active desks.
	basePhase := 0.5 + float64(0.5*xorshiftNoise(&c.rng))
	for d := 0; d < nDesks; d++ {
		dk := &v.desks[d]
		if nDesks == 1 {
			dk.detuneCents = 0
			dk.tractScale = prof.tractScale
			dk.panTargetL = 0.70710678
			dk.panTargetR = 0.70710678
			dk.genderBias = 0
		} else {
			dk.detuneCents = deskDetunePattern[d] - meanDetune
			dk.tractScale = prof.tractScale * deskTractPattern[d]
			pan := float64(deskPanOrder[d] * c.params.Spread * 0.92)
			if nDesks == 2 {
				if d == 0 {
					pan = float64(-0.82 * c.params.Spread)
				} else {
					pan = float64(+0.82 * c.params.Spread)
				}
			}
			angle := (pan + 1.0) * (math.Pi * 0.25)
			dk.panTargetL = detmath.Cos(angle)
			dk.panTargetR = detmath.Sin(angle)
			if d%2 == 0 {
				dk.genderBias = -0.18
			} else {
				dk.genderBias = +0.18
			}
		}
		dk.vibRateHz = prof.vibRateBase + deskVibRateOffset[d]
		dk.vibDelaySec = deskVibDelaySec[d]
		dk.driftRate = 0.24 + float64(0.055*float64(d))

		if fresh || dk.rng == 0 {
			dk.panL = dk.panTargetL
			dk.panR = dk.panTargetR
			// Deterministic per-voice, per-desk RNG seed for uncorrelated human phase & breath.
			s := c.rng ^ uint32(v.note*1315423911) ^ uint32((d+1)*2654435761) ^ uint32(c.noteSeq*2246822519)
			if s == 0 {
				s = 0x5f3759df ^ uint32(d+1)
			}
			dk.rng = s
			_ = xorshiftNoise(&c.rng)
			// Non-cancelling per-desk glottal phase spread with subtle deterministic jitter.
			jitter := float64(0.03 * xorshiftNoise(&dk.rng))
			pInit := basePhase + deskPhasePattern[d] + jitter
			pInit -= math.Floor(pInit)
			r2 := 0.5 + float64(0.5*xorshiftNoise(&dk.rng))
			r3 := 0.5 + float64(0.5*xorshiftNoise(&dk.rng))
			dk.phase = pInit
			dk.vibPhase = r2
			dk.driftPhase = r3
			dk.driftVal = 0
			dk.driftTarget = xorshiftNoise(&dk.rng)
			dk.tiltLP = 0
			dk.chestLP = 0
			dk.breathHPPrev = 0
			dk.breathHPOut = 0
			dk.breathLP = 0
			dk.airLP = 0
			for f := 0; f < choirFormants; f++ {
				dk.formants[f].reset()
			}
		}
	}
}

func interpVowelSpec(a, b *vowelSpec, t float64) vowelSpec {
	var out vowelSpec
	oneMinusT := 1.0 - t
	for f := 0; f < choirFormants; f++ {
		// Log-frequency interpolation yields smooth natural vowel glides.
		logRatio := detmath.Log(b.freq[f] / a.freq[f])
		out.freq[f] = a.freq[f] * detmath.Exp(t*logRatio)
		out.bw[f] = float64(oneMinusT*a.bw[f]) + float64(t*b.bw[f])
		out.gain[f] = float64(oneMinusT*a.gain[f]) + float64(t*b.gain[f])
	}
	out.trim = float64(oneMinusT*a.trim) + float64(t*b.trim)
	return out
}

func interpSwellSpec(ooh, aah *vowelSpec, f1Morph, hiMorph, swellMorph float64) vowelSpec {
	var out vowelSpec
	for f := 0; f < choirFormants; f++ {
		t := hiMorph
		if f == 0 {
			t = f1Morph
		}
		oneMinusT := 1.0 - t
		logRatio := detmath.Log(aah.freq[f] / ooh.freq[f])
		out.freq[f] = ooh.freq[f] * detmath.Exp(t*logRatio)
		out.bw[f] = float64(oneMinusT*ooh.bw[f]) + float64(t*aah.bw[f])
		out.gain[f] = float64(oneMinusT*ooh.gain[f]) + float64(t*aah.gain[f])
	}
	midBell := float64(4.0 * swellMorph * (1.0 - swellMorph))
	baseTrim := float64((1.0-swellMorph)*ooh.trim) + float64(swellMorph*aah.trim)
	out.trim = baseTrim * (1.0 - float64(0.32*midBell))
	return out
}

func evalVowel(vowel ChoirVowel, femaleMix, swellMorph float64) vowelSpec {
	var mSpec, fSpec vowelSpec
	if vowel == VowelSwell {
		// Natural choral crescendo: upper vocal brightness (F2..F5) blooms slightly ahead
		// of the jaw opening (F1) so ooh -> oh -> aah swells smoothly in brightness and level.
		f1Morph := detmath.Pow(swellMorph, 1.35)
		hiMorph := 1.0 - detmath.Pow(1.0-swellMorph, 1.45)
		mSpec = interpSwellSpec(&maleVowels[VowelOoh], &maleVowels[VowelAah], f1Morph, hiMorph, swellMorph)
		fSpec = interpSwellSpec(&femaleVowels[VowelOoh], &femaleVowels[VowelAah], f1Morph, hiMorph, swellMorph)
	} else {
		idx := int(vowel)
		if idx < 0 || idx >= 4 {
			idx = 0
		}
		mSpec = maleVowels[idx]
		fSpec = femaleVowels[idx]
	}
	if femaleMix <= 0.001 {
		return mSpec
	}
	if femaleMix >= 0.999 {
		return fSpec
	}
	return interpVowelSpec(&mSpec, &fSpec, femaleMix)
}

func (c *Choir) updateVoiceTick(v *choirVoice) {
	prof := &choirSections[c.params.Section]
	nDesks := c.params.Desks

	// Smooth swell morph driven by velocity and breath pressure (ooh -> aah).
	swellMorph := clamp01(float64(0.24*v.velNorm) + float64(0.92*c.pressureSmooth) - 0.14)
	if v.accent {
		swellMorph = clamp01(swellMorph + 0.10)
	}

	// Base female/male vocal tract blend (pitch-adaptive for ChoirMixed).
	baseFemale := prof.femaleMix
	if baseFemale < 0 {
		baseFemale = clamp01((v.currentMidi - 50.0) / 22.0)
	}

	// Base fundamental frequency for mipmap selection.
	baseFreq := 440.0 * fastmath.Exp2((v.currentMidi-69.0)/12.0)
	if baseFreq > 0.40*c.sampleRate {
		baseFreq = 0.40 * c.sampleRate
	}
	band := selectLFBand(baseFreq, c.sampleRate)

	// Warmth narrows upper formant sheen slightly and rounds F3..F5.
	warmBright := 1.18 - float64(0.45*c.warmthSmooth)
	pressBright := 0.84 + float64(0.36*c.pressureSmooth)
	highFormantScale := warmBright * pressBright

	trimSum := 0.0
	for d := 0; d < nDesks; d++ {
		dk := &v.desks[d]
		dk.band = band
		fMix := baseFemale
		if prof.femaleMix < 0 {
			fMix = clamp01(baseFemale + dk.genderBias)
		}
		spec := evalVowel(c.params.Vowel, fMix, swellMorph)
		trimSum += spec.trim

		for f := 0; f < choirFormants; f++ {
			fc := spec.freq[f] * dk.tractScale
			// Real high-register singers tune F1 onto f0 so fundamental stays resonant and in-tune.
			if f == 0 && baseFreq > fc {
				fc = baseFreq
			}
			bw := spec.bw[f] * (0.92 + float64(0.18*c.warmthSmooth))
			dk.formants[f].set(fc, bw, c.sampleRate)
			g := spec.gain[f]
			if f >= 2 {
				g = g * highFormantScale
			}
			dk.fGain[f] = g * formantSign[f]
		}
	}
	v.vowelTrim = trimSum / float64(nDesks)
}

// NextStereo renders one stereo audio frame of the studio choir.
func (c *Choir) NextStereo() (float32, float32) {
	c.pressureSmooth += float64(c.pressAlpha * (c.pressureTarget - c.pressureSmooth))
	c.breathSmooth += float64(c.paramAlpha * (c.params.Breath - c.breathSmooth))
	c.vibratoSmooth += float64(c.paramAlpha * (c.params.Vibrato - c.vibratoSmooth))
	c.warmthSmooth += float64(c.paramAlpha * (c.params.Warmth - c.warmthSmooth))
	c.spreadSmooth += float64(c.paramAlpha * (c.params.Spread - c.spreadSmooth))
	if c.frames&(choirControlInterval-1) == 0 {
		c.updateToneAlphas()
	}

	prof := &choirSections[c.params.Section]
	nDesks := c.params.Desks
	fs := c.sampleRate
	invFS := 1.0 / fs
	tiltAlpha := c.tiltAlpha

	// Vibrato peak depth in cents (0..22 cents peak => up to 44 cents peak-to-peak).
	vibPeakCents := float64(21.0*c.vibratoSmooth) * prof.vibDepthMul
	breathBase := float64(float64(0.28*c.breathSmooth) * prof.breathMult)
	airBase := float64(float64(0.15*c.breathSmooth) * prof.airHalo)
	chestBlend := prof.chestWarmth * (0.55 + float64(0.90*c.warmthSmooth))
	if c.params.Vowel == VowelEeh {
		chestBlend = float64(chestBlend * 0.22)
	}
	pressAmp := 0.50 + float64(0.92*c.pressureSmooth)

	var sumL, sumR float64
	for i := range c.voices {
		v := &c.voices[i]
		if !v.active {
			continue
		}

		// Smooth legato pitch glide.
		if v.currentMidi != v.targetMidi {
			diff := v.targetMidi - v.currentMidi
			if math.Abs(diff) < 1e-4 {
				v.currentMidi = v.targetMidi
			} else {
				v.currentMidi += float64(c.glideAlpha * diff)
			}
		}

		// Smooth attack/release envelope.
		if v.held {
			att := c.attackAlpha
			if v.accent {
				att = min(1.0, att*1.38)
			}
			v.env += float64(att * (1.0 - v.env))
		} else {
			v.env += float64(c.releaseAlpha * (0.0 - v.env))
		}
		v.breathPuff = v.breathPuff * c.puffDecay
		v.vibTime += invFS
		v.age++

		if !v.held && v.env < 1e-5 {
			v.active = false
			v.env = 0
			v.lastL, v.lastR = 0, 0
			continue
		}

		if v.tickRem <= 0 {
			c.updateVoiceTick(v)
			v.tickRem = choirControlInterval
		}
		v.tickRem--

		voiceGain := v.env * v.velAmp * pressAmp * c.deskNorm * prof.outTrim * v.vowelTrim
		puffGain := float64(float64(0.20*c.breathSmooth) * prof.breathMult * v.breathPuff)

		var vL, vR float64
		for d := 0; d < nDesks; d++ {
			dk := &v.desks[d]
			dk.panL += float64(c.paramAlpha * (dk.panTargetL - dk.panL))
			dk.panR += float64(c.paramAlpha * (dk.panTargetR - dk.panR))

			// Staggered human vibrato with natural onset delay (~185..265 ms).
			vibEnv := 0.0
			if v.vibTime > dk.vibDelaySec {
				t := (v.vibTime - dk.vibDelaySec) / 0.34
				if t >= 1.0 {
					vibEnv = 1.0
				} else {
					// Smooth cubic S-curve onset.
					vibEnv = float64(t*t) * (3.0 - float64(2.0*t))
				}
			}
			dk.vibPhase += float64(dk.vibRateHz * invFS)
			if dk.vibPhase >= 1.0 {
				dk.vibPhase -= 1.0
			}
			vibSin := sinLookup(dk.vibPhase)

			// Slow organic pitch drift (~+-1.0 cents).
			dk.driftPhase += float64(dk.driftRate * invFS)
			if dk.driftPhase >= 1.0 {
				dk.driftPhase -= 1.0
				dk.driftTarget = xorshiftNoise(&dk.rng)
			}
			dk.driftVal += float64(0.0004 * (dk.driftTarget - dk.driftVal))

			cents := dk.detuneCents + float64(vibPeakCents*vibEnv*vibSin) + float64(1.0*dk.driftVal)
			midiEff := v.currentMidi + float64(cents*(1.0/100.0))
			freq := 440.0 * fastmath.Exp2((midiEff-69.0)/12.0)
			if freq > 0.42*fs {
				freq = 0.42 * fs
			}

			dk.phase += float64(freq * invFS)
			if dk.phase >= 1.0 {
				dk.phase -= 1.0
			}

			// Bandlimited LF glottal source + spectral tilt lowpass.
			glot := lfGlottalLookup(dk.band, dk.phase)
			dk.tiltLP += float64(tiltAlpha * (glot - dk.tiltLP))

			// Aspirated breath noise shaped through gentle vocal-tract bandpass.
			nRaw := xorshiftNoise(&dk.rng)
			hpOut := (nRaw - dk.breathHPPrev) + float64(c.breathHPAlpha*dk.breathHPOut)
			dk.breathHPPrev = nRaw
			dk.breathHPOut = hpOut
			dk.breathLP += float64(c.breathLPAlpha * (hpOut - dk.breathLP))
			dk.airLP += float64(c.airLPAlpha * (hpOut - dk.airLP))

			// Subtle glottal breath modulation (real breath noise pulses with vocal-fold opening).
			breathMod := 0.80 + float64(0.20*glot)
			breathMix := breathBase + puffGain
			src := dk.tiltLP + float64(float64(breathMix*dk.breathLP)*breathMod)

			// 5 parallel peak-normalized vocal formant resonators (F1..F5).
			var formOut float64
			for f := 0; f < choirFormants; f++ {
				y := dk.formants[f].next(src)
				formOut += float64(dk.fGain[f] * y)
			}

			// Warm chest fundamental body + silky airy halo.
			dk.chestLP += float64(c.chestLPAlpha * (dk.tiltLP - dk.chestLP))
			singer := formOut + float64(chestBlend*dk.chestLP) + float64(airBase*dk.airLP)

			// Subtle vocal tremolo linked to vibrato.
			vibTrem := 1.0 + float64(0.055*c.vibratoSmooth*vibEnv*vibSin)
			sOut := singer * vibTrem * voiceGain

			vL += float64(sOut * dk.panL)
			vR += float64(sOut * dk.panR)
		}

		v.lastL = vL
		v.lastR = vR
		sumL += vL
		sumR += vR
	}

	// Click-free voice-steal decay tail.
	if c.tailFrames > 0 {
		sumL += c.tailL
		sumR += c.tailR
		c.tailL = c.tailL * c.tailDecay
		c.tailR = c.tailR * c.tailDecay
		c.tailFrames--
	}

	// Warm stereo output polish lowpass.
	c.outLP1L += float64(c.outLPAlpha * (sumL - c.outLP1L))
	c.outLP1R += float64(c.outLPAlpha * (sumR - c.outLP1R))

	// Soft headroom limiter (peaks strictly < 0.98) + 15 Hz DC blocker.
	limL := softCeiling(c.outLP1L)
	limR := softCeiling(c.outLP1R)
	dcL, dcR := c.dc.process(limL, limR)

	c.frames++
	if c.frames%subnormal.SweepFrames == 0 {
		c.flushSubnormals()
	}
	return subnormal.Flush(float32(dcL)), subnormal.Flush(float32(dcR))
}

func (c *Choir) flushSubnormals() {
	c.pressureSmooth = subnormal.Flush64(c.pressureSmooth)
	c.breathSmooth = subnormal.Flush64(c.breathSmooth)
	c.vibratoSmooth = subnormal.Flush64(c.vibratoSmooth)
	c.warmthSmooth = subnormal.Flush64(c.warmthSmooth)
	c.spreadSmooth = subnormal.Flush64(c.spreadSmooth)
	c.outLP1L = subnormal.Flush64(c.outLP1L)
	c.outLP1R = subnormal.Flush64(c.outLP1R)
	c.tailL = subnormal.Flush64(c.tailL)
	c.tailR = subnormal.Flush64(c.tailR)
	c.dc.flush()
	for i := range c.voices {
		v := &c.voices[i]
		if !v.active {
			continue
		}
		v.env = subnormal.Flush64(v.env)
		v.breathPuff = subnormal.Flush64(v.breathPuff)
		for d := 0; d < c.params.Desks; d++ {
			dk := &v.desks[d]
			dk.panL = subnormal.Flush64(dk.panL)
			dk.panR = subnormal.Flush64(dk.panR)
			dk.tiltLP = subnormal.Flush64(dk.tiltLP)
			dk.chestLP = subnormal.Flush64(dk.chestLP)
			dk.breathHPPrev = subnormal.Flush64(dk.breathHPPrev)
			dk.breathHPOut = subnormal.Flush64(dk.breathHPOut)
			dk.breathLP = subnormal.Flush64(dk.breathLP)
			dk.airLP = subnormal.Flush64(dk.airLP)
			for f := 0; f < choirFormants; f++ {
				dk.formants[f].flush()
			}
		}
	}
}
