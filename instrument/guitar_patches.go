package instrument

var guitarPatches = []Patch{
	{ID: "bridge-pick", Family: "Guitars", Name: "Bridge pick", Description: "Clean bright wound string with a short pick scrape and a spectrum that darkens as it decays.", Mode: "poly", body: `  param brightness = 4300Hz
  param resonance = 0.12
  param strike = 0.32
  param motion = 0.1
  param attack = 2ms
  param decay = 1050ms
  param release = 190ms
  voice poly {
    let amp = adsr(gate, attack, decay, 0, release)
    let pick = env(gate, 48ms)
    let drift = lfo(0.31Hz, sine) * motion
    let wire = sine(pitch) + sine(pitch * 2.003) * 0.26 + saw(pitch) * 0.1
    let scrape = highpass(noise(), 2600Hz) * strike
    out = svf(wire + scrape * pick * velocity, brightness * exp2(amp * 1.6 + drift), resonance) * amp * (0.32 + velocity * 0.68) * 0.088
  }
`},
	{ID: "palm-stack", Family: "Guitars", Name: "Palm stack", Description: "Muted, amp-driven guitar chunk with fast damping, a hard pick transient, and tight cabinet filtering.", Mode: "poly", body: `  param drive = 2.3
  param brightness = 1750Hz
  param strike = 0.3
  param attack = 3ms
  param decay = 300ms
  param release = 75ms
  voice poly {
    let amp = adsr(gate, attack, decay, 0, release)
    let pick = env(gate, 55ms)
    let wire = sine(pitch) + saw(pitch) * 0.2
    let chunk = highpass(noise(), 850Hz) * strike
    let driven = tanh((wire * (0.68 + velocity * 0.55) + chunk * pick * velocity) * drive)
    let cab = highpass(lowpass(driven, brightness * exp2(amp * 1.35)), 65Hz)
    out = cab * amp * (0.3 + velocity * 0.7) * 0.1
  }
`},
}
