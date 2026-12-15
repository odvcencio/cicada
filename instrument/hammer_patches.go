package instrument

var hammerPatches = []Patch{
	{
		ID:          "felt-upright",
		Name:        "Felt upright piano",
		Description: "Upright piano: two beating unison strings over a soft octave partial, a short felt hammer thump, and a tone that darkens as it decays. Harder strikes are brighter and louder.",
		Family:      "Keys",
		Mode:        "poly",
		body: `  param brightness = 3600Hz
  param detune = 0.005
  param felt = 0.16
  param attack = 3ms
  param decay = 1350ms
  param sustain = 0.15
  param release = 320ms
  voice poly {
    let amp = adsr(gate, attack, decay, sustain, release)
    let hammer = adsr(gate, 1ms, 90ms, 0, 50ms)
    let string = sine(pitch) * 0.58 + sine(pitch * exp2(detune)) * 0.24
    let oct = sine(pitch * 2.004) * 0.19
    let body = string + oct * (0.35 + amp)
    let hit = noise() * felt * hammer
    out = lowpass(body + hit, brightness * exp2(amp * velocity + hammer)) * amp * velocity * 0.09
  }
`,
	},
	{
		ID:          "copper-kettle",
		Name:        "Copper kettle",
		Description: "Tuned orchestral kettledrum: a clear fundamental with fifth and copper-kettle membrane modes, a soft felt-mallet thump, and a gentle pitch settle into the written note.",
		Family:      "Percussion",
		Mode:        "poly",
		body: `  param drop = 0.06
  param strike = 0.28
  param brightness = 2300Hz
  param attack = 5ms
  param decay = 1750ms
  param release = 380ms
  voice poly {
    let dip = env(gate, 85ms)
    let f = pitch * exp2(drop * dip)
    let fund = sine(f)
    let modes = sine(f * 1.5) + sine(f * 1.98) * 0.36 + sine(f * 2.44) * 0.22
    let amp = adsr(gate, attack, decay, 0, release)
    let hit = adsr(gate, 1ms, 360ms, 0, 120ms)
    let excite = hit * strike * velocity
    let mallet = noise() * excite
    out = lowpass(fund + modes * excite + mallet, brightness) * amp * velocity * 0.092
  }
`,
	},
}
