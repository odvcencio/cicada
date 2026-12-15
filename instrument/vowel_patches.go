package instrument

var vowelPatches = []Patch{
	{ID: "open-vowel", Family: "Voices", Name: "Open vowel", Description: "Open AH voice: a clear sine fundamental and breathy harmonic source through 730 and 1090 Hz formants, with gentle vibrato swelling in after the attack.", Mode: "poly", body: `  param attack = 130ms
  param decay = 450ms
  param sustain = 0.84
  param release = 340ms
  param air = 0.08
  param vibrato_depth = 0.004
  param resonance = 0.38
  voice poly {
    let vib_rise = adsr(gate, 620ms, 150ms, 1, 250ms)
    let drift = pitch * exp2(lfo(5.1Hz, sine, note) * vibrato_depth * vib_rise)
    let source = saw(drift) + noise() * air
    let fund = sine(drift)
    let f1 = svf(highpass(source, 365Hz), 730Hz, resonance)
    let f2 = svf(highpass(source, 545Hz), 1090Hz, resonance)
    let amp = adsr(gate, attack, decay, sustain, release)
    let tone = mix(fund, f1, 0.5)
    out = mix(tone, f2, 0.3) * amp * (0.15 + velocity * 0.85) * 0.095
  }
`},
	{ID: "closed-vowel", Family: "Voices", Name: "Closed vowel", Description: "Closed OO voice: a clear sine fundamental and breathy harmonic source through 360 and 850 Hz formants, with gentle vibrato swelling in after the attack.", Mode: "poly", body: `  param attack = 130ms
  param decay = 450ms
  param sustain = 0.84
  param release = 340ms
  param air = 0.08
  param vibrato_depth = 0.004
  param resonance = 0.38
  voice poly {
    let vib_rise = adsr(gate, 620ms, 150ms, 1, 250ms)
    let drift = pitch * exp2(lfo(5.1Hz, sine, note) * vibrato_depth * vib_rise)
    let source = saw(drift) + noise() * air
    let fund = sine(drift)
    let f1 = svf(highpass(source, 180Hz), 360Hz, resonance)
    let f2 = svf(highpass(source, 425Hz), 850Hz, resonance)
    let amp = adsr(gate, attack, decay, sustain, release)
    let tone = mix(fund, f1, 0.5)
    out = mix(tone, f2, 0.3) * amp * (0.15 + velocity * 0.85) * 0.095
  }
`},
	// Map the note timbre control to rounded, open and spread vowels.
	{ID: "cantabile", Family: "Voices", Name: "Cantabile", Description: "Sing OO, AH and EE with note timbre. Pressure moves the glottal sound forward through the breath.", Mode: "poly", body: `  param attack = 37ms
  param release = 160ms
  param air = 0.15
  param resonance = 0.47
  param vibrato_depth = 0.003
  voice poly {
    let drift = pitch * exp2(lfo(5.3Hz, sine, note) * vibrato_depth)
    let spread = clamp(timbre * 2 - 1, 0, 1)
    let first = 350Hz + 830Hz * timbre - 850Hz * spread
    let second = 810Hz + 1470Hz * timbre
    let hiss = noise() * air
    let breath = saw(drift) + hiss
    let mouth = svf(highpass(breath, 260Hz), first, resonance) + svf(highpass(breath, 770Hz), second, resonance)
    let amp = adsr(gate, attack, 360ms, 0.83, release)
    out = (sine(drift) * 0.61 + mouth * (0.55 + pressure)) * velocity * amp * 0.115
  }
`},
}
