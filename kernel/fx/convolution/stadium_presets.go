//go:build !tinygo

package convolution

import (
	"errors"
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// StadiumIRMeta describes a synthesized stadium impulse response returned by
// SynthesizeStadiumIR. The early taps are separate from the late field: they
// are filtered at EarlyDampHz, while the diffuse tail decays over
// LateDecaySec through the darker LateDampHz lowpass.
type StadiumIRMeta struct {
	Preset       string
	SampleRate   int
	Frames       int
	DurationSec  float64
	LateDecaySec float64 // late-field RT60 in seconds, within [0.7, 1.6]
	LateDampHz   float64 // late-field damping lowpass cutoff
	EarlyDampHz  float64 // distinct, brighter lowpass cutoff for the discrete taps
	DirectGain   float64 // actual amplitude of the aligned 0 ms direct spike
	EarlyTapMsL  [6]float64
	EarlyTapMsR  [6]float64
	EarlyGainL   [6]float64
	EarlyGainR   [6]float64
}

type stadiumSpec struct {
	name        string
	lateDecay   float64
	lateDampHz  float64
	earlyDampHz float64
	earlyGain   float64
	lateGain    float64
	seed        uint32
}

// fixed asymmetric stand taps; every weight is positive so the mono fold
// never suffers destructive cancellation between channels.
var stadiumSpecs = []stadiumSpec{
	{name: "near-stand", lateDecay: 0.85, lateDampHz: 3400, earlyDampHz: 9500, earlyGain: 1.15, lateGain: 0.07, seed: 0x4E454152},
	{name: "stadium-field", lateDecay: 1.5, lateDampHz: 1700, earlyDampHz: 7000, earlyGain: 0.9, lateGain: 0.09, seed: 0x4649454C},
}

var stadiumTapMsL = [6]float64{35, 48, 63, 79, 94, 110}
var stadiumTapMsR = [6]float64{37, 47, 59, 73, 89, 106}
var stadiumTapWeightsL = [6]float64{0.42, 0.34, 0.28, 0.22, 0.17, 0.13}
var stadiumTapWeightsR = [6]float64{0.38, 0.31, 0.25, 0.20, 0.15, 0.11}

// StadiumPresetNames returns the stadium impulse preset names in order.
func StadiumPresetNames() []string {
	out := make([]string, len(stadiumSpecs))
	for i, s := range stadiumSpecs {
		out[i] = s.name
	}
	return out
}

// ValidStadiumPreset reports whether name is a stadium impulse preset.
func ValidStadiumPreset(name string) bool {
	_, ok := lookupStadium(name)
	return ok
}

func lookupStadium(name string) (stadiumSpec, bool) {
	for _, s := range stadiumSpecs {
		if s.name == name {
			return s, true
		}
	}
	return stadiumSpec{}, false
}

// SynthesizeStadiumIR generates a deterministic stereo stadium impulse
// response: an aligned 0 ms direct spike per channel, six asymmetric
// 35-110 ms stand-return taps per channel through a bright early filter,
// and a separately damped diffuse late field decaying over
// LateDecaySec (0.7-1.6 s). The linked stereo energy is normalised to a
// bounded norm (0.65), all samples are finite and subnormal-flushed, and
// the direct spike remains the largest sample in each channel.
func SynthesizeStadiumIR(preset string, sampleRate int) (left, right []float32, meta StadiumIRMeta, err error) {
	return synthesizeStadiumIR(preset, sampleRate, true)
}

// SynthesizeStadiumWetIR is SynthesizeStadiumIR without the 0 ms direct
// dry spike: a clean wet-only send IR carrying only the stand returns
// and the diffuse late field, normalised to the same bounded norm.
// meta.DirectGain is therefore 0 and frame 0 of each channel is silent
// (the late field fades in over 5 ms); every other meta field, the frame
// count and the tap layout match SynthesizeStadiumIR for the preset.
func SynthesizeStadiumWetIR(preset string, sampleRate int) (left, right []float32, meta StadiumIRMeta, err error) {
	return synthesizeStadiumIR(preset, sampleRate, false)
}

func synthesizeStadiumIR(preset string, sampleRate int, includeDirect bool) (left, right []float32, meta StadiumIRMeta, err error) {
	if sampleRate < 8000 || sampleRate > 192000 {
		return nil, nil, StadiumIRMeta{}, errors.New("invalid convolution sample rate")
	}
	spec, ok := lookupStadium(preset)
	if !ok {
		return nil, nil, StadiumIRMeta{}, errors.New("unknown stadium preset")
	}
	rate := float64(sampleRate)
	durationSec := spec.lateDecay * 2
	frames := int(float64(durationSec*rate) + 0.5)
	if frames < 64 {
		frames = 64
	}
	if frames > MaxFrames || frames > sampleRate*12 {
		return nil, nil, StadiumIRMeta{}, errors.New("stadium impulse exceeds frame limit")
	}
	left = make([]float32, frames)
	right = make([]float32, frames)

	meta = StadiumIRMeta{
		Preset:       preset,
		SampleRate:   sampleRate,
		Frames:       frames,
		DurationSec:  float64(frames) / rate,
		LateDecaySec: spec.lateDecay,
		LateDampHz:   spec.lateDampHz,
		EarlyDampHz:  spec.earlyDampHz,
		EarlyTapMsL:  stadiumTapMsL,
		EarlyTapMsR:  stadiumTapMsR,
	}
	for i := 0; i < 6; i++ {
		meta.EarlyGainL[i] = spec.earlyGain * stadiumTapWeightsL[i]
		meta.EarlyGainR[i] = spec.earlyGain * stadiumTapWeightsR[i]
	}

	// Per-channel early tap buffers, run through their own bright filter.
	earlyBufL := make([]float64, frames)
	earlyBufR := make([]float64, frames)
	for i := 0; i < 6; i++ {
		idxL := int(float64(meta.EarlyTapMsL[i]*0.001*rate) + 0.5)
		idxR := int(float64(meta.EarlyTapMsR[i]*0.001*rate) + 0.5)
		if idxL >= 0 && idxL < frames {
			earlyBufL[idxL] += meta.EarlyGainL[i]
		}
		if idxR >= 0 && idxR < frames {
			earlyBufR[idxR] += meta.EarlyGainR[i]
		}
	}
	earlyAlpha := detmath.Exp(-6.283185307179586 * spec.earlyDampHz / rate)
	lateAlpha := detmath.Exp(-6.283185307179586 * spec.lateDampHz / rate)
	hpAlpha := detmath.Exp(-6.283185307179586 * 25.0 / rate)
	// Late field envelope: -60 dB at LateDecaySec, so -120 dB at the end
	// of the twice-as-long impulse, before the final fade to exact zero.
	decayRate := -6.907755278982137 / (spec.lateDecay * rate)
	fadeIn := max(1, int(0.005*rate))
	fadeOut := min(frames/4, max(8, int(0.05*rate)))

	out := [2][]float32{left, right}
	bufs := [2][]float64{earlyBufL, earlyBufR}
	seeds := [2]uint32{spec.seed ^ 0x9E3779B9, spec.seed ^ 0x85EBCA6B}
	var maxEnergy float64
	for ch := 0; ch < 2; ch++ {
		rng := seeds[ch]
		var earlyState, lateState, hpPrevIn, hpPrevOut, energy float64
		for n := 0; n < frames; n++ {
			// Early taps through the bright distinct filter (peak at the
			// tap frame itself, so tap alignment is sample-exact).
			earlyIn := bufs[ch][n]
			earlyState = float64((1-earlyAlpha)*earlyIn) + float64(earlyAlpha*earlyState)
			early := earlyState

			// Diffuse late field: seeded noise, exponential decay, soft
			// 5 ms onset, then the dark late damper.
			var tail float64
			if n >= fadeIn {
				t := float64(n - fadeIn)
				env := detmath.Exp(float64(decayRate * t))
				tail = float64(float64(xorshift32(&rng)*env) * spec.lateGain)
			}
			lateState = float64((1-lateAlpha)*tail) + float64(lateAlpha*lateState)

			direct := 0.0
			if includeDirect && n == 0 {
				direct = 1.0
			}
			y := float64(direct + float64(early+lateState))
			// Gentle 25 Hz clean-up, exactly as in SynthesizePreset; the
			// direct spike passes this with only the hpAlpha factor.
			hpOut := float64(hpAlpha * (hpPrevOut + y - hpPrevIn))
			hpPrevIn, hpPrevOut = y, hpOut
			y = hpOut

			if n >= frames-fadeOut {
				rem := float64(frames-1-n) / float64(fadeOut)
				win := 0.5 * (1 - detmath.Cos(math.Pi*rem))
				y = float64(y * win)
			}
			if y != y || math.IsInf(y, 0) || math.Abs(y) > math.MaxFloat32 {
				return nil, nil, StadiumIRMeta{}, errors.New("stadium impulse overflow")
			}
			f32 := subnormal.Flush(float32(y))
			out[ch][n] = f32
			energy += float64(float64(f32) * float64(f32))
		}
		if energy > maxEnergy {
			maxEnergy = energy
		}
	}

	// Linked stereo normalisation to a bounded norm, like SynthesizePreset.
	const targetNorm = 0.65
	if maxEnergy > 0 {
		scale := float32(targetNorm / math.Sqrt(maxEnergy))
		for n := 0; n < frames; n++ {
			left[n] = subnormal.Flush(left[n] * scale)
			right[n] = subnormal.Flush(right[n] * scale)
		}
	}
	meta.DirectGain = float64(left[0])
	return left, right, meta, nil
}
