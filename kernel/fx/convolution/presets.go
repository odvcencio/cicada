//go:build !tinygo

package convolution

import (
	"errors"
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

type presetSpec struct {
	name          string
	durationSec   float64
	predelayMs    float64
	rt60Sec       float64
	dampHz        float64
	earlyCount    int
	earlySpanMs   float64
	earlyGain     float64
	stereoWidth   float64
	springMod     bool
	seed          uint32
}

var presetSpecs = []presetSpec{
	{
		name:        "hall",
		durationSec: 2.6,
		predelayMs:  18,
		rt60Sec:     2.4,
		dampHz:      4200,
		earlyCount:  14,
		earlySpanMs: 85,
		earlyGain:   0.35,
		stereoWidth: 0.9,
		seed:        0x48414C4C,
	},
	{
		name:        "plate",
		durationSec: 1.8,
		predelayMs:  2,
		rt60Sec:     1.6,
		dampHz:      8500,
		earlyCount:  18,
		earlySpanMs: 28,
		earlyGain:   0.25,
		stereoWidth: 1.0,
		seed:        0x504C4154,
	},
	{
		name:        "room",
		durationSec: 0.75,
		predelayMs:  6,
		rt60Sec:     0.65,
		dampHz:      6500,
		earlyCount:  12,
		earlySpanMs: 42,
		earlyGain:   0.45,
		stereoWidth: 0.75,
		seed:        0x524F4F4D,
	},
	{
		name:        "chamber",
		durationSec: 1.25,
		predelayMs:  10,
		rt60Sec:     1.1,
		dampHz:      5200,
		earlyCount:  16,
		earlySpanMs: 58,
		earlyGain:   0.4,
		stereoWidth: 0.85,
		seed:        0x4348414D,
	},
	{
		name:        "spring",
		durationSec: 1.0,
		predelayMs:  4,
		rt60Sec:     0.9,
		dampHz:      3600,
		earlyCount:  10,
		earlySpanMs: 95,
		earlyGain:   0.5,
		stereoWidth: 0.6,
		springMod:   true,
		seed:        0x53505249,
	},
}

// PresetNames returns the built-in procedural impulse preset names in canonical order.
func PresetNames() []string {
	out := make([]string, len(presetSpecs))
	for i, s := range presetSpecs {
		out[i] = s.name
	}
	return out
}

// ValidPreset reports whether name is a built-in procedural convolution IR preset.
func ValidPreset(name string) bool {
	_, ok := lookupPreset(name)
	return ok
}

func lookupPreset(name string) (presetSpec, bool) {
	for _, s := range presetSpecs {
		if s.name == name {
			return s, true
		}
	}
	return presetSpec{}, false
}

func xorshift32(state *uint32) float64 {
	x := *state
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	*state = x
	// Map to [-1, 1) using exact 24-bit integer fraction.
	return float64(int32(x)>>8) / (1 << 23)
}

// SynthesizePreset generates a deterministic stereo impulse response for the
// named acoustic space at sampleRate with bounded length, bounded energy,
// zero NaNs/Infs, and flushed subnormals.
func SynthesizePreset(name string, sampleRate int) (left, right []float32, err error) {
	if sampleRate < 8000 || sampleRate > 192000 {
		return nil, nil, errors.New("invalid convolution sample rate")
	}
	spec, ok := lookupPreset(name)
	if !ok {
		return nil, nil, errors.New("unknown convolution preset")
	}
	frames := int(math.Round(spec.durationSec * float64(sampleRate)))
	if frames < 64 {
		frames = 64
	}
	if frames > MaxFrames || frames > sampleRate*12 {
		return nil, nil, errors.New("procedural convolution impulse exceeds frame limit")
	}
	left = make([]float32, frames)
	right = make([]float32, frames)

	rate := float64(sampleRate)
	predelayFrames := int(math.Round(spec.predelayMs * 0.001 * rate))
	if predelayFrames < 0 {
		predelayFrames = 0
	}
	if predelayFrames >= frames-8 {
		predelayFrames = frames / 4
	}

	// Exponential tail decay constant: -ln(1000) / RT60 ≈ -6.907755278982137 / RT60.
	decayRate := -6.907755278982137 / (spec.rt60Sec * rate)
	lpAlpha := detmath.Exp(-2 * math.Pi * spec.dampHz / rate)
	lpGain := 1 - lpAlpha
	hpAlpha := detmath.Exp(-2 * math.Pi * 25.0 / rate)

	// Deterministic early reflections seeded per channel.
	seedL := spec.seed ^ 0x13572468
	seedR := spec.seed ^ 0x24681357

	earlyBufL := make([]float64, frames)
	earlyBufR := make([]float64, frames)
	for i := 0; i < spec.earlyCount; i++ {
		frac := float64(i+1) / float64(spec.earlyCount+1)
		rL := float64(0.5 * xorshift32(&seedL))
		uL := 0.5 + rL
		jitterL := 0.85 + float64(0.3*uL)
		rR := float64(0.5 * xorshift32(&seedR))
		uR := 0.5 + rR
		jitterR := 0.85 + float64(0.3*uR)
		idxL := predelayFrames + int(float64(frac*spec.earlySpanMs*0.001*rate)*jitterL)
		idxR := predelayFrames + int(float64(frac*spec.earlySpanMs*0.001*rate)*jitterR)
		amp := spec.earlyGain * detmath.Exp(-2.5*frac)
		signL := 1.0
		if xorshift32(&seedL) < 0 {
			signL = -1.0
		}
		signR := 1.0
		if xorshift32(&seedR) < 0 {
			signR = -1.0
		}
		if idxL >= 0 && idxL < frames {
			earlyBufL[idxL] += float64(amp * signL)
		}
		if idxR >= 0 && idxR < frames {
			earlyBufR[idxR] += float64(amp * signR)
		}
	}

	// Fade-in over 1 ms and fade-out over the final 50 ms so the tail lands at exact zero.
	fadeInFrames := max(1, int(0.001*rate))
	fadeOutFrames := min(frames/4, max(8, int(0.05*rate)))

	var maxEnergy float64
	for ch := 0; ch < 2; ch++ {
		rng := spec.seed ^ 0x9E3779B9
		early := earlyBufL
		out := left
		if ch == 1 {
			rng = spec.seed ^ 0x85EBCA6B
			early = earlyBufR
			out = right
		}
		var lpState, hpPrevIn, hpPrevOut, energy float64
		for n := 0; n < frames; n++ {
			var tail float64
			if n >= predelayFrames {
				t := float64(n - predelayFrames)
				env := detmath.Exp(float64(decayRate * t))
				noise := xorshift32(&rng)
				if spec.springMod {
					// Dispersive spring chirp resonances modulate the noise bed.
					modExp := float64(420.0 * detmath.Exp(-t/float64(0.12*rate)))
					freqHz := 140.0 + modExp
					chirpArg := float64(float64(2*math.Pi*freqHz) * t) / rate
					chirp := detmath.Sin(chirpArg)
					boing := detmath.Cos(float64(2 * math.Pi * 52.0 * t / rate))
					noise = float64(0.65*noise) + float64(0.35*float64(chirp*boing))
				}
				// Soft onset for diffuse tail after predelay.
				onset := 1.0
				if n-predelayFrames < fadeInFrames {
					phase := float64(n-predelayFrames) / float64(fadeInFrames)
					onset = 0.5 * (1 - detmath.Cos(math.Pi*phase))
				}
				tail = float64(float64(noise*env)*onset) * 0.12
			}
			// Combine early reflections and tail, then lowpass-damp and highpass-clean.
			x := early[n] + tail
			lpState = float64(lpGain*x) + float64(lpAlpha*lpState)
			y := lpState
			if spec.stereoWidth < 1 && ch == 1 {
				// Mild deterministic stereo blending with left early reflection cue.
				y = float64(spec.stereoWidth*y) + float64((1-spec.stereoWidth)*earlyBufL[n])
			}
			hpOut := float64(hpAlpha * (hpPrevOut + y - hpPrevIn))
			hpPrevIn, hpPrevOut = y, hpOut
			y = hpOut

			if n >= frames-fadeOutFrames {
				rem := float64(frames-1-n) / float64(fadeOutFrames)
				win := 0.5 * (1 - detmath.Cos(math.Pi*rem))
				y = float64(y * win)
			}
			if !finite(y) || math.Abs(y) > math.MaxFloat32 {
				return nil, nil, errors.New("procedural convolution impulse overflow")
			}
			f32 := subnormal.Flush(float32(y))
			out[n] = f32
			sq := float64(float64(f32) * float64(f32))
			energy += sq
		}
		if energy > maxEnergy {
			maxEnergy = energy
		}
	}

	// Normalize linked stereo energy so channel L2 norm <= 0.65 (bounded headroom).
	const targetNorm = 0.65
	if maxEnergy > 0 {
		scale := float32(targetNorm / math.Sqrt(maxEnergy))
		for n := 0; n < frames; n++ {
			left[n] = subnormal.Flush(left[n] * scale)
			right[n] = subnormal.Flush(right[n] * scale)
		}
	}
	return left, right, nil
}
