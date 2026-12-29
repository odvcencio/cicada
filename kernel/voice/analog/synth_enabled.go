//go:build !tinygo

// Package analog implements Cicada's native-only Studio Analog Polysynth and
// Classic Studio Electric Keys synthesis engine.
//
// All audio rendering is 100% deterministic across amd64, arm64, and other
// native targets: zero fusable multiply-adds on render paths, exact detmath
// and fastmath transcendental replacements, zero heap allocations after New,
// and continuous subnormal flushing.
package analog

import (
	"math"
	"sync"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

const (
	// Enabled reports whether the native studio analog & electric keys DSP
	// engine is compiled in.
	Enabled = true
	// MaxVoices is the maximum simultaneous polyphonic voice count.
	MaxVoices = 12

	minSampleRate = 8000
	maxSampleRate = 384000

	waveTableSize = 2048
	waveTableMask = waveTableSize - 1
	sawMipCount   = 14
	triMipCount   = 10

	chorusBufSize = 8192
	chorusBufMask = chorusBufSize - 1

	leslieBufSize = 4096
	leslieBufMask = leslieBufSize - 1

	wheelMin   = 24
	wheelMax   = 114
	wheelCount = wheelMax - wheelMin + 1
)

type validationError string

func (e validationError) Error() string { return string(e) }

// Model selects the classic analog synthesizer or studio electric keyboard model.
type Model uint8

const (
	ModelProphet Model = iota
	ModelJuno
	ModelMoog
	ModelRhodes
	ModelWurli
	ModelB3
	ModelCount
)

// ModelNames lists canonical model names in enum order.
var ModelNames = [ModelCount]string{
	"prophet",
	"juno",
	"moog",
	"rhodes",
	"wurli",
	"b3",
}

// ParseModel parses a canonical model name.
func ParseModel(name string) (Model, bool) {
	for i, candidate := range ModelNames {
		if candidate == name {
			return Model(i), true
		}
	}
	return 0, false
}

// String returns the canonical name for m.
func (m Model) String() string {
	if m < ModelCount {
		return ModelNames[m]
	}
	return "unknown"
}

// Params configures the studio analog polysynth and classic electric keys engine.
type Params struct {
	Model     Model   `json:",omitempty"`
	Tone      float64 `json:",omitempty"`
	Res       float64 `json:",omitempty"`
	Warmth    float64 `json:",omitempty"`
	Chorus    float64 `json:",omitempty"`
	AttackMs  float64 `json:",omitempty"`
	ReleaseMs float64 `json:",omitempty"`
	Width     float64 `json:",omitempty"`
	GlideMs   float64 `json:",omitempty"`
}

// DefaultParams returns the default studio analog parameters.
func DefaultParams() Params {
	return Params{
		Model:     ModelProphet,
		Tone:      0.55,
		Res:       0.22,
		Warmth:    0.45,
		Chorus:    0.35,
		AttackMs:  12,
		ReleaseMs: 260,
		Width:     0.65,
		GlideMs:   0,
	}
}

// Validate checks bounds and finiteness for all parameters.
func (p Params) Validate() error {
	if p.Model >= ModelCount {
		return validationError("analog model is invalid")
	}
	for _, x := range [...]float64{p.Tone, p.Warmth, p.Chorus, p.Width} {
		if math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x > 1 {
			return validationError("analog parameter must be finite and between 0 and 1")
		}
	}
	if math.IsNaN(p.Res) || math.IsInf(p.Res, 0) || p.Res < 0 || p.Res > 0.95 {
		return validationError("analog res must be finite and between 0 and 0.95")
	}
	if math.IsNaN(p.AttackMs) || math.IsInf(p.AttackMs, 0) || p.AttackMs < 1 || p.AttackMs > 2000 {
		return validationError("analog attack_ms must be finite and between 1 and 2000")
	}
	if math.IsNaN(p.ReleaseMs) || math.IsInf(p.ReleaseMs, 0) || p.ReleaseMs < 10 || p.ReleaseMs > 4000 {
		return validationError("analog release_ms must be finite and between 10 and 4000")
	}
	if math.IsNaN(p.GlideMs) || math.IsInf(p.GlideMs, 0) || p.GlideMs < 0 || p.GlideMs > 500 {
		return validationError("analog glide_ms must be finite and between 0 and 500")
	}
	return nil
}

// Deterministic bandlimited wavetables and 15-tap Blackman halfband FIR taps.
var (
	sinTbl  [waveTableSize + 1]float64
	sawTbl  [sawMipCount][waveTableSize + 1]float64
	triTbl  [triMipCount][waveTableSize + 1]float64
	sawMaxK = [sawMipCount]int{256, 181, 128, 90, 64, 45, 32, 22, 16, 11, 8, 5, 3, 2}
	triMaxK = [triMipCount]int{64, 45, 32, 22, 16, 11, 8, 5, 3, 2}

	hbC1, hbC3, hbC5, hbC7 float64

	// Balanced per-voice stereo pan offsets across 12 slots (mean = 0).
	voicePanTable = [MaxVoices]float64{
		-0.62, 0.62, -0.28, 0.28, -0.82, 0.82,
		-0.45, 0.45, -0.14, 0.14, -0.74, 0.74,
	}
)

// prepareTables fills the tables above when the first synthesizer is made.
// They take milliseconds to compute, and the package is linked into every
// cicada command, so an init function would delay each one.
var prepareTables = sync.OnceFunc(buildTables)

func buildTables() {
	const twoPi = 2.0 * math.Pi
	for i := 0; i < waveTableSize; i++ {
		ang := twoPi * float64(i) / float64(waveTableSize)
		sinTbl[i] = detmath.Sin(ang)
	}
	sinTbl[waveTableSize] = 0

	// Build strictly bandlimited mipmapped sawtooth tables with raised-cosine
	// anti-Gibbs taper over the top 25% of partials in each band.
	for b := 0; b < sawMipCount; b++ {
		kLim := sawMaxK[b]
		taperStart := float64(float64(kLim) * 0.75)
		for i := 0; i < waveTableSize; i++ {
			v := 0.0
			for k := 1; k <= kLim; k++ {
				w := 1.0
				if kLim > 3 && float64(k) > taperStart {
					u := (float64(k) - taperStart) / (float64(kLim) - taperStart + 1.0)
					w = float64(0.5 * (1.0 + detmath.Cos(math.Pi*u)))
				}
				idx := (k * i) & waveTableMask
				amp := float64(w * (2.0 / (math.Pi * float64(k))))
				v += float64(amp * sinTbl[idx])
			}
			sawTbl[b][i] = v
		}
		sawTbl[b][waveTableSize] = sawTbl[b][0]
	}

	// Build strictly bandlimited mipmapped triangle tables (odd harmonics 1/k^2).
	const triScale = 8.0 / (math.Pi * math.Pi)
	for b := 0; b < triMipCount; b++ {
		kLim := triMaxK[b]
		for i := 0; i < waveTableSize; i++ {
			v := 0.0
			sign := 1.0
			for k := 1; k <= kLim; k += 2 {
				idx := (k * i) & waveTableMask
				amp := sign * triScale / float64(k*k)
				v += float64(amp * sinTbl[idx])
				sign = -sign
			}
			triTbl[b][i] = v
		}
		triTbl[b][waveTableSize] = triTbl[b][0]
	}

	// 15-tap Blackman-windowed halfband FIR (offsets +-1, +-3, +-5, +-7, center 0.5).
	blackman := func(m int) float64 {
		u := float64(math.Pi * float64(m) / 8.0)
		u2 := float64(2.0 * u)
		return 0.42 + float64(0.5*detmath.Cos(u)) + float64(0.08*detmath.Cos(u2))
	}
	c1 := float64((1.0 / (math.Pi * 1.0)) * blackman(1))
	c3 := float64((-1.0 / (math.Pi * 3.0)) * blackman(3))
	c5 := float64((1.0 / (math.Pi * 5.0)) * blackman(5))
	c7 := float64((-1.0 / (math.Pi * 7.0)) * blackman(7))
	sum := c1 + c3 + c5 + c7
	norm := 0.25 / sum
	hbC1 = float64(c1 * norm)
	hbC3 = float64(c3 * norm)
	hbC5 = float64(c5 * norm)
	hbC7 = float64(c7 * norm)
}

func wrap01(p float64) float64 {
	if p >= 1.0 {
		p -= math.Floor(p)
	} else if p < 0.0 {
		p -= math.Floor(p)
	}
	return p
}

func sinLookup(phase float64) float64 {
	p := wrap01(phase)
	pos := float64(p * float64(waveTableSize))
	idx := int(pos)
	frac := pos - float64(idx)
	s0 := sinTbl[idx]
	return s0 + float64(frac*(sinTbl[idx+1]-s0))
}

func readTable(tbl *[waveTableSize + 1]float64, phase float64) float64 {
	p := wrap01(phase)
	pos := float64(p * float64(waveTableSize))
	idx := int(pos)
	frac := pos - float64(idx)
	s0 := tbl[idx]
	return s0 + float64(frac*(tbl[idx+1]-s0))
}

// readSaw evaluates a strictly bandlimited sawtooth whose harmonics NEVER
// exceed maxK * f0 <= 0.41 * sampleRate, crossfading continuously across bands.
func readSaw(phase, maxK float64) float64 {
	if maxK <= float64(sawMaxK[sawMipCount-1]) {
		return float64(0.6366197723675814 * sinLookup(phase))
	}
	if maxK >= float64(sawMaxK[0]) {
		return readTable(&sawTbl[0], phase)
	}
	// On interval [sawMaxK[b+1], sawMaxK[b]], blend sawTbl[b+2] -> sawTbl[b+1]
	// so the highest active harmonic is always <= sawMaxK[b+1] <= maxK.
	for b := 0; b < sawMipCount-1; b++ {
		hiK := float64(sawMaxK[b])
		loK := float64(sawMaxK[b+1])
		if maxK >= loK {
			t := (maxK - loK) / (hiK - loK)
			vHi := readTable(&sawTbl[b+1], phase)
			var vLo float64
			if b+2 < sawMipCount {
				vLo = readTable(&sawTbl[b+2], phase)
			} else {
				vLo = float64(0.6366197723675814 * sinLookup(phase))
			}
			return vLo + float64(t*(vHi-vLo))
		}
	}
	return float64(0.6366197723675814 * sinLookup(phase))
}

// readPulse evaluates a zero-DC strictly bandlimited symmetric variable-width
// pulse wave. Shifting the two sawtooth edges symmetrically (-0.5*pw, +0.5*pw)
// keeps instantaneous pitch locked to 0.0 cents during LFO PWM sweeps.
func readPulse(phase, pw, maxK float64) float64 {
	halfPW := float64(0.5 * pw)
	a := readSaw(phase-halfPW, maxK)
	b := readSaw(phase+halfPW, maxK)
	return float64(0.58 * (a - b))
}

// readTri evaluates a strictly bandlimited triangle wave whose harmonics never
// exceed maxK * f0 <= 0.41 * sampleRate.
func readTri(phase, maxK float64) float64 {
	if maxK <= float64(triMaxK[triMipCount-1]) {
		return float64(0.8105694691387022 * sinLookup(phase))
	}
	if maxK >= float64(triMaxK[0]) {
		return readTable(&triTbl[0], phase)
	}
	for b := 0; b < triMipCount-1; b++ {
		hiK := float64(triMaxK[b])
		loK := float64(triMaxK[b+1])
		if maxK >= loK {
			t := (maxK - loK) / (hiK - loK)
			vHi := readTable(&triTbl[b+1], phase)
			var vLo float64
			if b+2 < triMipCount {
				vLo = readTable(&triTbl[b+2], phase)
			} else {
				vLo = float64(0.8105694691387022 * sinLookup(phase))
			}
			return vLo + float64(t*(vHi-vLo))
		}
	}
	return float64(0.8105694691387022 * sinLookup(phase))
}

// upperTaper returns 1.0 below 300 Hz and smoothly tapers to 0.0 by 500 Hz via
// a C1 smoothstep rolloff so upper-register notes (C5/E5/A5) stay alias-clean.
func upperTaper(freq float64) float64 {
	if freq <= 300.0 {
		return 1.0
	}
	if freq >= 500.0 {
		return 0.0
	}
	u := (freq - 300.0) / 200.0
	u2 := float64(u * u)
	return 1.0 - float64(u2*(3.0-float64(2.0*u)))
}

// halfband15 is a 15-tap Blackman-windowed 2:1 halfband FIR downsampler.
type halfband15 struct {
	z [13]float64
}

func (h *halfband15) reset() {
	h.z = [13]float64{}
}

func (h *halfband15) flush() {
	for i := range h.z {
		h.z[i] = subnormal.Flush64(h.z[i])
	}
}

// downsample accepts two consecutive 2x-rate samples (s0 even, s1 odd) and
// returns one 1x-rate filtered sample with >58 dB stopband rejection.
func (h *halfband15) downsample(s0, s1 float64) float64 {
	// Window x[0..14]: x[0]=s1, x[1]=s0, x[2..14]=z[0..12].
	out := float64(0.5 * h.z[5])
	out += float64(hbC1 * (h.z[4] + h.z[6]))
	out += float64(hbC3 * (h.z[2] + h.z[8]))
	out += float64(hbC5 * (h.z[0] + h.z[10]))
	out += float64(hbC7 * (s1 + h.z[12]))

	// Shift delay history by 2 samples.
	for i := 12; i >= 2; i-- {
		h.z[i] = h.z[i-2]
	}
	h.z[1] = s0
	h.z[0] = s1
	return out
}

// ladder4 is a 24 dB/oct Zero-Delay-Feedback 4-pole transistor ladder filter.
type ladder4 struct {
	s0, s1, s2, s3 float64
}

func (f *ladder4) reset() {
	f.s0, f.s1, f.s2, f.s3 = 0, 0, 0, 0
}

func (f *ladder4) flush() {
	f.s0 = subnormal.Flush64(f.s0)
	f.s1 = subnormal.Flush64(f.s1)
	f.s2 = subnormal.Flush64(f.s2)
	f.s3 = subnormal.Flush64(f.s3)
}

func (f *ladder4) process(x, g, k, drive, bassComp float64) float64 {
	G := g / (1.0 + g)
	G2 := float64(G * G)
	G3 := float64(G2 * G)
	G4 := float64(G2 * G2)

	S := float64(G3*f.s0) + float64(G2*f.s1) + float64(G*f.s2) + f.s3
	xComp := float64(x * (1.0 + float64(bassComp*k)))
	u := (xComp - float64(k*S)) / (1.0 + float64(k*G4))
	if drive > 1.001 {
		u = fastmath.Tanh(float64(u*drive)) / drive
	}

	v0 := float64((u - f.s0) * G)
	y0 := v0 + f.s0
	f.s0 = y0 + v0

	v1 := float64((y0 - f.s1) * G)
	y1 := v1 + f.s1
	f.s1 = y1 + v1

	v2 := float64((y1 - f.s2) * G)
	y2 := v2 + f.s2
	f.s2 = y2 + v2

	v3 := float64((y2 - f.s3) * G)
	y3 := v3 + f.s3
	f.s3 = y3 + v3
	return y3
}

// biquad is a Direct Form II Transposed biquad filter with FMA-safe rounding.
type biquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             float64
}

func (b *biquad) reset() {
	b.z1, b.z2 = 0, 0
}

func (b *biquad) flush() {
	b.z1 = subnormal.Flush64(b.z1)
	b.z2 = subnormal.Flush64(b.z2)
}

func (b *biquad) setIdentity() {
	b.b0, b.b1, b.b2, b.a1, b.a2 = 1, 0, 0, 0, 0
}

func (b *biquad) setLowpass(fc, q, sr float64) {
	if fc > float64(0.42*sr) {
		fc = float64(0.42 * sr)
	}
	if fc < 20.0 {
		fc = 20.0
	}
	w0 := 2.0 * math.Pi * fc / sr
	sn, cs := detmath.Sincos(w0)
	alpha := sn / (2.0 * q)
	a0 := 1.0 + alpha
	invA0 := 1.0 / a0
	b.b0 = float64(float64(0.5*(1.0-cs)) * invA0)
	b.b1 = float64((1.0 - cs) * invA0)
	b.b2 = b.b0
	b.a1 = float64(float64(-2.0*cs) * invA0)
	b.a2 = float64((1.0 - alpha) * invA0)
}

func (b *biquad) setPeaking(fc, q, gainDB, sr float64) {
	if fc > float64(0.42*sr) {
		fc = float64(0.42 * sr)
	}
	if fc < 40.0 {
		fc = 40.0
	}
	A := detmath.Exp10(gainDB / 40.0)
	w0 := 2.0 * math.Pi * fc / sr
	sn, cs := detmath.Sincos(w0)
	alpha := sn / (2.0 * q)
	a0 := 1.0 + alpha/A
	invA0 := 1.0 / a0
	b.b0 = float64((1.0 + float64(alpha*A)) * invA0)
	b.b1 = float64(float64(-2.0*cs) * invA0)
	b.b2 = float64((1.0 - float64(alpha*A)) * invA0)
	b.a1 = b.b1
	b.a2 = float64((1.0 - alpha/A) * invA0)
}

func (b *biquad) setBandpass(fc, q, sr float64) {
	if fc > float64(0.42*sr) {
		fc = float64(0.42 * sr)
	}
	if fc < 40.0 {
		fc = 40.0
	}
	w0 := 2.0 * math.Pi * fc / sr
	sn, cs := detmath.Sincos(w0)
	alpha := sn / (2.0 * q)
	a0 := 1.0 + alpha
	invA0 := 1.0 / a0
	b.b0 = float64(alpha * invA0)
	b.b1 = 0
	b.b2 = -b.b0
	b.a1 = float64(float64(-2.0*cs) * invA0)
	b.a2 = float64((1.0 - alpha) * invA0)
}

func (b *biquad) process(x float64) float64 {
	y := float64(b.b0*x) + b.z1
	b.z1 = float64(b.b1*x) - float64(b.a1*y) + b.z2
	b.z2 = float64(b.b2*x) - float64(b.a2*y)
	return y
}

// voice holds per-note state for both the 3 analog synth models and the 3
// studio electric keyboard models, stored inline inside Synth (0 allocs).
type voice struct {
	active   bool
	held     bool
	model    Model
	midiNote int
	age      uint64
	vel      float64
	accent   bool

	// Pitch & V/oct portamento glide state.
	currNote   float64
	targetNote float64
	glideAlpha float64

	// Analog synth oscillator phases & per-voice organic drift.
	ph1, ph2, ph3, phSub float64
	driftPhase           float64
	driftRate            float64
	driftCents           float64
	cutoffJitter         float64

	// Envelopes.
	env      float64
	envStage uint8 // 0=attack, 1=decay/sustain, 2=release
	fEnv     float64

	// Analog synth 2x filter + halfband downsampler + Juno HPF.
	ladder ladder4
	hb     halfband15
	hpfIn  float64
	hpfOut float64

	// Electric piano (Rhodes / Wurli) physical tone & strike state.
	epPhase       float64
	epSymPhase    float64
	epBellPhase   float64
	epThumpPhase  float64
	epFundEnv     float64
	epFundDecay   float64
	epH2Env       float64
	epH2Decay     float64
	epH3Env       float64
	epH3Decay     float64
	epBellEnv     float64
	epBellDecay   float64
	epThumpEnv    float64
	epThumpDecay  float64
	epBarkEnv     float64
	epBarkDecay   float64
	epToneLP      float64
	epToneLP2     float64
	epMidPeak     biquad
	epPickupDCIn  float64
	epPickupDCOut float64

	// Hammond B3 per-voice contact gates & key-click transient state.
	b3Gate       float64
	b3ClickEnv   float64
	b3ClickState float64
	b3ClickLP    float64
	b3Noise      uint32
	b3ContactAge int

	// Last stereo sample for click-free voice stealing.
	lastL, lastR float64
}

// Synth is Cicada's native-only Studio Analog Polysynth and Classic Electric
// Keys engine. New allocates once; all subsequent calls allocate zero bytes.
type Synth struct {
	sr       int
	fs       float64
	fs2      float64
	initSeed uint32
	rng      uint32
	params   Params
	clock    uint64
	frames   uint32

	// Smoothly automated control parameters (~12 ms one-pole).
	alphaCtrl float64
	toneS     float64
	resS      float64
	warmthS   float64
	chorusS   float64
	widthS    float64
	pressureS float64
	pressureT float64

	// Envelope & glide rates.
	atkAlpha     float64
	relMul       float64
	b3RelMul     float64
	b3AtkAlpha   float64
	epRhodesAtkA float64
	epWurliAtkA  float64
	stealDecay   float64
	junoHpfPole  float64
	epDcPole     float64

	// Voices and legato tracking.
	voices       [MaxVoices]voice
	lastVoiceIdx int
	lastNote     int
	hasLastNote  bool
	stealL       float64
	stealR       float64

	// Shared synth LFOs & stereo BBD chorus.
	pwmPhase      float64
	chorusLfo1    float64
	chorusLfo2    float64
	chorusBufL    [chorusBufSize]float64
	chorusBufR    [chorusBufSize]float64
	chorusHead    int
	chorusPreLP   [2]float64
	chorusPostLP  [2]float64
	chorusPreA    float64
	chorusPostA   float64
	chorusSweepAt int

	// Rhodes stereo suitcase tremolo & Wurli reed vibrato LFOs.
	tremPhase float64
	vibPhase  float64

	// Hammond B3 shared 91-tonewheel bank, single-trigger percussion,
	// 2x oversampled tube preamp, and dual-band stereo Leslie rotary speaker.
	wheelPhase      [wheelCount]float64
	wheelInc        [wheelCount]float64
	wheelGain       [wheelCount]float64
	wheelVal        [wheelCount]float64
	b3PercEnv       float64
	b3PercDecay     float64
	b3ClickDecay    float64
	b3ClickAlpha    float64
	b3HeldCount     int
	b3PrePrev       float64
	b3HighPrev      float64
	b3PreHB         halfband15
	b3SatLP         float64
	b3SatA          float64
	leslieCrossA    float64
	leslieLP1       float64
	leslieLP2       float64
	hornRing        [leslieBufSize]float64
	drumRing        [leslieBufSize]float64
	leslieHead      int
	leslieSweepAt   int
	hornPhase       float64
	drumPhase       float64
	hornSpeed       float64
	drumSpeed       float64
	hornRiseA       float64
	hornFallA       float64
	drumRiseA       float64
	drumFallA       float64
	hornToneL       float64
	hornToneR       float64
	leslieHornDelay float64
	leslieHornSwing float64
	leslieDrumDelay float64
	leslieDrumSwing float64

	// Output 15 Hz stereo DC blocker.
	dcPole float64
	dcInL  float64
	dcOutL float64
	dcInR  float64
	dcOutR float64
}

// New constructs a deterministic studio analog / electric keys synthesizer.
func New(sampleRate int, seed uint32, p Params) (*Synth, error) {
	if sampleRate < minSampleRate || sampleRate > maxSampleRate {
		return nil, validationError("analog sample rate must be between 8000 and 384000")
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	prepareTables()
	s := &Synth{
		sr:       sampleRate,
		fs:       float64(sampleRate),
		fs2:      float64(2 * sampleRate),
		initSeed: seed,
		params:   p,
	}
	s.initCoefficients()
	s.initB3Wheels()
	s.resetState()
	return s, nil
}

func (s *Synth) initCoefficients() {
	fs := s.fs
	s.alphaCtrl = 1.0 - detmath.Exp(-1.0/(0.012*fs))
	s.epRhodesAtkA = 1.0 - detmath.Exp(-2.8/(0.0025*fs))
	s.epWurliAtkA = 1.0 - detmath.Exp(-2.8/(0.0018*fs))
	s.stealDecay = detmath.Exp(-1.0 / (0.005 * fs))
	s.dcPole = detmath.Exp(-2.0 * math.Pi * 15.0 / fs)
	s.junoHpfPole = detmath.Exp(-2.0 * math.Pi * 52.0 / fs)
	s.epDcPole = detmath.Exp(-2.0 * math.Pi * 18.0 / fs)

	// BBD chorus anti-alias / warm smoothing poles.
	preFc := math.Min(7600.0, float64(0.38*fs))
	postFc := math.Min(6800.0, float64(0.36*fs))
	s.chorusPreA = 1.0 - detmath.Exp(-2.0*math.Pi*preFc/fs)
	s.chorusPostA = 1.0 - detmath.Exp(-2.0*math.Pi*postFc/fs)

	// B3 percussion, key-click, and Leslie 122 rotary constants.
	s.b3PercDecay = detmath.Exp(-1.0 / (0.135 * fs))
	s.b3ClickDecay = detmath.Exp(-1.0 / (0.0024 * fs))
	clickFc := math.Min(3200.0, float64(0.35*fs))
	s.b3ClickAlpha = 1.0 - detmath.Exp(-2.0*math.Pi*clickFc/fs)
	crossFc := math.Min(800.0, float64(0.25*fs))
	s.leslieCrossA = 1.0 - detmath.Exp(-2.0*math.Pi*crossFc/fs)
	satFc := math.Min(1100.0, float64(0.25*fs))
	s.b3SatA = 1.0 - detmath.Exp(-2.0*math.Pi*satFc/fs)
	s.hornRiseA = 1.0 - detmath.Exp(-1.0/(0.85*fs))
	s.hornFallA = 1.0 - detmath.Exp(-1.0/(1.25*fs))
	s.drumRiseA = 1.0 - detmath.Exp(-1.0/(2.8*fs))
	s.drumFallA = 1.0 - detmath.Exp(-1.0/(3.6*fs))
	s.leslieHornDelay = math.Min(float64(0.0022*fs), float64(leslieBufSize-64)*0.5)
	s.leslieHornSwing = math.Min(float64(0.00038*fs), float64(0.45*s.leslieHornDelay))
	s.leslieDrumDelay = math.Min(float64(0.0032*fs), float64(leslieBufSize-64)*0.5)
	s.leslieDrumSwing = math.Min(float64(0.00058*fs), float64(0.45*s.leslieDrumDelay))

	s.updateEnvelopeRates()
}

func (s *Synth) updateEnvelopeRates() {
	fs := s.fs
	atkSec := float64(s.params.AttackMs * 0.001)
	if atkSec < 0.001 {
		atkSec = 0.001
	}
	s.atkAlpha = 1.0 - detmath.Exp(-2.8/(atkSec*fs))

	relSec := float64(s.params.ReleaseMs * 0.001)
	if relSec < 0.010 {
		relSec = 0.010
	}
	s.relMul = detmath.Exp(-6.907755278982137 / (relSec * fs))

	// Organ key-contact onset/release tracks AttackMs / ReleaseMs musically:
	// crisp key-contact at default AttackMs <= 20 ms, smooth swell if raised.
	b3AtkSec := 0.0024
	if s.params.AttackMs > 20.0 {
		b3AtkSec = float64((s.params.AttackMs - 17.6) * 0.001)
	}
	s.b3AtkAlpha = 1.0 - detmath.Exp(-2.8/(b3AtkSec*fs))
	b3RelSec := float64((10.0 + float64(0.25*(s.params.ReleaseMs-10.0))) * 0.001)
	s.b3RelMul = detmath.Exp(-6.907755278982137 / (b3RelSec * fs))
}

func (s *Synth) nextRandU32() uint32 {
	x := s.rng
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	s.rng = x
	return x
}

func (s *Synth) nextRandBipolar() float64 {
	return float64(int32(s.nextRandU32())) / 2147483648.0
}

func (s *Synth) resetState() {
	seed := s.initSeed ^ 0x9e3779b9
	if seed == 0 {
		seed = 0x6d2b79f5
	}
	s.rng = seed
	s.clock = 0
	s.frames = 0

	s.toneS = s.params.Tone
	s.resS = s.params.Res
	s.warmthS = s.params.Warmth
	s.chorusS = s.params.Chorus
	s.widthS = s.params.Width
	s.pressureS = 0
	s.pressureT = 0

	s.lastVoiceIdx = -1
	s.lastNote = 60
	s.hasLastNote = false
	s.stealL, s.stealR = 0, 0

	for i := range s.voices {
		s.voices[i] = voice{}
		// Deterministic per-voice analog component signature (strictly bounded).
		s.voices[i].driftRate = (0.17 + float64(0.023*float64(i))) / s.fs
		s.voices[i].driftPhase = float64(i) * 0.08333333333333333
		s.voices[i].driftCents = float64(0.75 * s.nextRandBipolar())
		s.voices[i].cutoffJitter = float64(0.038 * s.nextRandBipolar())
		s.voices[i].epMidPeak.setIdentity()
	}

	s.pwmPhase = 0
	s.chorusLfo1 = 0.13
	s.chorusLfo2 = 0.41
	s.chorusBufL = [chorusBufSize]float64{}
	s.chorusBufR = [chorusBufSize]float64{}
	s.chorusHead = 0
	s.chorusPreLP = [2]float64{}
	s.chorusPostLP = [2]float64{}
	s.chorusSweepAt = 0

	s.tremPhase = 0
	s.vibPhase = 0

	s.resetB3State()

	s.dcInL, s.dcOutL = 0, 0
	s.dcInR, s.dcOutR = 0, 0
}

// Reset restores the synthesizer to its exact post-New deterministic initial state.
func (s *Synth) Reset() {
	s.updateEnvelopeRates()
	s.resetState()
}

// SetParams validates and smoothly applies updated synthesis parameters.
func (s *Synth) SetParams(p Params) error {
	if err := p.Validate(); err != nil {
		return err
	}
	s.params = p
	s.updateEnvelopeRates()
	return nil
}

// SetPressure sets continuous expressive channel pressure (aftertouch) in [0, 1].
func (s *Synth) SetPressure(p float64) {
	if math.IsNaN(p) || math.IsInf(p, 0) {
		return
	}
	if p < 0 {
		p = 0
	} else if p > 1 {
		p = 1
	}
	s.pressureT = p
}

// NoteOff releases held voices matching midiNote, or all voices when midiNote < 0.
func (s *Synth) NoteOff(midiNote int) {
	if midiNote < 0 {
		s.AllNotesOff()
		return
	}
	for i := range s.voices {
		v := &s.voices[i]
		if v.active && v.held && v.midiNote == midiNote {
			v.held = false
			v.envStage = 2
			if v.model == ModelB3 && s.b3HeldCount > 0 {
				s.b3HeldCount--
			}
		}
	}
}

// AllNotesOff cleanly releases every active voice.
func (s *Synth) AllNotesOff() {
	for i := range s.voices {
		v := &s.voices[i]
		if v.active && v.held {
			v.held = false
			v.envStage = 2
		}
	}
	s.b3HeldCount = 0
}

func (s *Synth) computeGlideAlpha() float64 {
	if s.params.GlideMs <= 0 {
		return 1.0
	}
	tau := float64(s.params.GlideMs * 0.001 * 0.28)
	if tau < 0.002 {
		tau = 0.002
	}
	return 1.0 - detmath.Exp(-1.0/(tau*s.fs))
}

// NoteOn triggers a polyphonic note or smoothly slides a legato voice when
// slide is true.
func (s *Synth) NoteOn(midiNote int, vel uint8, slide, accent bool) {
	if vel == 0 {
		s.NoteOff(midiNote)
		return
	}
	if midiNote < 12 {
		midiNote = 12
	} else if midiNote > 120 {
		midiNote = 120
	}
	if vel > 127 {
		vel = 127
	}
	velNorm := float64(vel) / 127.0
	model := s.params.Model

	// Legato slide: retarget the most recently active matching voice smoothly
	// without resetting oscillator phase or clicking.
	if slide && s.lastVoiceIdx >= 0 && s.lastVoiceIdx < MaxVoices {
		lv := &s.voices[s.lastVoiceIdx]
		if lv.active && lv.model == model {
			lv.midiNote = midiNote
			lv.targetNote = float64(midiNote)
			lv.held = true
			lv.vel = velNorm
			lv.accent = accent
			lv.glideAlpha = s.computeGlideAlpha()
			if lv.glideAlpha >= 1.0 {
				// Even with GlideMs == 0, apply tiny 6 ms click-free legato transition.
				lv.glideAlpha = 1.0 - detmath.Exp(-1.0/(0.006*s.fs))
			}
			if lv.envStage == 2 {
				lv.envStage = 0
			}
			if accent && lv.fEnv < 0.9 {
				lv.fEnv = 0.9
			}
			s.lastNote = midiNote
			s.hasLastNote = true
			return
		}
	}

	slot := s.allocateVoice()
	v := &s.voices[slot]
	if v.active {
		// Capture last stereo energy into exponential steal tail to prevent clicks.
		s.stealL += v.lastL
		s.stealR += v.lastR
		if v.held && v.model == ModelB3 && s.b3HeldCount > 0 {
			s.b3HeldCount--
		}
	}

	s.clock++
	// Preserve per-voice analog component signature across triggers.
	dRate, dPhase, dCents, cJitter := v.driftRate, v.driftPhase, v.driftCents, v.cutoffJitter
	*v = voice{
		active:       true,
		held:         true,
		model:        model,
		midiNote:     midiNote,
		age:          s.clock,
		vel:          velNorm,
		accent:       accent,
		currNote:     float64(midiNote),
		targetNote:   float64(midiNote),
		glideAlpha:   1.0,
		driftRate:    dRate,
		driftPhase:   dPhase,
		driftCents:   dCents,
		cutoffJitter: cJitter,
	}

	if slide && s.hasLastNote && s.params.GlideMs > 0 {
		v.currNote = float64(s.lastNote)
		v.glideAlpha = s.computeGlideAlpha()
	}

	if model == ModelProphet || model == ModelJuno || model == ModelMoog {
		s.triggerSynthVoice(v, slot)
	} else {
		s.triggerKeysVoice(v, midiNote, velNorm, accent)
	}

	s.lastVoiceIdx = slot
	s.lastNote = midiNote
	s.hasLastNote = true
}

func (s *Synth) allocateVoice() int {
	// 1. Prefer a free voice.
	for i := range s.voices {
		if !s.voices[i].active {
			return i
		}
	}
	// 2. Otherwise steal the quietest releasing voice.
	bestRel := -1
	bestEnv := 1e9
	for i := range s.voices {
		v := &s.voices[i]
		if !v.held && v.env < bestEnv {
			bestEnv = v.env
			bestRel = i
		}
	}
	if bestRel >= 0 {
		return bestRel
	}
	// 3. Otherwise steal the oldest active voice.
	oldest := 0
	oldestAge := s.voices[0].age
	for i := 1; i < MaxVoices; i++ {
		if s.voices[i].age < oldestAge {
			oldestAge = s.voices[i].age
			oldest = i
		}
	}
	return oldest
}

func (s *Synth) triggerSynthVoice(v *voice, slot int) {
	// Stagger initial phase across voice slots so chords sound organic, while
	// keeping oscillators within a voice loosely aligned so attacks stay fat
	// and never begin in fundamental phase cancellation.
	basePh := float64(float64(slot)*0.173) + float64(0.15*s.nextRandBipolar())
	v.ph1 = wrap01(basePh)
	v.ph2 = wrap01(v.ph1 + 0.04 + float64(0.03*s.nextRandBipolar()))
	v.ph3 = wrap01(v.ph1 - 0.04 + float64(0.03*s.nextRandBipolar()))
	v.phSub = wrap01(float64(v.ph1 * 0.5))
	v.env = 0
	v.envStage = 0
	v.fEnv = 0
	v.ladder.reset()
	v.hb.reset()
	v.hpfIn, v.hpfOut = 0, 0
}

func (s *Synth) renderSynthVoice(v *voice, slot int) (float64, float64) {
	// Advance V/oct pitch glide.
	if v.currNote != v.targetNote {
		v.currNote += float64(v.glideAlpha * (v.targetNote - v.currNote))
		if math.Abs(v.targetNote-v.currNote) < 1e-5 {
			v.currNote = v.targetNote
		}
	}

	// Amp envelope.
	var sustainLvl, decayRate, fDecayRate, fSustain float64
	switch v.model {
	case ModelProphet:
		sustainLvl = 0.74
		decayRate = 0.42
		fDecayRate = 0.36
		fSustain = 0.34
	case ModelJuno:
		sustainLvl = 0.80
		decayRate = 0.52
		fDecayRate = 0.44
		fSustain = 0.40
	default: // ModelMoog
		sustainLvl = 0.72
		decayRate = 0.30
		fDecayRate = 0.22
		fSustain = 0.22
	}

	switch v.envStage {
	case 0: // Attack
		v.env += float64(s.atkAlpha * (1.06 - v.env))
		if v.env >= 1.0 {
			v.env = 1.0
			v.envStage = 1
		}
		v.fEnv += float64(s.atkAlpha * (1.06 - v.fEnv))
		if v.fEnv > 1.0 {
			v.fEnv = 1.0
		}
	case 1: // Decay -> Sustain
		decA := 1.0 / float64(decayRate*s.fs)
		v.env += float64(decA * (sustainLvl - v.env))
		fDecA := 1.0 / float64(fDecayRate*s.fs)
		v.fEnv += float64(fDecA * (fSustain - v.fEnv))
	default: // Release
		v.env = float64(v.env * s.relMul)
		v.fEnv = float64(v.fEnv * s.relMul)
		if v.env < 1e-6 {
			v.env = 0
			v.fEnv = 0
			v.active = false
			v.lastL, v.lastR = 0, 0
			return 0, 0
		}
	}

	// Base fundamental frequency via exact deterministic Exp2.
	baseFreq := float64(440.0 * fastmath.Exp2Finite((v.currNote-69.0)/12.0))

	// Per-voice slow analog drift (Prophet & Moog only; Juno DCO stays rock-solid).
	driftCents := 0.0
	if v.model == ModelProphet || v.model == ModelMoog {
		v.driftPhase = wrap01(v.driftPhase + v.driftRate)
		slowDrift := float64(0.45 * sinLookup(v.driftPhase))
		driftCents = float64((v.driftCents + slowDrift) * s.warmthS)
		if v.model == ModelMoog {
			driftCents = float64(driftCents * 0.75)
		}
	}
	f0 := float64(baseFreq * fastmath.Exp2Finite(driftCents/1200.0))

	// Strictly bandlimited harmonic ceiling: never exceed 0.41 * sampleRate.
	maxK := float64(0.41*s.fs) / f0
	maxKSub := float64(0.41*s.fs) / float64(0.5*f0)
	taper := upperTaper(f0)

	// Oscillator detune tapers smoothly in cents above C5 so high chords stay
	// crystalline and harmonic spacing stays tight.
	detuneScale := 0.28 + float64(0.72*taper)

	// Filter cutoff, resonance, and ladder drive per model.
	tone := s.toneS
	res := s.resS
	warmth := s.warmthS
	press := s.pressureS

	velOpen := 0.42 + float64(0.58*v.vel)
	accentBoost := 0.0
	if v.accent {
		accentBoost = 0.34
	}

	var baseCutHz, envOct, keyTrack, kRes, drive, bassComp, voiceGain, panScale float64
	switch v.model {
	case ModelProphet:
		// Warm dual-VCO polysynth: base cutoff 165 Hz .. 9500 Hz + expressive brass env.
		baseCutHz = float64(165.0 * fastmath.Exp2Finite(float64(5.85*tone)))
		envOct = float64((1.7 + accentBoost) * velOpen)
		keyTrack = 0.58
		kRes = float64(3.48 * res)
		drive = 1.0 + float64(float64(1.35*warmth)*taper)
		bassComp = 0.20
		voiceGain = 0.55
		panScale = 0.78
	case ModelJuno:
		// Silky liquid IR3109 filter: slightly brighter, cleaner, wide stereo bloom.
		baseCutHz = float64(210.0 * fastmath.Exp2Finite(float64(5.40*tone)))
		envOct = float64((1.45 + float64(0.75*accentBoost)) * velOpen)
		keyTrack = 0.65
		kRes = float64(3.38 * res)
		drive = 1.0 + float64(float64(0.65*warmth)*taper)
		bassComp = 0.24
		voiceGain = 0.56
		panScale = 0.62
	default: // ModelMoog
		// Fat saturated 3-osc transistor ladder lead/bass: punchier contour & drive.
		baseCutHz = float64(135.0 * fastmath.Exp2Finite(float64(5.75*tone)))
		envOct = float64((2.35 + float64(1.3*accentBoost)) * velOpen)
		keyTrack = 0.50
		kRes = float64(3.64 * res)
		drive = 1.0 + float64(float64(2.15*warmth)*taper)
		if v.accent {
			drive += float64(0.55 * taper)
		}
		bassComp = 0.14
		voiceGain = 0.58
		panScale = 0.28
	}

	// Combine cutoff, keyboard tracking, filter envelope, pressure, and subtle
	// per-voice analog component variance.
	ktRatio := fastmath.Exp2Finite(float64(keyTrack * (v.currNote - 60.0) / 12.0))
	envRatio := fastmath.Exp2Finite(float64(envOct*v.fEnv) + float64(1.35*press))
	jitter := 1.0
	if v.model == ModelProphet {
		jitter = 1.0 + float64(v.cutoffJitter*warmth)
	}
	fc := float64(float64(baseCutHz*ktRatio) * float64(envRatio*jitter))
	maxCut := math.Min(17500.0, float64(0.39*s.fs))
	if fc > maxCut {
		fc = maxCut
	} else if fc < 28.0 {
		fc = 28.0
	}
	g := fastmath.TanSmall(math.Pi * fc / s.fs2)

	// Run oscillators + ZDF 4-pole ladder filter at 2x internal sample rate,
	// then downsample with our 15-tap Blackman halfband FIR.
	invFs2 := 1.0 / s.fs2
	var sub0, sub1 float64

	switch v.model {
	case ModelProphet:
		// Amplitude-weighted symmetric detune (-0.40/+0.60 around 0.64/0.42 mix)
		// keeps weighted pitch center locked to 0.0 cents while preventing
		// equal-amplitude phase cancellation nulls.
		detSpread := float64((5.2 + float64(3.6*warmth)) * detuneScale)
		inc1 := float64(float64(f0*fastmath.Exp2Finite(float64(-0.40*detSpread)/1200.0)) * invFs2)
		inc2 := float64(float64(f0*fastmath.Exp2Finite(float64(0.60*detSpread)/1200.0)) * invFs2)
		slotOff := float64(float64(slot) * 0.09)
		pw := 0.44 + float64(0.10*sinLookup(s.pwmPhase+slotOff))
		for step := 0; step < 2; step++ {
			v.ph1 = wrap01(v.ph1 + inc1)
			v.ph2 = wrap01(v.ph2 + inc2)
			oscA := float64(0.76*readSaw(v.ph1, maxK)) + float64(0.24*readTri(v.ph1, maxK))
			oscB := float64(0.62*readSaw(v.ph2, maxK)) + float64(0.38*readPulse(v.ph2, pw, maxK))
			raw := float64(0.64*oscA) + float64(0.42*oscB)
			y := v.ladder.process(raw, g, kRes, drive, bassComp)
			if step == 0 {
				sub0 = y
			} else {
				sub1 = y
			}
		}

	case ModelJuno:
		inc := float64(f0 * invFs2)
		incSub := float64(float64(0.5*f0) * invFs2)
		pw := 0.50 + float64(0.22*sinLookup(s.pwmPhase))
		// Gentle pitch-aware sub balance so bass/mid chords have lush sub weight
		// while upper notes preserve crisp fundamental presence.
		subLvl := 0.28
		if f0 > 480.0 {
			subLvl = 0.22
		}
		for step := 0; step < 2; step++ {
			v.ph1 = wrap01(v.ph1 + inc)
			v.phSub = wrap01(v.phSub + incSub)
			saw := readSaw(v.ph1, maxK)
			pls := readPulse(v.ph1, pw, maxK)
			subSq := readPulse(v.phSub, 0.5, maxKSub)
			raw := float64(0.46*saw) + float64(0.48*pls) + float64(subLvl*subSq)
			y := v.ladder.process(raw, g, kRes, drive, bassComp)
			if step == 0 {
				sub0 = y
			} else {
				sub1 = y
			}
		}

	default: // ModelMoog
		detCents := float64((3.6 + float64(2.6*warmth)) * detuneScale)
		inc1 := float64(f0 * invFs2)
		inc2 := float64(float64(f0*fastmath.Exp2Finite(-detCents/1200.0)) * invFs2)
		inc3 := float64(float64(f0*fastmath.Exp2Finite(detCents/1200.0)) * invFs2)
		incSub := float64(float64(0.5*f0) * invFs2)
		subMix := 0.0
		if v.currNote >= 45.0 {
			subMix = 0.18
		}
		for step := 0; step < 2; step++ {
			v.ph1 = wrap01(v.ph1 + inc1)
			v.ph2 = wrap01(v.ph2 + inc2)
			v.ph3 = wrap01(v.ph3 + inc3)
			v.phSub = wrap01(v.phSub + incSub)
			o1 := readSaw(v.ph1, maxK)
			o2 := float64(0.75*readSaw(v.ph2, maxK)) + float64(0.25*readPulse(v.ph2, 0.36, maxK))
			o3 := float64(0.65*readSaw(v.ph3, maxK)) + float64(0.35*readTri(v.ph3, maxK))
			raw := float64(0.50*o1) + float64(0.30*o2) + float64(0.30*o3)
			if subMix > 0 {
				raw += float64(subMix * readTri(v.phSub, maxKSub))
			}
			y := v.ladder.process(raw, g, kRes, drive, bassComp)
			if step == 0 {
				sub0 = y
			} else {
				sub1 = y
			}
		}
	}

	out := v.hb.downsample(sub0, sub1)

	// Iconic Juno gentle bass-tightening HPF (~52 Hz) for clean mix placement.
	if v.model == ModelJuno {
		hOut := (out - v.hpfIn) + float64(s.junoHpfPole*v.hpfOut)
		v.hpfIn = out
		v.hpfOut = hOut
		out = float64(0.35*out) + float64(0.65*hOut)
	}

	// Velocity-responsive amplitude scaling + smooth pressure swell.
	velAmp := 0.38 + float64(0.62*v.vel)
	if v.accent {
		velAmp = float64(velAmp * 1.12)
	}
	amp := float64(float64(v.env*velAmp) * float64(voiceGain*(1.0+float64(0.14*press))))
	sig := float64(out * amp)

	// Equal-power stereo voice pan scaled by Width.
	pan := float64(voicePanTable[slot] * float64(panScale*s.widthS))
	// Narrow low bass slightly below C3 so bottom end remains punchy & mono-tight.
	if v.currNote < 48.0 {
		bassKeep := math.Max(0.25, (v.currNote-24.0)/24.0)
		pan = float64(pan * bassKeep)
	}
	angle := float64(0.25 * (pan + 1.0)) // 0..0.5 cycles -> 0..pi/2
	gL := sinLookup(0.25 - float64(0.5*angle))
	gR := sinLookup(float64(0.5 * angle))
	// Normalized so pan=0 gives exact (0.7071, 0.7071) * sqrt(2) = (1, 1).
	l := float64(sig * float64(math.Sqrt2*gL))
	r := float64(sig * float64(math.Sqrt2*gR))
	v.lastL, v.lastR = l, r
	return l, r
}

func readDelayInterp(buf *[chorusBufSize]float64, head int, delaySamples float64) float64 {
	if delaySamples < 1.0 {
		delaySamples = 1.0
	} else if delaySamples > float64(chorusBufSize-3) {
		delaySamples = float64(chorusBufSize - 3)
	}
	n := int(delaySamples)
	frac := delaySamples - float64(n)
	i0 := (head - n) & chorusBufMask
	i1 := (i0 - 1) & chorusBufMask
	s0 := buf[i0]
	return s0 + float64(frac*(buf[i1]-s0))
}

// processChorus applies lush stereo BBD chorus for Prophet, Juno, and Moog.
// Always feeds the delay lines so enabling/sweeping Chorus live is 100% click-free.
func (s *Synth) processChorus(inL, inR float64, model Model) (float64, float64) {
	// Pre-BBD warm anti-alias LP.
	s.chorusPreLP[0] += float64(s.chorusPreA * (inL - s.chorusPreLP[0]))
	s.chorusPreLP[1] += float64(s.chorusPreA * (inR - s.chorusPreLP[1]))
	s.chorusBufL[s.chorusHead] = s.chorusPreLP[0]
	s.chorusBufR[s.chorusHead] = s.chorusPreLP[1]

	var rate1, rate2, baseL, baseR, depth1, depth2, wetScale float64
	if model == ModelJuno {
		// Iconic Juno-106 dual anti-phase BBD stereo chorus!
		rate1 = 0.51 / s.fs
		rate2 = 0.86 / s.fs
		baseL = float64(0.0038 * s.fs)
		baseR = float64(0.0041 * s.fs)
		depth1 = float64(0.0017 * s.fs)
		depth2 = float64(0.0009 * s.fs)
		wetScale = 0.78
	} else if model == ModelProphet {
		rate1 = 0.39 / s.fs
		rate2 = 0.57 / s.fs
		baseL = float64(0.0072 * s.fs)
		baseR = float64(0.0089 * s.fs)
		depth1 = float64(0.0021 * s.fs)
		depth2 = float64(0.0011 * s.fs)
		wetScale = 0.60
	} else { // ModelMoog — subtle focused stereo dimension
		rate1 = 0.43 / s.fs
		rate2 = 0.67 / s.fs
		baseL = float64(0.0064 * s.fs)
		baseR = float64(0.0078 * s.fs)
		depth1 = float64(0.0015 * s.fs)
		depth2 = float64(0.0008 * s.fs)
		wetScale = 0.45
	}

	s.chorusLfo1 = wrap01(s.chorusLfo1 + rate1)
	s.chorusLfo2 = wrap01(s.chorusLfo2 + rate2)

	// Triangle-softened sine LFOs for classic BBD chorus glide.
	lfo1L := sinLookup(s.chorusLfo1)
	lfo1R := -lfo1L // anti-phase L/R creates wide Juno/BBD bloom!
	lfo2L := sinLookup(s.chorusLfo2)
	lfo2R := sinLookup(s.chorusLfo2 + 0.25)

	// Scale modulation depth softly with chorusS so subtle settings stay rich & pitch-stable.
	modAmt := 0.45 + float64(0.55*s.chorusS)
	dL := baseL + float64(modAmt*(float64(depth1*lfo1L)+float64(depth2*lfo2L)))
	dR := baseR + float64(modAmt*(float64(depth1*lfo1R)+float64(depth2*lfo2R)))

	tapL := readDelayInterp(&s.chorusBufL, s.chorusHead, dL)
	tapR := readDelayInterp(&s.chorusBufR, s.chorusHead, dR)
	s.chorusHead = (s.chorusHead + 1) & chorusBufMask

	// Post-BBD warm bucket-brigade smoothing LP.
	s.chorusPostLP[0] += float64(s.chorusPostA * (tapL - s.chorusPostLP[0]))
	s.chorusPostLP[1] += float64(s.chorusPostA * (tapR - s.chorusPostLP[1]))

	wetL := s.chorusPostLP[0]
	wetR := s.chorusPostLP[1]
	// On Juno, feed cross-mixed L/R into wet taps for unmistakable wide stereo bloom.
	if model == ModelJuno {
		monoTap := float64(0.5 * (wetL + wetR))
		sideTap := float64(0.5 * (wetL - wetR))
		wetL = monoTap + float64(1.28*sideTap)
		wetR = monoTap - float64(1.28*sideTap)
	}

	// Collapse stereo difference smoothly to mono as Width -> 0.
	wetMid := float64(0.5 * (wetL + wetR))
	wetSide := float64(0.5 * (wetL - wetR))
	wetL = wetMid + float64(s.widthS*wetSide)
	wetR = wetMid - float64(s.widthS*wetSide)

	mix := float64(s.chorusS * wetScale)
	// Subtle level compensation so chorus bloom doesn't spike headroom.
	dryGain := 1.0 - float64(0.32*mix)
	outL := float64(dryGain*inL) + float64(mix*wetL)
	outR := float64(dryGain*inR) + float64(mix*wetR)
	return outL, outR
}

// softLimitHeadroom is strictly linear (y = x, 0 distortion, 0 aliasing) up to
// |x| <= 0.72 and smoothly asymptotes to 0.94 so dense 12-voice chords stay
// cleanly under 0.96 peak.
func softLimitHeadroom(x float64) float64 {
	const knee = 0.72
	const ceil = 0.22 // knee + ceil = 0.94 < 0.96
	if x > knee {
		return knee + float64(ceil*fastmath.Tanh((x-knee)/ceil))
	}
	if x < -knee {
		return -knee - float64(ceil*fastmath.Tanh((-x-knee)/ceil))
	}
	return x
}

func (s *Synth) flushSubnormals() {
	s.toneS = subnormal.Flush64(s.toneS)
	s.resS = subnormal.Flush64(s.resS)
	s.warmthS = subnormal.Flush64(s.warmthS)
	s.chorusS = subnormal.Flush64(s.chorusS)
	s.widthS = subnormal.Flush64(s.widthS)
	s.pressureS = subnormal.Flush64(s.pressureS)

	s.stealL = subnormal.Flush64(s.stealL)
	s.stealR = subnormal.Flush64(s.stealR)
	s.dcInL = subnormal.Flush64(s.dcInL)
	s.dcOutL = subnormal.Flush64(s.dcOutL)
	s.dcInR = subnormal.Flush64(s.dcInR)
	s.dcOutR = subnormal.Flush64(s.dcOutR)

	s.chorusPreLP[0] = subnormal.Flush64(s.chorusPreLP[0])
	s.chorusPreLP[1] = subnormal.Flush64(s.chorusPreLP[1])
	s.chorusPostLP[0] = subnormal.Flush64(s.chorusPostLP[0])
	s.chorusPostLP[1] = subnormal.Flush64(s.chorusPostLP[1])

	// Sweep a 256-slot slice of the chorus ring buffers each sweep interval.
	base := s.chorusSweepAt
	for i := 0; i < subnormal.SweepFrames; i++ {
		idx := (base + i) & chorusBufMask
		s.chorusBufL[idx] = subnormal.Flush64(s.chorusBufL[idx])
		s.chorusBufR[idx] = subnormal.Flush64(s.chorusBufR[idx])
	}
	s.chorusSweepAt = (base + subnormal.SweepFrames) & chorusBufMask

	// Flush B3 / Leslie states and a 256-slot slice of Leslie delay rings.
	s.b3PercEnv = subnormal.Flush64(s.b3PercEnv)
	s.b3PrePrev = subnormal.Flush64(s.b3PrePrev)
	s.b3HighPrev = subnormal.Flush64(s.b3HighPrev)
	s.b3SatLP = subnormal.Flush64(s.b3SatLP)
	s.b3PreHB.flush()
	s.leslieLP1 = subnormal.Flush64(s.leslieLP1)
	s.leslieLP2 = subnormal.Flush64(s.leslieLP2)
	s.hornToneL = subnormal.Flush64(s.hornToneL)
	s.hornToneR = subnormal.Flush64(s.hornToneR)
	lBase := s.leslieSweepAt
	for i := 0; i < subnormal.SweepFrames; i++ {
		idx := (lBase + i) & leslieBufMask
		s.hornRing[idx] = subnormal.Flush64(s.hornRing[idx])
		s.drumRing[idx] = subnormal.Flush64(s.drumRing[idx])
	}
	s.leslieSweepAt = (lBase + subnormal.SweepFrames) & leslieBufMask

	for i := range s.voices {
		v := &s.voices[i]
		if !v.active {
			continue
		}
		v.env = subnormal.Flush64(v.env)
		v.fEnv = subnormal.Flush64(v.fEnv)
		v.ladder.flush()
		v.hb.flush()
		v.hpfIn = subnormal.Flush64(v.hpfIn)
		v.hpfOut = subnormal.Flush64(v.hpfOut)
		v.epFundEnv = subnormal.Flush64(v.epFundEnv)
		v.epH2Env = subnormal.Flush64(v.epH2Env)
		v.epH3Env = subnormal.Flush64(v.epH3Env)
		v.epBellEnv = subnormal.Flush64(v.epBellEnv)
		v.epThumpEnv = subnormal.Flush64(v.epThumpEnv)
		v.epBarkEnv = subnormal.Flush64(v.epBarkEnv)
		v.epToneLP = subnormal.Flush64(v.epToneLP)
		v.epToneLP2 = subnormal.Flush64(v.epToneLP2)
		v.epMidPeak.flush()
		v.epPickupDCIn = subnormal.Flush64(v.epPickupDCIn)
		v.epPickupDCOut = subnormal.Flush64(v.epPickupDCOut)
		v.b3Gate = subnormal.Flush64(v.b3Gate)
		v.b3ClickEnv = subnormal.Flush64(v.b3ClickEnv)
		v.b3ClickState = subnormal.Flush64(v.b3ClickState)
		v.b3ClickLP = subnormal.Flush64(v.b3ClickLP)
	}
}

// NextStereo renders one deterministic stereo sample pair with zero heap
// allocations and zero subnormal float32 output leaks.
func (s *Synth) NextStereo() (float32, float32) {
	// Smooth continuous controls over ~12 ms.
	s.toneS += float64(s.alphaCtrl * (s.params.Tone - s.toneS))
	s.resS += float64(s.alphaCtrl * (s.params.Res - s.resS))
	s.warmthS += float64(s.alphaCtrl * (s.params.Warmth - s.warmthS))
	s.chorusS += float64(s.alphaCtrl * (s.params.Chorus - s.chorusS))
	s.widthS += float64(s.alphaCtrl * (s.params.Width - s.widthS))
	s.pressureS += float64(s.alphaCtrl * (s.pressureT - s.pressureS))

	// Shared synth PWM LFO (~0.66 Hz).
	s.pwmPhase = wrap01(s.pwmPhase + 0.66/s.fs)

	// Check if B3 tonewheels are needed this frame.
	needB3 := s.params.Model == ModelB3
	if !needB3 {
		for i := range s.voices {
			if s.voices[i].active && s.voices[i].model == ModelB3 {
				needB3 = true
				break
			}
		}
	}
	if needB3 {
		s.stepB3Wheels()
	}

	// Render active voices into synth/EP stereo bus and B3 mono bus.
	sumL := s.stealL
	sumR := s.stealR
	s.stealL = float64(s.stealL * s.stealDecay)
	s.stealR = float64(s.stealR * s.stealDecay)

	b3Sum := 0.0
	for i := range s.voices {
		v := &s.voices[i]
		if !v.active {
			continue
		}
		switch v.model {
		case ModelProphet, ModelJuno, ModelMoog:
			vl, vr := s.renderSynthVoice(v, i)
			sumL += vl
			sumR += vr
		case ModelRhodes:
			vl, vr := s.renderRhodesVoice(v, i)
			sumL += vl
			sumR += vr
		case ModelWurli:
			vl, vr := s.renderWurliVoice(v, i)
			sumL += vl
			sumR += vr
		case ModelB3:
			b3Sum += s.renderB3Voice(v)
		}
	}

	// Apply model-authentic master spatial / modulation stage.
	// If any B3 voice is still releasing after a live Model switch, fold its
	// tail cleanly into the stereo sum so it never drops abruptly.
	if s.params.Model != ModelB3 && b3Sum != 0 {
		sumL += b3Sum
		sumR += b3Sum
	}
	var outL, outR float64
	switch s.params.Model {
	case ModelProphet, ModelJuno, ModelMoog:
		outL, outR = s.processChorus(sumL, sumR, s.params.Model)
	case ModelRhodes:
		outL, outR = s.processRhodesTremolo(sumL, sumR)
	case ModelWurli:
		outL, outR = s.processWurliVibrato(sumL, sumR)
	case ModelB3:
		b3L, b3R := s.processB3Master(b3Sum)
		outL = sumL + b3L
		outR = sumR + b3R
	}

	// 15 Hz stereo DC blocker.
	yL := (outL - s.dcInL) + float64(s.dcPole*s.dcOutL)
	s.dcInL = outL
	s.dcOutL = yL

	yR := (outR - s.dcInR) + float64(s.dcPole*s.dcOutR)
	s.dcInR = outR
	s.dcOutR = yR

	// Transparent soft-knee headroom protection (linear below 0.72, max < 0.95).
	yL = softLimitHeadroom(yL)
	yR = softLimitHeadroom(yR)

	s.frames++
	if s.frames%subnormal.SweepFrames == 0 {
		s.flushSubnormals()
	}

	return subnormal.Flush(float32(yL)), subnormal.Flush(float32(yR))
}
