// Package brass is a deterministic physical model of marching brass:
// a self-oscillating lip reed coupled to a fractional bore delay line, a
// pressure-and-edge driven asymmetric nonlinear steepening stage, an
// attack air-chiff transient, and a broad bell formant bank with DC
// blocking and a soft (never hard-clipping) limiter. Every transcendental
// on the audio path uses kernel/dsp/detmath so the same score renders to
// the same bits on every architecture.
package brass

// Profile identifies which marching brass instrument a Voice models.
type Profile uint8

const (
	ProfileTrumpet Profile = iota
	ProfileMellophone
	ProfileTrombone
	ProfileSousaphone
	ProfileFrenchHorn
	ProfileTuba
	TotalProfileCount
)

// ProfileCount is the legacy marching-brass count (trumpet through
// sousaphone). It is intentionally unchanged so existing
// 0..ProfileCount-1 ordering/centroid tests keep their original
// marching-only meaning; concert profiles live at 4..5 and are
// bounded by TotalProfileCount.
const ProfileCount Profile = 4

// Names gives the lowercase profile names in declaration order.
var Names = [TotalProfileCount]string{"trumpet", "mellophone", "trombone", "sousaphone", "french_horn", "tuba"}

// ParseProfile looks up a profile by lowercase name.
func ParseProfile(name string) (Profile, bool) {
	switch name {
	case "horn":
		return ProfileFrenchHorn, true
	case "concert_tuba":
		return ProfileTuba, true
	}
	for p, candidate := range Names {
		if candidate == name {
			return Profile(p), true
		}
	}
	return 0, false
}

// String returns the lowercase profile name, or "unknown".
func (p Profile) String() string {
	if p < TotalProfileCount {
		return Names[p]
	}
	return "unknown"
}

// DynamicLevel is a named musical dynamic. Each level sets a target
// blowing pressure (and a corresponding gain target); brightness then
// follows pressure and edge, not gain alone, so an RMS-matched forte
// still carries measurably more 3-8 kHz energy than a piano.
type DynamicLevel uint8

const (
	DynamicP DynamicLevel = iota
	DynamicMF
	DynamicF
	DynamicFF
	DynamicCount
)

// Pressure returns the blowing pressure (0..1) for the dynamic.
func (d DynamicLevel) Pressure() float32 {
	switch d {
	case DynamicMF:
		return 0.5
	case DynamicF:
		return 0.75
	case DynamicFF:
		return 1
	default:
		return 0.25
	}
}

// Gain returns the target amplitude envelope level for the dynamic.
func (d DynamicLevel) Gain() float32 {
	switch d {
	case DynamicMF:
		return 0.45
	case DynamicF:
		return 0.70
	case DynamicFF:
		return 1
	default:
		return 0.24
	}
}

// Spec describes one instrument's bore, lip and bell parameters.
// EdgeRiseMS is the time over which the brilliance edge opens after a
// note-on; it is independent of output RMS (it moves spectrum, not gain).
type Spec struct {
	// LipStiffness scales the lip-reed restoring drive (higher, lighter
	// lips for the trumpet; heavier for the sousaphone).
	LipStiffness float32
	// BoreFeedback is the gain of the delay-line bore reflection fed
	// back into the lip oscillator (0..1 exclusive).
	BoreFeedback float32
	// BoreReflectionMS is the nominal bore round-trip reflection time.
	BoreReflectionMS float32
	// BellHighpassHz is the output / bell flare highpass cutoff.
	BellHighpassHz float32
	// BellLowpassMinHz is the warm closed bell lowpass cutoff at piano/closed edge.
	BellLowpassMinHz float32
	// BellLowpassHz is the open bell lowpass cutoff at fortissimo; smaller
	// instruments radiate far more high harmonics.
	BellLowpassHz float32
	// FormantHz holds the three bell/body formant bandpass centre frequencies.
	FormantHz [3]float32
	// FormantGain holds the three formant gains.
	FormantGain [3]float32
	// FormantQ is the formant bandpass Q shared by the bank.
	FormantQ float32
	// BrillianceEdgeThreshold is the pressure/edge brilliance level at
	// which the edge stage starts to open (0..1).
	BrillianceEdgeThreshold float32
	// EdgeThreshold aliases BrillianceEdgeThreshold for convenience.
	EdgeThreshold float32
	// EdgeRiseMS is the default attack time of the brilliance edge,
	// always within 25..90 ms.
	EdgeRiseMS float32
	// AttackMS is the target 10-90% fundamental amplitude rise time.
	AttackMS float32
	// LipLockCents is the initial flat lip-attack pitch offset (negative cents)
	// that settles into tune over LipLockMS.
	LipLockCents float32
	// LipLockMS is the nominal catch duration of the lip-lock pitch
	// settling transient (the one-pole tau in brass.go is 0.4*LipLockMS,
	// so the residual is well under 0.5 cents by 120 ms).
	LipLockMS float32
	// ChiffGain is the relative attack air-noise level (~ -30 to -36 dB vs sustain).
	ChiffGain float32
	// Register low/mid/high MIDI bounds (inclusive).
	LowMinMIDI, LowMaxMIDI   int
	MidMinMIDI, MidMaxMIDI   int
	HighMinMIDI, HighMaxMIDI int
}

// specs is the authored profile table. Formant centres and bell
// cutoffs descend monotonically trumpet -> sousaphone, which is what
// makes their spectral centroids strictly ordered at a fixed pitch.
var specs = [TotalProfileCount]Spec{
	ProfileTrumpet: {
		LipStiffness: 1.22, BoreFeedback: 0.36, BoreReflectionMS: 2.9,
		BellHighpassHz: 70, BellLowpassMinHz: 1850, BellLowpassHz: 5900,
		FormantHz: [3]float32{900, 2140, 3160}, FormantGain: [3]float32{0.46, 0.44, 0.18}, FormantQ: 0.56,
		BrillianceEdgeThreshold: 0.22, EdgeThreshold: 0.22, EdgeRiseMS: 35,
		AttackMS: 16, LipLockCents: -16, LipLockMS: 24, ChiffGain: 0.18,
		LowMinMIDI: 52, LowMaxMIDI: 62, MidMinMIDI: 63, MidMaxMIDI: 71, HighMinMIDI: 72, HighMaxMIDI: 84,
	},
	ProfileMellophone: {
		LipStiffness: 1.04, BoreFeedback: 0.38, BoreReflectionMS: 3.8,
		BellHighpassHz: 55, BellLowpassMinHz: 1250, BellLowpassHz: 4800,
		FormantHz: [3]float32{620, 1420, 2850}, FormantGain: [3]float32{0.44, 0.46, 0.38}, FormantQ: 0.76,
		BrillianceEdgeThreshold: 0.25, EdgeThreshold: 0.25, EdgeRiseMS: 45,
		AttackMS: 24, LipLockCents: -14, LipLockMS: 28, ChiffGain: 0.15,
		LowMinMIDI: 48, LowMaxMIDI: 58, MidMinMIDI: 59, MidMaxMIDI: 67, HighMinMIDI: 68, HighMaxMIDI: 79,
	},
	ProfileTrombone: {
		LipStiffness: 0.86, BoreFeedback: 0.41, BoreReflectionMS: 5.2,
		BellHighpassHz: 35, BellLowpassMinHz: 980, BellLowpassHz: 3800,
		FormantHz: [3]float32{460, 1330, 2250}, FormantGain: [3]float32{0.42, 0.44, 0.34}, FormantQ: 0.74,
		BrillianceEdgeThreshold: 0.28, EdgeThreshold: 0.28, EdgeRiseMS: 58,
		AttackMS: 25, LipLockCents: -18, LipLockMS: 34, ChiffGain: 0.14,
		LowMinMIDI: 40, LowMaxMIDI: 51, MidMinMIDI: 52, MidMaxMIDI: 60, HighMinMIDI: 61, HighMaxMIDI: 72,
	},
	ProfileSousaphone: {
		LipStiffness: 0.65, BoreFeedback: 0.44, BoreReflectionMS: 8.5,
		BellHighpassHz: 45, BellLowpassMinHz: 500, BellLowpassHz: 2500,
		FormantHz: [3]float32{155, 420, 1080}, FormantGain: [3]float32{0.46, 0.46, 0.38}, FormantQ: 0.72,
		BrillianceEdgeThreshold: 0.32, EdgeThreshold: 0.32, EdgeRiseMS: 72,
		AttackMS: 38, LipLockCents: -18, LipLockMS: 42, ChiffGain: 0.10,
		LowMinMIDI: 29, LowMaxMIDI: 42, MidMinMIDI: 43, MidMaxMIDI: 52, HighMinMIDI: 53, HighMaxMIDI: 65,
	},
	// Symphonic low-mid carve (v25): the lowest formant gain is
	// trimmed 0.54 -> 0.47 (~-1.2 dB) and its centre nudged
	// 380 -> 410 Hz with a slightly narrower Q, reducing the
	// 200-240 Hz resonance tail that boomed under inner string
	// voices at a chorale crest, while the conical depth
	// (remaining formants, bore) is unchanged.
	ProfileFrenchHorn: {
		LipStiffness: 0.96, BoreFeedback: 0.42, BoreReflectionMS: 4.6,
		BellHighpassHz: 45, BellLowpassMinHz: 950, BellLowpassHz: 3900,
		FormantHz: [3]float32{410, 980, 2100}, FormantGain: [3]float32{0.47, 0.40, 0.24}, FormantQ: 0.80,
		BrillianceEdgeThreshold: 0.34, EdgeThreshold: 0.34, EdgeRiseMS: 75,
		AttackMS: 44, LipLockCents: -14, LipLockMS: 28, ChiffGain: 0.07,
		LowMinMIDI: 41, LowMaxMIDI: 53, MidMinMIDI: 54, MidMaxMIDI: 65, HighMinMIDI: 66, HighMaxMIDI: 77,
	},
	// Symphonic low-mid carve (v25): the 320 Hz band nearest
	// 200-240 Hz is trimmed 0.46 -> 0.40 (~-1.2 dB) and nudged
	// 320 -> 350 Hz, and the lowest band 0.62 -> 0.56 with a
	// slightly narrower Q, so inner ~220 Hz voices read cleanly
	// at the crest without losing tuba depth (the singing
	// fundamental path in brass.go is untouched).
	ProfileTuba: {
		LipStiffness: 0.62, BoreFeedback: 0.45, BoreReflectionMS: 9.2,
		BellHighpassHz: 32, BellLowpassMinHz: 420, BellLowpassHz: 2150,
		FormantHz: [3]float32{120, 350, 820}, FormantGain: [3]float32{0.56, 0.40, 0.24}, FormantQ: 0.78,
		BrillianceEdgeThreshold: 0.42, EdgeThreshold: 0.42, EdgeRiseMS: 75,
		AttackMS: 52, LipLockCents: -16, LipLockMS: 42, ChiffGain: 0.08,
		LowMinMIDI: 28, LowMaxMIDI: 40, MidMinMIDI: 41, MidMaxMIDI: 50, HighMinMIDI: 51, HighMaxMIDI: 62,
	},
}

// SpecFor returns the authored spec for a profile; out-of-range
// profiles fall back to the trumpet spec.
func SpecFor(profile Profile) Spec {
	if profile < TotalProfileCount {
		return specs[profile]
	}
	return specs[ProfileTrumpet]
}

// AllSpecs returns a copy of every profile spec in declaration order.
func AllSpecs() [TotalProfileCount]Spec { return specs }

// --- Register-interpolated helpers (Tier 2-D) ---
// All helpers are pure, allocation-free, and defined down to MIDI 29
// (sousaphone pedal register, F1). Values are anchored near MIDI 60
// where existing timbre expectations were authored, so mid-register
// behaviour is essentially unchanged while low registers gain the
// extra cycles / leakage / bounded flare they physically need.

func lerpF32(a, b, t float32) float32 { return a + float32((b-a)*clamp01(t)) }

// RegisterT returns 0 at/below the low bound and 1 at/above the high
// bound of this spec's authored register range.
func (s Spec) RegisterT(midi int) float32 {
	lo, hi := s.LowMinMIDI, s.HighMaxMIDI
	if hi <= lo {
		return 0.5
	}
	return clamp01(float32(midi-lo) / float32(hi-lo))
}

// Lowness returns 1 in the pedal/low register (MIDI <=29) fading to 0
// by MIDI 52.
func (s Spec) Lowness(midi int) float32 {
	return clamp01(float32(52-midi) / 23.0)
}

func (s Spec) attackCyclesRaw(midi int) float32 {
	t := s.RegisterT(midi)
	stiffDeficit := 1.22 - s.LipStiffness
	low := 22 + float32(stiffDeficit*14)
	high := 9 + float32(stiffDeficit*6)
	if low < 18 {
		low = 18
	}
	if high < 7 {
		high = 7
	}
	return lerpF32(low, high, t)
}

// AttackCycles is the register-interpolated attack duration measured
// in fundamental cycles: low/pedal notes need more cycles to speak,
// high notes speak in fewer. Monotonically non-increasing with pitch.
func (s Spec) AttackCycles(midi int) float32 { return s.attackCyclesRaw(midi) }

// AttackCycleScale is AttackCycles relative to MIDI 60, bounded to
// 0.82..1.35 so register interpolation modulates (never replaces)
// the authored AttackMS.
func (s Spec) AttackCycleScale(midi int) float32 {
	ref := s.attackCyclesRaw(60)
	if ref <= 0 {
		return 1
	}
	return clamp(s.attackCyclesRaw(midi)/ref, 0.82, 1.35)
}

// RegisterAttackMS is the effective attack time for a pitch/pressure:
// authored AttackMS, pressure-crispened, scaled by AttackCycleScale.
func (s Spec) RegisterAttackMS(midi int, pressure float32) float32 {
	ms := float64(s.AttackMS) * (0.95 - float64(0.25*float64(clamp01(pressure)))) * float64(s.AttackCycleScale(midi))
	if ms < 6 {
		ms = 6
	}
	if ms > 90 {
		ms = 90
	}
	return float32(ms)
}

// LipClosureDuty is the fraction of a cycle the lips are effectively
// closed: heavier closure in the high register, looser (more open,
// leakier) in the pedal register. Range clamped to 0.40..0.95.
func (s Spec) LipClosureDuty(midi int, pressure float32) float32 {
	d := lerpF32(0.58, 0.86, s.RegisterT(midi)) + float32(0.08*(clamp01(pressure)-0.5))
	return clamp(d, 0.40, 0.95)
}

// AirLeakageCoupling is the aperture/air leakage coupling 0..1:
// high in the pedal register (leaky, breathy coupling to the bore),
// lower in the high register, and reduced as pressure seals the lips.
func (s Spec) AirLeakageCoupling(midi int, pressure float32) float32 {
	v := lerpF32(0.85, 0.30, s.RegisterT(midi)) * (1.15 - float32(0.5*clamp01(pressure)))
	return clamp(v, 0.12, 1.0)
}

// AirLeakage is an alias for AirLeakageCoupling.
func (s Spec) AirLeakage(midi int, pressure float32) float32 {
	return s.AirLeakageCoupling(midi, pressure)
}

// FormantGainScale scales the bell formant bank by register, anchored
// to 1.0 at MIDI 60: slightly reduced in the pedal register (where
// the direct low path carries F1 and the lowest formant must not
// overload) and slightly reduced at the top.
func (s Spec) FormantGainScale(midi int) float32 {
	if midi < 60 {
		t := clamp01(float32(midi-29) / 31.0)
		return lerpF32(0.82, 1.0, t)
	}
	t := clamp01(float32(midi-60) / 24.0)
	return lerpF32(1.0, 0.90, t)
}

// FormantGainScaleFor is FormantGainScale varied slightly per band
// (lowest band backed off most in the pedal register).
func (s Spec) FormantGainScaleFor(band int, midi int) float32 {
	base := s.FormantGainScale(midi)
	low := s.Lowness(midi)
	// Smooth the upper-register F5 transition (MIDI 75..78) so bell F2
	// supports H3 while F3 avoids an H4 ridge, zeroing out cleanly by G5.
	d77 := float32(midi) - 76.8
	if d77 < 0 {
		d77 = -d77
	}
	f5Bridge := clamp01(1 - float32(d77/2.0))
	switch band {
	case 0:
		return base * (1 - float32(0.18*low))
	case 1:
		return base * (1 + float32(0.56*f5Bridge))
	case 2:
		return base * (1 - float32(0.06*low)) * (1 - float32(0.42*f5Bridge))
	default:
		return base
	}
}

// EdgeCeiling caps the brilliance edge opening in the low register
// (0.52 at MIDI 29 rising to 1.0 by MIDI 60) so pedal notes flare
// warmly rather than with a bright electronic zip.
func (s Spec) EdgeCeiling(midi int) float32 {
	if midi >= 60 {
		return 1
	}
	t := clamp01(float32(midi-29) / 31.0)
	return lerpF32(0.52, 1.0, t)
}

// FlareDriveCap is the bounded low-register flare cap, always in
// 6..10: 6 at MIDI 29 rising to 10 by MIDI 52. It replaces the
// former unbounded p^3*lowComp^2 boost (which reached ~24x).
func (s Spec) FlareDriveCap(midi int) float32 {
	return clamp(10-float32(4*s.Lowness(midi)), 6, 10)
}

// LowFlareCap is an alias for FlareDriveCap.
func (s Spec) LowFlareCap(midi int) float32 { return s.FlareDriveCap(midi) }

// LowFlareDriveCap is an alias for FlareDriveCap.
func (s Spec) LowFlareDriveCap(midi int) float32 { return s.FlareDriveCap(midi) }
