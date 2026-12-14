//go:build !tinygo

package instrument

import "strings"

// Band wind recipes are authored DSP-graph fallbacks built only from
// shipped kernel/graph primitives (sine, noise, adsr, svf, lowpass,
// highpass). They compile through the ordinary instrument pipeline, so
// they add zero bytes to the tiny core cicada-kernel.wasm: the sound is
// described in the score, not baked into the kernel. Each recipe returns
// a Patch, the same authored form as the built-in patch library, so its
// source can be copied into a score and edited there.

// FluteBandRecipe is an air-led flute: a warm fundamental with a soft
// second harmonic, a breath-chiff noise burst at the attack, and a
// whisper of sustained breath under the tone.
func FluteBandRecipe() Patch {
	return Patch{
		ID:          "flute-band",
		Name:        "Flute (band)",
		Description: "Air-led flute: fundamental warmth under a breath-chiff burst and a faint sustained breath.",
		Mode:        "poly",
		body: `  param brightness = 3200Hz
  param breath = 0.4
  param attack = 80ms
  param decay = 600ms
  param sustain = 0.85
  param release = 350ms
  voice poly {
    let tone = sine(pitch) * 0.72 + sine(pitch * 2) * 0.2 + sine(pitch * 3.01) * 0.06 + sine(pitch * 4.02) * 0.02
    let amp = adsr(gate, attack, decay, sustain, release)
    let chiff = adsr(gate, 5ms, 160ms, 0, 90ms)
    let air = noise() * (chiff * breath + amp * 0.05)
    let body = tone + air * 0.35
    out = svf(body, brightness, 0.08) * amp * (0.55 + velocity * 0.45) * 0.09
  }
`,
	}
}

// ClarinetBandRecipe is a mellow clarinet in the lower register: a
// cylindrical bore speaks odd harmonics only (sine partials at 1x, 3x,
// 5x, 7x — no even harmonics), darkened by a low resting cutoff.
func ClarinetBandRecipe() Patch {
	return Patch{
		ID:          "clarinet-band",
		Name:        "Clarinet (band)",
		Description: "Mellow odd-harmonic clarinet: hollow sine partials at 1x, 3x, 5x, 7x under a dark lowpass.",
		Mode:        "poly",
		body: `  param brightness = 950Hz
  param attack = 55ms
  param decay = 700ms
  param sustain = 0.8
  param release = 220ms
  voice poly {
    let tone = sine(pitch) * 0.62 + sine(pitch * 3) * 0.27 + sine(pitch * 5) * 0.085 + sine(pitch * 7) * 0.025
    let amp = adsr(gate, attack, decay, sustain, release)
    out = lowpass(tone, brightness) * amp * (0.6 + velocity * 0.4) * 0.1
  }
`,
	}
}

// ShimmerBandRecipe is a bright piccolo/shimmer voice: the sounding
// fundamental sits an octave above the written pitch with its own
// harmonics, a fast attack, a highpass that strips the written
// fundamental, and a sparkling noise edge.
func ShimmerBandRecipe() Patch {
	return Patch{
		ID:          "shimmer-band",
		Name:        "Shimmer piccolo (band)",
		Description: "Bright upper shimmer/piccolo: octave-up harmonics, highpassed body, and a short sparkling noise edge.",
		Mode:        "poly",
		body: `  param brightness = 6500Hz
  param attack = 18ms
  param decay = 450ms
  param sustain = 0.7
  param release = 160ms
  voice poly {
    let tone = sine(pitch * 2) * 0.5 + sine(pitch * 4) * 0.22 + sine(pitch * 6) * 0.1 + sine(pitch * 8) * 0.04 + sine(pitch) * 0.08
    let amp = adsr(gate, attack, decay, sustain, release)
    let sparkle_env = adsr(gate, 2ms, 120ms, 0, 70ms)
    let sparkle = noise() * sparkle_env * 0.18
    let body = highpass(tone + sparkle, pitch * 1.5)
    out = svf(body, brightness, 0.12) * amp * (0.5 + velocity * 0.5) * 0.085
  }
`,
	}
}

// BandWindRecipe returns the band wind recipe for a kind name
// ("flute", "clarinet", "shimmer"/"piccolo", with optional "-band" or
// "_band" suffix). The second result is false for an unknown kind.
func BandWindRecipe(kind string) (Patch, bool) {
	normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(kind)), "_", "-")
	switch normalized {
	case "flute", "flute-band":
		return FluteBandRecipe(), true
	case "clarinet", "clarinet-band":
		return ClarinetBandRecipe(), true
	case "shimmer", "shimmer-band", "piccolo", "piccolo-band":
		return ShimmerBandRecipe(), true
	}
	return Patch{}, false
}
