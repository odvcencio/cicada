//go:build !tinygo || band

package bowed

import "m31labs.dev/cicada/kernel/dsp/detmath"

// MaxSectionDesks is the maximum number of players (desks) in one
// bowed Section. All desk state lives in fixed-size arrays of this
// size, so a Section never allocates on the audio path.
const MaxSectionDesks = 8

const sectionPi = 3.141592653589793

// SectionConfig configures a bowed Section. Zero fields take the
// defaults (Desks 4, Spread 0.7, CorrelationRho 0.35); non-zero
// fields are clamped (Desks to 1..MaxSectionDesks, Spread and
// CorrelationRho to 0..1).
type SectionConfig struct {
	Desks          int
	Spread         float32
	CorrelationRho float32
}

func normalizeSectionConfig(cfg SectionConfig) SectionConfig {
	if cfg.Desks <= 0 {
		cfg.Desks = 4
	}
	if cfg.Desks > MaxSectionDesks {
		cfg.Desks = MaxSectionDesks
	}
	if cfg.Spread == 0 || cfg.Spread != cfg.Spread {
		cfg.Spread = 0.7
	}
	cfg.Spread = clamp01(cfg.Spread)
	if cfg.CorrelationRho == 0 || cfg.CorrelationRho != cfg.CorrelationRho {
		cfg.CorrelationRho = 0.35
	}
	cfg.CorrelationRho = clamp01(cfg.CorrelationRho)
	return cfg
}

type sectionArgError string

func (e sectionArgError) Error() string { return string(e) }

var errInvalidSectionArgs = sectionArgError("bowed: invalid section arguments")

const (
	sectionDomainRNG          uint64 = 0x243f6a8885a308d3
	sectionDomainPressure     uint64 = 0x13198a2e03707344
	sectionDomainTilt         uint64 = 0xa4093822299f31d0
	sectionDomainTuning       uint64 = 0x082efa98ec4e6c89
	sectionDomainStaticTune   uint64 = 0x452821e638d01377
	sectionDomainVibrato      uint64 = 0xbe5466cf34e90c6c
	sectionDomainSharedPress  uint64 = 0xc0ac29b7c97c50dd
	sectionDomainPhraseSeed   uint64 = 0x3f84d5b5b5470917
	sectionDomainTimbre       uint64 = 0x74696d6272657631
	sectionDomainReleaseDelay uint64 = 0x85ebca6b27d4eb2f
	sectionDomainAttackDelay  uint64 = 0x61747461636b6431
	sectionDomainRetongueDelay uint64 = 0x7265746f6e677565
	sectionDomainEdgeBias     uint64 = 0x6564676562696173
	sectionDomainReleaseScale uint64 = 0x72656c6561736564
	sectionDomainBowStroke    uint64 = 0x626f777374726f6b
	sectionDomainBowInitial   uint64 = 0x626f77696e697431
	sectionDomainVibRate      uint64 = 0x7669627261746531
	sectionDomainJoinDelay    uint64 = 0x6a6f696e64656c31
	sectionDomainPressLag     uint64 = 0x70726573736c6167
	sectionDomainDynLag       uint64 = 0x64796e6c616731
	sectionDomainBowCatch     uint64 = 0x626f776361746368
	sectionDomainCatchDecay   uint64 = 0x6361746368646563
	sectionDomainSwell        uint64 = 0x7377656c6c303131
	sectionDomainSwellTau     uint64 = 0x7377656c6c746175
)

// sectionAvalanche is the splitmix64 finalizer (integer ops only, so
// identical bits on every target).
func sectionAvalanche(z uint64) uint64 {
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// sectionHash01 maps (seed, domain, desk) to a deterministic [0,1).
func sectionHash01(seed, domain uint64, desk int) float64 {
	z := sectionAvalanche(seed ^ domain ^ (uint64(desk+1) * 0x9e3779b97f4a7c15))
	return float64(float64(z>>11) * (1.0 / 9007199254740992.0))
}

func sectionNextUnit01(state *uint64) float64 {
	*state += 0x9e3779b97f4a7c15
	return float64(float64(sectionAvalanche(*state)>>11) * (1.0 / 9007199254740992.0))
}

func sectionNextSigned(state *uint64) float64 { return float64(2*sectionNextUnit01(state)) - 1 }

// sectionTickAlpha is the AR(1) coefficient for tau (ms) on the
// 64-frame tick grid.
func sectionTickAlpha(sampleRate, tauMS float64) float32 {
	return float32(detmath.Exp(-64.0 / (sampleRate * (tauMS * 0.001))))
}

// sectionExpectedStd is the stationary std of x <- a*x+(1-a)*u for
// u uniform on [-1,1], used to calibrate AR(1) trait scales.
func sectionExpectedStd(a float32) float32 {
	v := (1 - float64(a)) / (1 + float64(a)) / 3
	if v < 1e-9 {
		v = 1e-9
	}
	return float32(detmath.Pow(v, 0.5))
}

func sectionAbsInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func sectionClampPitch(note int) int {
	if note < 0 {
		return 0
	}
	if note > 127 {
		return 127
	}
	return note
}

// sectionDesk is one player in a Section: a bowed Voice plus slow
// per-player bow traits that make desks differ from each other.
type sectionDesk struct {
	voice    *Voice
	active   bool // assigned to a pitch in the current chord
	sounding bool // still audible (release tail) if not active
	midiNote int
	pan      float32
	gainL    float32
	gainR    float32
	gain     float32 // current per-pitch gain (25 ms smoothed)
	targetGain float32

	edgeRiseMS float32
	edgeBias   float32

	releasePending bool
	releaseDelay   int
	releaseCutoff  bool
	attackPending  bool
	attackDelay    int
	attackNote     int
	attackVel      float32
	retonguePending bool
	retongueDelay  int
	retongueVel    float32
	joinPending    bool
	joinDelay      int
	joinNote       int
	joinVel        float32
	joinCatch      bool // bow-change Retongue catch at join execution

	// Per-desk vibrato: 4.9..6.4 Hz base with slow AR(1) wander,
	// 14..26 cents (7..12 contrabass), 110..360 ms delay.
	vibDepth float32
	vibRate  float32
	vibDelay float32
	aVib         float32
	vibRateScale float32
	vibRateCurr  float32

	// AR(1) bow wander: pitch, pressure and bow-tilt states.
	aPress  float32
	aTilt   float32
	aTune   float32
	pressScale float32
	tiltScale  float32
	tuneScale  float32
	pressCurr  float32
	tiltCurr   float32
	tuneCurr   float32

	staticCents float32

	rng        uint64
	initRNG    uint64
	phraseSeed uint32
	// stored timbre traits, re-applied after Voice.Reset
	bodyScale    float32
	brightScale  float32
	attackScale  float32
	releaseScale float32
	pressTauMS   float32 // per-desk pressure lag, re-applied after Reset
	dynTauMS     float32 // per-desk dynamic-gain lag, re-applied after Reset
	catchGain    float32 // per-desk rosin catch gain, re-applied after Reset
	catchDecayMS float32 // per-desk rosin catch decay, re-applied after Reset

	// Per-desk swell contour: a slow AR(1) gain wander (650..2200 ms
	// tau, 5..12% std) so sustained players breathe and crest
	// individually instead of swelling as one pad. The gain factor
	// ramps in only after the first 0.3 s of a phrase, keeping the
	// opening smooth and click-free.
	aSwell     float32
	swellScale float32
	swellCurr  float32
	swellAmp   float32
	swellTauMS float32
}

// Section is a stereo ensemble of up to MaxSectionDesks bowed desks
// playing tempered chords with individual slow bow wander, tuning
// residuals, delayed per-desk vibrato, staggered bow onsets and
// stratified releases. All state is fixed-size; construction
// allocates, rendering never does.
type Section struct {
	desks      [MaxSectionDesks]sectionDesk
	cfg        SectionConfig
	sampleRate float64
	profile    Profile
	seed       uint64

	tickPos   int
	phraseAge int
	// swellAge counts rendered frames since construction/Reset and
	// drives the swell-contour fade-in; unlike phraseAge it is not
	// reset by chord changes, so sustained swell never snaps.
	swellAge  int
	phraseSeq uint64
	gainAlpha float32

	// Shared bow-pressure AR(1) state (one per section).
	aShared       float32
	sharedScale   float32
	sharedCurr    float32
	sharedRNG     uint64
	sharedInitRNG uint64

	// Stored phrase expression, applied to every desk.
	dynamic DynamicLevel
	pPhrase float32
	edge    float32
	bend    float32
	lastVel float32
}

// NewSection builds a Section of cfg.Desks preallocated voices for
// the given profile. It returns an error for a non-positive sample
// rate or out-of-range profile; cfg fields are clamped/defaulted.
func NewSection(sampleRate int, profile Profile, cfg SectionConfig, seed uint64) (*Section, error) {
	if sampleRate <= 0 || profile >= ProfileCount {
		return nil, errInvalidSectionArgs
	}
	cfg = normalizeSectionConfig(cfg)
	s := &Section{
		cfg:        cfg,
		sampleRate: float64(sampleRate),
		profile:    profile,
		seed:       seed,
		dynamic:    DynamicMF,
		pPhrase:    DynamicMF.Pressure(),
		edge:       0.5,
		lastVel:    0.8,
		gainAlpha:  float32(1 - detmath.Exp(-1/(0.025*float64(sampleRate)))),
	}
	tauSharedMS := 300 + float64(400*sectionHash01(seed, sectionDomainSharedPress, 0))
	s.aShared = sectionTickAlpha(s.sampleRate, tauSharedMS)
	s.sharedScale = float32(0.035) / sectionExpectedStd(s.aShared)
	s.sharedInitRNG = sectionAvalanche(seed ^ sectionDomainSharedPress)
	s.sharedRNG = s.sharedInitRNG

	for i := 0; i < cfg.Desks; i++ {
		d := &s.desks[i]
		d.voice = NewVoice(sampleRate, profile)

		d.initRNG = sectionAvalanche(seed ^ sectionDomainRNG ^ (uint64(i+1) * 0x9e3779b97f4a7c15))
		d.rng = d.initRNG

		tauPressMS := 250 + float64(550*sectionHash01(seed, sectionDomainPressure, i))
		tauTiltMS := 200 + float64(500*sectionHash01(seed, sectionDomainTilt, i))
		tauTuneMS := 600 + float64(1200*sectionHash01(seed, sectionDomainTuning, i))
		d.aPress = sectionTickAlpha(s.sampleRate, tauPressMS)
		d.aTilt = sectionTickAlpha(s.sampleRate, tauTiltMS)
		d.aTune = sectionTickAlpha(s.sampleRate, tauTuneMS)
		d.pressScale = float32(0.05) / sectionExpectedStd(d.aPress)
		d.tiltScale = float32(0.055) / sectionExpectedStd(d.aTilt)
		tuneRMS := float32(1.2 + float64(1.6*sectionHash01(seed, sectionDomainTuning^0x51ab, i)))
		d.tuneScale = tuneRMS / sectionExpectedStd(d.aTune)

		mag := float32(1 + float64(3*sectionHash01(seed, sectionDomainStaticTune, i)))
		if sectionHash01(seed, sectionDomainStaticTune^0x51ab, i) < 0.5 {
			mag = -mag
		}
		d.staticCents = mag

		if profile == ProfileContrabass {
			// Gentler vibrato on the big instrument.
			d.vibDepth = float32(7 + float64(5*sectionHash01(seed, sectionDomainVibrato, i)))
			d.vibRate = float32(4.9 + float64(1.5*sectionHash01(seed, sectionDomainVibrato^0x51ab, i)))
			d.vibDelay = float32(110 + float64(250*sectionHash01(seed, sectionDomainVibrato^0x9e37, i)))
		} else {
			d.vibDepth = float32(14 + float64(12*sectionHash01(seed, sectionDomainVibrato, i)))
			d.vibRate = float32(4.9 + float64(1.5*sectionHash01(seed, sectionDomainVibrato^0x51ab, i)))
			d.vibDelay = float32(110 + float64(250*sectionHash01(seed, sectionDomainVibrato^0x9e37, i)))
		}
		// Slow AR(1) wander of the vibrato rate (±0.25 Hz std).
		tauVibMS := 1200 + float64(1800*sectionHash01(seed, sectionDomainVibRate, i))
		d.aVib = sectionTickAlpha(s.sampleRate, tauVibMS)
		d.vibRateScale = float32(0.25) / sectionExpectedStd(d.aVib)

		phraseSeed := uint32(sectionAvalanche(seed^sectionDomainPhraseSeed^(uint64(i+1)*0x85ebca6b)) >> 32)
		if phraseSeed == 0 {
			phraseSeed = 1
		}
		d.phraseSeed = phraseSeed
		d.voice.SetSeed(phraseSeed)

		d.bodyScale = float32(0.90 + float64(0.20*sectionHash01(seed, sectionDomainTimbre, i)))
		d.brightScale = float32(0.85 + float64(0.31*sectionHash01(seed, sectionDomainTimbre^0x51ab, i)))
		d.attackScale = float32(0.80 + float64(0.50*sectionHash01(seed, sectionDomainTimbre^0x9e37, i)))
		uRel := sectionHash01(seed, sectionDomainReleaseScale, i)
		switch profile {
		case ProfileViola:
			d.releaseScale = float32(0.82 + float64(0.34*uRel))
		case ProfileCello:
			d.releaseScale = float32(0.95 + float64(0.40*uRel))
		case ProfileContrabass:
			d.releaseScale = float32(1.05 + float64(0.40*uRel))
		default:
			d.releaseScale = float32(0.78 + float64(0.30*uRel))
		}
		d.voice.SetTimbreVariation(d.bodyScale, d.brightScale, d.attackScale)
		d.voice.SetReleaseScale(d.releaseScale)
		// Asynchronous bow travel per desk, so stroke reversals
		// never synchronise across the section.
		d.voice.SetBowStroke(float32(1.05+float64(1.30*sectionHash01(seed, sectionDomainBowStroke, i))), float32(sectionHash01(seed, sectionDomainBowInitial, i)))
		d.voice.turnEnv = 0.55
		// Per-desk control lags: pressure and dynamic-gain changes
		// swell asynchronously across players instead of pulsing
		// together on a chord-change step. Stratified over the full
		// v25 ranges: pressure 25..190 ms, dynamic gain 40..250 ms.
		d.pressTauMS = float32(25 + float64(165*sectionHash01(seed, sectionDomainPressLag, i)))
		d.dynTauMS = float32(40 + float64(210*sectionHash01(seed, sectionDomainDynLag, i)))
		d.voice.SetControlLag(d.pressTauMS, d.dynTauMS)
		// Seeded per-desk rosin catch: each chair catches the string
		// with a distinct tactile bite strength and decay.
		d.catchGain = float32(0.55 + float64(1.25*sectionHash01(seed, sectionDomainBowCatch, i)))
		d.catchDecayMS = float32(28 + float64(44*sectionHash01(seed, sectionDomainCatchDecay, i)))
		d.voice.SetBowCatch(d.catchGain, d.catchDecayMS)
		// Seeded per-desk swell contour for sustained notes.
		d.swellTauMS = float32(650 + float64(1550*sectionHash01(seed, sectionDomainSwellTau, i)))
		d.aSwell = sectionTickAlpha(s.sampleRate, float64(d.swellTauMS))
		d.swellAmp = float32(0.05 + float64(0.07*sectionHash01(seed, sectionDomainSwell, i)))
		d.swellScale = d.swellAmp / sectionExpectedStd(d.aSwell)
		d.edgeBias = float32(-0.08 + float64(0.16*sectionHash01(seed, sectionDomainEdgeBias, i)))
		d.edgeRiseMS = clamp(d.voice.spec.EdgeRiseMS*float32(0.85+float64(0.35*sectionHash01(seed, sectionDomainEdgeBias^0x51ab, i))), 25, 90)

		if cfg.Desks == 1 {
			d.pan = 0
		} else {
			frac := float32(2*i)/float32(cfg.Desks-1) - 1
			d.pan = frac * cfg.Spread * 0.95
		}
		angle := (float64(d.pan) + 1) * (sectionPi / 4)
		d.gainL = float32(detmath.Cos(angle))
		d.gainR = float32(detmath.Sin(angle))

		s.applyExpressionToDesk(d)
	}
	return s, nil
}

// Reset silences every desk and restores all per-desk traits, RNG
// streams and the shared bow state to their seeded initial values,
// so replaying the same calls after Reset is bit-identical.
func (s *Section) Reset() {
	if s == nil {
		return
	}
	s.tickPos = 0
	s.phraseAge = 0
	s.swellAge = 0
	s.phraseSeq = 0
	s.sharedCurr = 0
	s.sharedRNG = s.sharedInitRNG
	s.dynamic = DynamicMF
	s.pPhrase = DynamicMF.Pressure()
	s.edge = 0.5
	s.bend = 0
	s.lastVel = 0.8
	for i := 0; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		d.rng = d.initRNG
		d.pressCurr = 0
		d.tiltCurr = 0
		d.tuneCurr = 0
		d.gain, d.targetGain = 0, 0
		d.active, d.sounding = false, false
		d.releasePending = false
		d.releaseDelay = 0
		d.releaseCutoff = false
		d.attackPending = false
		d.attackDelay = 0
		d.attackNote = 0
		d.attackVel = 0
		d.retonguePending = false
		d.retongueDelay = 0
		d.joinPending = false
		d.joinDelay = 0
		d.joinNote = 0
		d.joinVel = 0
		d.joinCatch = false
		d.vibRateCurr = 0
		d.swellCurr = 0
		d.midiNote = 0
		if d.voice != nil {
			d.voice.Reset()
			d.voice.noteCount = 0
			d.voice.SetSeed(d.phraseSeed)
			d.voice.SetTimbreVariation(d.bodyScale, d.brightScale, d.attackScale)
			d.voice.SetReleaseScale(d.releaseScale)
			d.voice.SetControlLag(d.pressTauMS, d.dynTauMS)
			d.voice.SetBowCatch(d.catchGain, d.catchDecayMS)
			d.voice.turnEnv = 0.55
		}
		s.applyExpressionToDesk(d)
	}
}

// ActiveDesks returns the number of desks currently assigned to a
// pitch in the section's chord (release tails do not count).
func (s *Section) ActiveDesks() int {
	if s == nil {
		return 0
	}
	n := 0
	for i := 0; i < s.cfg.Desks; i++ {
		if s.desks[i].active {
			n++
		}
	}
	return n
}

// pEff is a desk's effective bow pressure: phrase pressure plus
// shared and individual AR(1) bow wander.
func (s *Section) pEff(d *sectionDesk) float32 {
	return clamp01(s.pPhrase + float32(0.35*s.sharedCurr*s.sharedScale) + float32(d.pressCurr*d.pressScale))
}

// applyExpressionToDesk pushes the stored phrase expression (with
// this desk's bow wander, tuning residual and vibrato) into its Voice.
func (s *Section) applyExpressionToDesk(d *sectionDesk) {
	if d.voice == nil {
		return
	}
	d.voice.SetDynamic(s.dynamic)
	d.voice.SetPressure(s.pEff(d))
	d.voice.SetEdge(clamp01(s.edge + d.edgeBias + float32(d.tiltCurr*d.tiltScale)))
	if d.edgeRiseMS > 0 {
		d.voice.SetEdgeRiseMS(d.edgeRiseMS)
	}
	d.voice.SetPitchBendCents(s.bend)
	d.voice.SetVibrato(d.vibDepth, clamp(d.vibRate+float32(d.vibRateCurr*d.vibRateScale), 0.5, 12), d.vibDelay)
	d.voice.SetDetuneCents(clamp(d.staticCents+float32(d.tuneCurr*d.tuneScale), -100, 100))
}

// advanceTicks steps every AR(1) bow state by one 64-frame tick and
// pushes the refreshed expression into every desk voice.
func (s *Section) advanceTicks() {
	u := float32(sectionNextSigned(&s.sharedRNG))
	s.sharedCurr = float32(s.aShared*s.sharedCurr) + float32((1-s.aShared)*u)
	for i := 0; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		u = float32(sectionNextSigned(&d.rng))
		d.pressCurr = float32(d.aPress*d.pressCurr) + float32((1-d.aPress)*u)
		u = float32(sectionNextSigned(&d.rng))
		d.tiltCurr = float32(d.aTilt*d.tiltCurr) + float32((1-d.aTilt)*u)
		u = float32(sectionNextSigned(&d.rng))
		d.tuneCurr = float32(d.aTune*d.tuneCurr) + float32((1-d.aTune)*u)
		u = float32(sectionNextSigned(&d.rng))
		d.vibRateCurr = float32(d.aVib*d.vibRateCurr) + float32((1-d.aVib)*u)
		u = float32(sectionNextSigned(&d.rng))
		d.swellCurr = float32(d.aSwell*d.swellCurr) + float32((1-d.aSwell)*u)
		s.applyExpressionToDesk(d)
	}
}

// deskCatchGain returns a desk's rosin catch gain for scaling a
// join/carry bite floor, defaulting to the neutral desk (1).
func deskCatchGain(d *sectionDesk) float32 {
	if d.catchGain <= 0 {
		return 1
	}
	return d.catchGain
}

// swellRamp returns the swell-contour fade-in for swellAge: 0 for
// the first 0.3 s after construction/Reset (the opening stays
// smooth and click-free), then a smoothstep to 1 over the next
// 0.7 s of sustain. Chord changes do not reset it, so a crest in
// progress never snaps back to unity.
func (s *Section) swellRamp() float32 {
	if s.sampleRate <= 0 {
		return 1
	}
	ageSec := float64(s.swellAge) / s.sampleRate
	if ageSec <= 0.30 {
		return 0
	}
	r := (ageSec - 0.30) / 0.70
	if r >= 1 {
		return 1
	}
	return float32(r * r * (3 - 2*r))
}

// deskSwellGain is a desk's slow swell-contour gain factor at the
// current phrase age: 1 during the opening, then 1 +/- the desk's
// seeded AR(1) swell (clamped to +/-18%), so players crest
// individually without ever stepping level >> click.
func (s *Section) deskSwellGain(d *sectionDesk, ramp float32) float32 {
	if ramp <= 0 || d.swellScale == 0 {
		return 1
	}
	mod := clamp(d.swellCurr*d.swellScale*ramp, -0.175, 0.175)
	return 1 + mod
}

// applyChord is the shared assignment core of BeginChord and
// JoinChord: every distinct pitch reserves one desk before doubling,
// desks match pitches by exact held pitch then least travel, and
// gain per pitch follows 1/sqrt(N + rho*N*(N-1)). Slot 0 bow-starts
// immediately (downbeats stay locked); other desks stagger 0..24 ms.
func (s *Section) applyChord(notes []int, vel float32, join bool) {
	if s == nil || s.cfg.Desks <= 0 {
		return
	}
	if len(notes) == 0 {
		s.Release(false)
		return
	}
	effVel := s.lastVel
	if !join {
		effVel = clamp01(vel)
		s.lastVel = effVel
	}
	s.phraseAge = 0
	s.phraseSeq++

	var groupPitch [MaxSectionDesks]int
	var groupCount [MaxSectionDesks]int
	groups := 0
	for _, raw := range notes {
		p := sectionClampPitch(raw)
		found := false
		for g := 0; g < groups; g++ {
			if groupPitch[g] == p {
				found = true
				break
			}
		}
		if !found && groups < MaxSectionDesks {
			groupPitch[groups] = p
			groups++
		}
	}
	if groups == 0 {
		s.Release(false)
		return
	}
	effective := groups
	if effective > s.cfg.Desks {
		effective = s.cfg.Desks
	}
	for g := 0; g < effective; g++ {
		groupCount[g] = 1
	}
	for r := 0; r < s.cfg.Desks-effective; r++ {
		groupCount[r%effective]++
	}

	var slotPitch [MaxSectionDesks]int
	var slotGroup [MaxSectionDesks]int
	slots := 0
	for g := 0; g < effective; g++ {
		for c := 0; c < groupCount[g]; c++ {
			slotPitch[slots] = groupPitch[g]
			slotGroup[slots] = g
			slots++
		}
	}

	var wasActive [MaxSectionDesks]bool
	for i := 0; i < s.cfg.Desks; i++ {
		wasActive[i] = s.desks[i].active
	}

	var deskForSlot [MaxSectionDesks]int
	var deskTaken [MaxSectionDesks]bool
	for i := range deskForSlot {
		deskForSlot[i] = -1
	}
	// A desk still sounding through a brief gate gap (Release
	// stagger not yet executed, ampEnv still up) counts as held
	// for exact-pitch matching, so common tones stay with the
	// desk already bowing them.
	soundingAlive := func(d int) bool {
		vd := s.desks[d].voice
		return s.desks[d].sounding && vd != nil && vd.ampEnv > 0.05 && vd.delayLen > 0
	}
	for slot := 0; slot < slots; slot++ {
		for d := 0; d < s.cfg.Desks; d++ {
			if !deskTaken[d] && (wasActive[d] || soundingAlive(d)) && s.desks[d].midiNote == slotPitch[slot] {
				deskForSlot[slot] = d
				deskTaken[d] = true
				break
			}
		}
	}
	for slot := 0; slot < slots; slot++ {
		if deskForSlot[slot] >= 0 {
			continue
		}
		best, bestTravel := -1, 0
		for d := 0; d < s.cfg.Desks; d++ {
			if deskTaken[d] {
				continue
			}
			travel := 0
			if wasActive[d] || soundingAlive(d) {
				travel = sectionAbsInt(s.desks[d].midiNote - slotPitch[slot])
			}
			if best < 0 || travel < bestTravel {
				best, bestTravel = d, travel
			}
		}
		if best >= 0 {
			deskForSlot[slot] = best
			deskTaken[best] = true
		}
	}

	// Cold-section detection (v27): a section with no desk active
	// or audibly sounding at entry separates its opening entrances
	// by instrument size. Warm entries (legato, re-attacks) keep
	// totalBaseMS = 0 below and stay latency-free.
	sectionCold := true
	for i := 0; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		if wasActive[i] || (d.sounding && d.voice != nil && d.voice.ampEnv > 0.05 && d.voice.delayLen > 0) {
			sectionCold = false
			break
		}
	}

	for slot := 0; slot < slots; slot++ {
		dIdx := deskForSlot[slot]
		if dIdx < 0 {
			continue
		}
		d := &s.desks[dIdx]
		pitch := slotPitch[slot]
		prevNote := d.midiNote
		prevActive := wasActive[dIdx]
		prevSounding := d.sounding
		hadAttackPending := d.attackPending
		d.active = true
		d.sounding = true
		d.midiNote = pitch
		n := float64(groupCount[slotGroup[slot]])
		rho := float64(s.cfg.CorrelationRho)
		d.targetGain = float32(1 / detmath.Pow(n+float64(rho*n*(n-1)), 0.5))
		d.releasePending = false
		d.releaseDelay = 0
		d.releaseCutoff = false
		d.attackPending = false
		d.attackDelay = 0
		d.retonguePending = false
		d.retongueDelay = 0
		d.joinPending = false
		d.joinDelay = 0
		d.joinNote = 0
		d.joinVel = 0
		d.joinCatch = false
		// Legato chord change (even from a non-join step pattern):
		// a desk that was already sounding never re-attacks. Same
		// pitch keeps bowing seamlessly; a new pitch joins legato
		// after an 8..38 ms stagger. Only cold entries (not
		// previously active, or an attack still pending) use
		// BeginPhrase below.
		// stillBowing also covers brief (<60 ms GatePercent-style)
		// note-off gaps: Release stagger may be pending or the
		// voice release just lifted while ampEnv/rails are still
		// alive, so the hold is continued instead of re-bowed.
		stillBowing := prevActive || (prevSounding && d.voice != nil && d.voice.ampEnv > 0.05 && d.voice.delayLen > 0)
		samePitch := stillBowing && prevNote == pitch && !hadAttackPending && d.voice != nil
		movingActive := stillBowing && prevNote != pitch && !hadAttackPending && d.voice != nil
		if samePitch {
			// Common tone: releasePending was cancelled above;
			// continue the hold without clearing rails, biting,
			// restarting bow travel or re-attacking. Only
			// targetGain (set above, smoothed in ProcessStereo)
			// and the per-desk dynGain lag may move level.
			d.voice.ContinueHold(effVel)
		} else if movingActive {
			u := sectionHash01(s.seed+s.phraseSeq+uint64(dIdx)+0x6a6f696e, sectionDomainJoinDelay, dIdx)
			d.joinDelay = int((10 + float64(38*u)) * 0.001 * s.sampleRate)
			if d.joinDelay < 1 {
				d.joinDelay = 1
			}
			d.joinPending = true
			d.joinNote = pitch
			d.joinVel = effVel
			d.joinCatch = false
			if floor := 0.24 * deskCatchGain(d); d.voice.biteEnv < floor {
				d.voice.biteEnv = floor
			}
			// d.sounding stays true and the voice is neither
			// released nor cleared while the join is pending.
		} else {
			// Cold-entry separation (v27): only a cold section
			// pays a size/pitch-graded base delay; warm entries
			// get totalBaseMS = 0 (latency-free).
			totalBaseMS := 0.0
			if sectionCold {
				baseMS := [ProfileCount]float64{0, 22, 34, 52}[s.profile]
				pitchLagMS := float64(float64(clamp01(float32(69-pitch)/24.0)) * 10.0)
				totalBaseMS = baseMS + pitchLagMS
				if totalBaseMS > 60.0 {
					totalBaseMS = 60.0
				}
			}
			if slot == 0 {
				if totalBaseMS <= 0 {
					d.attackDelay = 0
					d.voice.BeginPhrase(pitch, effVel, d.phraseSeed)
				} else {
					d.attackDelay = int(totalBaseMS * 0.001 * s.sampleRate)
					if d.attackDelay < 1 {
						d.attackDelay = 1
					}
					d.attackPending = true
					d.attackNote = pitch
					d.attackVel = effVel
				}
			} else {
				u := sectionHash01(s.seed+s.phraseSeq+uint64(dIdx)+0x61746b, sectionDomainAttackDelay, dIdx)
				d.attackDelay = int((totalBaseMS + float64(24*u)) * 0.001 * s.sampleRate)
				d.attackPending = true
				d.attackNote = pitch
				d.attackVel = effVel
				if wasActive[dIdx] || d.sounding {
				// Let the previous bow lift while this desk waits,
				// so the staggered re-bow starts near silence.
				d.voice.Release(false)
				}
			}
		}
		s.applyExpressionToDesk(d)
	}

	for i := 0; i < s.cfg.Desks; i++ {
		if deskTaken[i] {
			continue
		}
		d := &s.desks[i]
		if d.active || d.sounding {
			d.voice.Release(false)
		}
		d.active = false
		d.attackPending = false
		d.attackDelay = 0
		d.retonguePending = false
		d.retongueDelay = 0
		d.joinPending = false
		d.joinDelay = 0
		d.joinCatch = false
		d.releasePending = false
		d.releaseDelay = 0
		d.targetGain = 0
		if d.gain < 0.0001 {
			d.sounding = false
		}
	}
}

// BeginPhrase starts a single-pitch phrase in unison across all desks.
func (s *Section) BeginPhrase(midiNote int, vel float32) {
	var one [1]int
	one[0] = midiNote
	s.applyChord(one[:], vel, false)
}

// BeginChord attacks a chord with staggered per-desk bow onsets
// (slot 0 immediate, others 0..24 ms).
func (s *Section) BeginChord(notes []int, vel float32) {
	s.applyChord(notes, vel, false)
}

// JoinChord moves the section to a new chord legato: matched desks
// glide via Voice.Join, preserving string and carrier energy with
// no re-attack click. Idle desks bow-start immediately (slot 0) or
// staggered.
func (s *Section) JoinChord(notes []int) {
	s.applyChord(notes, 0, true)
}

// Retongue re-bows every active desk at the given velocity: the
// first active desk immediately, the rest within a few ms.
func (s *Section) Retongue(vel float32) {
	if s == nil {
		return
	}
	if vel <= 0 {
		vel = 1
	}
	vel = clamp01(vel)
	s.lastVel = vel
	first := true
	for i := 0; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		if !d.active || d.voice == nil {
			continue
		}
		if first {
			first = false
			d.retonguePending = false
			d.retongueDelay = 0
			d.voice.Retongue(vel)
		} else {
			u := sectionHash01(s.seed+s.phraseSeq+uint64(i)+0x7265746f, sectionDomainRetongueDelay, i)
			d.retongueDelay = int((1 + float64(5*u)) * 0.001 * s.sampleRate)
			if d.retongueDelay < 1 {
				d.retongueDelay = 1
			}
			d.retonguePending = true
			d.retongueVel = vel
		}
	}
}

// Release begins the stratified release of every desk: bows lift
// after 25..100 ms (natural) or 10..32 ms (cutoff) of seeded per-desk
// stagger, executed in ProcessStereo. Desks stop counting as active
// immediately; tails keep sounding until their voice decays.
func (s *Section) Release(cutoff bool) {
	if s == nil {
		return
	}
	for i := 0; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		if !d.sounding && !d.active {
			continue
		}
		d.active = false
		d.attackPending = false
		d.joinPending = false
		d.joinDelay = 0
		d.retonguePending = false
		u := sectionHash01(s.seed+s.phraseSeq+0x72656c31, sectionDomainReleaseDelay, i)
		remBow := float64(0)
		if d.voice != nil {
			if d.voice.bowDir > 0 {
				remBow = 1 - float64(d.voice.bowPos)
			} else {
				remBow = float64(d.voice.bowPos)
			}
			if remBow < 0 {
				remBow = 0
			} else if remBow > 1 {
				remBow = 1
			}
		}
		var delayMS float64
		if cutoff {
			switch s.profile {
			case ProfileCello:
				delayMS = 14 + float64(24*u)
			case ProfileContrabass:
				delayMS = 18 + float64(30*u)
			default:
				delayMS = 10 + float64(18*u)
			}
		} else {
			switch s.profile {
			case ProfileViola:
				delayMS = 24 + float64(54*u) + float64(22*remBow)
			case ProfileCello:
				delayMS = 52 + float64(72*u) + float64(34*remBow)
			case ProfileContrabass:
				delayMS = 78 + float64(82*u) + float64(38*remBow)
			default:
				delayMS = 16 + float64(48*u) + float64(18*remBow)
			}
		}
		d.releaseDelay = int(delayMS * 0.001 * s.sampleRate)
		if d.releaseDelay < 1 {
			d.releaseDelay = 1
		}
		d.releasePending = true
		d.releaseCutoff = cutoff
	}
}

// SetExpression stores a phrase expression (dynamic, bow pressure,
// edge tilt, pitch bend) and pushes it into every desk voice with
// per-desk bow wander applied.
func (s *Section) SetExpression(dynamic DynamicLevel, pressure, edge, pitchBendCents float32) {
	if s == nil {
		return
	}
	if dynamic >= DynamicCount {
		dynamic = DynamicFF
	}
	s.dynamic = dynamic
	s.pPhrase = clamp01(pressure)
	s.edge = clamp01(edge)
	s.bend = pitchBendCents
	for i := 0; i < s.cfg.Desks; i++ {
		s.applyExpressionToDesk(&s.desks[i])
	}
}

// ProcessStereo sums every desk into left and right with constant-
// power pan, advancing staggered bow onsets, re-bows and releases
// frame by frame and the 64-frame AR(1) tick grid. It allocates
// nothing.
func (s *Section) ProcessStereo(left, right []float32) {
	if s == nil {
		return
	}
	n := len(left)
	if len(right) < n {
		n = len(right)
	}
	for i := 0; i < n; i++ {
		if s.tickPos == 0 {
			s.advanceTicks()
		}
		s.tickPos++
		if s.tickPos >= 64 {
			s.tickPos = 0
		}
		s.phraseAge++
		s.swellAge++
		swellRamp := s.swellRamp()

		var sumL, sumR float32
		for di := 0; di < s.cfg.Desks; di++ {
			d := &s.desks[di]
			// Staggered bow onset.
			if d.attackPending {
				d.attackDelay--
				if d.attackDelay <= 0 {
					d.attackPending = false
					d.voice.BeginPhrase(d.attackNote, d.attackVel, d.phraseSeed)
					s.applyExpressionToDesk(d)
				}
			}
			// Staggered legato join for a moving desk.
			if d.joinPending {
				d.joinDelay--
				if d.joinDelay <= 0 {
					d.joinPending = false
					d.voice.Join(d.joinNote, 0)
					// Legato join only: no Retongue catch. Retongue
					// dipped bowEngage and re-pumped ampAge, causing
					// the accordion squeeze on chord changes; a soft
					// rosin touch is the only extra articulation.
					if floor := 0.24 * deskCatchGain(d); d.voice.biteEnv < floor {
						d.voice.biteEnv = floor
					}
					d.joinCatch = false
					s.applyExpressionToDesk(d)
				}
			}
			// Staggered re-bow.
			if d.retonguePending {
				d.retongueDelay--
				if d.retongueDelay <= 0 {
					d.retonguePending = false
					d.voice.Retongue(d.retongueVel)
				}
			}
			// Stratified bow lift.
			if d.releasePending {
				d.releaseDelay--
				if d.releaseDelay <= 0 {
					d.releasePending = false
					d.voice.Release(d.releaseCutoff)
				}
			}
			if !d.sounding {
				continue
			}
			d.gain += float32(s.gainAlpha * (d.targetGain - d.gain))
			sample := d.voice.Next() * d.gain * s.deskSwellGain(d, swellRamp)
			sumL += float32(sample * d.gainL)
			sumR += float32(sample * d.gainR)
			if !d.active && !d.attackPending && !d.releasePending &&
				d.voice.ampEnv < 1e-7 && d.voice.bowEngage < 1e-4 {
				d.sounding = false
				d.gain = 0
				d.targetGain = 0
			}
		}
		left[i] = sumL
		right[i] = sumR
	}
}
