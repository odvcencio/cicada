package instrument

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Patch is an authored instrument graph. Adding a patch copies its source into
// the score so its parameters and sound remain editable and versioned there.
type Patch struct {
	ID          string
	Name        string
	Description string
	Family      string
	Mode        string
	body        string
}

var patchName = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,63}$`)

// Source emits a declaration using the requested score identifier. Every patch
// has a fixed output gain; changing polyphony never changes a held note's gain.
func (p Patch) Source(name string) (string, error) {
	if !patchName.MatchString(name) || name == "acid" || name == "drums" || name == "audio" {
		return "", fmt.Errorf("choose a lowercase instrument name, excluding acid, drums, and audio")
	}
	if p.body == "" {
		return "", fmt.Errorf("unknown instrument patch")
	}
	return "instrument " + name + " {\n" + p.body + "}\n", nil
}

// Patches returns a copy of the built-in patch library in display order.
func Patches() []Patch {
	return slices.Clone(patches)
}

func FindPatch(id string) (Patch, bool) {
	for _, p := range patches {
		if p.ID == id {
			return p, true
		}
	}
	return Patch{}, false
}

// ParameterLiteral accepts a finite number in a declared parameter's unit or
// an explicit compatible Cicada literal. Primitive-specific limits belong to
// the DSP implementation; this adapter does not invent a universal range.
func ParameterLiteral(program *Program, name, value string) (string, error) {
	if program == nil {
		return "", fmt.Errorf("instrument graph is required")
	}
	var parameter *Node
	for i := range program.Nodes {
		if program.Nodes[i].Op == "param" && program.Nodes[i].Name == name {
			parameter = &program.Nodes[i]
			break
		}
	}
	if parameter == nil {
		return "", fmt.Errorf("instrument does not declare parameter %q", name)
	}
	value = strings.TrimSpace(value)
	if number, err := strconv.ParseFloat(value, 64); err == nil {
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return "", fmt.Errorf("instrument parameter must be finite")
		}
		switch parameter.Type {
		case Hz:
			value += "Hz"
		case MS:
			value += "ms"
		case DB:
			value += "dB"
		}
	}
	typ, err := literalType(value)
	if err != nil || typ != parameter.Type {
		return "", fmt.Errorf("parameter %s must use %s", name, parameter.Type)
	}
	number, err := numericLiteral(value)
	if err != nil || math.IsNaN(float64(number)) || math.IsInf(float64(number), 0) {
		return "", fmt.Errorf("instrument parameter must be finite and representable")
	}
	return value, nil
}

// Detune is in octaves (0.005 = 6 cents). ADSR times are milliseconds;
// brightness is the resting filter cutoff, before its separate envelope.
var patches = slices.Concat(originalPatches, deskPatches, guitarPatches, hammerPatches, vowelPatches, vectorPatches())

var originalPatches = []Patch{
	{ID: "warm-pad", Family: "Pads", Name: "Warm pad", Description: "Two softly detuned saws, a slow filter bloom, and a long release.", Mode: "poly", body: `  param brightness = 1100Hz
  param resonance = 0.16
  param detune = 0.005
  param attack = 320ms
  param decay = 900ms
  param sustain = 0.72
  param release = 1400ms
  voice poly {
    let tone = (saw(pitch / exp2(detune)) + saw(pitch * exp2(detune))) * 0.5
    let amp = adsr(gate, attack, decay, sustain, release)
    let bloom = adsr(gate, 480ms, 1200ms, 0.28, 1700ms)
    out = svf(tone, brightness * exp2(bloom * 2), resonance) * amp * (0.65 + velocity * 0.35) * 0.065
  }
`},
	{ID: "wide-strings", Family: "Pads", Name: "Wide strings", Description: "Three detuned saws with a gentle bow attack and sustained, airy harmonics.", Mode: "poly", body: `  param brightness = 2400Hz
  param resonance = 0.1
  param detune = 0.0085
  param attack = 180ms
  param decay = 850ms
  param sustain = 0.82
  param release = 1100ms
  voice poly {
    let tone = (saw(pitch / exp2(detune)) + saw(pitch) + saw(pitch * exp2(detune))) / 3
    let amp = adsr(gate, attack, decay, sustain, release)
    let color = adsr(gate, 280ms, 1100ms, 0.45, 1200ms)
    out = svf(tone, brightness * exp2(color * 1.2), resonance) * amp * (0.7 + velocity * 0.3) * 0.06
  }
`},
	{ID: "poly-brass", Family: "Keys", Name: "Poly brass", Description: "A saw and pulse blend with a quick, expressive filter attack for brass and keys.", Mode: "poly", body: `  param brightness = 850Hz
  param resonance = 0.2
  param width = 0.43
  param attack = 12ms
  param decay = 550ms
  param sustain = 0.65
  param release = 180ms
  voice poly {
    let tone = (saw(pitch) + pulse(pitch * 1.003, width)) * 0.5
    let amp = adsr(gate, attack, decay, sustain, release)
    let bite = adsr(gate, 9ms, 320ms, 0.18, 160ms)
    out = svf(tone, brightness * exp2(bite * (1.7 + velocity)), resonance) * amp * (0.45 + velocity * 0.55) * 0.065
  }
`},
	{ID: "silk-pluck", Family: "Plucks", Name: "Silk pluck", Description: "A narrow pulse and sine with a bright transient and short, rounded decay.", Mode: "poly", body: `  param brightness = 720Hz
  param resonance = 0.17
  param width = 0.32
  param attack = 2ms
  param decay = 320ms
  param release = 90ms
  voice poly {
    let tone = pulse(pitch, width) * 0.7 + sine(pitch) * 0.3
    let amp = adsr(gate, attack, decay, 0, release)
    let snap = adsr(gate, 1ms, 210ms, 0, 80ms)
    out = svf(tone, brightness * exp2(snap * 3.7), resonance) * amp * (0.35 + velocity * 0.65) * 0.08
  }
`},
	{ID: "round-bass", Family: "Bass", Name: "Round bass", Description: "A monophonic sine, saw, and sub blend with a warm, restrained filter punch.", Mode: "mono", body: `  param brightness = 260Hz
  param resonance = 0.12
  param attack = 4ms
  param decay = 240ms
  param sustain = 0.78
  param release = 85ms
  voice mono {
    let tone = sine(pitch) * 0.5 + saw(pitch) * 0.25 + sine(pitch / 2) * 0.25
    let amp = adsr(gate, attack, decay, sustain, release)
    let punch = adsr(gate, 2ms, 190ms, 0.1, 80ms)
    out = svf(tone, brightness * exp2(punch * 1.8), resonance) * amp * (0.55 + velocity * 0.45) * 0.25
  }
`},
	{ID: "soft-bell", Family: "Plucks", Name: "Soft bell", Description: "Three gently inharmonic sine partials with a soft strike and lingering decay.", Mode: "poly", body: `  param brightness = 6500Hz
  param resonance = 0.05
  param color = 0.32
  param attack = 3ms
  param decay = 1700ms
  param release = 700ms
  voice poly {
    let body = sine(pitch) * 0.68
    let partials = sine(pitch * 2.005) * 0.22 + sine(pitch * 3.99) * 0.1
    let amp = adsr(gate, attack, decay, 0, release)
    let shimmer = adsr(gate, 2ms, 950ms, 0, 500ms)
    let tone = body + partials * (color + shimmer * 0.68)
    out = svf(tone, brightness, resonance) * amp * (0.3 + velocity * 0.7) * 0.075
  }
`},
	{ID: "celesta", Family: "Keys", Name: "Celesta", Description: "Felt strike and a steel bar over a ringing wooden resonator. Harder strokes bring out the metal.", Mode: "poly", body: `  octave = 5
  param attack = 3ms
  param decay = 1650ms
  param release = 470ms
  param steel = 0.42
  param felt = 0.07
  voice poly {
    let ring = adsr(gate, attack, decay, 0, release)
    let strike = adsr(gate, 1ms, 152ms, 0, 95ms)
    let touch = env(gate, 31ms)
    let box = sine(pitch) + sine(pitch * 2.003) * 0.109
    let bar = sine(pitch * 2.756) + sine(pitch * 5.408) * 0.32
    let hammer = lowpass(noise(), 3400Hz) * touch * felt
    let metal = bar * strike * steel * velocity
    out = (box * ring * ring + metal + hammer) * velocity * 0.077
  }
`},
	{ID: "felt-tines", Family: "Keys", Name: "Felt tines", Description: "A soft electric piano with a bright tine that rings out on harder strikes.", Mode: "poly", body: `  param bark = 1.65
  param brightness = 3600Hz
  param attack = 4ms
  param decay = 1350ms
  param sustain = 0.24
  param release = 290ms
  voice poly {
    let hammer = adsr(gate, 1ms, 290ms, 0.08, 90ms)
    let tine = pm(pitch, sine(pitch * 2.003), hammer * bark * velocity * velocity)
    let body = sine(pitch) * 0.38 + tine * 0.62
    let amp = adsr(gate, attack, decay, sustain, release)
    out = lowpass(body, brightness) * amp * (0.18 + velocity * 0.82) * 0.092
  }
`},
	{ID: "reed-console", Family: "Keys", Name: "Reed console", Description: "A reedy electric keyboard with a driven attack and slow tremolo.", Mode: "poly", body: `  param drive = 1.7
  param motion = 0.18
  param brightness = 1850Hz
  param attack = 5ms
  param decay = 780ms
  param sustain = 0.36
  param release = 145ms
  voice poly {
    let edge = adsr(gate, 2ms, 180ms, 0.1, 80ms)
    let reed = sine(pitch) + saw(pitch * 2) * edge * velocity
    let tone = lowpass(tanh(reed * drive), brightness)
    let amp = adsr(gate, attack, decay, sustain, release)
    out = tone * amp * (1 + lfo(4.8Hz, sine) * motion) * (0.2 + velocity * 0.8) * 0.073
  }
`},
	{ID: "drawbar-room", Family: "Keys", Name: "Drawbar room", Description: "A sustained organ with a percussive third harmonic and pulsing upper bars.", Mode: "poly", body: `  param strike = 0.43
  param motion = 0.25
  param attack = 6ms
  param decay = 220ms
  param sustain = 0.9
  param release = 54ms
  voice poly {
    let click = adsr(gate, 1ms, 160ms, 0, 45ms)
    let bars = sine(pitch * 2) * 0.3 + sine(pitch * 4) * 0.12
    let keys = sine(pitch) + bars * (1 + lfo(5.6Hz, sine) * motion)
    let amp = adsr(gate, attack, decay, sustain, release)
    out = (keys + sine(pitch * 3) * click * strike) * amp * (0.58 + velocity * 0.42) * 0.064
  }
`},
	{ID: "tape-choir", Family: "Pads", Name: "Tape choir", Description: "Breathy vowel bands drift over a steady fundamental as the chord opens.", Mode: "poly", body: `  param brightness = 1050Hz
  param motion = 0.32
  param air = 0.13
  param attack = 440ms
  param decay = 1250ms
  param sustain = 0.78
  param release = 1850ms
  voice poly {
    let breath = saw(pitch) + noise() * air
    let sweep = brightness * exp2(lfo(0.19Hz, sine) * motion)
    let vowel = highpass(svf(breath, sweep, 0.63), sweep * 0.55)
    let amp = adsr(gate, attack, decay, sustain, release)
    out = (vowel * 0.55 + sine(pitch) * 0.45) * amp * (0.4 + velocity * 0.6) * 0.085
  }
`},
	{ID: "polar-light", Family: "Pads", Name: "Polar light", Description: "A glassy pad with a slow wave of phase modulation and a floating octave.", Mode: "poly", body: `  param bark = 0.85
  param motion = 0.65
  param attack = 610ms
  param decay = 1500ms
  param sustain = 0.76
  param release = 2150ms
  voice poly {
    let tide = 1 + lfo(0.23Hz, sine) * motion
    let core = pm(pitch, sine(pitch * 3.002), bark * tide * velocity)
    let halo = sine(pitch * 2.004) * 0.24
    let amp = adsr(gate, attack, decay, sustain, release)
    out = (core + halo) * amp * (0.35 + velocity * 0.65) * 0.067
  }
`},
	{ID: "cedar-pick", Family: "Plucks", Name: "Cedar pick", Description: "A rounded string pluck with a brief pick noise and a hollow second harmonic.", Mode: "poly", body: `  param strike = 0.26
  param brightness = 2600Hz
  param attack = 2ms
  param decay = 580ms
  param release = 130ms
  voice poly {
    let pick = adsr(gate, 1ms, 36ms, 0, 26ms)
    let string = sine(pitch) + sine(pitch * 2.009) * 0.35
    let tone = lowpass(string + noise() * strike * pick * velocity, brightness)
    let amp = adsr(gate, attack, decay, 0, release)
    out = tone * amp * (0.2 + velocity * 0.8) * 0.076
  }
`},
	{ID: "wire-harp", Family: "Plucks", Name: "Wire harp", Description: "A long wire shimmer that settles into a clear, plucked fundamental.", Mode: "poly", body: `  param bark = 1.35
  param brightness = 5500Hz
  param attack = 2ms
  param decay = 1250ms
  param release = 460ms
  voice poly {
    let bend = adsr(gate, 1ms, 180ms, 0.09, 70ms)
    let wire = pm(pitch, sine(pitch * 5.01), bend * bark * velocity)
    let body = wire * 0.7 + sine(pitch * 1.003) * 0.3
    let amp = adsr(gate, attack, decay, 0, release)
    out = lowpass(body, brightness) * amp * (0.26 + velocity * 0.74) * 0.095
  }
`},
	{ID: "velvet-sub", Family: "Bass", Name: "Velvet sub", Description: "A deep sine bass with a quick pitch drop and soft saturation for smaller speakers.", Mode: "mono", body: `  octave = 2
  param drop = 0.47
  param drive = 1.8
  param attack = 3ms
  param decay = 960ms
  param sustain = 0.42
  param release = 140ms
  voice mono {
    let dive = adsr(gate, 1ms, 42ms, 0, 20ms)
    let sub = sine(pitch * exp2(drop * dive))
    let amp = adsr(gate, attack, decay, sustain, release)
    out = lowpass(tanh(sub * drive), 950Hz) * amp * (0.32 + velocity * 0.68) * 0.18
  }
`},
	{ID: "split-reese", Family: "Bass", Name: "Split reese", Description: "Two beating saws over a centred sine, with slow movement in the upper band.", Mode: "mono", body: `  octave = 2
  param brightness = 520Hz
  param detune = 0.016
  param motion = 0.58
  param attack = 9ms
  param decay = 350ms
  param sustain = 0.81
  param release = 105ms
  voice mono {
    let pair = saw(pitch / exp2(detune)) + saw(pitch * exp2(detune))
    let growl = svf(pair, brightness * exp2(lfo(0.56Hz, sine) * motion), 0.27)
    let amp = adsr(gate, attack, decay, sustain, release)
    out = (sine(pitch) * 0.62 + growl * 0.24) * amp * (0.32 + velocity * 0.68) * 0.22
  }
`},
	{ID: "rubber-bass", Family: "Bass", Name: "Rubber bass", Description: "A short, springy bass with a velocity-sensitive slap and a smooth tail.", Mode: "mono", body: `  octave = 2
  param bark = 2.85
  param brightness = 2100Hz
  param attack = 3ms
  param decay = 370ms
  param sustain = 0.18
  param release = 86ms
  voice mono {
    let snap = adsr(gate, 2ms, 125ms, 0.08, 60ms)
    let bass = pm(pitch, sine(pitch * 2), snap * bark * velocity)
    let amp = adsr(gate, attack, decay, sustain, release)
    out = lowpass(bass, brightness) * amp * (0.25 + velocity * 0.75) * 0.2
  }
`},
	{ID: "hollow-flute", Family: "Leads", Name: "Hollow flute", Description: "A soft, breathy lead with a little pitch movement and a rounded attack.", Mode: "mono", body: `  param air = 0.16
  param vibrato_depth = 0.004
  param brightness = 2800Hz
  param attack = 48ms
  param decay = 280ms
  param sustain = 0.86
  param release = 170ms
  voice mono {
    let drift = pitch * exp2(lfo(5.2Hz, sine) * vibrato_depth)
    let pipe = sine(drift) + sine(drift * 2) * velocity * 0.21
    let wind = highpass(noise(), 1200Hz) * air
    let amp = adsr(gate, attack, decay, sustain, release)
    out = lowpass(pipe + wind, brightness) * amp * (0.22 + velocity * 0.78) * 0.16
  }
`},
	{ID: "ribbon-lead", Family: "Leads", Name: "Ribbon lead", Description: "A singing saw lead that scoops up to the note as the filter opens.", Mode: "mono", body: `  param scoop = 0.065
  param brightness = 1450Hz
  param resonance = 0.28
  param attack = 18ms
  param decay = 430ms
  param sustain = 0.78
  param release = 235ms
  voice mono {
    let lip = adsr(gate, 1ms, 75ms, 0, 20ms)
    let body = saw(pitch / exp2(lip * scoop))
    let amp = adsr(gate, attack, decay, sustain, release)
    out = svf(body, brightness * exp2(amp * velocity), resonance) * amp * (0.3 + velocity * 0.7) * 0.16
  }
`},
	{ID: "pulse-arc", Family: "Leads", Name: "Pulse arc", Description: "A bright, moving pulse under a sharp resonant sweep.", Mode: "mono", body: `  param width = 0.38
  param brightness = 980Hz
  param resonance = 0.42
  param attack = 6ms
  param decay = 260ms
  param sustain = 0.66
  param release = 115ms
  voice mono {
    let pwm = pulse(pitch, width + lfo(0.92Hz, triangle) * 0.09)
    let sweep = adsr(gate, 12ms, 250ms, 0.24, 85ms)
    let amp = adsr(gate, attack, decay, sustain, release)
    out = svf(pwm, brightness * exp2(sweep * 2.2), resonance) * amp * (0.26 + velocity * 0.74) * 0.14
  }
`},
	{ID: "ember-horn", Family: "Leads", Name: "Ember horn", Description: "A warm solo horn that grows rougher with harder attacks.", Mode: "mono", body: `  param drive = 1.45
  param brightness = 1680Hz
  param attack = 67ms
  param decay = 510ms
  param sustain = 0.8
  param release = 210ms
  voice mono {
    let brass = sine(pitch) * 0.78 + saw(pitch) * 0.42
    let amp = adsr(gate, attack, decay, sustain, release)
    let edge = tanh(brass * drive * (0.5 + velocity))
    out = lowpass(edge, brightness * amp + 240Hz) * amp * (0.38 + velocity * 0.62) * 0.16
  }
`},
	{ID: "rosewood", Family: "Percussion", Name: "Rosewood", Description: "A tuned wooden bar with a hard mallet click and a fast, hollow decay.", Mode: "poly", body: `  param strike = 0.58
  param attack = 2ms
  param decay = 410ms
  param release = 135ms
  voice poly {
    let hit = adsr(gate, 1ms, 55ms, 0, 32ms)
    let bar = sine(pitch * 4.02) + sine(pitch * 9.13) * 0.24
    let amp = adsr(gate, attack, decay, 0, release)
    out = (sine(pitch) + bar * hit * strike * velocity) * amp * (0.16 + velocity * 0.84) * 0.072
  }
`},
	{ID: "copper-bowl", Family: "Percussion", Name: "Copper bowl", Description: "A ringing metal bowl with beating partials that drift into a long tail.", Mode: "poly", body: `  param strike = 0.48
  param attack = 6ms
  param decay = 2450ms
  param release = 1240ms
  voice poly {
    let ring = sine(pitch * 2.71) + sine(pitch * 4.85) * 0.55
    let strike_env = adsr(gate, 1ms, 620ms, 0, 320ms)
    let bowl = sine(pitch) + sine(pitch * 1.006) * 0.45
    let amp = adsr(gate, attack, decay, 0, release)
    out = (bowl + ring * strike_env * strike) * amp * (0.24 + velocity * 0.76) * 0.054
  }
`},
	{ID: "clay-drum", Family: "Percussion", Name: "Clay drum", Description: "A pitched hand drum with a falling tone and a short skin slap.", Mode: "poly", body: `  param drop = 0.24
  param strike = 0.42
  param brightness = 3400Hz
  param attack = 2ms
  param decay = 280ms
  param release = 105ms
  voice poly {
    let tap = adsr(gate, 1ms, 48ms, 0, 15ms)
    let drum = sine(pitch * exp2(tap * drop))
    let slap = lowpass(noise(), brightness) * strike * tap
    let amp = adsr(gate, attack, decay, 0, release)
    out = (drum + slap) * amp * (0.2 + velocity * 0.8) * 0.092
  }
`},
	{ID: "ice-chime", Family: "Percussion", Name: "Ice chime", Description: "A bright struck chime with a brittle attack and a clean, high ring.", Mode: "poly", body: `  param bark = 2.2
  param attack = 1ms
  param decay = 980ms
  param release = 670ms
  voice poly {
    let sparkle = adsr(gate, 1ms, 320ms, 0.16, 125ms)
    let bell = pm(pitch, sine(pitch * 3.47), sparkle * bark * velocity)
    let amp = adsr(gate, attack, decay, 0, release)
    out = (bell * 0.64 + sine(pitch * 2.001) * 0.36) * amp * (0.2 + velocity * 0.8) * 0.089
  }
`},
	{ID: "downstroke", Family: "Bass", Name: "Downstroke", Description: "Picked bass with a short fret clank over a sustained, driven low string.", Mode: "poly", body: `  octave = 2
  param strike = 0.48
  param drive = 2.1
  param brightness = 1450Hz
  param release = 31ms
  voice poly {
    let snap = env(gate, 37ms)
    let wire = pitch * (1 + snap * 0.016)
    let body = sine(wire) + sine(wire * 2.002) * 0.45 + saw(wire) * 0.38
    let pick = (highpass(noise(), 1700Hz) * 0.45 + pulse(wire * 5, 0.29)) * strike * snap
    let amp = adsr(gate, 1ms, 412ms, 0.42, release)
    let bass = lowpass(tanh(body * drive + pick), brightness * (1 + 3 * snap))
    out = highpass(bass, 22Hz) * amp * velocity * 0.137
  }
`},
	{ID: "redial", Family: "Leads", Name: "Redial", Description: "Five detuned saws opening into a bright octave with a short pitch scoop.", Mode: "poly", body: `  param detune = 0.014
  param scoop = 0.065
  param brightness = 3950Hz
  param release = 76ms
  voice poly {
    let f = pitch / exp2(env(gate, 44ms) * scoop)
    let wide = exp2(detune)
    let close = exp2(detune * 0.39)
    let outside = saw(f * wide) + saw(f / wide)
    let inside = saw(f / close) + saw(f * close)
    let stack = saw(f) + outside + inside + saw(f * 2.003) * 0.43
    let amp = adsr(gate, 4ms, 205ms, 0.84, release)
    out = svf(stack, brightness * exp2(env(gate, 225ms)), 0.13) * amp * velocity * 0.053
  }
`},
	{ID: "two-step", Family: "Bass", Name: "Two step", Description: "A hollow organ bass with a quick octave knock and a rounded sub.", Mode: "poly", body: `  octave = 2
  param bark = 1.46
  param strike = 0.39
  param decay = 315ms
  param release = 51ms
  voice poly {
    let knock = env(gate, 99ms)
    let key = pm(pitch, sine(pitch * 2), knock * bark * velocity)
    let organ = sine(pitch * 3) * 0.22 + sine(pitch * 2) * strike * knock
    let amp = adsr(gate, 3ms, decay, 0.15, release)
    out = tanh(key * 0.85 + organ) * amp * velocity * 0.248
  }
`},
	{ID: "deck-stop", Family: "Percussion", Name: "Deck stop", Description: "A pitched scratch that slides down as the platter stops. Short gates cut the slide.", Mode: "poly", body: `  param drop = 0.53
  param strike = 0.57
  param decay = 290ms
  param resonance = 0.64
  voice poly {
    let speed = env(gate, decay)
    let f = pitch * exp2(drop * 5 * speed)
    let rasp = pulse(f, 0.17) + noise() * strike + saw(f * 1.98)
    let cut = adsr(gate, 3ms, decay, 0, 17ms)
    out = (svf(rasp, f * 2.8, resonance) + sine(pitch)) * cut * velocity * 0.048
  }
`},
	{ID: "flashbulb", Family: "Keys", Name: "Flashbulb", Description: "A clipped electric keyboard chord with an envelope wah that opens on hard hits.", Mode: "poly", body: `  param brightness = 500Hz
  param resonance = 0.41
  param motion = 0.82
  param decay = 370ms
  voice poly {
    let flick = adsr(gate, 29ms, decay, 0.09, 58ms)
    let tone = pulse(pitch, 0.26) * 0.31 + saw(pitch * 1.005) * 0.6 + sine(pitch * 2) * 0.29
    let amp = adsr(gate, 2ms, decay, 0.18, 45ms)
    out = svf(tone, brightness * exp2(motion * 3.5 * flick * velocity), resonance) * amp * velocity * 0.16
  }
`},
	{ID: "keypad", Family: "Plucks", Name: "Keypad", Description: "A glassy pluck with two metallic side tones and a momentary button click.", Mode: "poly", body: `  param color = 0.39
  param strike = 0.24
  param decay = 530ms
  param release = 167ms
  voice poly {
    let tap = env(gate, 17ms)
    let pair = sine(pitch * 2.013) + sine(pitch * 4.97) * 0.42
    let ring = sine(pitch) + pair * color * env(gate, 160ms)
    let amp = adsr(gate, 2ms, decay, 0, release)
    out = (ring + tap * strike * highpass(noise(), 2300Hz)) * amp * velocity * 0.107
  }
`},
	{ID: "underpass", Family: "Bass", Name: "Underpass", Description: "Phase modulation sweeps a pair of moving upper voices above a steady sine bass.", Mode: "poly", body: `  octave = 2
  param bark = 2.23
  param motion = 0.72
  param brightness = 1220Hz
  param release = 48ms
  voice poly {
    let swing = lfo(1.39Hz, sine) * motion
    let rasp = pm(pitch * 2, sine(pitch * 1.007), bark * (1 + swing))
    let comb = pm(pitch * 2.014, sine(pitch * 2.02), bark * (1 - swing))
    let top = highpass(lowpass(rasp + comb, brightness * exp2(swing)), 116Hz)
    let amp = adsr(gate, 4ms, 330ms, 0.8, release)
    out = (sine(pitch) + top * 0.49) * amp * velocity * 0.126
  }
`},
	{ID: "porch-light", Family: "Plucks", Name: "Porch light", Description: "A doubled high course that shimmers above a plucked string and slowly settles.", Mode: "poly", body: `  param detune = 0.007
  param strike = 0.55
  param decay = 1780ms
  param release = 480ms
  voice poly {
    let tap = env(gate, 145ms)
    let course = sine(pitch * 2 * exp2(detune)) + sine(pitch * 2 / exp2(detune))
    let string = pm(pitch, sine(pitch * 3.002), tap * velocity * 1.65)
    let amp = adsr(gate, 4ms, decay, 0.04, release)
    out = (string + course * (0.16 + tap * strike)) * amp * velocity * 0.103
  }
`},
}
