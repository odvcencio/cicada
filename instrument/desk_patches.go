package instrument

var deskPatches = []Patch{
	{
		ID:          "bow-desk",
		Name:        "Bow desk",
		Description: "Slow bowed solo: a short rosin scrape at the bow catch, warm saw harmonics over a clear sine fundamental, and vibrato that blooms in after the attack.",
		Family:      "Strings",
		Mode:        "poly",
		body: `  param brightness = 1800Hz
  param resonance = 0.14
  param vibrato_depth = 0.010
  param motion = 0.20
  param strike = 0.42
  param attack = 240ms
  param decay = 650ms
  param release = 580ms
  voice poly {
    let vib_on = adsr(gate, 620ms, 950ms, 1, 420ms)
    let fund = pitch * exp2(lfo(5.1Hz, sine, note) * vibrato_depth * vib_on)
    let body = sine(fund) + saw(fund) * 0.48
    let ros = env(gate, 165ms)
    let scrape = highpass(noise(), 3000Hz) * ros * strike * velocity
    let sway = lfo(0.27Hz, sine, note)
    let amp = adsr(gate, attack, decay, 0.85, release)
    out = svf(body + scrape, brightness * exp2(amp * 0.6 + sway * motion), resonance) * amp * velocity * 0.09
  }
`,
	},
	{
		ID:          "cane-reed",
		Name:        "Cane reed",
		Description: "Woody, breathy clarinet-like reed: a clear fundamental with odd harmonics only, a soft attack puff, and slowly drifting breath and brightness.",
		Family:      "Winds",
		Mode:        "poly",
		body: `  param brightness = 1550Hz
  param resonance = 0.18
  param air = 0.24
  param motion = 0.18
  param attack = 62ms
  param decay = 520ms
  param sustain = 0.82
  param release = 260ms
  voice poly {
    let reed = sine(pitch) * 0.62 + pulse(pitch, 0.5) * 0.22 + sine(pitch * 3) * 0.16
    let puff = env(gate, 150ms)
    let sway = lfo(0.31Hz, sine, note)
    let drift = sway * motion
    let breath = noise() * air * (0.4 + puff + drift)
    let amp = adsr(gate, attack, decay, sustain, release)
    out = svf(reed + breath, brightness * exp2(velocity * 0.4 + drift), resonance) * amp * velocity * 0.09
  }
`,
	},
}
