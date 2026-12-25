//go:build !tinygo

package granular

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// StudioEnabled reports whether the native-only studio ambient cloud, shimmer,
// warmth, and stereo width extensions are compiled in.
const StudioEnabled = true

// StudioParams configures the opt-in native-only studio ambient cloud, octave
// shimmer, analog warmth, and stereo dispersion controls. DefaultStudioParams
// selects the exact legacy granular engine.
type StudioParams struct {
	Shimmer float64 `json:",omitempty"` // 0..1; probability/blend of smooth octave-up (+12 st) shimmer grains
	Warmth  float64 `json:",omitempty"` // 0..1; warm analog soft-clip, low-mid fullness, and 15 Hz DC blocker
	Width   float64 `json:",omitempty"` // 0..1; true stereo per-grain pan dispersion + subtle stereo decorrelation
}

// DefaultStudioParams returns the neutral defaults matching the exact legacy
// granular engine.
func DefaultStudioParams() StudioParams {
	return StudioParams{
		Shimmer: 0,
		Warmth:  0,
		Width:   0,
	}
}

// IsLegacy reports whether p selects the exact legacy granular path.
func (p StudioParams) IsLegacy() bool {
	return p == DefaultStudioParams()
}

// Validate checks finiteness and [0, 1] range for all studio controls.
func (p StudioParams) Validate() error {
	for _, v := range [...]float64{p.Shimmer, p.Warmth, p.Width} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return Error("granular studio parameter must be finite")
		}
	}
	if p.Shimmer < 0 || p.Shimmer > 1 {
		return Error("granular studio shimmer is out of range")
	}
	if p.Warmth < 0 || p.Warmth > 1 {
		return Error("granular studio warmth is out of range")
	}
	if p.Width < 0 || p.Width > 1 {
		return Error("granular studio width is out of range")
	}
	return nil
}

const (
	studioSmoothSec   = 0.012
	studioButterQ     = 0.7071067811865476
	studioRNGSeed     = uint64(0x73747564696f4772)
	studioWarmDrive   = 1.35
	studioWarmBias    = 0.34
	studioSmoothSnap  = 1e-6
	studioShimmerRate = 2.0
)

var (
	// Olli Niemitalo's 4-section 2nd-order allpass Hilbert quadrature pair
	// (c_k = a_k^2 for H_k(z) = (z^-2 - c_k) / (1 - c_k * z^-2); branch A
	// includes a 1-sample delay z^-1). Phase difference is 90 +/- 0.7 degrees
	// across 0.001..0.499 * sampleRate with exact unity magnitude everywhere.
	studioHilbertCoeffA = [4]float64{
		0.47940086558884,
		0.8762184935393101,
		0.9765975895081993,
		0.9974992559355491,
	}
	studioHilbertCoeffB = [4]float64{
		0.16175849836770106,
		0.7330289323414905,
		0.9453497003291133,
		0.9905991566845292,
	}
)

// studioBiquad is a deterministic stereo Direct Form II Transposed biquad
// whose products are explicitly rounded before addition/subtraction to prevent
// FMA contraction on arm64 and amd64/v3.
type studioBiquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             [2]float64
}

func designStudioButterworthLP(rate, freqHz float64) studioBiquad {
	w := float64(2.0*math.Pi*freqHz) / rate
	s, c := detmath.Sincos(w)
	alpha := s / float64(2.0*studioButterQ)
	a0 := 1.0 + alpha
	half := float64((1.0 - c) * 0.5)
	return studioBiquad{
		b0: half / a0,
		b1: (1.0 - c) / a0,
		b2: half / a0,
		a1: float64(-2.0*c) / a0,
		a2: (1.0 - alpha) / a0,
	}
}

func designStudioBPF(rate, freqHz, q float64) studioBiquad {
	w := float64(2.0*math.Pi*freqHz) / rate
	s, c := detmath.Sincos(w)
	alpha := s / float64(2.0*q)
	a0 := 1.0 + alpha
	return studioBiquad{
		b0: alpha / a0,
		b1: 0,
		b2: -alpha / a0,
		a1: float64(-2.0*c) / a0,
		a2: (1.0 - alpha) / a0,
	}
}

func (f *studioBiquad) process(x float64, ch int) float64 {
	y := float64(f.b0*x) + f.z1[ch]
	f.z1[ch] = float64(f.b1*x) - float64(f.a1*y) + f.z2[ch]
	f.z2[ch] = float64(f.b2*x) - float64(f.a2*y)
	return y
}

func (f *studioBiquad) reset() {
	f.z1 = [2]float64{}
	f.z2 = [2]float64{}
}

func (f *studioBiquad) flush() {
	f.z1[0] = subnormal.Flush64(f.z1[0])
	f.z1[1] = subnormal.Flush64(f.z1[1])
	f.z2[0] = subnormal.Flush64(f.z2[0])
	f.z2[1] = subnormal.Flush64(f.z2[1])
}

func (f *studioBiquad) silent() bool {
	return f.z1 == [2]float64{} && f.z2 == [2]float64{}
}

// studioHP1 is a deterministic stereo 1st-order bilinear highpass filter.
type studioHP1 struct {
	b0, b1, a1 float64
	z1         [2]float64
}

func designStudioHP1(rate, freqHz float64) studioHP1 {
	s, c := detmath.Sincos(float64(math.Pi*freqHz) / rate)
	k := s / c
	inv := 1.0 / (1.0 + k)
	return studioHP1{
		b0: inv,
		b1: -inv,
		a1: float64((k - 1.0) * inv),
	}
}

func (f *studioHP1) process(x float64, ch int) float64 {
	y := float64(f.b0*x) + f.z1[ch]
	f.z1[ch] = float64(f.b1*x) - float64(f.a1*y)
	return y
}

func (f *studioHP1) reset() {
	f.z1 = [2]float64{}
}

func (f *studioHP1) flush() {
	f.z1[0] = subnormal.Flush64(f.z1[0])
	f.z1[1] = subnormal.Flush64(f.z1[1])
}

func (f *studioHP1) silent() bool {
	return f.z1 == [2]float64{}
}

// studioHilbert4 is a 4-section 2nd-order allpass chain used in a 90-degree
// quadrature stereo decorrelator pair (zero L/R tilt, 100% mono-compatible).
type studioHilbert4 struct {
	x1, x2 [4]float64
	y1, y2 [4]float64
	delay1 float64
}

func (h *studioHilbert4) processA(x float64) float64 {
	in := x
	for i := 0; i < 4; i++ {
		c := studioHilbertCoeffA[i]
		y := float64(c*(h.y2[i]-in)) + h.x2[i]
		h.x2[i] = h.x1[i]
		h.x1[i] = in
		h.y2[i] = h.y1[i]
		h.y1[i] = y
		in = y
	}
	out := h.delay1
	h.delay1 = in
	return out
}

func (h *studioHilbert4) processB(x float64) float64 {
	in := x
	for i := 0; i < 4; i++ {
		c := studioHilbertCoeffB[i]
		y := float64(c*(h.y2[i]-in)) + h.x2[i]
		h.x2[i] = h.x1[i]
		h.x1[i] = in
		h.y2[i] = h.y1[i]
		h.y1[i] = y
		in = y
	}
	return in
}

func (h *studioHilbert4) reset() {
	*h = studioHilbert4{}
}

func (h *studioHilbert4) flush() {
	for i := 0; i < 4; i++ {
		h.x1[i] = subnormal.Flush64(h.x1[i])
		h.x2[i] = subnormal.Flush64(h.x2[i])
		h.y1[i] = subnormal.Flush64(h.y1[i])
		h.y2[i] = subnormal.Flush64(h.y2[i])
	}
	h.delay1 = subnormal.Flush64(h.delay1)
}

func (h *studioHilbert4) silent() bool {
	return h.x1 == [4]float64{} && h.x2 == [4]float64{} &&
		h.y1 == [4]float64{} && h.y2 == [4]float64{} && h.delay1 == 0
}

const (
	shimTablePreset uint8 = iota
	shimTableWarm
	shimTablePure
)

type shimmerGrain struct {
	active     bool
	voiceIdx   int
	source     SourcePreset
	table      uint8
	age        uint64
	readPos    float64
	readInc    float64
	winPhase   float64
	winInc     float64
	panL, panR float64
	amp        float64
}

type studioState struct {
	active   bool
	retiring bool
	params   StudioParams
	smooth   float64

	// Smoothed studio controls (~12 ms one-pole).
	shimmer, targetShimmer float64
	warmth, targetWarmth   float64
	width, targetWidth     float64

	// Dedicated deterministic PRNG, independent L/R alternating pan signs for
	// main vs shimmer grains, and shimmer grain pool so legacy nv.rng and
	// legacy grain allocation are completely untouched.
	rng            uint64
	panSign        float64
	shimPanSign    float64
	shimGrainClock uint64
	noteFirstGrain [MaxVoices]bool
	shimmerGrains  [maxGrains]shimmerGrain

	// Shimmer bus shaping (silky celestial halo + upper-register alias control).
	shimHP studioHP1
	shimLP studioBiquad

	// Mono-compatible 90-degree quadrature Hilbert stereo decorrelator.
	hilbL   studioHilbert4
	hilbR   studioHilbert4
	hilbMid studioHilbert4

	// Warmth low-mid fullness, band-limited analog soft-clip, and 15 Hz DC blocker.
	warmBPF     studioBiquad
	satLP       studioBiquad
	warmT0      float64
	warmInvNorm float64
	dcAlpha     float64
	dcEst       [2]float64
}

func (v *Voice) initStudio(sampleRate int) {
	sr := float64(sampleRate)
	s := &v.studio
	s.params = DefaultStudioParams()
	s.smooth = 1.0 - detmath.Exp(-1.0/float64(studioSmoothSec*sr))

	s.shimHP = designStudioHP1(sr, 240.0)
	shimLPFreq := math.Min(11500.0, float64(sr*0.25))
	s.shimLP = designStudioButterworthLP(sr, shimLPFreq)

	s.warmBPF = designStudioBPF(sr, 240.0, 0.75)
	// Keep 2nd and 3rd harmonics of the band-limited warmth shaper strictly
	// below Nyquist across 44.1, 48, and 96 kHz for alias-clean upper highs.
	satLPFreq := math.Min(10000.0, float64(sr*0.125))
	s.satLP = designStudioButterworthLP(sr, satLPFreq)
	t0 := fastmath.Tanh(studioWarmBias)
	s.warmT0 = t0
	s.warmInvNorm = 1.0 / float64(studioWarmDrive*(1.0-float64(t0*t0)))
	s.dcAlpha = 1.0 - detmath.Exp(float64(-2.0*math.Pi*15.0)/sr)
	s.rng = studioRNGSeed
	s.panSign = 1.0
	s.shimPanSign = -1.0
}

func (v *Voice) studioActive() bool {
	return v.studio.active
}

// Studio returns the configured studio ambient cloud parameters.
func (v *Voice) Studio() StudioParams {
	return v.studio.params
}

// SetStudio configures opt-in native studio ambient cloud controls (Shimmer,
// Warmth, Width). Passing DefaultStudioParams() restores legacy behavior.
func (v *Voice) SetStudio(p StudioParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	s := &v.studio
	if p.IsLegacy() {
		if !s.active {
			s.params = DefaultStudioParams()
			return nil
		}
		s.params = DefaultStudioParams()
		s.targetShimmer = 0
		s.targetWarmth = 0
		s.targetWidth = 0
		if v.isIdleForStudioSnap() {
			v.clearStudioRuntime()
			s.active = false
			s.retiring = false
		} else {
			s.retiring = true
		}
		return nil
	}

	s.active = true
	s.retiring = false
	s.params = p
	s.targetShimmer = p.Shimmer
	s.targetWarmth = p.Warmth
	s.targetWidth = p.Width

	if v.isIdleForStudioSnap() {
		s.shimmer = p.Shimmer
		s.warmth = p.Warmth
		s.width = p.Width
	}
	return nil
}

func (v *Voice) isIdleForStudioSnap() bool {
	if v.grainClock == 0 {
		return true
	}
	for i := range v.voices {
		if v.voices[i].active {
			return false
		}
	}
	for i := range v.grains {
		if v.grains[i].active {
			return false
		}
	}
	return v.studio.studioSilent()
}

func (s *studioState) studioSilent() bool {
	for i := range s.shimmerGrains {
		if s.shimmerGrains[i].active {
			return false
		}
	}
	return s.shimHP.silent() &&
		s.shimLP.silent() &&
		s.hilbL.silent() &&
		s.hilbR.silent() &&
		s.hilbMid.silent() &&
		s.warmBPF.silent() &&
		s.satLP.silent() &&
		s.dcEst == [2]float64{}
}

func (v *Voice) clearStudioRuntime() {
	s := &v.studio
	for i := range s.shimmerGrains {
		s.shimmerGrains[i] = shimmerGrain{}
	}
	for i := range s.noteFirstGrain {
		s.noteFirstGrain[i] = false
	}
	s.shimHP.reset()
	s.shimLP.reset()
	s.hilbL.reset()
	s.hilbR.reset()
	s.hilbMid.reset()
	s.warmBPF.reset()
	s.satLP.reset()
	s.dcEst = [2]float64{}
	s.shimmer = 0
	s.warmth = 0
	s.width = 0
	s.rng = studioRNGSeed
	s.panSign = 1.0
	s.shimPanSign = -1.0
	s.shimGrainClock = 0
}

func (v *Voice) resetStudio() {
	s := &v.studio
	v.clearStudioRuntime()
	if s.params.IsLegacy() {
		s.active = false
		s.retiring = false
		s.targetShimmer = 0
		s.targetWarmth = 0
		s.targetWidth = 0
		return
	}
	s.active = true
	s.retiring = false
	s.targetShimmer = s.params.Shimmer
	s.targetWarmth = s.params.Warmth
	s.targetWidth = s.params.Width
	s.shimmer = s.params.Shimmer
	s.warmth = s.params.Warmth
	s.width = s.params.Width
}

func (v *Voice) retireStudioGrains(voiceIdx int) {
	s := &v.studio
	for i := range s.shimmerGrains {
		if s.shimmerGrains[i].active && s.shimmerGrains[i].voiceIdx == voiceIdx {
			s.shimmerGrains[i].active = false
		}
	}
}

func (v *Voice) stepStudioSmoothers() {
	s := &v.studio
	a := s.smooth
	if s.shimmer != s.targetShimmer {
		s.shimmer += float64((s.targetShimmer - s.shimmer) * a)
		if math.Abs(s.shimmer-s.targetShimmer) < studioSmoothSnap {
			s.shimmer = s.targetShimmer
		}
	}
	if s.warmth != s.targetWarmth {
		s.warmth += float64((s.targetWarmth - s.warmth) * a)
		if math.Abs(s.warmth-s.targetWarmth) < studioSmoothSnap {
			s.warmth = s.targetWarmth
		}
	}
	if s.width != s.targetWidth {
		s.width += float64((s.targetWidth - s.width) * a)
		if math.Abs(s.width-s.targetWidth) < studioSmoothSnap {
			s.width = s.targetWidth
		}
	}
}

func (v *Voice) applyStudioPan(legacyPan float64) float64 {
	s := &v.studio
	w := s.width
	if w <= 0 {
		return legacyPan
	}
	// Alternate left/right hemisphere dispersion with deterministic jitter so
	// ambient clouds spread wide and stay balanced even at moderate densities.
	u := 0.5 + float64(0.5*randUnit(&s.rng)) // [0, 1)
	wideOffset := float64(s.panSign * (0.30 + float64(0.20*u)))
	s.panSign = -s.panSign
	widePan := 0.5 + wideOffset
	pan := legacyPan + float64((widePan-legacyPan)*w)
	if pan < 0 {
		pan = 0
	} else if pan > 1 {
		pan = 1
	}
	return pan
}

func maxSourceHarmonic(preset SourcePreset) float64 {
	switch preset {
	case SourceSubDrone:
		return 5.0
	case SourceShimmer:
		return 8.0
	case SourceChoir, SourceCloud, SourceTapePad:
		return 9.0
	case SourceWarm, SourceAir, SourceCrystal, SourceVocalHalo:
		return 10.0
	case SourceGlass:
		return 11.0
	default:
		return 10.0
	}
}

func (v *Voice) maybeSpawnShimmerGrain(voiceIdx int, basePos, baseReadInc, grainSamples float64, external bool, bufLen int, preset SourcePreset) {
	s := &v.studio
	effShimmer := math.Max(s.shimmer, s.targetShimmer)
	if effShimmer <= 0 {
		return
	}
	// Always spawn on a voice's first grain when shimmer is enabled so even
	// low-density single-grain chords carry immediate octave-up bloom; on
	// subsequent grains, scale probability smoothly with Shimmer.
	first := !s.noteFirstGrain[voiceIdx]
	s.noteFirstGrain[voiceIdx] = true
	if !first {
		prob := 0.35 + float64(0.65*effShimmer)
		u := 0.5 + float64(0.5*randUnit(&s.rng))
		if u > prob {
			return
		}
	}

	shimReadInc := float64(baseReadInc * studioShimmerRate)
	// Select a band-limited shimmer table whenever the octave-up preset
	// harmonics would exceed Nyquist, and smoothly attenuate near Nyquist so
	// upper-register notes (E6/A6, Pitch=+12) stay alias-free (<= -48 dB)
	// while still singing with a clean octave-above halo.
	shimTable := shimTablePreset
	nyqScale := 1.0
	if !external {
		shimHz := float64(float64(shimReadInc*sourceHz) * (v.sampleRate / sourceRefRate))
		nyqLimit := float64(0.42 * v.sampleRate)
		if float64(shimHz*maxSourceHarmonic(preset)) > nyqLimit {
			if float64(shimHz*3.0) <= nyqLimit {
				shimTable = shimTableWarm
			} else {
				shimTable = shimTablePure
			}
		}
		fadeStart := float64(0.36 * v.sampleRate)
		fadeEnd := float64(0.44 * v.sampleRate)
		if shimHz >= fadeEnd {
			return
		}
		if shimHz > fadeStart {
			nyqScale = (fadeEnd - shimHz) / (fadeEnd - fadeStart)
		}
	}

	slot := -1
	for i := range s.shimmerGrains {
		if !s.shimmerGrains[i].active {
			slot = i
			break
		}
	}
	if slot < 0 {
		oldest := 0
		for i := 1; i < len(s.shimmerGrains); i++ {
			if s.shimmerGrains[i].age < s.shimmerGrains[oldest].age {
				oldest = i
			}
		}
		slot = oldest
	}

	// Decorrelate shimmer read position from the base grain via golden-ratio
	// offset + subtle spray jitter so octave partials never phase-cancel.
	shimPos := basePos + 0.38196601125 + float64(0.14*randUnit(&s.rng))
	shimPos -= math.Floor(shimPos)
	readPos := float64(shimPos * float64(bufLen))

	// Slightly longer, velvety Hann window for celestial shimmer bloom.
	shimSamples := math.Max(24.0, float64(grainSamples*1.25))
	winInc := 1.0 / shimSamples

	// Respect mono when both Spread == 0 and Width == 0. Use an independent
	// alternating hemisphere sign (shimPanSign) so main and shimmer clouds
	// each stay L/R balanced while paired grains land on opposite sides.
	pan := 0.5
	if v.spread > 0 {
		pan = 0.5 + float64(float64(0.5*v.spread)*randUnit(&s.rng))
	}
	if s.width > 0 {
		u := 0.5 + float64(0.5*randUnit(&s.rng))
		wideOffset := float64(s.shimPanSign * (0.34 + float64(0.16*u)))
		s.shimPanSign = -s.shimPanSign
		widePan := 0.5 + wideOffset
		pan += float64((widePan - pan) * s.width)
	}
	if pan < 0 {
		pan = 0
	} else if pan > 1 {
		pan = 1
	}

	s.shimGrainClock++
	s.shimmerGrains[slot] = shimmerGrain{
		active:   true,
		voiceIdx: voiceIdx,
		source:   preset,
		table:    shimTable,
		age:      s.shimGrainClock,
		readPos:  readPos,
		readInc:  shimReadInc,
		winPhase: 0,
		winInc:   winInc,
		panL:     math.Sqrt(1.0 - pan),
		panR:     math.Sqrt(pan),
		amp:      float64(float64(v.voices[voiceIdx].velocity) * nyqScale),
	}
}

func (v *Voice) mixStudioShimmer(outL, outR float64, useExt bool, bufLen int) (float64, float64) {
	s := &v.studio
	hasGrains := false
	var shimL, shimR float64
	for i := range s.shimmerGrains {
		g := &s.shimmerGrains[i]
		if !g.active {
			continue
		}
		if g.winPhase >= 1.0 {
			g.active = false
			continue
		}
		hasGrains = true

		wPos := float64(g.winPhase * float64(hannSize))
		wIdx := int(wPos)
		if wIdx >= hannSize {
			wIdx = hannSize - 1
		}
		wFrac := float32(float64(wPos) - float64(wIdx))
		wInv := float32(1.0 - wFrac)
		win := float64(float32(v.bank.hann[wIdx]*wInv) + float32(v.bank.hann[wIdx+1]*wFrac))

		rPos := g.readPos
		if rPos >= float64(bufLen) {
			rPos = math.Mod(rPos, float64(bufLen))
		}
		idx0 := int(rPos)
		if idx0 >= bufLen {
			idx0 = 0
		}
		idx1 := idx0 + 1
		if idx1 >= bufLen {
			idx1 = 0
		}
		rFrac := float32(rPos - float64(idx0))
		rInv := float32(1.0 - rFrac)

		var sL, sR float64
		if useExt {
			sL = float64(float32(v.extL[idx0]*rInv) + float32(v.extL[idx1]*rFrac))
			sR = float64(float32(v.extR[idx0]*rInv) + float32(v.extR[idx1]*rFrac))
		} else {
			var src *[sourceSamples]float32
			switch g.table {
			case shimTableWarm:
				src = &v.bank.shimWarm
			case shimTablePure:
				src = &v.bank.shimPure
			default:
				src = &v.bank.sources[g.source]
			}
			val := float64(float32(src[idx0]*rInv) + float32(src[idx1]*rFrac))
			sL, sR = val, val
		}

		envAmp := float64(win*g.amp) * v.voices[g.voiceIdx].env
		shimL += float64(float64(sL*envAmp) * g.panL)
		shimR += float64(float64(sR*envAmp) * g.panR)

		g.readPos += g.readInc
		if g.readPos >= float64(bufLen) {
			g.readPos = math.Mod(g.readPos, float64(bufLen))
		}
		g.winPhase += g.winInc
		if g.winPhase >= 1.0 {
			g.active = false
		}
	}

	sh := s.shimmer
	if sh == 0 && s.targetShimmer == 0 {
		if hasGrains || !s.shimHP.silent() || !s.shimLP.silent() {
			for i := range s.shimmerGrains {
				s.shimmerGrains[i].active = false
			}
			s.shimHP.reset()
			s.shimLP.reset()
		}
		return outL, outR
	}
	if !hasGrains && sh == 0 && s.shimHP.silent() && s.shimLP.silent() {
		return outL, outR
	}

	// Shape shimmer cloud into a clean, silky octave-above celestial halo.
	shimL = s.shimHP.process(shimL, 0)
	shimR = s.shimHP.process(shimR, 1)
	shimL = s.shimLP.process(shimL, 0)
	shimR = s.shimLP.process(shimR, 1)

	if sh > 0 {
		mainMix := 1.0 - float64(0.18*sh)
		shimMix := float64(0.78 * sh)
		outL = float64(outL*mainMix) + float64(shimL*shimMix)
		outR = float64(outR*mainMix) + float64(shimR*shimMix)
	}
	return outL, outR
}

func (v *Voice) processStudioPost(outL, outR float64) (float64, float64) {
	s := &v.studio

	// 1. Mono-compatible 90-degree quadrature stereo cloud decorrelation
	// (exact 0 dB L/R balance across frequency; skipped completely at Width=0).
	w := s.width
	if w == 0 && s.targetWidth == 0 {
		if !s.hilbL.silent() {
			s.hilbL.reset()
		}
		if !s.hilbR.silent() {
			s.hilbR.reset()
		}
		if !s.hilbMid.silent() {
			s.hilbMid.reset()
		}
	} else {
		lA := s.hilbL.processA(outL)
		rA := s.hilbR.processA(outR)
		mid := float64(0.5 * (outL + outR))
		midB := s.hilbMid.processB(mid)
		if w > 0 {
			// Smoothly crossfade base signal onto Hilbert branch A over the
			// bottom 10% of Width for click-free live 0 -> >0 transitions.
			fade := math.Min(1.0, float64(w*10.0))
			baseL := outL + float64((lA-outL)*fade)
			baseR := outR + float64((rA-outR)*fade)
			midBase := float64(0.5 * (baseL + baseR))
			sideBase := float64(0.5 * (baseL - baseR))
			sideBoost := 1.0 + float64(0.35*w)
			newSide := float64(sideBase*sideBoost) + float64(midB*float64(0.48*w))
			comp := 1.0 - float64(0.09*w)
			outL = float64((midBase + newSide) * comp)
			outR = float64((midBase - newSide) * comp)
		}
	}

	// 2. Warmth: low-mid harmonic fullness + alias-clean analog soft-clip + 15 Hz DC blocker.
	wm := s.warmth
	if wm == 0 && s.targetWarmth == 0 {
		if !s.warmBPF.silent() {
			s.warmBPF.reset()
		}
		if !s.satLP.silent() {
			s.satLP.reset()
		}
		s.dcEst = [2]float64{}
	} else {
		lmL := s.warmBPF.process(outL, 0)
		lmR := s.warmBPF.process(outR, 1)
		if wm > 0 {
			lmGain := float64(0.34 * wm)
			outL += float64(lmL * lmGain)
			outR += float64(lmR * lmGain)
		}

		uL := s.satLP.process(outL, 0)
		uR := s.satLP.process(outR, 1)
		if wm > 0 {
			satL := float64((fastmath.Tanh(float64(uL*studioWarmDrive)+studioWarmBias) - s.warmT0) * s.warmInvNorm)
			satR := float64((fastmath.Tanh(float64(uR*studioWarmDrive)+studioWarmBias) - s.warmT0) * s.warmInvNorm)
			outL += float64((satL - uL) * wm)
			outR += float64((satR - uR) * wm)
		}
		// Soft 15 Hz DC blocker via 1-pole LP subtraction: eliminates asymmetric
		// warmth DC and any sub-15 Hz offset with click-free live transitions.
		s.dcEst[0] += float64(s.dcAlpha * (outL - s.dcEst[0]))
		s.dcEst[1] += float64(s.dcAlpha * (outR - s.dcEst[1]))
		if wm > 0 {
			dcBlend := math.Min(1.0, float64(wm*20.0))
			outL -= float64(s.dcEst[0] * dcBlend)
			outR -= float64(s.dcEst[1] * dcBlend)
		}
	}

	return outL, outR
}

func (v *Voice) flushStudioSubnormals() {
	s := &v.studio
	s.shimmer = subnormal.Flush64(s.shimmer)
	s.warmth = subnormal.Flush64(s.warmth)
	s.width = subnormal.Flush64(s.width)
	s.shimHP.flush()
	s.shimLP.flush()
	s.hilbL.flush()
	s.hilbR.flush()
	s.hilbMid.flush()
	s.warmBPF.flush()
	s.satLP.flush()
	s.dcEst[0] = subnormal.Flush64(s.dcEst[0])
	s.dcEst[1] = subnormal.Flush64(s.dcEst[1])

	if s.retiring && s.shimmer == 0 && s.warmth == 0 && s.width == 0 && s.studioSilent() {
		s.active = false
		s.retiring = false
	}
}

// buildStudioSource synthesizes the 5 native studio ambient/cinematic source
// buffers with exact fundamental sourceHz = sourceCycles * sourceRefRate /
// sourceSamples, seamless loop wrap, and exact zero DC offset.
func buildStudioSource(preset SourcePreset, dst *[sourceSamples]float32) {
	rng := uint64(0x517cc1b727220a95) ^ uint64(preset+1)*0x9e3779b97f4a7c15

	// Generate seamlessly loopable 2-pole lowpassed + 1-pole highpassed breath
	// and tape-air texture by warming the filter state across the wrap seam.
	var raw [sourceSamples]float64
	for s := 0; s < sourceSamples; s++ {
		raw[s] = randUnit(&rng)
	}
	lp1, lp2, hp1, hp2 := 0.0, 0.0, 0.0, 0.0
	for s := sourceSamples - 512; s < sourceSamples; s++ {
		lp1 += float64(0.10 * (raw[s] - lp1))
		lp2 += float64(0.10 * (lp1 - lp2))
		hp1 += float64(0.05 * (lp2 - hp1))
		hp2 += float64(0.05 * ((lp2 - hp1) - hp2))
	}
	var noise [sourceSamples]float64
	for s := 0; s < sourceSamples; s++ {
		lp1 += float64(0.10 * (raw[s] - lp1))
		lp2 += float64(0.10 * (lp1 - lp2))
		hp1 += float64(0.05 * (lp2 - hp1))
		hp2 += float64(0.05 * ((lp2 - hp1) - hp2))
		noise[s] = (lp2 - hp1) - hp2
	}

	var buf [sourceSamples]float64
	sum := 0.0
	for s := 0; s < sourceSamples; s++ {
		t := float64(s) / float64(sourceSamples)
		twoPiT := float64(float64(2.0*math.Pi) * t)
		twoPiT2 := twoPiT + twoPiT
		twoPiT3 := twoPiT2 + twoPiT
		twoPiT4 := twoPiT2 + twoPiT2
		ang := float64(twoPiT * sourceCycles)
		ang2 := ang + ang
		ang3 := ang2 + ang
		ang4 := ang2 + ang2
		ang5 := ang4 + ang
		ang6 := ang3 + ang3
		ang7 := ang6 + ang
		ang8 := ang4 + ang4
		ang9 := ang8 + ang
		ang10 := ang5 + ang5
		var sample float64

		switch preset {
		case SourceCloud:
			// Lush evolving warm bowed-harmonic pad with rich odd+even acoustic bloom.
			w1 := 0.90 + float64(0.10*detmath.Cos(twoPiT))
			w2 := 0.72 + float64(0.28*detmath.Sin(twoPiT+0.4))
			w3 := 0.68 + float64(0.32*detmath.Cos(twoPiT+1.1))
			w4 := 0.62 + float64(0.38*detmath.Sin(twoPiT2+0.7))
			w5 := 0.60 + float64(0.40*detmath.Cos(twoPiT2+2.0))
			w6 := 0.58 + float64(0.42*detmath.Sin(twoPiT+2.6))
			w7 := 0.55 + float64(0.45*detmath.Cos(twoPiT3+1.4))
			w8 := 0.55 + float64(0.45*detmath.Sin(twoPiT2+3.1))

			sample = float64(float64(0.58*w1)*detmath.Sin(ang)) +
				float64(float64(0.38*w2)*detmath.Sin(ang2+0.35)) +
				float64(float64(0.33*w3)*detmath.Sin(ang3+0.90)) +
				float64(float64(0.26*w4)*detmath.Sin(ang4+1.55)) +
				float64(float64(0.20*w5)*detmath.Sin(ang5+2.15)) +
				float64(float64(0.15*w6)*detmath.Sin(ang6+0.65)) +
				float64(float64(0.10*w7)*detmath.Sin(ang7+1.80)) +
				float64(float64(0.065*w8)*detmath.Sin(ang8+2.50)) +
				float64(0.020*noise[s])

		case SourceTapePad:
			// Warm nostalgic Mellotron-inspired filtered analog tape ensemble texture.
			// Slow 2-cycle analog tape drift integrates to zero pitch bias per grain
			// without introducing upper-register audio-rate FM sidebands.
			wow := float64(0.024 * detmath.Sin(twoPiT2))
			angW := ang + wow
			angW2 := angW + angW
			angW3 := angW2 + angW
			angW4 := angW2 + angW2
			angW5 := angW4 + angW
			w1 := 0.92 + float64(0.08*detmath.Sin(twoPiT))
			w2 := 0.84 + float64(0.16*detmath.Cos(twoPiT+0.5))
			w3 := 0.78 + float64(0.22*detmath.Sin(twoPiT2+0.9))
			w4 := 0.72 + float64(0.28*detmath.Cos(twoPiT2+1.7))
			w5 := 0.68 + float64(0.32*detmath.Sin(twoPiT+2.3))

			stack := float64(float64(0.64*w1)*detmath.Sin(angW)) +
				float64(float64(0.39*w2)*detmath.Sin(angW2+0.55)) +
				float64(float64(0.26*w3)*detmath.Sin(angW3+1.25)) +
				float64(float64(0.13*w4)*detmath.Sin(angW4+2.05)) +
				float64(float64(0.055*w5)*detmath.Sin(angW5+0.80))
			sample = fastmath.Tanh(float64(stack*0.90)) + float64(0.018*noise[s])

		case SourceCrystal:
			// Sparkling bell-like crystalline upper harmonics & 5th/octave gleam.
			w2 := 0.70 + float64(0.30*detmath.Cos(twoPiT+0.2))
			w3 := 0.65 + float64(0.35*detmath.Sin(twoPiT2+0.6))
			w4 := 0.62 + float64(0.38*detmath.Cos(twoPiT2+1.3))
			w6 := 0.58 + float64(0.42*detmath.Sin(twoPiT3+0.4))
			w8 := 0.56 + float64(0.44*detmath.Cos(twoPiT3+1.9))
			w9 := 0.54 + float64(0.46*detmath.Sin(twoPiT4+1.1))
			w10 := 0.52 + float64(0.48*detmath.Cos(twoPiT4+2.6))

			sample = float64(0.48*detmath.Sin(ang)) +
				float64(float64(0.22*w2)*detmath.Cos(ang2)) +
				float64(float64(0.28*w3)*detmath.Sin(ang3+0.85)) +
				float64(float64(0.30*w4)*detmath.Sin(ang4+1.70)) +
				float64(float64(0.35*w6)*detmath.Sin(ang6+2.25)) +
				float64(float64(0.36*w8)*detmath.Sin(ang8+0.50)) +
				float64(float64(0.33*w9)*detmath.Sin(ang9+1.40)) +
				float64(float64(0.30*w10)*detmath.Sin(ang10+2.80))

		case SourceSubDrone:
			// Deep warm cinematic fundamental + soft 2nd/3rd sub-harmonic foundation.
			w1 := 0.90 + float64(0.10*detmath.Cos(twoPiT))
			w2 := 0.78 + float64(0.22*detmath.Sin(twoPiT+0.6))
			w3 := 0.70 + float64(0.30*detmath.Cos(twoPiT2+1.2))
			w4 := 0.50 + float64(0.50*detmath.Sin(twoPiT+2.0))

			sample = float64(float64(0.86*w1)*detmath.Sin(ang)) +
				float64(float64(0.19*w2)*detmath.Sin(ang2+0.45)) +
				float64(float64(0.08*w3)*detmath.Sin(ang3+1.15)) +
				float64(float64(0.02*w4)*detmath.Sin(ang4+1.90))

		case SourceVocalHalo:
			// Ethereal breathy cathedral vocal-formant pad texture.
			m1 := 0.50 + float64(0.50*detmath.Cos(twoPiT))
			m2 := 0.50 + float64(0.50*detmath.Sin(twoPiT))

			f2 := float64(float64((0.85+float64(0.15*m1))*0.24) * detmath.Cos(ang2+0.25))
			f3 := float64(float64(0.24-float64(0.08*m1)) * detmath.Sin(ang3+0.75))
			f4 := float64(float64(0.22-float64(0.06*m2)) * detmath.Sin(ang4+1.45))
			f5 := float64(float64(0.20+float64(0.14*m1)) * detmath.Sin(ang5+2.05))
			f6 := float64(float64(0.19+float64(0.14*m2)) * detmath.Sin(ang6+0.40))
			f7 := float64(float64(0.16+float64(0.12*m1)) * detmath.Sin(ang7+1.65))
			f8 := float64(float64(0.13+float64(0.08*m2)) * detmath.Sin(ang8+2.30))
			f9 := float64(float64(0.09+float64(0.07*m1)) * detmath.Sin(ang9+0.95))

			sample = float64(0.52*detmath.Sin(ang)) + f2 + f3 + f4 + f5 + f6 + f7 + f8 + f9 +
				float64(0.048*noise[s])
		}

		buf[s] = sample
		sum += sample
	}

	// Remove exact buffer mean (zero DC offset) and normalize to 0.8 peak.
	mean := float64(sum / float64(sourceSamples))
	maxAbs := 0.0
	for s := 0; s < sourceSamples; s++ {
		v := buf[s] - mean
		buf[s] = v
		a := math.Abs(v)
		if a > maxAbs {
			maxAbs = a
		}
	}
	if maxAbs > 1e-6 {
		inv := float32(0.8 / maxAbs)
		for s := 0; s < sourceSamples; s++ {
			dst[s] = float32(buf[s]) * inv
		}
	}
}

// buildStudioShimmerTables builds band-limited periodic shimmer fallback tables
// (exact fundamental sourceHz, zero DC) used automatically by upper-register
// octave-up shimmer grains so high notes never fold upper partials past Nyquist.
func buildStudioShimmerTables(warm, pure *[sourceSamples]float32) {
	var buf [sourceSamples]float64
	maxAbs := 0.0
	for s := 0; s < sourceSamples; s++ {
		t := float64(s) / float64(sourceSamples)
		twoPiT := float64(float64(2.0*math.Pi) * t)
		ang := float64(twoPiT * sourceCycles)
		ang2 := ang + ang
		ang3 := ang2 + ang
		pure[s] = float32(float64(0.8 * detmath.Sin(ang)))
		sample := float64(0.82*detmath.Sin(ang)) +
			float64(0.24*detmath.Sin(ang2+0.40)) +
			float64(0.08*detmath.Sin(ang3+1.10))
		buf[s] = sample
		a := math.Abs(sample)
		if a > maxAbs {
			maxAbs = a
		}
	}
	if maxAbs > 1e-6 {
		inv := float32(0.8 / maxAbs)
		for s := 0; s < sourceSamples; s++ {
			warm[s] = float32(buf[s]) * inv
		}
	}
}
