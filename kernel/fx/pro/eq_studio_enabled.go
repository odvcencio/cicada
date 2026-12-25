//go:build !tinygo

package pro

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// EQStudioEnabled reports whether the native-only studio analog mastering and
// console EQ character extensions are compiled into this binary.
const EQStudioEnabled = true

// EQCharacter selects the analog mastering or console EQ topology.
type EQCharacter uint8

const (
	EQClean EQCharacter = iota
	EQPultec
	EQNeve
	EQSSL
	EQAir
	EQCharacterCount
)

// EQCharacterNames maps each EQCharacter value to its canonical score name.
var EQCharacterNames = [EQCharacterCount]string{"clean", "pultec", "neve", "ssl", "air"}

// ParseEQCharacter parses an EQ character name.
func ParseEQCharacter(name string) (EQCharacter, bool) {
	for i, candidate := range EQCharacterNames {
		if candidate == name {
			return EQCharacter(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the EQ character.
func (c EQCharacter) String() string {
	if c < EQCharacterCount {
		return EQCharacterNames[c]
	}
	return "unknown"
}

// EQStudioParams configures the native-only studio analog mastering and
// console EQ character extensions: Pultec EQP-1A low bloom + mud carve,
// Neve 1073 proportional-Q and inductor/transformer warmth, SSL G/E-series
// console focus, Maag EQ4-inspired broad Air Band, and DC-blocked 2nd-harmonic
// output warmth. DefaultEQStudioParams selects the exact legacy digital EQ.
type EQStudioParams struct {
	Character EQCharacter `json:",omitempty"`
	Air       float64     `json:",omitempty"` // 0..1; broad 16-20 kHz air shelf (0..+5 dB)
	Punch     float64     `json:",omitempty"` // 0..1; Pultec 75 Hz bloom + 220 Hz mud carve
	Warmth    float64     `json:",omitempty"` // 0..1; DC-blocked 2nd-harmonic analog warmth
}

// DefaultEQStudioParams returns the neutral defaults matching legacy digital
// EQ behavior.
func DefaultEQStudioParams() EQStudioParams {
	return EQStudioParams{
		Character: EQClean,
		Air:       0,
		Punch:     0,
		Warmth:    0,
	}
}

// IsLegacy reports whether p selects the exact legacy digital EQ path.
func (p EQStudioParams) IsLegacy() bool {
	return p == DefaultEQStudioParams()
}

// Validate checks bounds and finiteness for all studio EQ controls.
func (p EQStudioParams) Validate() error {
	if p.Character >= EQCharacterCount ||
		!finite(p.Air) || p.Air < 0 || p.Air > 1 ||
		!finite(p.Punch) || p.Punch < 0 || p.Punch > 1 ||
		!finite(p.Warmth) || p.Warmth < 0 || p.Warmth > 1 {
		return ErrParams
	}
	return nil
}

const (
	eqStudioButterworthQ = 0.7071067811865476
	eqStudioSmoothSec    = 0.012
	eqStudioDefaultBD    = 0.54
	eqStudioSatDrive     = 0.85
)

// studioBiquad is a deterministic stereo Direct Form II Transposed biquad whose
// products are rounded before additions to prevent FMA contraction.
type studioBiquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             [2]float64
}

func studioBiquadFromBand(rate int, band Band) studioBiquad {
	b := designBand(rate, band)
	return studioBiquad{b0: b.b0, b1: b.b1, b2: b.b2, a1: b.a1, a2: b.a2}
}

// designStudioBPF constructs a constant-0-dB-peak bandpass filter used in
// additive/subtractive parallel bells (y = x +/- g*bpf(x)), which remain
// exact minimum-phase analog bells with zero coefficient modulation clicks.
func designStudioBPF(rate, freqHz, q float64) studioBiquad {
	w := 2 * math.Pi * freqHz / rate
	s, c := detmath.Sincos(w)
	alpha := s / (2 * q)
	a0 := 1 + alpha
	return studioBiquad{
		b0: alpha / a0,
		b1: 0,
		b2: -alpha / a0,
		a1: (-2 * c) / a0,
		a2: (1 - alpha) / a0,
	}
}

// designStudioButterworthLP builds a 2-pole Butterworth lowpass filter for
// band-limiting the analog harmonic warmth side-path so upper-register highs
// never alias or fold back.
func designStudioButterworthLP(rate, freqHz float64) studioBiquad {
	w := 2 * math.Pi * freqHz / rate
	s, c := detmath.Sincos(w)
	alpha := s / (2 * eqStudioButterworthQ)
	a0 := 1 + alpha
	half := (1 - c) * 0.5
	return studioBiquad{
		b0: half / a0,
		b1: (1 - c) / a0,
		b2: half / a0,
		a1: (-2 * c) / a0,
		a2: (1 - alpha) / a0,
	}
}

func (f *studioBiquad) process(x float64, ch int) float64 {
	y := float64(f.b0*x) + f.z1[ch]
	f.z1[ch] = float64(f.b1*x) - float64(f.a1*y) + f.z2[ch]
	f.z2[ch] = float64(f.b2*x) - float64(f.a2*y)
	return y
}

func (f *studioBiquad) setCoeffs(c studioBiquad) {
	f.b0, f.b1, f.b2, f.a1, f.a2 = c.b0, c.b1, c.b2, c.a1, c.a2
}

func (f *studioBiquad) smoothToward(t studioBiquad, s float64) {
	if f.b0 != t.b0 {
		f.b0 += float64((t.b0 - f.b0) * s)
	}
	if f.b1 != t.b1 {
		f.b1 += float64((t.b1 - f.b1) * s)
	}
	if f.b2 != t.b2 {
		f.b2 += float64((t.b2 - f.b2) * s)
	}
	if f.a1 != t.a1 {
		f.a1 += float64((t.a1 - f.a1) * s)
	}
	if f.a2 != t.a2 {
		f.a2 += float64((t.a2 - f.a2) * s)
	}
}

func (f *studioBiquad) reset() {
	f.z1 = [2]float64{}
	f.z2 = [2]float64{}
}

func (f *studioBiquad) flush() {
	f.z1[0] = subnormal.Flush64(f.z1[0])
	f.z1[1] = subnormal.Flush64(f.z1[1])
	f.z2[0] = subnormal.Flush64(f.z2[0])
	f.z2[1] = subnormal.Flush64(f.z2[1])
	f.b0 = subnormal.Flush64(f.b0)
	f.b1 = subnormal.Flush64(f.b1)
	f.b2 = subnormal.Flush64(f.b2)
	f.a1 = subnormal.Flush64(f.a1)
	f.a2 = subnormal.Flush64(f.a2)
}

func (f *studioBiquad) silent() bool {
	return f.z1 == [2]float64{} && f.z2 == [2]float64{}
}

// studioHP1 is a deterministic stereo 1st-order bilinear highpass filter.
// Adding g * hp1(x) to x realizes a smooth, minimum-phase 6 dB/octave shelving
// lift with zero resonance and click-free scalar gain automation.
type studioHP1 struct {
	b0, b1, a1 float64
	z1         [2]float64
}

func designStudioHP1(rate, freqHz float64) studioHP1 {
	s, c := detmath.Sincos(math.Pi * freqHz / rate)
	k := s / c
	inv := 1.0 / (1.0 + k)
	return studioHP1{
		b0: inv,
		b1: -inv,
		a1: float64((k - 1.0) * inv),
	}
}

func (f *studioHP1) process(x float64, ch int) float64 {
	y := float64(f.b0*x) + f.z1[ch]
	f.z1[ch] = float64(f.b1*x) - float64(f.a1*y)
	return y
}

func (f *studioHP1) reset() {
	f.z1 = [2]float64{}
}

func (f *studioHP1) flush() {
	f.z1[0] = subnormal.Flush64(f.z1[0])
	f.z1[1] = subnormal.Flush64(f.z1[1])
}

func (f *studioHP1) silent() bool {
	return f.z1 == [2]float64{}
}

type eqStudio struct {
	active bool
	params EQStudioParams
	bands  [4]Band
	smooth float64
	frames uint32

	// Character-shaped user EQ bands (smoothed inside stability triangle on
	// live character switches).
	userFilters       [4]studioBiquad
	targetUserFilters [4]studioBiquad
	userActive        [4]bool

	// Fixed-coefficient voicing filters driven by smoothed scalar gains.
	bpf75     studioBiquad // Pultec 75 Hz resonant low bloom
	bpf220    studioBiquad // Pultec 220 Hz mud attenuation carve
	sslLowMid studioBiquad // SSL 280 Hz tight low-mid focus dip
	sslHiMid  studioBiquad // SSL 3.8 kHz gentle high-mid clarity lift
	sheenHP   studioHP1    // 10.5 kHz silky broad high shelf (Pultec/Neve)
	airHP     studioHP1    // 13.5 kHz Maag-style smooth broad Air Band

	// Smoothed voicing & warmth controls (~12 ms one-pole).
	airGain, targetAirGain       float64
	punchBoost, targetPunchBoost float64
	punchDip, targetPunchDip     float64
	sheenGain, targetSheenGain   float64
	sslLowCut, targetSSLLowCut   float64
	sslHiBoost, targetSSLHiBoost float64
	warmK, targetWarmK           float64
	warmBD, targetWarmBD         float64

	// Alias-clean analog harmonic warmth side-path and 15 Hz DC blocker.
	satLP   studioBiquad
	dcCoeff float64
	dcIn    [2]float64
	dcOut   [2]float64
}

func shapeBandForCharacter(ch EQCharacter, band Band) Band {
	if !band.Enabled || band.Type != Peak || band.GainDB == 0 {
		return band
	}
	g := math.Abs(band.GainDB)
	var scale float64
	switch ch {
	case EQPultec:
		// Broad, musical vintage passive-EQ bell.
		scale = 0.82
	case EQNeve:
		// 1073-style proportional-Q: wide gentle bell on small boosts,
		// naturally tightening as boost/cut magnitude increases.
		scale = 0.50 + float64(0.10*g)
	case EQSSL:
		// Crisp, focused G/E-series console bell.
		scale = 1.15 + float64(0.03*g)
	default:
		return band
	}
	band.Q = math.Min(20.0, math.Max(0.1, float64(band.Q*scale)))
	return band
}

func (e *EQ) initStudio(sampleRate int, bands [4]Band) {
	sr := float64(sampleRate)
	s := &e.studio
	s.params = DefaultEQStudioParams()
	s.bands = bands
	s.smooth = 1 - detmath.Exp(-1/(eqStudioSmoothSec*sr))
	s.bpf75 = designStudioBPF(sr, 75.0, 1.05)
	s.bpf220 = designStudioBPF(sr, 220.0, 1.25)
	s.sslLowMid = designStudioBPF(sr, 280.0, 1.15)
	s.sslHiMid = designStudioBPF(sr, 3800.0, 0.85)
	s.sheenHP = designStudioHP1(sr, 10500.0)
	s.airHP = designStudioHP1(sr, 13500.0)
	// Keep 2nd and 3rd harmonics of the band-limited warmth path strictly
	// below Nyquist at 44.1, 48, and 96 kHz.
	satLPFreq := math.Min(12000.0, float64(sr*0.15625))
	s.satLP = designStudioButterworthLP(sr, satLPFreq)
	s.dcCoeff = detmath.Exp(-2 * math.Pi * 15.0 / sr)
	s.warmBD = eqStudioDefaultBD
	s.targetWarmBD = eqStudioDefaultBD
}

func (e *EQ) studioActive() bool {
	return e.studio.active
}

// Studio returns the configured studio EQ parameters.
func (e *EQ) Studio() EQStudioParams {
	return e.studio.params
}

func (e *EQ) legacySilent() bool {
	for i := range e.filters {
		if e.active[i] && (e.filters[i].z1 != [2]float64{} || e.filters[i].z2 != [2]float64{}) {
			return false
		}
	}
	return true
}

// SetStudio configures native-only studio analog mastering and console EQ
// extensions. Passing DefaultEQStudioParams() (where IsLegacy() is true)
// disables the studio path and restores exact legacy bit-identity.
func (e *EQ) SetStudio(p EQStudioParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	s := &e.studio
	if p.IsLegacy() {
		wasActive := s.active
		s.active = false
		s.params = DefaultEQStudioParams()
		if wasActive {
			// Carry band memory back to the legacy filters for click-free live
			// bypass; Reset() clears all state for exact legacy bit-identity.
			for i := range e.filters {
				if e.active[i] && s.userActive[i] {
					e.filters[i].z1 = s.userFilters[i].z1
					e.filters[i].z2 = s.userFilters[i].z2
				} else {
					e.filters[i].z1 = [2]float64{}
					e.filters[i].z2 = [2]float64{}
				}
			}
			e.clearStudioState()
		}
		return nil
	}

	wasActive := s.active
	s.active = true
	s.params = p

	if !wasActive {
		if e.legacySilent() && s.frames == 0 {
			e.syncStudioParams(true)
		} else {
			// Live activation while legacy audio is playing: seed user filters
			// from live legacy state and glide studio controls smoothly.
			for i := range e.filters {
				if e.active[i] {
					f := e.filters[i]
					s.userFilters[i] = studioBiquad{
						b0: f.b0, b1: f.b1, b2: f.b2, a1: f.a1, a2: f.a2,
						z1: f.z1, z2: f.z2,
					}
					s.userActive[i] = true
				} else {
					s.userFilters[i] = studioBiquad{b0: 1}
					s.userActive[i] = false
				}
			}
			e.syncStudioParams(false)
		}
		return nil
	}

	// Already active: snap if idle before audio has run, else smooth live.
	immediate := s.frames == 0 && e.studioSilent()
	e.syncStudioParams(immediate)
	return nil
}

func (e *EQ) setStudioBand(index int, band Band) {
	s := &e.studio
	s.bands[index] = band
	if !s.active {
		return
	}
	if !band.Enabled || (band.GainDB == 0 && band.Type <= HighShelf) {
		s.userActive[index] = false
		s.userFilters[index].reset()
		s.targetUserFilters[index] = studioBiquad{b0: 1}
		return
	}
	shaped := shapeBandForCharacter(s.params.Character, band)
	designed := studioBiquadFromBand(e.sampleRate, shaped)
	if !s.userActive[index] {
		s.userFilters[index] = designed
	} else {
		s.userFilters[index].setCoeffs(designed)
	}
	s.targetUserFilters[index] = designed
	s.userActive[index] = true
}

func (e *EQ) syncStudioParams(immediate bool) {
	s := &e.studio
	if !s.active {
		return
	}
	p := s.params

	// Update target coefficients for the 4 character-shaped user bands.
	for i, band := range s.bands {
		if !band.Enabled || (band.GainDB == 0 && band.Type <= HighShelf) {
			s.userActive[i] = false
			s.userFilters[i].reset()
			s.targetUserFilters[i] = studioBiquad{b0: 1}
			continue
		}
		shaped := shapeBandForCharacter(p.Character, band)
		designed := studioBiquadFromBand(e.sampleRate, shaped)
		s.targetUserFilters[i] = designed
		if immediate || !s.userActive[i] {
			if !s.userActive[i] {
				s.userFilters[i] = designed
			} else {
				s.userFilters[i].setCoeffs(designed)
			}
		}
		s.userActive[i] = true
	}

	// Effective Air & Punch (with musical character floors).
	effAir := p.Air
	if p.Character == EQAir {
		effAir = math.Max(effAir, 0.45)
	}
	effPunch := p.Punch
	if p.Character == EQPultec {
		effPunch = math.Max(effPunch, 0.45)
	}

	// Air Band: smooth broad 1st-order shelf lift 0..+5 dB.
	if effAir > 0 {
		s.targetAirGain = dbGain(float64(effAir*5.0)) - 1.0
	} else {
		s.targetAirGain = 0
	}

	// Pultec low-end trick: 75 Hz bloom (0..+4.5 dB) + 220 Hz mud carve (0..-4.2 dB).
	if effPunch > 0 {
		s.targetPunchBoost = dbGain(float64(effPunch*4.5)) - 1.0
		s.targetPunchDip = 1.0 - dbGain(float64(-effPunch*4.2))
	} else {
		s.targetPunchBoost = 0
		s.targetPunchDip = 0
	}

	// Character-specific console/mastering voicing & base harmonic color.
	var sheenDB, sslCutDB, sslBoostDB, baseWarmth, warmBD float64
	switch p.Character {
	case EQPultec:
		sheenDB = 1.2
		baseWarmth = 0.26
		warmBD = 0.56
	case EQNeve:
		sheenDB = 1.5
		baseWarmth = 0.34
		warmBD = 0.52
	case EQSSL:
		sslCutDB = 1.1
		sslBoostDB = 1.2
		baseWarmth = 0.12
		warmBD = 0.38
	case EQAir:
		baseWarmth = 0.0
		warmBD = eqStudioDefaultBD
	default: // EQClean
		baseWarmth = 0.0
		warmBD = eqStudioDefaultBD
	}

	if sheenDB > 0 {
		s.targetSheenGain = dbGain(sheenDB) - 1.0
	} else {
		s.targetSheenGain = 0
	}
	if sslCutDB > 0 {
		s.targetSSLLowCut = 1.0 - dbGain(-sslCutDB)
	} else {
		s.targetSSLLowCut = 0
	}
	if sslBoostDB > 0 {
		s.targetSSLHiBoost = dbGain(sslBoostDB) - 1.0
	} else {
		s.targetSSLHiBoost = 0
	}

	effWarmth := math.Min(1.05, baseWarmth+float64(p.Warmth*(1.0-float64(baseWarmth*0.35))))
	s.targetWarmK = float64(effWarmth * 0.62)
	s.targetWarmBD = warmBD

	if immediate {
		s.airGain = s.targetAirGain
		s.punchBoost = s.targetPunchBoost
		s.punchDip = s.targetPunchDip
		s.sheenGain = s.targetSheenGain
		s.sslLowCut = s.targetSSLLowCut
		s.sslHiBoost = s.targetSSLHiBoost
		s.warmK = s.targetWarmK
		s.warmBD = s.targetWarmBD
	}
}

func (e *EQ) clearStudioState() {
	s := &e.studio
	for i := range s.userFilters {
		s.userFilters[i].reset()
		s.userActive[i] = false
	}
	s.bpf75.reset()
	s.bpf220.reset()
	s.sslLowMid.reset()
	s.sslHiMid.reset()
	s.sheenHP.reset()
	s.airHP.reset()
	s.satLP.reset()
	s.dcIn = [2]float64{}
	s.dcOut = [2]float64{}
	s.airGain, s.targetAirGain = 0, 0
	s.punchBoost, s.targetPunchBoost = 0, 0
	s.punchDip, s.targetPunchDip = 0, 0
	s.sheenGain, s.targetSheenGain = 0, 0
	s.sslLowCut, s.targetSSLLowCut = 0, 0
	s.sslHiBoost, s.targetSSLHiBoost = 0, 0
	s.warmK, s.targetWarmK = 0, 0
	s.warmBD, s.targetWarmBD = eqStudioDefaultBD, eqStudioDefaultBD
	s.frames = 0
}

func (e *EQ) resetStudio() {
	s := &e.studio
	for i := range s.userFilters {
		s.userFilters[i].reset()
	}
	s.bpf75.reset()
	s.bpf220.reset()
	s.sslLowMid.reset()
	s.sslHiMid.reset()
	s.sheenHP.reset()
	s.airHP.reset()
	s.satLP.reset()
	s.dcIn = [2]float64{}
	s.dcOut = [2]float64{}
	s.frames = 0
	if s.active {
		e.syncStudioParams(true)
	} else {
		e.clearStudioState()
	}
}

func (e *EQ) studioSilent() bool {
	s := &e.studio
	for i := range s.userFilters {
		if s.userActive[i] && !s.userFilters[i].silent() {
			return false
		}
	}
	return s.bpf75.silent() &&
		s.bpf220.silent() &&
		s.sslLowMid.silent() &&
		s.sslHiMid.silent() &&
		s.sheenHP.silent() &&
		s.airHP.silent() &&
		s.satLP.silent() &&
		s.dcIn == [2]float64{} &&
		s.dcOut == [2]float64{}
}

func (e *EQ) flushStudioSubnormals() {
	s := &e.studio
	for i := range s.userFilters {
		s.userFilters[i].flush()
	}
	s.bpf75.flush()
	s.bpf220.flush()
	s.sslLowMid.flush()
	s.sslHiMid.flush()
	s.sheenHP.flush()
	s.airHP.flush()
	s.satLP.flush()
	s.dcIn[0] = subnormal.Flush64(s.dcIn[0])
	s.dcIn[1] = subnormal.Flush64(s.dcIn[1])
	s.dcOut[0] = subnormal.Flush64(s.dcOut[0])
	s.dcOut[1] = subnormal.Flush64(s.dcOut[1])
	s.airGain = subnormal.Flush64(s.airGain)
	s.punchBoost = subnormal.Flush64(s.punchBoost)
	s.punchDip = subnormal.Flush64(s.punchDip)
	s.sheenGain = subnormal.Flush64(s.sheenGain)
	s.sslLowCut = subnormal.Flush64(s.sslLowCut)
	s.sslHiBoost = subnormal.Flush64(s.sslHiBoost)
	s.warmK = subnormal.Flush64(s.warmK)
	s.warmBD = subnormal.Flush64(s.warmBD)
}

func (e *EQ) processStudio(left, right float32) (float32, float32) {
	s := &e.studio

	// Smooth live studio parameters (~12 ms one-pole) so automation is click-free.
	if s.airGain != s.targetAirGain {
		s.airGain += float64((s.targetAirGain - s.airGain) * s.smooth)
	}
	if s.punchBoost != s.targetPunchBoost {
		s.punchBoost += float64((s.targetPunchBoost - s.punchBoost) * s.smooth)
	}
	if s.punchDip != s.targetPunchDip {
		s.punchDip += float64((s.targetPunchDip - s.punchDip) * s.smooth)
	}
	if s.sheenGain != s.targetSheenGain {
		s.sheenGain += float64((s.targetSheenGain - s.sheenGain) * s.smooth)
	}
	if s.sslLowCut != s.targetSSLLowCut {
		s.sslLowCut += float64((s.targetSSLLowCut - s.sslLowCut) * s.smooth)
	}
	if s.sslHiBoost != s.targetSSLHiBoost {
		s.sslHiBoost += float64((s.targetSSLHiBoost - s.sslHiBoost) * s.smooth)
	}
	if s.warmK != s.targetWarmK {
		s.warmK += float64((s.targetWarmK - s.warmK) * s.smooth)
	}
	if s.warmBD != s.targetWarmBD {
		s.warmBD += float64((s.targetWarmBD - s.warmBD) * s.smooth)
	}

	l, r := float64(left), float64(right)
	if !finite(l) || !finite(r) {
		return 0, 0
	}
	if left == 0 && right == 0 && e.studioSilent() {
		// Advance user-band coefficient smoothing even during silence so
		// live character changes settle deterministically.
		for i := range s.userFilters {
			if s.userActive[i] {
				s.userFilters[i].smoothToward(s.targetUserFilters[i], s.smooth)
			}
		}
		s.frames++
		if s.frames%subnormal.SweepFrames == 0 {
			e.flushStudioSubnormals()
		}
		return 0, 0
	}

	// 1. Character-shaped 4-band user EQ.
	for i := range s.userFilters {
		if s.userActive[i] {
			s.userFilters[i].smoothToward(s.targetUserFilters[i], s.smooth)
			l = s.userFilters[i].process(l, 0)
			r = s.userFilters[i].process(r, 1)
		}
	}

	// 2. Pultec low-end punch: 75 Hz bloom paired with 220 Hz mud carve.
	if s.punchBoost > 0 || s.targetPunchBoost > 0 || !s.bpf75.silent() {
		bL := s.bpf75.process(l, 0)
		bR := s.bpf75.process(r, 1)
		l += float64(bL * s.punchBoost)
		r += float64(bR * s.punchBoost)
	}
	if s.punchDip > 0 || s.targetPunchDip > 0 || !s.bpf220.silent() {
		dL := s.bpf220.process(l, 0)
		dR := s.bpf220.process(r, 1)
		l -= float64(dL * s.punchDip)
		r -= float64(dR * s.punchDip)
	}

	// 3. SSL G/E-series console focus: tight 280 Hz dip + gentle 3.8 kHz clarity.
	if s.sslLowCut > 0 || s.targetSSLLowCut > 0 || !s.sslLowMid.silent() {
		cL := s.sslLowMid.process(l, 0)
		cR := s.sslLowMid.process(r, 1)
		l -= float64(cL * s.sslLowCut)
		r -= float64(cR * s.sslLowCut)
	}
	if s.sslHiBoost > 0 || s.targetSSLHiBoost > 0 || !s.sslHiMid.silent() {
		hL := s.sslHiMid.process(l, 0)
		hR := s.sslHiMid.process(r, 1)
		l += float64(hL * s.sslHiBoost)
		r += float64(hR * s.sslHiBoost)
	}

	// 4. Silky broad character high shelf (Pultec/Neve) & Maag-inspired Air Band.
	if s.sheenGain > 0 || s.targetSheenGain > 0 || !s.sheenHP.silent() {
		sL := s.sheenHP.process(l, 0)
		sR := s.sheenHP.process(r, 1)
		l += float64(sL * s.sheenGain)
		r += float64(sR * s.sheenGain)
	}
	if s.airGain > 0 || s.targetAirGain > 0 || !s.airHP.silent() {
		aL := s.airHP.process(l, 0)
		aR := s.airHP.process(r, 1)
		l += float64(aL * s.airGain)
		r += float64(aR * s.airGain)
	}

	// 5. Alias-clean, level-compensated, DC-blocked 2nd-harmonic output warmth.
	warmNeeded := s.warmK > 0 || s.targetWarmK > 0 || !s.satLP.silent() ||
		s.dcIn[0] != 0 || s.dcIn[1] != 0 || s.dcOut[0] != 0 || s.dcOut[1] != 0
	if warmNeeded {
		uL := s.satLP.process(l, 0)
		uR := s.satLP.process(r, 1)
		var resL, resR float64
		if s.warmK > 0 {
			bd := s.warmBD
			t0 := fastmath.Tanh(bd)
			norm := float64(eqStudioSatDrive * (1.0 - float64(t0*t0)))
			satL := (fastmath.Tanh(float64(uL*eqStudioSatDrive)+bd) - t0) / norm
			satR := (fastmath.Tanh(float64(uR*eqStudioSatDrive)+bd) - t0) / norm
			resL = float64((satL - uL) * s.warmK)
			resR = float64((satR - uR) * s.warmK)
		}
		dcL := resL - s.dcIn[0] + float64(s.dcCoeff*s.dcOut[0])
		s.dcIn[0], s.dcOut[0] = resL, dcL
		dcR := resR - s.dcIn[1] + float64(s.dcCoeff*s.dcOut[1])
		s.dcIn[1], s.dcOut[1] = resR, dcR
		l += dcL
		r += dcR
	}

	s.frames++
	if s.frames%subnormal.SweepFrames == 0 {
		e.flushStudioSubnormals()
	}

	if !finite(l) || !finite(r) || math.Abs(l) > math.MaxFloat32 || math.Abs(r) > math.MaxFloat32 {
		return 0, 0
	}
	return subnormal.Flush(float32(l)), subnormal.Flush(float32(r))
}
