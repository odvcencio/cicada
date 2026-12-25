//go:build !tinygo

package fx

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

const reverbStudioEnabled = true

// ReverbMode selects the acoustic space profile of the reverb processor.
type ReverbMode uint8

const (
	ReverbLegacy ReverbMode = iota
	ReverbHall
	ReverbPlate
	ReverbRoom
	ReverbChamber
	ReverbShimmer
	ReverbModeCount
)

var ReverbModeNames = [ReverbModeCount]string{"legacy", "hall", "plate", "room", "chamber", "shimmer"}

// ParseReverbMode parses a reverb mode name.
func ParseReverbMode(name string) (ReverbMode, bool) {
	for i, candidate := range ReverbModeNames {
		if candidate == name {
			return ReverbMode(i), true
		}
	}
	return 0, false
}

func (m ReverbMode) String() string {
	if m < ReverbModeCount {
		return ReverbModeNames[m]
	}
	return "unknown"
}

// ReverbStudioParams configures the native-only studio reverb extensions:
// acoustic mode profiles, 8-stage stereo input diffusion, 12-tap stereo early
// reflections, all-8-line incommensurate tank modulation, 2-band bass decay
// crossover, stereo wet width, and an octave-up shimmer feedback loop.
// DefaultReverbStudioParams selects the exact legacy engine behavior.
type ReverbStudioParams struct {
	Mode      ReverbMode `json:",omitempty"`
	Early     float64    `json:",omitempty"` // 0..1 early reflection blend
	Diffusion float64    `json:",omitempty"` // 0..1 input diffusion density
	Mod       float64    `json:",omitempty"` // 0..1 tank modulation depth
	BassDecay float64    `json:",omitempty"` // 0.25..2 low-band decay multiplier
	Width     float64    `json:",omitempty"` // 0..2 stereo wet width (0 = mono)
	Shimmer   float64    `json:",omitempty"` // 0..1 octave-up shimmer feedback
}

// DefaultReverbStudioParams returns the neutral defaults matching the legacy
// reverb behavior.
func DefaultReverbStudioParams() ReverbStudioParams {
	return ReverbStudioParams{
		Mode:      ReverbLegacy,
		Early:     0,
		Diffusion: 0.7,
		Mod:       0,
		BassDecay: 1,
		Width:     1,
		Shimmer:   0,
	}
}

// IsDefault reports whether s equals DefaultReverbStudioParams.
func (s ReverbStudioParams) IsDefault() bool {
	return s == DefaultReverbStudioParams()
}

// Validate checks bounds and finiteness for all studio reverb controls.
func (s ReverbStudioParams) Validate() error {
	if s.Mode >= ReverbModeCount {
		return validationError("reverb mode is invalid")
	}
	if !finite(s.Early) || !finite(s.Diffusion) || !finite(s.Mod) ||
		!finite(s.BassDecay) || !finite(s.Width) || !finite(s.Shimmer) ||
		s.Early < 0 || s.Early > 1 ||
		s.Diffusion < 0 || s.Diffusion > 1 ||
		s.Mod < 0 || s.Mod > 1 ||
		s.BassDecay < 0.25 || s.BassDecay > 2 ||
		s.Width < 0 || s.Width > 2 ||
		s.Shimmer < 0 || s.Shimmer > 1 {
		return validationError("reverb studio parameter is invalid or out of range")
	}
	return nil
}

type reverbModeProfile struct {
	lines      [8]float64    // base FDN delay lengths at 48 kHz
	earlyMs    [2][12]float64 // 12 stereo early reflection tap times (ms)
	earlyGains [12]float64
	baseMod    float64 // baseline modulation depth (0..1 scale)
	baseBass   float64 // baseline bass-decay multiplier
	baseShim   float64 // baseline shimmer amount
	baseDiff   float64 // baseline diffusion offset multiplier
}

// Early reflection tap gains decay naturally and alternate polarity to build
// smooth acoustic density without comb coloration.
var (
	studioEarlyGainsHall = [12]float64{
		0.30, -0.25, 0.22, -0.19, 0.17, 0.15, -0.14, 0.12, -0.11, 0.095, -0.08, 0.065,
	}
	studioEarlyGainsPlate = [12]float64{
		0.26, -0.24, 0.23, -0.21, 0.19, -0.17, 0.16, 0.14, -0.13, 0.11, -0.095, 0.08,
	}
	studioEarlyGainsRoom = [12]float64{
		0.34, -0.27, 0.23, 0.19, -0.16, 0.14, -0.12, 0.10, -0.085, 0.07, -0.055, 0.04,
	}
)

var reverbModeProfiles = [ReverbModeCount]reverbModeProfile{
	ReverbLegacy: {
		lines:      reverbLineLengths,
		earlyMs:    [2][12]float64{{5.3, 9.7, 14.9, 21.1, 27.7, 34.9, 41.9, 49.1, 56.3, 63.1, 70.1, 76.9}, {6.1, 11.3, 16.7, 22.9, 29.3, 36.7, 43.3, 50.9, 58.7, 65.3, 72.7, 79.7}},
		earlyGains: studioEarlyGainsRoom,
		baseMod:    0.18,
		baseBass:   1.0,
		baseShim:   0.0,
		baseDiff:   1.0,
	},
	ReverbHall: {
		lines:      [8]float64{1553, 1789, 2029, 2287, 2557, 2833, 3119, 3413},
		earlyMs:    [2][12]float64{{7.1, 12.7, 18.1, 25.3, 33.7, 41.9, 50.3, 58.9, 67.7, 76.1, 84.3, 93.7}, {8.3, 14.9, 20.7, 28.1, 35.9, 44.3, 52.7, 61.3, 70.1, 78.7, 87.9, 97.1}},
		earlyGains: studioEarlyGainsHall,
		baseMod:    0.45,
		baseBass:   1.22,
		baseShim:   0.0,
		baseDiff:   1.0,
	},
	ReverbPlate: {
		lines:      [8]float64{887, 1031, 1187, 1361, 1511, 1693, 1847, 2017},
		earlyMs:    [2][12]float64{{2.1, 4.3, 6.7, 9.1, 11.7, 14.3, 16.9, 19.7, 22.3, 25.1, 27.9, 31.3}, {2.7, 4.9, 7.3, 9.9, 12.5, 15.1, 17.9, 20.9, 23.7, 26.3, 29.3, 32.7}},
		earlyGains: studioEarlyGainsPlate,
		baseMod:    0.55,
		baseBass:   0.78,
		baseShim:   0.0,
		baseDiff:   1.08,
	},
	ReverbRoom: {
		lines:      [8]float64{613, 739, 859, 991, 1123, 1277, 1409, 1559},
		earlyMs:    [2][12]float64{{3.1, 5.9, 8.9, 12.3, 16.1, 19.9, 23.7, 27.9, 31.7, 35.9, 40.3, 44.9}, {3.7, 6.7, 9.7, 13.7, 17.3, 21.1, 25.3, 29.3, 33.1, 37.3, 41.9, 46.7}},
		earlyGains: studioEarlyGainsRoom,
		baseMod:    0.25,
		baseBass:   0.92,
		baseShim:   0.0,
		baseDiff:   0.95,
	},
	ReverbChamber: {
		lines:      [8]float64{1069, 1231, 1423, 1609, 1783, 1993, 2179, 2381},
		earlyMs:    [2][12]float64{{4.7, 8.3, 12.7, 17.9, 23.3, 28.9, 34.7, 40.9, 46.7, 52.3, 58.9, 64.7}, {5.3, 9.7, 14.3, 19.3, 24.7, 30.7, 36.1, 42.1, 48.7, 54.1, 60.7, 67.3}},
		earlyGains: studioEarlyGainsHall,
		baseMod:    0.35,
		baseBass:   1.06,
		baseShim:   0.0,
		baseDiff:   1.04,
	},
	ReverbShimmer: {
		lines:      [8]float64{1699, 1951, 2213, 2477, 2749, 3023, 3307, 3583},
		earlyMs:    [2][12]float64{{6.7, 12.1, 17.9, 24.7, 31.9, 39.7, 47.9, 56.3, 64.9, 73.7, 82.9, 91.9}, {7.9, 13.7, 19.9, 26.9, 34.1, 42.1, 50.9, 59.3, 67.9, 76.9, 85.7, 94.9}},
		earlyGains: studioEarlyGainsHall,
		baseMod:    0.62,
		baseBass:   1.12,
		baseShim:   0.30,
		baseDiff:   1.08,
	},
}

// 4 extra prime allpass diffuser lengths per channel (8 stages total with legacy 4).
var studioExtraDiffusers = [4]int{523, 677, 829, 997}

// Mutually prime modulation rates (Hz) for all 8 FDN lines.
var studioModRatesHz = [8]float64{0.23, 0.31, 0.37, 0.43, 0.53, 0.61, 0.71, 0.83}

const (
	shimmerHannSize = 1024
	shimmerGrainSec = 0.075
	studioMaxLine48 = 3600.0
)

type reverbStudio struct {
	active bool

	// Extended tank lines (larger capacity for hall/shimmer modes).
	lines [8]reverbLine
	damp  [8]float64 // per-line HF damping filter state
	low   [8]float64 // per-line 250 Hz crossover low band state
	hp    [8]float64 // per-line highpass state

	// 4 extra input diffuser stages per channel (stages 4..7).
	extraDiff [2][4]allpass

	// 12-tap stereo early reflection engine.
	earlyBuf  [2][]float64
	earlyIdx  int
	earlyTaps [2][12]int
	earlyLP   [2]float64

	// All-8-line independent modulation LFOs (phase in half-turns [0, 2)).
	modPhase [8]float64
	modStep  [8]float64
	modDepth float64 // peak excursion in frames

	// Crossover and decay parameters.
	crossover      float64
	gainLow        [8]float64
	targetGainLow  [8]float64
	gainMid        [8]float64
	targetGainMid  [8]float64

	// Smoothed studio controls.
	earlyMix       float64
	targetEarlyMix float64
	diffCoeff      float64
	targetDiff     float64
	width          float64
	targetWidth    float64
	shimmer        float64
	targetShimmer  float64
	earlyDamp      float64
	targetEarlyDamp float64

	// Dual-grain Hann-windowed +1 octave pitch shifter for shimmer feedback.
	shimmerBuf     [2][]float64
	shimmerWrite   int
	shimmerGrain   int
	shimmerPhase   float64
	shimmerStep    float64
	shimmerLP      [2]float64
	shimmerHPIn    [2]float64
	shimmerHPOut   [2]float64
	shimmerLPCoeff float64
	shimmerHPCoeff float64
	hann           [shimmerHannSize + 1]float64
}

func (r *Reverb) initStudio(sampleRate int) {
	s := &r.studio
	sr := float64(sampleRate)
	s.crossover = 1 - detmath.Exp(-2*math.Pi*250/sr)
	for i, hz := range studioModRatesHz {
		s.modStep[i] = 2 * hz / sr // half-turns per frame
	}
	for ch := range s.extraDiff {
		for st, length := range studioExtraDiffusers {
			frames := max(8, int(math.Round(float64(length)*sr/48_000)))
			s.extraDiff[ch][st].buffer = make([]float64, frames)
		}
		// Covers max predelay (200 ms) + max early tap (~97 ms * 1.5 size) = 346 ms.
		s.earlyBuf[ch] = make([]float64, int(math.Ceil(0.38*sr))+16)
	}
	for line := range s.lines {
		capacity := int(math.Ceil(studioMaxLine48*1.5*sr/48_000)) + 48
		s.lines[line].buffer = make([]float64, capacity)
	}
	grain := max(64, int(math.Round(shimmerGrainSec*sr)))
	s.shimmerGrain = grain
	s.shimmerStep = 1.0 / float64(grain)
	for ch := range s.shimmerBuf {
		s.shimmerBuf[ch] = make([]float64, grain*2+16)
	}
	for i := 0; i <= shimmerHannSize; i++ {
		s.hann[i] = 0.5 * (1 - detmath.Cos(2*math.Pi*float64(i)/float64(shimmerHannSize)))
	}
	s.shimmerHPCoeff = detmath.Exp(-2 * math.Pi * 300 / sr)
	s.earlyMix = 0
	s.diffCoeff = 0.525
	s.width = 1
	s.shimmer = 0
	s.earlyDamp = 1 - detmath.Exp(-2*math.Pi*6500/sr)
	s.shimmerLPCoeff = 1 - detmath.Exp(-2*math.Pi*7000/sr)
}

func (r *Reverb) studioActive() bool {
	return r.studio.active
}

func (r *Reverb) disableStudio() {
	r.studio.active = false
}

func (r *Reverb) setStudioParams(p ReverbParams) {
	s := &r.studio
	sp := *p.Studio
	profile := &reverbModeProfiles[sp.Mode]
	wasActive := s.active
	s.active = true

	// Effective parameters smoothly combine the mode's acoustic character with
	// explicit user controls.
	effMod := min(1.0, max(0.0, float64(profile.baseMod*0.65)+float64(sp.Mod*0.85)))
	s.modDepth = float64(12.0 * effMod) * r.sampleRate / 48_000

	effBass := min(2.0, max(0.25, float64(profile.baseBass*sp.BassDecay)))
	decayLow := min(24.0, max(0.2, float64(p.DecaySec*effBass)))

	effShim := sp.Shimmer
	if sp.Mode == ReverbShimmer && effShim < profile.baseShim {
		effShim = min(1.0, float64(profile.baseShim+float64(sp.Shimmer*0.7)))
	}

	effDiff := min(0.75, max(0.0, float64(0.75*sp.Diffusion*profile.baseDiff)))

	initial := !wasActive || r.newLength[0] == 0
	lengthFade := r.lengthFade
	changedSize := false
	for line, base := range profile.lines {
		frames := base * p.Size * r.sampleRate / 48_000
		if initial {
			r.oldLength[line] = frames
		} else if r.newLength[line] != frames {
			r.oldLength[line] = float64(r.oldLength[line]*(1-lengthFade)) + float64(r.newLength[line]*lengthFade)
			changedSize = true
		}
		r.newLength[line] = frames
		s.targetGainMid[line] = detmath.Pow(10, -3*frames/float64(p.DecaySec*r.sampleRate))
		s.targetGainLow[line] = detmath.Pow(10, -3*frames/float64(decayLow*r.sampleRate))
		r.targetGain[line] = s.targetGainMid[line]
	}
	if initial {
		r.lengthFade = 1
		for line := range s.lines {
			s.gainLow[line] = s.targetGainLow[line]
			s.gainMid[line] = s.targetGainMid[line]
		}
	} else if changedSize {
		r.lengthFade = 0
	}

	pre := p.PredelayMs * r.sampleRate / 1000
	if r.newPre != pre {
		r.oldPre = float64(r.oldPre*(1-r.preFade)) + float64(r.newPre*r.preFade)
		r.newPre, r.preFade = pre, 0
	}

	maxEarlyIdx := len(s.earlyBuf[0]) - 2
	for ch := range s.earlyTaps {
		for i, ms := range profile.earlyMs[ch] {
			frames := int(math.Round((float64(ms*p.Size) + p.PredelayMs) * r.sampleRate / 1000))
			if frames < 1 {
				frames = 1
			} else if frames > maxEarlyIdx {
				frames = maxEarlyIdx
			}
			s.earlyTaps[ch][i] = frames
		}
	}

	r.targetDamp = 1 - detmath.Exp(-2*math.Pi*p.DampHz/r.sampleRate)
	r.targetHP = detmath.Exp(-2 * math.Pi * p.HighpassHz / r.sampleRate)
	r.targetMix = p.Mix

	s.targetEarlyMix = sp.Early
	s.targetDiff = effDiff
	s.targetWidth = sp.Width
	s.targetShimmer = effShim
	s.targetEarlyDamp = 1 - detmath.Exp(-2*math.Pi*min(p.DampHz*1.15, 14_000)/r.sampleRate)
	s.shimmerLPCoeff = 1 - detmath.Exp(-2*math.Pi*min(p.DampHz, 7_500)/r.sampleRate)

	if initial {
		s.earlyMix = s.targetEarlyMix
		s.diffCoeff = s.targetDiff
		s.width = s.targetWidth
		s.shimmer = s.targetShimmer
		s.earlyDamp = s.targetEarlyDamp
	}
}

func (r *Reverb) resetStudio() {
	s := &r.studio
	for ch := range s.extraDiff {
		for st := range s.extraDiff[ch] {
			clear(s.extraDiff[ch][st].buffer)
			s.extraDiff[ch][st].index = 0
		}
		clear(s.earlyBuf[ch])
		s.earlyLP[ch] = 0
		clear(s.shimmerBuf[ch])
		s.shimmerLP[ch], s.shimmerHPIn[ch], s.shimmerHPOut[ch] = 0, 0, 0
	}
	s.earlyIdx = 0
	s.shimmerWrite = 0
	s.shimmerPhase = 0
	for line := range s.lines {
		clear(s.lines[line].buffer)
		s.lines[line].index, s.lines[line].low, s.lines[line].high = 0, 0, 0
		s.damp[line], s.low[line], s.hp[line] = 0, 0, 0
		s.gainLow[line] = s.targetGainLow[line]
		s.gainMid[line] = s.targetGainMid[line]
		s.modPhase[line] = float64(line) * 0.25
	}
	s.earlyMix = s.targetEarlyMix
	s.diffCoeff = s.targetDiff
	s.width = s.targetWidth
	s.shimmer = s.targetShimmer
	s.earlyDamp = s.targetEarlyDamp
}

func processAllpassCoeff(a *allpass, input, coeff float64) float64 {
	delayed := a.buffer[a.index]
	output := delayed - float64(coeff*input)
	a.buffer[a.index] = input + float64(coeff*output)
	a.index++
	if a.index == len(a.buffer) {
		a.index = 0
	}
	return output
}

func (s *reverbStudio) hannWeight(phase float64) float64 {
	x := float64(phase * shimmerHannSize)
	idx := int(x)
	if idx < 0 {
		idx = 0
	} else if idx >= shimmerHannSize {
		idx = shimmerHannSize - 1
	}
	frac := x - float64(idx)
	return s.hann[idx] + float64((s.hann[idx+1]-s.hann[idx])*frac)
}

func (s *reverbStudio) readShimmer(ch int, delay float64) float64 {
	buf := s.shimmerBuf[ch]
	pos := float64(s.shimmerWrite) - delay
	if pos < 0 {
		pos += float64(len(buf))
	}
	base := int(pos)
	if base >= len(buf) {
		base -= len(buf)
	}
	frac := pos - float64(base)
	next := base + 1
	if next >= len(buf) {
		next = 0
	}
	return buf[base] + float64((buf[next]-buf[base])*frac)
}

func (r *Reverb) processStudio(left, right float32) (float32, float32) {
	s := &r.studio
	input := [2]float64{float64(left), float64(right)}
	r.damp += float64((r.targetDamp - r.damp) * r.smooth)
	r.highpass += float64((r.targetHP - r.highpass) * r.smooth)
	r.mix += float64((r.targetMix - r.mix) * r.smooth)
	s.earlyMix += float64((s.targetEarlyMix - s.earlyMix) * r.smooth)
	s.diffCoeff += float64((s.targetDiff - s.diffCoeff) * r.smooth)
	s.width += float64((s.targetWidth - s.width) * r.smooth)
	s.shimmer += float64((s.targetShimmer - s.shimmer) * r.smooth)
	s.earlyDamp += float64((s.targetEarlyDamp - s.earlyDamp) * r.smooth)

	var sweep uint8
	if left == 0 || right == 0 {
		if left == 0 && right == 0 {
			if !r.excited {
				r.advanceStudioSilent()
				return 0, 0
			}
			r.quiet++
			if r.quiet%reverbFlushFrames == 0 {
				sweep = sweepLines
			}
		} else {
			r.quiet = 0
		}
		if left == 0 {
			r.quietIn[0]++
			if r.quietIn[0]%reverbFlushFrames == 0 {
				sweep |= sweepLeftInput
			}
		}
		if right == 0 {
			r.quietIn[1]++
			if r.quietIn[1]%reverbFlushFrames == 0 {
				sweep |= sweepRightInput
			}
		}
	} else {
		r.quiet = 0
	}
	r.excited = true

	// 12-tap stereo early reflections (cross-coupled L/R).
	earlyLen := len(s.earlyBuf[0])
	s.earlyBuf[0][s.earlyIdx] = input[0]
	s.earlyBuf[1][s.earlyIdx] = input[1]
	profile := &reverbModeProfiles[r.params.Studio.Mode]
	var early [2]float64
	for ch := range early {
		sum := 0.0
		for i, frames := range s.earlyTaps[ch] {
			idx := s.earlyIdx - frames
			if idx < 0 {
				idx += earlyLen
			}
			src := ch ^ (i & 1)
			sum += float64(s.earlyBuf[src][idx] * profile.earlyGains[i])
		}
		s.earlyLP[ch] += float64((sum - s.earlyLP[ch]) * s.earlyDamp)
		early[ch] = s.earlyLP[ch]
	}
	s.earlyIdx++
	if s.earlyIdx == earlyLen {
		s.earlyIdx = 0
	}

	// Predelay + 8-stage stereo input diffusion.
	var diffIn [2]float64
	diffCoeff := s.diffCoeff
	for ch := range input {
		pre := r.preRead(ch, r.newPre, input[ch])
		if r.preFade < 1 {
			old := r.preRead(ch, r.oldPre, input[ch])
			pre = float64(old*(1-r.preFade)) + float64(pre*r.preFade)
		}
		r.predelay[ch][r.preIndex] = input[ch]
		// Feed a modest share of early reflections into the tank so the room
		// blooms seamlessly into the diffuse tail.
		pre = pre + float64(early[ch]*float64(0.22*s.earlyMix))
		for st := range r.input[ch] {
			pre = processAllpassCoeff(&r.input[ch][st], pre, diffCoeff)
		}
		for st := range s.extraDiff[ch] {
			pre = processAllpassCoeff(&s.extraDiff[ch][st], pre, diffCoeff)
		}
		diffIn[ch] = pre
	}
	r.preIndex++
	if r.preIndex == len(r.predelay[0]) {
		r.preIndex = 0
		r.mix = subnormal.Flush64(r.mix)
	}
	if r.preFade < 1 {
		r.preFade = math.Min(1, r.preFade+r.fadeStep)
	}

	// All-8-line incommensurate modulated FDN read.
	var taps [8]float64
	var sum float64
	for line := range s.lines {
		mod := float64(s.modDepth * detmath.SinPi(s.modPhase[line]))
		s.modPhase[line] += s.modStep[line]
		if s.modPhase[line] >= 2 {
			s.modPhase[line] -= 2
		}
		length := r.newLength[line] + mod
		val := s.lines[line].read(length)
		if r.lengthFade < 1 {
			old := s.lines[line].read(r.oldLength[line] + mod)
			val = float64(old*(1-r.lengthFade)) + float64(val*r.lengthFade)
		}
		taps[line] = val
		sum += val
	}
	if r.lengthFade < 1 {
		r.lengthFade = math.Min(1, r.lengthFade+r.fadeStep)
	}

	// Dual-grain Hann-windowed +1 octave shimmer feedback.
	var shimOut [2]float64
	if s.shimmer > 1e-6 || s.targetShimmer > 1e-6 {
		inL := fastmath.Tanh(float64(0.25 * (taps[0] + taps[2] + taps[4] + taps[6])))
		inR := fastmath.Tanh(float64(0.25 * (taps[1] + taps[3] + taps[5] + taps[7])))
		s.shimmerBuf[0][s.shimmerWrite] = inL
		s.shimmerBuf[1][s.shimmerWrite] = inR

		ph0 := s.shimmerPhase
		ph1 := ph0 + 0.5
		if ph1 >= 1 {
			ph1 -= 1
		}
		g := float64(s.shimmerGrain)
		d0 := float64((1 - ph0) * g)
		d1 := float64((1 - ph1) * g)
		w0 := s.hannWeight(ph0)
		w1 := s.hannWeight(ph1)
		for ch := range shimOut {
			pitched := float64(s.readShimmer(ch, d0)*w0) + float64(s.readShimmer(ch, d1)*w1)
			s.shimmerLP[ch] += float64((pitched - s.shimmerLP[ch]) * s.shimmerLPCoeff)
			hp := float64(s.shimmerHPCoeff * (s.shimmerHPOut[ch] + s.shimmerLP[ch] - s.shimmerHPIn[ch]))
			s.shimmerHPIn[ch] = s.shimmerLP[ch]
			s.shimmerHPOut[ch] = hp
			shimOut[ch] = float64(hp * float64(s.shimmer*0.38))
		}
		s.shimmerPhase += s.shimmerStep
		if s.shimmerPhase >= 1 {
			s.shimmerPhase -= 1
		}
		s.shimmerWrite++
		if s.shimmerWrite == len(s.shimmerBuf[0]) {
			s.shimmerWrite = 0
		}
	}

	// Householder feedback with 2-band crossover decay, HF damping, and loop HP.
	var tankL, tankR float64
	for line := range s.lines {
		l := &s.lines[line]
		fb := taps[line] - float64(0.25*sum)
		s.low[line] += float64((fb - s.low[line]) * s.crossover)
		lowBand := s.low[line]
		midBand := fb - lowBand
		s.gainLow[line] += float64((s.targetGainLow[line] - s.gainLow[line]) * r.smooth)
		s.gainMid[line] += float64((s.targetGainMid[line] - s.gainMid[line]) * r.smooth)
		decayed := float64(lowBand*s.gainLow[line]) + float64(midBand*s.gainMid[line])

		s.damp[line] += float64((decayed - s.damp[line]) * r.damp)
		s.hp[line] += float64((s.damp[line] - s.hp[line]) * (1 - r.highpass))
		loopOut := s.damp[line] - s.hp[line]

		ch := line & 1
		in := float64(diffIn[ch]*0.25) + float64(shimOut[ch]*0.25)
		l.buffer[l.index] = in + loopOut
		l.index++
		if l.index == len(l.buffer) {
			l.index = 0
		}
		if ch == 0 {
			tankL += taps[line]
		} else {
			tankR += taps[line]
		}
	}
	tankL = float64(tankL * 0.25)
	tankR = float64(tankR * 0.25)

	// Blend early reflections, late tank, and a touch of direct shimmer sheen,
	// then apply M/S stereo width.
	earlyGain := float64(s.earlyMix * 0.9)
	wetL := tankL + float64(early[0]*earlyGain) + float64(shimOut[0]*0.35)
	wetR := tankR + float64(early[1]*earlyGain) + float64(shimOut[1]*0.35)
	mid := float64((wetL + wetR) * 0.5)
	side := float64(float64((wetL-wetR)*0.5) * s.width)
	wetL = mid + side
	wetR = mid - side

	outL := float64(input[0]*(1-r.mix)) + float64(wetL*r.mix)
	outR := float64(input[1]*(1-r.mix)) + float64(wetR*r.mix)
	if !finite(outL) || !finite(outR) || math.Abs(outL) > math.MaxFloat32 || math.Abs(outR) > math.MaxFloat32 {
		r.fault = true
		return 0, 0
	}
	if sweep != 0 {
		r.flushSubnormals(sweep)
		r.flushStudioSubnormals(sweep)
	}
	return subnormal.Flush(float32(outL)), subnormal.Flush(float32(outR))
}

func (r *Reverb) flushStudioSubnormals(parts uint8) {
	s := &r.studio
	for ch := range s.extraDiff {
		if parts&(sweepLeftInput<<ch) != 0 {
			for st := range s.extraDiff[ch] {
				a := &s.extraDiff[ch][st]
				flushRecent(a.buffer, a.index)
			}
			s.earlyLP[ch] = subnormal.Flush64(s.earlyLP[ch])
			flushRecent(s.earlyBuf[ch], s.earlyIdx)
		}
	}
	if parts&sweepLines == 0 {
		return
	}
	for line := range s.lines {
		l := &s.lines[line]
		s.damp[line] = subnormal.Flush64(s.damp[line])
		s.low[line] = subnormal.Flush64(s.low[line])
		s.hp[line] = subnormal.Flush64(s.hp[line])
		flushRecent(l.buffer, l.index)
	}
	for ch := range s.shimmerBuf {
		s.shimmerLP[ch] = subnormal.Flush64(s.shimmerLP[ch])
		s.shimmerHPIn[ch] = subnormal.Flush64(s.shimmerHPIn[ch])
		s.shimmerHPOut[ch] = subnormal.Flush64(s.shimmerHPOut[ch])
		flushRecent(s.shimmerBuf[ch], s.shimmerWrite)
	}
}

func (r *Reverb) advanceStudioSilent() {
	s := &r.studio
	for ch := range r.input {
		for st := range r.input[ch] {
			a := &r.input[ch][st]
			a.index++
			if a.index == len(a.buffer) {
				a.index = 0
			}
		}
		for st := range s.extraDiff[ch] {
			a := &s.extraDiff[ch][st]
			a.index++
			if a.index == len(a.buffer) {
				a.index = 0
			}
		}
	}
	s.earlyIdx++
	if s.earlyIdx == len(s.earlyBuf[0]) {
		s.earlyIdx = 0
	}
	r.preIndex++
	if r.preIndex == len(r.predelay[0]) {
		r.preIndex = 0
		r.mix = subnormal.Flush64(r.mix)
	}
	if r.preFade < 1 {
		r.preFade = math.Min(1, r.preFade+r.fadeStep)
	}
	if r.lengthFade < 1 {
		r.lengthFade = math.Min(1, r.lengthFade+r.fadeStep)
	}
	for line := range s.lines {
		s.modPhase[line] += s.modStep[line]
		if s.modPhase[line] >= 2 {
			s.modPhase[line] -= 2
		}
		s.gainLow[line] += float64((s.targetGainLow[line] - s.gainLow[line]) * r.smooth)
		s.gainMid[line] += float64((s.targetGainMid[line] - s.gainMid[line]) * r.smooth)
		l := &s.lines[line]
		l.index++
		if l.index == len(l.buffer) {
			l.index = 0
		}
	}
	s.shimmerPhase += s.shimmerStep
	if s.shimmerPhase >= 1 {
		s.shimmerPhase -= 1
	}
	s.shimmerWrite++
	if s.shimmerWrite == len(s.shimmerBuf[0]) {
		s.shimmerWrite = 0
	}
}
