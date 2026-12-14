//go:build !tinygo || band

// Package bowed is a deterministic physical model of the bowed string
// family: a Helmholtz stick-slip bow junction coupling two fractional
// delay rails of a damped string waveguide, a four-mode Cremonese body
// resonator bank, a gentle bridge rolloff, delayed organic vibrato,
// slow pitch drift, DC blocking and a soft (never hard-clipping)
// limiter. Every transcendental on the audio path uses
// kernel/dsp/detmath so the same score renders to the same bits on
// every architecture, and rendering allocates no heap memory after
// construction.
package bowed

// Profile identifies which bowed-string instrument a Voice models.
type Profile uint8

const (
	ProfileViolin Profile = iota
	ProfileViola
	ProfileCello
	ProfileContrabass
	ProfileCount
)

// Names gives the lowercase profile names in declaration order.
var Names = [ProfileCount]string{"violin", "viola", "cello", "contrabass"}

// ParseProfile looks up a profile by lowercase name.
func ParseProfile(name string) (Profile, bool) {
	for p, candidate := range Names {
		if candidate == name {
			return Profile(p), true
		}
	}
	return 0, false
}

// String returns the lowercase profile name, or "unknown".
func (p Profile) String() string {
	if p < ProfileCount {
		return Names[p]
	}
	return "unknown"
}

// DynamicLevel is a named musical dynamic. Each level sets a target
// bow pressure (and a corresponding gain target); brightness then
// follows pressure and edge, not gain alone, so a forte still carries
// measurably more bow-hair bite and upper harmonics than a piano.
type DynamicLevel uint8

const (
	DynamicP DynamicLevel = iota
	DynamicMF
	DynamicF
	DynamicFF
	DynamicCount
)

// Pressure returns the bow pressure (0..1) for the dynamic.
func (d DynamicLevel) Pressure() float32 {
	switch d {
	case DynamicMF:
		return 0.48
	case DynamicF:
		return 0.70
	case DynamicFF:
		return 0.92
	default:
		return 0.28
	}
}

// Gain returns the target amplitude envelope level for the dynamic.
func (d DynamicLevel) Gain() float32 {
	switch d {
	case DynamicMF:
		return 0.48
	case DynamicF:
		return 0.74
	case DynamicFF:
		return 1.0
	default:
		return 0.26
	}
}

// String returns a short dynamic mark, or "unknown".
func (d DynamicLevel) String() string {
	switch d {
	case DynamicP:
		return "p"
	case DynamicMF:
		return "mf"
	case DynamicF:
		return "f"
	case DynamicFF:
		return "ff"
	}
	return "unknown"
}

// Spec describes one instrument's string, bow and Cremonese body
// parameters. FormantHz holds the four body resonances (A0 air mode,
// B1- and B1+ plate modes, and the bridge hill), FormantGain their
// peak gains, and FormantQ the shared resonator Q. The formant bank
// descends monotonically violin -> contrabass, which (together with
// DampLPHz and the bow position fraction) makes the spectral
// centroids strictly ordered at a fixed pitch.
type Spec struct {
	// FormantHz holds the four Cremonese body resonance centres:
	// A0, B1-, B1+ and the bridge hill.
	FormantHz [4]float32
	// FormantGain holds the four formant peak gains.
	FormantGain [4]float32
	// FormantQ is the body resonator Q shared by the bank.
	FormantQ float32
	// AttackMS is the target fundamental amplitude rise time.
	AttackMS float32
	// BiteGain is the relative bow-rosin crunch level on note-on
	// (the ~35 ms attack scratch burst).
	BiteGain float32
	// RosinFloor is the subtle sustained bow-hair air level.
	RosinFloor float32
	// DampLPHz is the string/body bridge lowpass damping cutoff:
	// the loop loss filter and the output bridge rolloff both scale
	// from it, so smaller instruments radiate far more harmonics.
	DampLPHz float32
	// BodyHighpassHz is the body highpass cutoff removing subsonic
	// thump below the lowest string fundamental (pitch-capped).
	BodyHighpassHz float32
	// BowBeta is the nominal bow contact fraction of the speaking
	// length (bridge side); larger instruments bow relatively
	// farther from the bridge, darkening the comb spectrum.
	BowBeta float32
	// EdgeRiseMS is the default time over which the sul-ponticello
	// edge tilt opens after a note-on (25..90 ms).
	EdgeRiseMS float32
	// Register bounds (inclusive). MinMIDI/MaxMIDI span the whole
	// authored range; Low/Mid/High partition it.
	MinMIDI, MaxMIDI         int
	LowMinMIDI, LowMaxMIDI   int
	MidMinMIDI, MidMaxMIDI   int
	HighMinMIDI, HighMaxMIDI int
}

// specs is the authored profile table. Body formants, bridge damping
// and bow fraction all move monotonically violin -> contrabass.
// V25 de-mudding: violin/viola carry a strong bridge hill in the
// 2.2-4.2 kHz presence band (2600/2400 Hz) while the 140-240 Hz body
// hump gains on viola/cello/contrabass are trimmed, so sustained
// energy exposes the 2-6 kHz bow-hair band instead of piling up
// under ~80% fundamental mass at 100-250 Hz.
var specs = [ProfileCount]Spec{
	ProfileViolin: {
		FormantHz:      [4]float32{275, 460, 530, 2600},
		FormantGain:    [4]float32{0.32, 0.34, 0.34, 0.96},
		FormantQ:       2.2,
		AttackMS:       48,
		BiteGain:       0.32,
		RosinFloor:     0.055,
		DampLPHz:       5800,
		BodyHighpassHz: 55,
		BowBeta:        0.088,
		EdgeRiseMS:     45,
		MinMIDI:        55, MaxMIDI: 100,
		LowMinMIDI: 55, LowMaxMIDI: 67, MidMinMIDI: 68, MidMaxMIDI: 79, HighMinMIDI: 80, HighMaxMIDI: 100,
	},
	ProfileViola: {
		FormantHz:      [4]float32{225, 380, 450, 2400},
		FormantGain:    [4]float32{0.28, 0.28, 0.28, 1.24},
		FormantQ:       2.0,
		AttackMS:       56,
		BiteGain:       0.31,
		RosinFloor:     0.056,
		DampLPHz:       4700,
		BodyHighpassHz: 45,
		BowBeta:        0.115,
		EdgeRiseMS:     55,
		MinMIDI:        48, MaxMIDI: 88,
		LowMinMIDI: 48, LowMaxMIDI: 57, MidMinMIDI: 58, MidMaxMIDI: 69, HighMinMIDI: 70, HighMaxMIDI: 88,
	},
	ProfileCello: {
		FormantHz:      [4]float32{100, 185, 245, 1450},
		FormantGain:    [4]float32{0.28, 0.19, 0.18, 0.30},
		FormantQ:       1.8,
		AttackMS:       68,
		BiteGain:       0.22,
		RosinFloor:     0.040,
		DampLPHz:       3000,
		BodyHighpassHz: 35,
		BowBeta:        0.135,
		EdgeRiseMS:     68,
		MinMIDI:        36, MaxMIDI: 79,
		LowMinMIDI: 36, LowMaxMIDI: 47, MidMinMIDI: 48, MidMaxMIDI: 60, HighMinMIDI: 61, HighMaxMIDI: 79,
	},
	ProfileContrabass: {
		FormantHz:      [4]float32{62, 115, 165, 920},
		FormantGain:    [4]float32{0.44, 0.32, 0.28, 0.36},
		FormantQ:       1.6,
		AttackMS:       88,
		BiteGain:       0.20,
		RosinFloor:     0.038,
		DampLPHz:       2100,
		BodyHighpassHz: 25,
		BowBeta:        0.16,
		EdgeRiseMS:     85,
		MinMIDI:        24, MaxMIDI: 64,
		LowMinMIDI: 24, LowMaxMIDI: 36, MidMinMIDI: 37, MidMaxMIDI: 48, HighMinMIDI: 49, HighMaxMIDI: 64,
	},
}

// SpecFor returns the authored spec for a profile; out-of-range
// profiles fall back to the violin spec.
func SpecFor(profile Profile) Spec {
	if profile < ProfileCount {
		return specs[profile]
	}
	return specs[ProfileViolin]
}

// AllSpecs returns a copy of every profile spec in declaration order.
func AllSpecs() [ProfileCount]Spec { return specs }

// RegisterT returns 0 at/below this spec's lowest authored pitch and
// 1 at/above its highest.
func (s Spec) RegisterT(midi int) float32 {
	lo, hi := s.MinMIDI, s.MaxMIDI
	if hi <= lo {
		return 0.5
	}
	return clamp01(float32(midi-lo) / float32(hi-lo))
}

// Lowness returns 1 at the lowest authored pitch, fading to 0 two
// octaves above it: the extra weight low strings need in the pedal
// register (slower bow engagement, darker damping).
func (s Spec) Lowness(midi int) float32 {
	return clamp01(float32((s.MinMIDI+24)-midi) / 24.0)
}
