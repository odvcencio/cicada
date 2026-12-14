package instrument

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/notation"
)

// crowdCicadaScore is the standalone stadium-crowd score, embedded inline
// so this test needs no files beyond the repository.
const crowdCicadaScore = `// The Federation stadium crowd, synthesized: no recordings.
//
// It is built on two Cicada graph functions added for it:
//   crowd(hz, size, effort)  up to 16 people as raw voice: each has their own
//                            pitch near hz, their own syllables and pauses
//   bandpass(audio, hz, q)   one formant; three in parallel make a vowel
// A Cicada build without them refuses these scores at check.
//
// Every instrument here holds three such groups of 16, each shaped into a
// different vowel, so one track is 48 people saying three things at once.
// A stand sustains; a shout swells and dies away on its own. Both restart
// their people on a fresh note and keep them running through a slide (~),
// which is how the beds hold one note for ever without a seam.
// No adsr, svf or pulse anywhere: those double a voice's cost.

// A block of the stands. effort runs from talk (0) to a roar (1); the
// pressure row of a pattern adds to it. size is how much of the block is in
// use. Hold it with a one-step sliding pattern: { step = 1/4  c3~ }.
instrument stand {
  octave = 2
  param effort = 0.5
  param size = 1
  param swell = 900ms
  voice mono {
    let push = clamp(effort + pressure, 0, 1)
    let tilt = 650Hz + push * 2600Hz
    let q = 4.8
    let ah = lowpass(crowd(pitch, size, push), tilt)
    let oh = lowpass(crowd(pitch * 1.19, size, push), tilt)
    let eh = lowpass(crowd(pitch * 0.84, size, push), tilt)
    let low = bandpass(ah, 760Hz, q) * (0.7 + push * 0.5) + bandpass(oh, 520Hz, q) * (1 - push * 0.45) + bandpass(eh, 600Hz, q) * 0.8
    let mid = bandpass(ah, 1180Hz, q) + bandpass(oh, 900Hz, q) * 0.7 + bandpass(eh, 1750Hz, q) * 0.6
    let high = bandpass(ah + eh, 2650Hz, q)
    let rasp = bandpass(noise() * (ah + eh), 3100Hz, 1.4) * push * push * 0.45
    out = (low + mid * (0.45 + push * 0.4) + high * (0.2 + push * 0.5) + rasp) * (1 - env(gate, swell)) * (0.5 + velocity * 0.5) * 2
  }
}

// A reaction: the same 48 people, but the note is an event. It swells in
// swell, stays at the top until its fade envelope has dropped to 1/hold,
// then dies away at 40 dB per fade; its effort falls with it, and its pitch
// drops by fall of itself on the way (0.2 is about four semitones: a groan).
// open moves the vowel from "oo" (0) through "oh" to "ah" (1).
instrument shout {
  octave = 2
  param effort = 0.9
  param size = 1
  param swell = 120ms
  param fade = 3000ms
  param fall = 0.05
  param open = 0.8
  param breath = 0.4
  param hold = 3
  voice mono {
    let life = env(gate, fade)
    let top = clamp(life * hold, 0, 1)
    let push = clamp(effort * (0.45 + top * 0.55) + pressure, 0, 1)
    let f = pitch * (1 - fall * (1 - env(gate, fade * 0.6)))
    let tilt = 650Hz + push * 2600Hz
    let q = 4.8
    let a = lowpass(crowd(f, size, push), tilt)
    let b = lowpass(crowd(f * 1.19, size, push), tilt)
    let c = lowpass(crowd(f * 0.84, size, push), tilt)
    let f1 = 330Hz + open * 450Hz
    let f2 = 820Hz + open * 380Hz
    let low = bandpass(a, f1, q) + bandpass(b, f1 * 0.9, q) + bandpass(c, f1 * 1.1, q)
    let mid = bandpass(a, f2, q) + bandpass(b, f2 * 1.08, q) + bandpass(c, f2 * 0.93, q)
    let high = bandpass(a + b, 2600Hz, q) * (0.2 + open * push * 0.5)
    let rasp = bandpass(noise() * (a + c), 3000Hz, 1.3) * breath * push * 0.6
    out = (low + mid * 0.6 + high + rasp) * (1 - env(gate, swell)) * top * (0.5 + velocity * 0.5) * 2
  }
}

// Hands. Three noises multiplied are mostly quiet with sudden spikes, which is
// what many separate claps add up to; one bandpass per palm resonance.
// A note is one clap of the whole stand, spread wide. Hold a note with a
// long spread for applause. tanh keeps the spikes under the ceiling, so the
// claps can be loud without a limiter.
instrument hands {
  octave = 3
  param spread = 70ms
  voice mono {
    let crackle = noise() * noise() * noise()
    let palms = bandpass(crackle, 1150Hz, 2.2) + bandpass(crackle, 1900Hz, 2.5) * 0.7 + bandpass(crackle, 2900Hz, 3) * 0.4
    out = tanh(palms * env(gate, spread) * (1 - env(gate, 3ms)) * velocity * 14) * 0.5
  }
}

// Feet on the bleachers: a low boom, the boards rattling above it.
instrument feet {
  octave = 1
  param spread = 110ms
  voice mono {
    let thud = noise() * noise()
    let boom = bandpass(thud, 72Hz, 3) * 3 + bandpass(thud, 145Hz, 3) * 1.6
    let boards = bandpass(thud, 420Hz, 2) * 0.5 + bandpass(thud, 900Hz, 2) * 0.2
    out = tanh((boom + boards) * env(gate, spread) * (1 - env(gate, 5ms)) * velocity * 12) * 0.6
  }
}

// One person's two-finger whistle: a tone that scoops up and wobbles, with
// breath in it. Play it high (octave 6) and short.
instrument whistle {
  octave = 6
  param scoop = 0.12
  voice mono {
    let rise = env(gate, 90ms)
    let f = pitch * (1 - scoop * rise)
    let tone = sine(f) + bandpass(noise(), f, 18) * 0.5
    out = tone * (1 - env(gate, 25ms)) * env(gate, 900ms) * velocity * 0.5
  }
}

// The bowl: a long, late tail that turns 48 people into the far side of a stadium.
fx bowl reverb {
  size = 1.5
  decay = 3.2s
  damp = 5kHz
  highpass = 200Hz
  predelay = 60ms
  mix = 1
}
`

func crowdSpectralCentroid(samples []float32, sampleRate int) float64 {
	var weighted, total float64
	for semi := 0; ; semi++ {
		freq := 50 * math.Pow(2, float64(semi)/12)
		if freq > 8000 {
			break
		}
		var re, im float64
		step := 2 * math.Pi * freq / float64(sampleRate)
		for n, s := range samples {
			angle := step * float64(n)
			re += float64(s) * math.Cos(angle)
			im -= float64(s) * math.Sin(angle)
		}
		power := re*re + im*im
		weighted += freq * power
		total += power
	}
	if total == 0 {
		return 0
	}
	return weighted / total
}

func TestCrowdCicadaScoreCompilesAndRenders(t *testing.T) {
	// The embedded score is a declaration library; add the smallest
	// playable scaffolding so the notation validator accepts it.
	source := crowdCicadaScore + "\ntrack crowd_probe stand {}\npattern crowd_probe_pattern notes { c4 }\nscene crowd_probe_scene { crowd_probe = crowd_probe_pattern }\nsong { crowd_probe_scene }\n"
	score, ds := notation.Parse([]byte(source))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("crowd score diagnostics: %+v", ds)
		}
	}
	if score == nil || len(score.Instruments) != 5 {
		t.Fatalf("crowd score instruments: %+v", score)
	}
	byName := make(map[string]notation.Instrument, len(score.Instruments))
	for _, inst := range score.Instruments {
		byName[inst.Name] = inst
	}
	cases := []struct {
		name       string
		note       uint8
		windowLo   int
		windowHi   int
		wantCrowd  bool
		wantBand   bool
	}{
		{name: "stand", note: 55, windowLo: 12000, windowHi: 24000, wantCrowd: true, wantBand: true},
		{name: "shout", note: 55, windowLo: 6000, windowHi: 18000, wantCrowd: true, wantBand: true},
		{name: "hands", note: 60, windowLo: 0, windowHi: 6000, wantBand: true},
		{name: "feet", note: 36, windowLo: 0, windowHi: 6000, wantBand: true},
		{name: "whistle", note: 84, windowLo: 0, windowHi: 12000, wantBand: true},
	}
	centroids := make(map[string]float64, len(cases))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inst, ok := byName[tc.name]
			if !ok {
				t.Fatalf("missing instrument %s", tc.name)
			}
			program, ds := Compile(inst)
			for _, d := range ds {
				if d.Severity == "error" {
					t.Fatalf("compile %s: %+v", tc.name, ds)
				}
			}
			if program == nil || len(program.Nodes) > 128 || program.StatefulNodes > 32 {
				t.Fatalf("%s graph too large: nodes=%d stateful=%d", tc.name, len(program.Nodes), program.StatefulNodes)
			}
			lowered, err := Lower(program, nil)
			if err != nil {
				t.Fatalf("lower %s: %v", tc.name, err)
			}
			var sawCrowd, sawBand bool
			for _, n := range lowered.Nodes[:lowered.Len] {
				if n.Op == graph.Crowd {
					sawCrowd = true
				}
				if n.Op == graph.Bandpass {
					sawBand = true
				}
			}
			if sawCrowd != tc.wantCrowd || sawBand != tc.wantBand {
				t.Fatalf("%s ops crowd=%v bandpass=%v want crowd=%v bandpass=%v", tc.name, sawCrowd, sawBand, tc.wantCrowd, tc.wantBand)
			}
			voice, err := graph.NewVoice(lowered, 48_000)
			if err != nil {
				t.Fatalf("voice %s: %v", tc.name, err)
			}
			voice.NoteOn(tc.note, 110, false)
			samples := make([]float32, 24000)
			var sumSq float64
			for i := range samples {
				samples[i] = voice.Next()
				v := samples[i]
				if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
					t.Fatalf("%s non-finite sample at %d: %v", tc.name, i, v)
				}
				if v > 16 || v < -16 {
					t.Fatalf("%s unbounded sample at %d: %v", tc.name, i, v)
				}
				sumSq += float64(v) * float64(v)
			}
			voice.NoteOff()
			if sumSq == 0 {
				t.Fatalf("%s rendered silence", tc.name)
			}
			window := samples[tc.windowLo:tc.windowHi]
			var windowEnergy float64
			for _, v := range window {
				windowEnergy += float64(v) * float64(v)
			}
			if windowEnergy == 0 {
				t.Fatalf("%s analysis window is silent", tc.name)
			}
			centroids[tc.name] = crowdSpectralCentroid(window, 48_000)
			t.Logf("%s centroid %.1f Hz", tc.name, centroids[tc.name])
		})
	}
	names := make([]string, 0, len(cases))
	for _, tc := range cases {
		names = append(names, tc.name)
	}
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			a, b := centroids[names[i]], centroids[names[j]]
			hi, lo := math.Max(a, b), math.Min(a, b)
			if lo == 0 || hi < lo*1.05 {
				t.Fatalf("centroids not distinct: %s %.1f Hz, %s %.1f Hz", names[i], a, names[j], b)
			}
		}
	}
	if centroids["shout"] <= centroids["stand"]*1.05 {
		t.Fatalf("shout not brighter than stand: shout %.1f Hz, stand %.1f Hz", centroids["shout"], centroids["stand"])
	}
}
