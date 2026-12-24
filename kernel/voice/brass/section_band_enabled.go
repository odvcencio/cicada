//go:build !tinygo || band

package brass

import "m31labs.dev/cicada/kernel/dsp/detmath"

// MaxSectionDesks is the maximum number of players (desks) in one brass
// Section. All desk state lives in fixed-size arrays of this size, so a
// Section never allocates on the audio path.
const MaxSectionDesks = 8

const sectionPi = 3.141592653589793

// SectionConfig configures a brass Section. Zero fields take the defaults
// (Desks 4, Spread 0.7, CorrelationRho 0.35); non-zero fields are clamped
// (Desks to 1..MaxSectionDesks, Spread and CorrelationRho to 0..1). To set
// a near-zero Spread or CorrelationRho use a small positive value.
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

// sectionArgError is a tiny error type so neither build of the band
// split needs the errors package.
type sectionArgError string

func (e sectionArgError) Error() string { return string(e) }

var errInvalidSectionArgs = sectionArgError("brass: invalid section arguments")

// Domain-separated IDs for the splitmix avalanche hashes that seed every
// per-desk random trait. Distinct domains keep, e.g., a desk's breath
// draw uncorrelated with its vibrato draw.
const (
	sectionDomainRNG          uint64 = 0x243f6a8885a308d3
	sectionDomainBreath       uint64 = 0x13198a2e03707344
	sectionDomainFatigue      uint64 = 0xa4093822299f31d0
	sectionDomainEmbouchure   uint64 = 0x082efa98ec4e6c89
	sectionDomainTuning       uint64 = 0x452821e638d01377
	sectionDomainStaticTune   uint64 = 0xbe5466cf34e90c6c
	sectionDomainTuneRMS      uint64 = 0xc0ac29b7c97c50dd
	sectionDomainVibrato      uint64 = 0x3f84d5b5b5470917
	sectionDomainJitter       uint64 = 0x9216d5d98979f81b
	sectionDomainShimmer      uint64 = 0xd1310ba698dfb5ac
	sectionDomainSharedBreath uint64 = 0x2ffd72dbd01adfb7
	sectionDomainPhraseSeed   uint64 = 0xb8e1afed6a267e96
	sectionDomainBloomPress   uint64 = 0x27d4eb2f165667c5
	sectionDomainBloomEdge    uint64 = 0x9e3779b97f4a7c15
	sectionDomainReleaseDelay uint64 = 0x85ebca6b27d4eb2f
	sectionDomainTimbre        uint64 = 0x74696d6272657631
	sectionDomainAttackDelay   uint64 = 0x61747461636b6431
	sectionDomainRetongueDelay uint64 = 0x7265746f6e677565
	sectionDomainEdgeBias      uint64 = 0x6564676562696173
	sectionDomainEdgeWander    uint64 = 0x6564676577616e64
	sectionDomainPhraseEdge    uint64 = 0x70687245646765
	sectionDomainPhrasePress   uint64 = 0x70687250726573
	sectionDomainPhraseDetune  uint64 = 0x70687244657475
	sectionDomainPhraseTauPress uint64 = 0x70747250617373
	sectionDomainPhraseTauEdge  uint64 = 0x65746765746175
	sectionDomainReleaseScale  uint64 = 0x72656c5363616c65
	sectionDomainDynLag        uint64 = 0x64796e6c616731
	sectionDomainPhraseEnergy  uint64 = 0x706872456e657267
	sectionDomainSlurSpeed     uint64 = 0x736c757253706565
	sectionDomainLipLockScale  uint64 = 0x6c69704c6f636b31
	sectionDomainChiffDesk     uint64 = 0x6368696666446573
	sectionDomainJoinDelay     uint64 = 0x6a6f696e44656c31
	sectionDomainJoinCents     uint64 = 0x6a6f696e43656e31
	sectionDomainTunePermute   uint64 = 0x74756e655065726d
	sectionDomainSectionEdge   uint64 = 0x7365634564676531
	sectionDomainZeroSlot      uint64 = 0x7a65726f536c6f31
	sectionDomainLeadMove      uint64 = 0x6c6561644d6f7631
	sectionDomainControlLag    uint64 = 0x63746c6c616731
	sectionDomainPhraseBloom   uint64 = 0x706872426c6f6f6d
	sectionDomainPhraseAtkScale uint64 = 0x70687241746b5363
	sectionDomainSlurHold       uint64 = 0x736c7572486f6c64
	sectionDomainSlurCatchBias  uint64 = 0x736c757243617463
	sectionDomainSlurBloomDelay uint64 = 0x736c7572426c6f6d
	sectionDomainStamina        uint64 = 0x7374616d696e6131
)

// sectionAvalanche is the splitmix64 finalizer: a strong integer avalanche
// hash with no floating-point or architecture-dependent steps.
func sectionAvalanche(z uint64) uint64 {
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// sectionHash01 maps (seed, domain, desk) to a deterministic value in [0,1).
func sectionHash01(seed, domain uint64, desk int) float64 {
	z := sectionAvalanche(seed ^ domain ^ (uint64(desk+1) * 0x9e3779b97f4a7c15))
	return float64(float64(z>>11) * (1.0 / 9007199254740992.0))
}

// sectionNextUnit01 advances a splitmix64 stream and returns a value in [0,1).
func sectionNextUnit01(state *uint64) float64 {
	*state += 0x9e3779b97f4a7c15
	return float64(float64(sectionAvalanche(*state)>>11) * (1.0 / 9007199254740992.0))
}

// sectionNextSigned returns a value in [-1,1) from a splitmix64 stream.
func sectionNextSigned(state *uint64) float64 {
	return float64(2*sectionNextUnit01(state)) - 1
}

// sectionTickAlpha is the AR(1) coefficient for a tau (ms) process updated
// once per 64-frame tick: a = exp(-64/(Fs*tau)).
func sectionTickAlpha(sampleRate, tauMS float64) float32 {
	return float32(detmath.Exp(-64.0 / (sampleRate * (tauMS * 0.001))))
}

// sectionExpectedStd is the stationary standard deviation of
// x <- a*x + (1-a)*u for u uniform on [-1,1] (variance 1/3):
// std = sqrt((1-a)/(1+a) * 1/3). Per-desk states are divided by this so a
// trait calibrated to an RMS of R cents/pressure really delivers R.
func sectionExpectedStd(a float32) float32 {
	v := (1 - float64(a)) / (1 + float64(a)) / 3
	if v < 1e-9 {
		v = 1e-9
	}
	return float32(detmath.Pow(v, 0.5))
}

func sectionLerp(a, b, t float32) float32 { return a + float32((b-a)*t) }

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

// sectionStratifiedSlots permutes quantile slots for desks
// start..start+count-1 by a seeded hash key, so a trait spread over
// slot/(count-1) covers its full range without clumping.
func sectionStratifiedSlots(seed, domain uint64, start, count int) [MaxSectionDesks]int {
	var slots [MaxSectionDesks]int
	if count <= 0 {
		return slots
	}
	var order [MaxSectionDesks]int
	var keyOf [MaxSectionDesks]float64
	for i := 0; i < count; i++ {
		order[i] = start + i
		keyOf[start+i] = sectionHash01(seed, domain, start+i)
	}
	for a := 1; a < count; a++ {
		for b := a; b > 0 && keyOf[order[b]] < keyOf[order[b-1]]; b-- {
			tmp := order[b]
			order[b] = order[b-1]
			order[b-1] = tmp
		}
	}
	for rank := 0; rank < count; rank++ {
		slots[order[rank]] = rank
	}
	return slots
}

// sectionCycleLen is the nominal period, in frames, of a MIDI note.
func sectionCycleLen(sampleRate float64, midiNote int) int {
	f := 440 * detmath.Exp2((float64(midiNote)-69)/12)
	if f <= 0 {
		return int(sampleRate / 220)
	}
	n := int(sampleRate/f + 0.5)
	if n < 1 {
		n = 1
	}
	return n
}

// sectionDesk is one player in a Section: a brass Voice plus the slow
// per-player traits that make desks differ from each other.
type sectionDesk struct {
	voice      *Voice
	active     bool // assigned to a pitch in the current chord
	sounding   bool // still audible (release tail) even if not active
	midiNote   int
	pan        float32
	gainL      float32
	gainR      float32
	gain       float32 // current per-pitch gain (25 ms smoothed)
	targetGain float32

	// Per-desk staggered bloom: own edge-bloom time and smoothed
	// pressure/edge targets, each with its own time constant.
	edgeRiseMS     float32
	pressSmooth    float32
	edgeSmooth     float32
	pressAlpha     float32
	edgeAlpha      float32
	releasePending bool
	releaseDelay   int
	releaseCutoff  bool
	attackPending  bool
	attackDelay    int
	attackNote     int
	attackVel      float32
	retonguePending bool
	retongueDelay  int
	// Per-desk slur/tongue player profile, applied to the Voice at
	// construction and restored by Reset.
	slurSpeedScale float32
	lipLockScale   float32
	chiffDeskScale float32
	// Per-chair slur arc, stratified at construction and restored
	// by Reset via SetSlurArc on the desk's Voice.
	slurHoldMS       float32
	slurCatchBias    float32
	slurBloomDelayMS float32
	// Staggered Join slur: a moving desk waits joinDelay samples, then
	// Join(joinNote, joinCents) fires in ProcessStereo.
	joinPending bool
	joinDelay   int
	joinNote    int
	joinCents   float32
	edgeBias       float32
	phraseEdgeTilt float32
	phraseEdgeRiseMS float32 // per-phrase voice edge rise (0 = desk init edgeRiseMS)
	// Per-phrase independent player traits (redrawn on every
	// BeginChord/JoinChord/Retongue from phraseSeq + desk index).
	phrasePressureTilt float32 // ±0.09
	phraseDetune       float32 // ±3.5 cents
	pressTauMS         float32 // AR(1) pressure smoothing tau, 45..260 ms
	edgeTauMS          float32 // AR(1) edge smoothing tau, 55..300 ms
	pressTauInitMS     float32 // construction taus, restored by Reset
	edgeTauInitMS      float32
	dynLagMS           float32 // per-desk dynamic-gain lag, 45..190 ms
	controlLagMS       float32 // per-desk control lag: lead 13..20 ms, others 24..84 ms
	baseFormantScale   float32 // construction timbre bases, restored by Reset/phrase redraws
	baseBellScale      float32
	baseAttackScale    float32
	phraseVelScale     float32 // per-phrase velocity scale, 0.88..1.12

	// Cross-note breath reserve: expended while playing (toward 0.56)
	// and recovered at rest (toward 1.06), so consecutive figures carry
	// player breath continuity. staminaScale (0.85..1.18) is seeded once
	// at construction; the alphas are fixed taus (expend ~3.8 s,
	// recover ~0.34 s). Reset restores breathReserve=1, restFrames=0
	// and phraseBreathTilt=0 so post-Reset replay is bit-identical.
	breathReserve    float32
	staminaScale     float32
	expendAlpha      float32
	recoverAlpha     float32
	restFrames       int
	phraseBreathTilt float32 // clamp((breathReserve-0.92)*0.18, -0.05, +0.05)

	// Autonomous per-desk slow edge wander AR(1) (450..1300 ms).
	aEdgeWander     float32
	edgeWanderScale float32
	edgeWanderPrev  float32
	edgeWanderCurr  float32

	// Per-desk vibrato (tightened ranges on ProfileSousaphone).
	vibDepth float32
	vibRate  float32
	vibDelay float32

	// AR(1) coefficients for the 64-frame tick grid and the calibration
	// scales that convert unit-variance-ish states to cents/pressure.
	aBreath  float32
	aFatigue float32
	aEmb     float32
	aTune    float32

	breathScale  float32
	fatigueScale float32
	embScale     float32 // cents per unit state
	tuneScale    float32 // cents per unit state

	breathPrev  float32
	breathCurr  float32
	fatiguePrev float32
	fatigueCurr float32
	embPrev     float32
	embCurr     float32
	tunePrev    float32
	tuneCurr    float32

	staticCents float32 // fixed tuning offset, stratified across desks (see NewSection)
	jitterAmp   float32 // per-cycle pitch jitter amplitude, cents
	shimmerAmp  float32 // per-cycle amplitude shimmer, fraction
	jitterVal   float32
	shimmerVal  float32
	cyclePos    int
	cycleLen    int

	rng        uint64
	initRNG    uint64
	phraseSeed uint32
}

// Section is a stereo ensemble of up to MaxSectionDesks brass desks
// playing tempered chords with individual slow drift: shared and
// individual breath, fatigue, embouchure lag, static and slow tuning
// residuals, per-cycle jitter/shimmer and per-desk vibrato. All state is
// fixed-size; construction allocates, rendering never does.
type Section struct {
	desks      [MaxSectionDesks]sectionDesk
	cfg        SectionConfig
	sampleRate float64
	profile    Profile
	seed       uint64

	tickPos   int // 0..63 position on the 64-frame tick grid
	phraseAge int // frames since the current phrase began
	phraseSeq uint64
	phraseEnergyArc float32 // per-phrase energy scale, 0.90..1.10
	arcMode           int     // (phraseSeq-1)%4, set in applyChord, 0 in Reset
	phraseDynEnv    float32 // intra-phrase smoothed envelope (reset to 1)
	phraseDynEdge   float32 // intra-phrase edge tilt, zeroed in Reset
	lastPhraseJoined bool   // join flag of current phrase, zeroed in Reset
	phraseSectionEdgeTilt float32 // per-phrase section-wide edge tilt, zeroed in Reset
	gainAlpha float32
	// Gentler post-release gain ramp (~55 ms tau), used when a desk is
	// no longer active and has no pending staggered release.
	releaseGainAlpha float32

	// Shared breath AR(1) state (one per section, not per desk).
	aShared       float32
	sharedScale   float32
	sharedPrev    float32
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

// NewSection builds a Section of cfg.Desks preallocated voices for the
// given profile. It returns an error for a non-positive sample rate or an
// out-of-range profile; cfg fields are clamped/defaulted, never an error.
func NewSection(sampleRate int, profile Profile, cfg SectionConfig, seed uint64) (*Section, error) {
	if sampleRate <= 0 || profile >= TotalProfileCount {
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
		edge:       0.6,
		lastVel:    0.8,
		phraseEnergyArc: 1,
		phraseDynEnv:    1,
		gainAlpha:  float32(1 - detmath.Exp(-1/(0.025*float64(sampleRate)))),
		releaseGainAlpha: float32(1 - detmath.Exp(-1/(0.055*float64(sampleRate)))),
	}
	tauSharedMS := 350 + float64(350*sectionHash01(seed, sectionDomainSharedBreath, 0))
	s.aShared = sectionTickAlpha(s.sampleRate, tauSharedMS)
	s.sharedScale = float32(0.045) / sectionExpectedStd(s.aShared)
	s.sharedInitRNG = sectionAvalanche(seed ^ sectionDomainSharedBreath)
	s.sharedRNG = s.sharedInitRNG

	// Stratified static tuning: permute the quantile slots across desks
	// by a seeded hash key so staticCents spread evenly over the full
	// interval without clumping (no two desks share a slot).
	var tuneSlot [MaxSectionDesks]int
	{
		var order [MaxSectionDesks]int
		var keyOf [MaxSectionDesks]float64
		for i := 0; i < cfg.Desks; i++ {
			order[i] = i
			keyOf[i] = sectionHash01(seed, sectionDomainTunePermute, i)
		}
		for a := 1; a < cfg.Desks; a++ {
			for b := a; b > 0 && keyOf[order[b]] < keyOf[order[b-1]]; b-- {
				tmp := order[b]
				order[b] = order[b-1]
				order[b-1] = tmp
			}
		}
		for rank := 0; rank < cfg.Desks; rank++ {
			tuneSlot[order[rank]] = rank
		}
	}

	// Stratified control lag for supporting desks (1..N-1): permute
	// quantile slots deterministically so lags spread over 24..72 ms
	// without clumping. Lead desk 0 is handled separately (14..22 ms).
	var ctrlSlot [MaxSectionDesks]int
	{
		n := cfg.Desks - 1
		if n > 0 {
			var order [MaxSectionDesks]int
			var keyOf [MaxSectionDesks]float64
			for i := 0; i < n; i++ {
				order[i] = i + 1
				keyOf[i+1] = sectionHash01(seed, sectionDomainControlLag, i+1)
			}
			for a := 1; a < n; a++ {
				for b := a; b > 0 && keyOf[order[b]] < keyOf[order[b-1]]; b-- {
					tmp := order[b]
					order[b] = order[b-1]
					order[b-1] = tmp
				}
			}
			for rank := 0; rank < n; rank++ {
				ctrlSlot[order[rank]] = rank
			}
		}
	}

	// Stratified per-chair slur-arc slots for supporting desks
	// (1..N-1); the lead chair is drawn from its own tight ranges.
	holdSlot := sectionStratifiedSlots(seed, sectionDomainSlurHold, 1, cfg.Desks-1)
	catchSlot := sectionStratifiedSlots(seed, sectionDomainSlurCatchBias, 1, cfg.Desks-1)
	bloomSlot := sectionStratifiedSlots(seed, sectionDomainSlurBloomDelay, 1, cfg.Desks-1)
	slurSpeedSlot := sectionStratifiedSlots(seed, sectionDomainSlurSpeed, 1, cfg.Desks-1)

	for i := 0; i < cfg.Desks; i++ {
		d := &s.desks[i]
		d.voice = NewVoice(sampleRate, profile)

		d.initRNG = sectionAvalanche(seed ^ sectionDomainRNG ^ (uint64(i+1) * 0x9e3779b97f4a7c15))
		d.rng = d.initRNG

		tauBreathMS := 250 + float64(550*sectionHash01(seed, sectionDomainBreath, i))
		tauFatigueMS := 250 + float64(550*sectionHash01(seed, sectionDomainFatigue, i))
		tauEmbMS := 35 + float64(55*sectionHash01(seed, sectionDomainEmbouchure, i))
		tauTuneMS := 600 + float64(1200*sectionHash01(seed, sectionDomainTuning, i))
		tauEdgeWanderMS := 450 + float64(850*sectionHash01(seed, sectionDomainEdgeWander, i))
		d.aBreath = sectionTickAlpha(s.sampleRate, tauBreathMS)
		d.aFatigue = sectionTickAlpha(s.sampleRate, tauFatigueMS)
		d.aEmb = sectionTickAlpha(s.sampleRate, tauEmbMS)
		d.aTune = sectionTickAlpha(s.sampleRate, tauTuneMS)
		d.aEdgeWander = sectionTickAlpha(s.sampleRate, tauEdgeWanderMS)

		d.breathScale = float32(0.13) / sectionExpectedStd(d.aBreath)
		d.fatigueScale = float32(0.05) / sectionExpectedStd(d.aFatigue)
		d.embScale = float32(2.4) / sectionExpectedStd(d.aEmb)
		tuneRMS := float32(1.8 + float64(2.2*sectionHash01(seed, sectionDomainTuneRMS, i)))
		d.tuneScale = tuneRMS / sectionExpectedStd(d.aTune)
		d.edgeWanderScale = float32(0.17) / sectionExpectedStd(d.aEdgeWander)

		{
			limit := 8.5
			if profile == ProfileSousaphone || profile == ProfileTuba {
				limit = 4.5
			}
			q := 0.5
			if cfg.Desks > 1 {
				q = float64(tuneSlot[i]) / float64(cfg.Desks-1)
			}
			d.staticCents = float32((2*q - 1) * limit)
		}

		if profile == ProfileSousaphone || profile == ProfileTuba {
			// Tightened vibrato: shallower, and rate/delay ranges compressed.
			d.vibDepth = float32(3 + float64(3*sectionHash01(seed, sectionDomainVibrato, i)))
			d.vibRate = float32(5.0 + float64(0.3*sectionHash01(seed, sectionDomainVibrato^0x51ab, i)))
			d.vibDelay = float32(230 + float64(90*sectionHash01(seed, sectionDomainVibrato^0x9e37, i)))
		} else {
			d.vibDepth = float32(5 + float64(7*sectionHash01(seed, sectionDomainVibrato, i)))
			d.vibRate = float32(4.7 + float64(0.9*sectionHash01(seed, sectionDomainVibrato^0x51ab, i)))
			d.vibDelay = float32(180 + float64(270*sectionHash01(seed, sectionDomainVibrato^0x9e37, i)))
		}

		d.jitterAmp = float32(0.5 + float64(1.1*sectionHash01(seed, sectionDomainJitter, i)))
		d.shimmerAmp = float32(0.02 + float64(0.04*sectionHash01(seed, sectionDomainShimmer, i)))
		d.shimmerVal = 1
		d.cycleLen = sectionCycleLen(s.sampleRate, 60)

		// Staggered bloom: per-desk edge rise and pressure/edge
		// smoothing time constants, all seeded deterministically.
		pressTauMS := 45 + float64(215*sectionHash01(seed, sectionDomainBloomPress, i))
		edgeTauMS := 55 + float64(245*sectionHash01(seed, sectionDomainBloomEdge, i))
		d.pressTauMS, d.pressTauInitMS = float32(pressTauMS), float32(pressTauMS)
		d.edgeTauMS, d.edgeTauInitMS = float32(edgeTauMS), float32(edgeTauMS)
		d.pressAlpha = float32(1 - detmath.Exp(-1/(pressTauMS*0.001*s.sampleRate)))
		d.edgeAlpha = float32(1 - detmath.Exp(-1/(edgeTauMS*0.001*s.sampleRate)))
		if i == 0 {
			// Lead desk: crisp projection.
			d.edgeRiseMS = float32(28 + float64(14*sectionHash01(seed, sectionDomainBloomEdge^0x51ab, i)))
		} else {
			// Supporting desks: warmer, more diverse embouchures.
			d.edgeRiseMS = float32(36 + float64(52*sectionHash01(seed, sectionDomainBloomEdge^0x9e37, i)))
		}
		d.pressSmooth = s.pPhrase
		d.edgeSmooth = s.edge

		phraseSeed := uint32(sectionAvalanche(seed^sectionDomainPhraseSeed^(uint64(i+1)*0x85ebca6b)) >> 32)
		if phraseSeed == 0 {
			phraseSeed = 1
		}
		d.phraseSeed = phraseSeed
		d.voice.SetSeed(phraseSeed)
		formantScale := float32(0.86 + float64(0.29*sectionHash01(seed, sectionDomainTimbre, i)))
		var bellScale, attackScale float32
		if i == 0 {
			bellScale = float32(1.04 + float64(0.12*sectionHash01(seed, sectionDomainTimbre^0x51ab, i)))
			attackScale = float32(0.78 + float64(0.12*sectionHash01(seed, sectionDomainTimbre^0x9e37, i)))
		} else {
			bellScale = float32(0.84 + float64(0.24*sectionHash01(seed, sectionDomainTimbre^0x51ab, i)))
			attackScale = float32(0.90 + float64(0.45*sectionHash01(seed, sectionDomainTimbre^0x9e37, i)))
		}
		d.baseFormantScale, d.baseBellScale, d.baseAttackScale = formantScale, bellScale, attackScale
		d.phraseVelScale = 1
		d.breathReserve = 1.0
		d.staminaScale = float32(0.85 + float64(0.33*sectionHash01(seed, sectionDomainStamina, i)))
		d.expendAlpha = float32(1 - detmath.Exp(-1/(3.8*s.sampleRate)))
		d.recoverAlpha = float32(1 - detmath.Exp(-1/(0.34*s.sampleRate)))
		d.voice.SetTimbreVariation(formantScale, bellScale, attackScale)
		relScale := float32(0.78 + float64(0.50*sectionHash01(seed, sectionDomainReleaseScale, i)))
		if profile == ProfileSousaphone {
			relScale *= 1.18
		}
		d.voice.SetReleaseScale(relScale)
		d.dynLagMS = float32(45 + float64(145*sectionHash01(seed, sectionDomainDynLag, i)))
		d.voice.SetDynamicLagMS(d.dynLagMS)
		if i == 0 {
			d.controlLagMS = float32(13 + float64(7*sectionHash01(seed, sectionDomainControlLag, i)))
		} else {
			q := 0.5
			if cfg.Desks > 2 {
				q = float64(ctrlSlot[i]) / float64(cfg.Desks-2)
			}
			d.controlLagMS = float32(24 + float64(60*q))
		}
		d.voice.SetControlLagMS(d.controlLagMS)
		if i == 0 {
			// Lead (left-panned) chair: eager fast slur.
			d.slurSpeedScale = float32(0.62 + float64(0.14*sectionHash01(seed, sectionDomainSlurSpeed, i)))
		} else {
			// Supporting chairs stratified across 0.80..1.52 so
			// L/R chairs turn slur corners at different times.
			qSpeed := 0.5
			if cfg.Desks > 2 {
				qSpeed = float64(slurSpeedSlot[i]) / float64(cfg.Desks-2)
			}
			d.slurSpeedScale = float32(0.80 + float64(0.72*qSpeed))
		}
		d.lipLockScale = float32(0.58 + float64(0.90*sectionHash01(seed, sectionDomainLipLockScale, i)))
		d.chiffDeskScale = float32(0.68 + float64(0.74*sectionHash01(seed, sectionDomainChiffDesk, i)))
		d.voice.SetSlurProfile(d.slurSpeedScale, d.lipLockScale, d.chiffDeskScale)
		if i == 0 {
			// Lead chair: near-immediate slot, eager catch, early bloom.
			d.slurHoldMS = float32(0 + float64(3*sectionHash01(seed, sectionDomainSlurHold, i)))
			d.slurCatchBias = float32(0.35 + float64(0.30*sectionHash01(seed, sectionDomainSlurCatchBias, i)))
			d.slurBloomDelayMS = float32(8 + float64(14*sectionHash01(seed, sectionDomainSlurBloomDelay, i)))
		} else {
			// Supporting chairs: stratified across the full arc ranges.
			qHold, qCatch, qBloom := 0.5, 0.5, 0.5
			if cfg.Desks > 2 {
				den := float64(cfg.Desks - 2)
				qHold = float64(holdSlot[i]) / den
				qCatch = float64(catchSlot[i]) / den
				qBloom = float64(bloomSlot[i]) / den
			}
			d.slurHoldMS = float32(6.5 + float64(17.3*qHold))
			d.slurCatchBias = float32(-0.74 + float64(1.03*qCatch))
			d.slurBloomDelayMS = float32(25.5 + float64(62*qBloom))
		}
		d.voice.SetSlurArc(d.slurHoldMS, d.slurCatchBias, d.slurBloomDelayMS)
		if i == 0 {
			d.edgeBias = float32(0.04 + float64(0.08*sectionHash01(seed, sectionDomainEdgeBias, i)))
		} else {
			d.edgeBias = float32(-0.20 + float64(0.26*sectionHash01(seed, sectionDomainEdgeBias, i)))
		}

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

// Reset silences every desk and restores all per-desk traits, RNG streams
// and the shared breath state to their seeded initial values, so replaying
// the same calls after Reset is bit-identical.
func (s *Section) Reset() {
	if s == nil {
		return
	}
	s.tickPos = 0
	s.phraseAge = 0
	s.phraseSeq = 0
	s.arcMode = 0
	s.sharedPrev, s.sharedCurr = 0, 0
	s.sharedRNG = s.sharedInitRNG
	s.dynamic = DynamicMF
	s.pPhrase = DynamicMF.Pressure()
	s.edge = 0.6
	s.bend = 0
	s.lastVel = 0.8
	s.phraseEnergyArc = 1
	s.phraseDynEnv = 1
	s.phraseDynEdge = 0
	s.lastPhraseJoined = false
	s.phraseSectionEdgeTilt = 0
	for i := 0; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		d.rng = d.initRNG
		d.breathPrev, d.breathCurr = 0, 0
		d.fatiguePrev, d.fatigueCurr = 0, 0
		d.embPrev, d.embCurr = 0, 0
		d.tunePrev, d.tuneCurr = 0, 0
		d.edgeWanderPrev, d.edgeWanderCurr = 0, 0
		d.phraseEdgeTilt = 0
		d.phraseEdgeRiseMS = 0
		d.phrasePressureTilt = 0
		d.phraseDetune = 0
		d.phraseVelScale = 1
		d.breathReserve = 1.0
		d.restFrames = 0
		d.phraseBreathTilt = 0
		if s.sampleRate > 0 {
			d.expendAlpha = float32(1 - detmath.Exp(-1/(3.8*s.sampleRate)))
			d.recoverAlpha = float32(1 - detmath.Exp(-1/(0.34*s.sampleRate)))
		}
		if d.staminaScale <= 0 {
			d.staminaScale = 1
		}
		if d.pressTauInitMS > 0 && d.edgeTauInitMS > 0 && s.sampleRate > 0 {
			d.pressTauMS, d.edgeTauMS = d.pressTauInitMS, d.edgeTauInitMS
			d.pressAlpha = float32(1 - detmath.Exp(-1/(float64(d.pressTauMS)*0.001*s.sampleRate)))
			d.edgeAlpha = float32(1 - detmath.Exp(-1/(float64(d.edgeTauMS)*0.001*s.sampleRate)))
		}
		d.jitterVal = 0
		d.shimmerVal = 1
		d.cyclePos = 0
		d.gain, d.targetGain = 0, 0
		d.active, d.sounding = false, false
		d.pressSmooth = DynamicMF.Pressure()
		d.edgeSmooth = 0.6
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
		d.joinCents = 0
		d.midiNote = 0
		if d.voice != nil {
			d.voice.Reset()
			// Voice.Reset restores the seeded RNG stream but not the
			// per-voice note counter that seeds each phrase's phase;
			// restoring it makes a post-Reset replay bit-identical.
			d.voice.noteCount = 0
			d.voice.SetSeed(d.phraseSeed)
			if d.baseFormantScale > 0 && d.baseBellScale > 0 && d.baseAttackScale > 0 {
				d.voice.SetTimbreVariation(d.baseFormantScale, d.baseBellScale, d.baseAttackScale)
			}
			if d.dynLagMS > 0 {
				d.voice.SetDynamicLagMS(d.dynLagMS)
			} else {
				d.dynLagMS = float32(45 + float64(145*sectionHash01(s.seed, sectionDomainDynLag, i)))
				d.voice.SetDynamicLagMS(d.dynLagMS)
			}
			if d.controlLagMS > 0 {
				d.voice.SetControlLagMS(d.controlLagMS)
			} else if i == 0 {
				d.controlLagMS = float32(13 + float64(7*sectionHash01(s.seed, sectionDomainControlLag, i)))
				d.voice.SetControlLagMS(d.controlLagMS)
			} else {
				d.controlLagMS = float32(24 + float64(60*sectionHash01(s.seed, sectionDomainControlLag, i)))
				d.voice.SetControlLagMS(d.controlLagMS)
			}
			if d.slurSpeedScale <= 0 {
				if i == 0 {
					d.slurSpeedScale = float32(0.62 + float64(0.14*sectionHash01(s.seed, sectionDomainSlurSpeed, i)))
				} else {
					d.slurSpeedScale = float32(0.80 + float64(0.72*sectionHash01(s.seed, sectionDomainSlurSpeed, i)))
				}
			}
			if d.lipLockScale <= 0 {
				d.lipLockScale = float32(0.58 + float64(0.90*sectionHash01(s.seed, sectionDomainLipLockScale, i)))
			}
			if d.chiffDeskScale <= 0 {
				d.chiffDeskScale = float32(0.68 + float64(0.74*sectionHash01(s.seed, sectionDomainChiffDesk, i)))
			}
			d.voice.SetSlurProfile(d.slurSpeedScale, d.lipLockScale, d.chiffDeskScale)
			if d.slurHoldMS == 0 && d.slurCatchBias == 0 && d.slurBloomDelayMS == 0 {
				if i == 0 {
					d.slurHoldMS = float32(3 * sectionHash01(s.seed, sectionDomainSlurHold, i))
					d.slurCatchBias = float32(0.35 + float64(0.30*sectionHash01(s.seed, sectionDomainSlurCatchBias, i)))
					d.slurBloomDelayMS = float32(8 + float64(14*sectionHash01(s.seed, sectionDomainSlurBloomDelay, i)))
				} else {
					d.slurHoldMS = float32(7 + float64(16*sectionHash01(s.seed, sectionDomainSlurHold, i)))
					d.slurCatchBias = float32(-0.75 + float64(1.05*sectionHash01(s.seed, sectionDomainSlurCatchBias, i)))
					d.slurBloomDelayMS = float32(25 + float64(63*sectionHash01(s.seed, sectionDomainSlurBloomDelay, i)))
				}
			}
			d.voice.SetSlurArc(d.slurHoldMS, d.slurCatchBias, d.slurBloomDelayMS)
		}
		s.applyExpressionToDesk(d)
	}
}

// fatigueRamp grows from 0 to 0.06 of pressure over the first 10 seconds
// of a phrase: breath expenditure that slowly tires every desk.
func (s *Section) fatigueRamp() float32 {
	r := float32(s.phraseAge) / float32(s.sampleRate) / 10
	if r > 1 {
		r = 1
	}
	return float32(r * 0.06)
}

// pEff is the effective blowing pressure for a desk: the raw target
// clamp(pPhrase + 0.30*sharedBreath + 0.55*individualBreath - fatigue, 0, 1)
// smoothed per desk with its own time constant (35..110 ms), with every
// breath/fatigue term linearly interpolated between 64-frame ticks.
func (s *Section) pEff(d *sectionDesk) float32 {
	frac := float32(s.tickPos) / 64
	sharedBreath := sectionLerp(s.sharedPrev, s.sharedCurr, frac) * s.sharedScale
	individualBreath := sectionLerp(d.breathPrev, d.breathCurr, frac) * d.breathScale
	fatigue := float32(sectionLerp(d.fatiguePrev, d.fatigueCurr, frac)*d.fatigueScale) + s.fatigueRamp()
	target := clamp01(s.pPhrase + d.phrasePressureTilt + d.phraseBreathTilt + float32(0.25*sharedBreath) + float32(0.75*individualBreath) - fatigue)
	if d.pressAlpha <= 0 {
		return target
	}
	d.pressSmooth += float32(d.pressAlpha * (target - d.pressSmooth))
	return clamp01(d.pressSmooth)
}

// edgeEff is the effective edge opening for a desk: the shared phrase
// edge smoothed per desk with its own time constant (45..135 ms), so
// desks bloom into brilliance at slightly different times.
func (s *Section) edgeEff(d *sectionDesk) float32 {
	frac := float32(s.tickPos) / 64
	wander := clamp(sectionLerp(d.edgeWanderPrev, d.edgeWanderCurr, frac)*d.edgeWanderScale, -0.17, 0.17)
	target := clamp01(s.edge + d.edgeBias + d.phraseEdgeTilt + s.phraseSectionEdgeTilt + s.phraseDynEdge + d.phraseBreathTilt + wander)
	if d.edgeAlpha <= 0 {
		return target
	}
	d.edgeSmooth += float32(d.edgeAlpha * (target - d.edgeSmooth))
	return clamp01(d.edgeSmooth)
}

// deskResidual is the desk's current pitch offset in cents: static tuning
// plus slow tuning residual plus embouchure lag plus per-cycle jitter.
// The shared phrase term is deliberately excluded.
func (s *Section) deskResidual(d *sectionDesk) float32 {
	frac := float32(s.tickPos) / 64
	tune := float32(sectionLerp(d.tunePrev, d.tuneCurr, frac) * d.tuneScale)
	emb := float32(sectionLerp(d.embPrev, d.embCurr, frac) * d.embScale)
	return clamp(d.staticCents+d.phraseDetune+tune+emb+d.jitterVal, -100, 100)
}

// applyExpressionToDesk pushes the stored phrase expression (with this
// desk's individual pressure and tuning) into its Voice.
func (s *Section) applyExpressionToDesk(d *sectionDesk) {
	if d.voice == nil {
		return
	}
	d.voice.SetDynamic(s.dynamic)
	d.voice.SetEdge(s.edgeEff(d))
	if d.phraseEdgeRiseMS > 0 {
		d.voice.SetEdgeRiseMS(d.phraseEdgeRiseMS)
	} else if d.edgeRiseMS > 0 {
		d.voice.SetEdgeRiseMS(d.edgeRiseMS)
	}
	d.voice.SetPitchBendCents(s.bend)
	d.voice.SetVibrato(d.vibDepth, d.vibRate, d.vibDelay)
	d.voice.SetPressure(s.pEff(d))
	d.voice.SetDetuneCents(s.deskResidual(d))
}

// advanceTicks steps every AR(1) state by one 64-frame tick:
// x <- a*x + (1-a)*u with u from the desk's splitmix stream.
func (s *Section) advanceTicks() {
	s.sharedPrev = s.sharedCurr
	u := float32(sectionNextSigned(&s.sharedRNG))
	s.sharedCurr = float32(s.aShared*s.sharedCurr) + float32((1-s.aShared)*u)
	for i := 0; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		d.breathPrev = d.breathCurr
		u = float32(sectionNextSigned(&d.rng))
		d.breathCurr = float32(d.aBreath*d.breathCurr) + float32((1-d.aBreath)*u)

		d.fatiguePrev = d.fatigueCurr
		u = float32(sectionNextSigned(&d.rng))
		d.fatigueCurr = float32(d.aFatigue*d.fatigueCurr) + float32((1-d.aFatigue)*u)

		d.embPrev = d.embCurr
		u = float32(sectionNextSigned(&d.rng))
		d.embCurr = float32(d.aEmb*d.embCurr) + float32((1-d.aEmb)*u)

		d.tunePrev = d.tuneCurr
		u = float32(sectionNextSigned(&d.rng))
		d.tuneCurr = float32(d.aTune*d.tuneCurr) + float32((1-d.aTune)*u)

		d.edgeWanderPrev = d.edgeWanderCurr
		u = float32(sectionNextSigned(&d.rng))
		if d.aEdgeWander <= 0 {
			d.edgeWanderCurr = u
		} else {
			d.edgeWanderCurr = float32(d.aEdgeWander*d.edgeWanderCurr) + float32((1-d.aEdgeWander)*u)
		}
	}
}

// setPhraseTraits redraws one desk's per-phrase pressure/edge tilts,
// detune and AR(1) smoothing taus from (seed, phraseSeq, desk), so
// consecutive identical BeginChord/Retongue calls never sound like
// bit-identical copies, while a Reset (phraseSeq=0) replay is exact.
func (s *Section) setPhraseTraits(dIdx int, d *sectionDesk) {
	base := s.seed + s.phraseSeq*0x9e3779b97f4a7c15
	d.phrasePressureTilt = float32((float64(2*sectionHash01(base, sectionDomainPhrasePress, dIdx)) - 1) * 0.09)
	d.phraseEdgeTilt = float32((float64(2*sectionHash01(base, sectionDomainPhraseEdge, dIdx)) - 1) * 0.14)
	d.phraseDetune = float32((float64(2*sectionHash01(base, sectionDomainPhraseDetune, dIdx)) - 1) * 3.5)
	d.pressTauMS = float32(45 + float64(215*sectionHash01(base, sectionDomainPhraseTauPress, dIdx)))
	d.edgeTauMS = float32(55 + float64(245*sectionHash01(base, sectionDomainPhraseTauEdge, dIdx)))
	if s.sampleRate > 0 {
		d.pressAlpha = float32(1 - detmath.Exp(-1/(float64(d.pressTauMS)*0.001*s.sampleRate)))
		d.edgeAlpha = float32(1 - detmath.Exp(-1/(float64(d.edgeTauMS)*0.001*s.sampleRate)))
	}
	d.phraseVelScale = float32(0.88 + float64(0.24*sectionHash01(base, sectionDomainPhraseEnergy^0x1357, dIdx)))
	if d.voice != nil {
		atkMod := float32(0.86 + float64(0.34*sectionHash01(base, sectionDomainPhraseTauPress^0x2468, dIdx)))
		bf, bb, ba := d.baseFormantScale, d.baseBellScale, d.baseAttackScale
		if bf <= 0 {
			bf = 1
		}
		if bb <= 0 {
			bb = 1
		}
		if ba <= 0 {
			ba = 1
		}
		d.voice.SetTimbreVariation(bf, bb, ba*atkMod)
	}
}

// phraseStaggerSamples is the per-desk onset stagger for this phrase:
// strong accents (effVel >= 0.85) stagger 3..18 ms, otherwise
// 5..28 ms; the zero-delay slot attacks at 0 (see applyChord).
func (s *Section) phraseStaggerSamples(dIdx int, domain uint64, salt uint64) int {
	return s.phraseStaggerSamplesForVel(dIdx, domain, salt, s.lastVel)
}

func (s *Section) phraseStaggerSamplesForVel(dIdx int, domain uint64, salt uint64, effVel float32) int {
	u := sectionHash01(s.seed+s.phraseSeq*0x9e3779b97f4a7c15+salt, domain, dIdx)
	lo, span := 5.0, 23.0
	if effVel >= 0.85 {
		lo, span = 3.0, 15.0
	}
	return int((lo + float64(span*u)) * 0.001 * s.sampleRate)
}

// applyChord is the shared assignment core of BeginChord and JoinChord. It
// first reserves one desk for every distinct pitch (so inner chord voices
// are never dropped while outer voices double), then distributes the
// remaining desks evenly across pitches. Physical desks are matched to
// pitches by exact held pitch first, then least semitone travel, with
// stable lowest-desk-index tie-breaking. No allocation: fixed arrays only.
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
	s.arcMode = int((s.phraseSeq - 1) % 4)
	s.lastPhraseJoined = join
	// Per-phrase energy arc: 12-step contour plus ±0.06 seeded
	// variation (clamped 0.78..1.18) so repeated figures develop
	// organically instead of a flat random draw.
	contour := [12]float32{0.84, 0.92, 1.04, 0.96, 0.88, 0.97, 1.05, 1.01, 0.95, 1.06, 1.13, 1.18}
	arcIdx := int((s.phraseSeq - 1) % 12)
	seeded := float32((float64(2*sectionHash01(s.seed+s.phraseSeq*0x9e3779b97f4a7c15, sectionDomainPhraseEnergy, 0)) - 1) * 0.06)
	s.phraseEnergyArc = clamp(contour[arcIdx]+seeded, 0.78, 1.18)
	// Per-phrase section-wide edge tilt varies repeated punches.
	sectionEdgeContour := [12]float32{-0.08, -0.04, 0.04, -0.02, -0.05, 0.01, 0.06, 0.02, -0.01, 0.06, 0.11, 0.14}
	seededEdge := float32((float64(2*sectionHash01(s.seed+s.phraseSeq*0x9e3779b97f4a7c15, sectionDomainSectionEdge, 0)) - 1) * 0.05)
	s.phraseSectionEdgeTilt = sectionEdgeContour[arcIdx] + seededEdge
	// Per-phrase 12-step articulation envelope (used only when !join):
	// breaks identical beat-for-beat accent shapes across punches.
	bloomBase := [12]float32{0.04, 0.09, 0.14, 0.08, 0.06, 0.11, 0.16, 0.12, 0.09, 0.15, 0.19, 0.23}[arcIdx]
	atkBase := [12]float32{1.26, 1.06, 0.90, 1.08, 1.16, 1.00, 0.88, 0.96, 1.04, 0.88, 0.80, 0.74}[arcIdx]
	// Per-figure crest stagger (v25): consecutive figures must
	// not crest identically like a static layer. Figure 1
	// arrives latest (slowest attack, least bloom), figure 2
	// is pushed early, figure 3 sits in between lyrically,
	// and figure 4 speaks crispest with the largest bloom
	// into its push. The 12-step tables above keep their
	// shapes; these arcMode factors separate the figures
	// within every 12-step cycle (clamped downstream in
	// SetPhraseAttackScale / SetAttackBloom).
	atkBase *= [4]float32{1.14, 0.94, 1.05, 0.86}[s.arcMode]
	bloomBase *= [4]float32{0.88, 1.08, 0.96, 1.18}[s.arcMode]
	phraseEdgeRise := [12]float32{58, 42, 34, 27, 50, 40, 32, 36, 46, 34, 29, 25}[arcIdx]
	if arcIdx >= 4 {
		// Beyond step 4, modulate the rise by the 4-figure arc so
		// later figures do not replay the first four edge shapes.
		phraseEdgeRise *= [4]float32{1.25, 0.85, 1.15, 0.78}[s.arcMode]
		phraseEdgeRise = clamp(phraseEdgeRise, 25, 90)
	}
	// Soft velocity arc: loud inputs stay below the clip ceiling and
	// the phrase build lives in the unclipped targetGain below.
	effVel = clamp01(effVel * (0.94 + float32(0.06*s.phraseEnergyArc)))

	// Distinct pitches in first-appearance order.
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
	// Reserve one desk per distinct pitch before doubling.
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

	// Expand groups into per-desk slots.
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
	// Phase 1: exact held pitches first (lowest free desk index wins).
	for slot := 0; slot < slots; slot++ {
		for d := 0; d < s.cfg.Desks; d++ {
			if !deskTaken[d] && wasActive[d] && s.desks[d].midiNote == slotPitch[slot] {
				deskForSlot[slot] = d
				deskTaken[d] = true
				break
			}
		}
	}
	// Phase 2: least semitone travel; idle desks travel 0. Ties keep the
	// lowest desk index because only a strictly smaller travel replaces.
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
			if wasActive[d] {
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

	// Zero-delay attack slot and lead mover, both permuted per phrase.
	// On strong accents (>= 0.85) one permuted slot attacks at 0 ms so
	// downbeats stay tight; below that slot 0 keeps its 0..3.5 ms
	// micro-offset. On a Join, one moving desk (the lead mover) slurs
	// immediately while the remaining movers queue staggered joins.
	zeroSlot := 0
	if !join && slots > 1 && effVel >= 0.85 {
		zeroSlot = int(sectionHash01(s.seed+s.phraseSeq*0x9e3779b97f4a7c15, sectionDomainZeroSlot, 0) * float64(slots))
		if zeroSlot >= slots {
			zeroSlot = slots - 1
		}
	}
	leadMoveSlot := -1
	if join {
		moveCount := 0
		for slot := 0; slot < slots; slot++ {
			dd := deskForSlot[slot]
			if dd >= 0 && wasActive[dd] && s.desks[dd].midiNote != slotPitch[slot] {
				moveCount++
			}
		}
		if moveCount > 0 {
			pick := int(sectionHash01(s.seed+s.phraseSeq*0x9e3779b97f4a7c15, sectionDomainLeadMove, 0) * float64(moveCount))
			seen := 0
			for slot := 0; slot < slots; slot++ {
				dd := deskForSlot[slot]
				if dd >= 0 && wasActive[dd] && s.desks[dd].midiNote != slotPitch[slot] {
					if seen == pick {
						leadMoveSlot = slot
						break
					}
					seen++
				}
			}
		}
	}

	for slot := 0; slot < slots; slot++ {
		dIdx := deskForSlot[slot]
		if dIdx < 0 {
			continue
		}
		d := &s.desks[dIdx]
		pitch := slotPitch[slot]
		oldNote := d.midiNote
		resumeHold := d.sounding && d.releasePending && d.voice != nil && d.voice.ampEnv > 0.12 && d.midiNote == pitch
		d.active = true
		d.sounding = true
		d.midiNote = pitch
		// Cross-note breath: log the reserve carried into this phrase
		// as a soft pressure/edge tilt, then start the rest counter.
		if d.breathReserve == 0 {
			d.breathReserve = 1.0
		}
		d.phraseBreathTilt = clamp((d.breathReserve-0.92)*0.18, -0.05, 0.05)
		d.restFrames = 0
		s.setPhraseTraits(dIdx, d)
		if !join && d.voice != nil {
			base := s.seed + s.phraseSeq*0x9e3779b97f4a7c15
			uB := sectionHash01(base, sectionDomainPhraseBloom, dIdx)
			uA := sectionHash01(base, sectionDomainPhraseAtkScale, dIdx)
			d.voice.SetAttackBloom(bloomBase * float32(0.78+float64(0.44*uB)))
			d.voice.SetPhraseAttackScale(atkBase * float32(0.86+float64(0.28*uA)))
			// Per-phrase edge rise from the 4-step arc (desk init
			// edgeRiseMS field is left untouched for Reset/tests).
			d.phraseEdgeRiseMS = clamp(phraseEdgeRise, 25, 90)
			d.voice.SetEdgeRiseMS(d.phraseEdgeRiseMS)
			// Rotating internal chair shift: the ±0.10 tilt
			// pattern advances across chairs every phrase.
			rotIdx := (dIdx + arcIdx) % 4
			rotShift := float32((float32(rotIdx)/3*2 - 1) * 0.10)
			d.phraseEdgeTilt = clamp(d.phraseEdgeTilt+rotShift, -0.10, 0.10)
		}
		n := float64(groupCount[slotGroup[slot]])
		rho := float64(s.cfg.CorrelationRho)
		d.targetGain = float32(1 / detmath.Pow(n+float64(rho*n*(n-1)), 0.5))
		// Unclipped phrase dynamic scaling: Bar-4 figures genuinely
		// land louder instead of flattening against a 1.0 ceiling.
		d.targetGain *= 0.86 + 0.22*(s.phraseEnergyArc-0.78)/0.40
		d.cycleLen = sectionCycleLen(s.sampleRate, pitch)
		d.cyclePos = 0
		d.jitterVal = 0
		d.shimmerVal = 1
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
		d.joinCents = 0
		deskVel := effVel
		if d.phraseVelScale > 0 {
			deskVel = clamp01(effVel * d.phraseVelScale)
		}
		if join && wasActive[dIdx] {
			// Common-tone desks and the one lead mover Join immediately
			// (exact carrier phase preserved, no re-attack); the
			// remaining moving desks queue a staggered Join below.
			if oldNote == pitch || slot == leadMoveSlot {
				d.voice.Join(pitch, 0)
			} else {
				base := s.seed + s.phraseSeq*0x9e3779b97f4a7c15
				u := sectionHash01(base, sectionDomainJoinDelay, dIdx)
				d.joinDelay = int((5 + float64(20.5*u)) * 0.001 * s.sampleRate)
				if d.joinDelay < 1 {
					d.joinDelay = 1
				}
				d.joinPending = true
				d.joinNote = pitch
				d.joinCents = float32((float64(2*sectionHash01(base, sectionDomainJoinCents, dIdx)) - 1) * 2.5)
			}
		} else if resumeHold {
			// Brief step-gate gap: resume the still-sounding bore
			// continuously instead of a cold re-attack.
			d.voice.ContinueHold(deskVel)
		} else if slot == zeroSlot {
			if effVel < 0.85 {
				u := sectionHash01(s.seed+s.phraseSeq*0x9e3779b97f4a7c15, sectionDomainAttackDelay^0x1357, dIdx)
				d.attackDelay = int((3.5 * u) * 0.001 * s.sampleRate)
			}
			if d.attackDelay > 0 {
				d.attackPending = true
				d.attackNote = pitch
				d.attackVel = deskVel
			} else {
				d.voice.BeginPhrase(pitch, deskVel, d.phraseSeed)
			}
		} else {
			d.attackDelay = s.phraseStaggerSamplesForVel(dIdx, sectionDomainAttackDelay, 0x61746b, effVel)
			d.attackPending = true
			d.attackNote = pitch
			d.attackVel = deskVel
		}
		s.applyExpressionToDesk(d)
	}

	// Desks left unassigned (only possible when notes was empty, handled
	// above) release cleanly.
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
		d.joinNote = 0
		d.joinCents = 0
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

// BeginChord attacks a chord: every distinct pitch keeps at least one
// desk, extra desks double pitches evenly, and the gain per pitch is
// scaled by 1/sqrt(N + rho*N*(N-1)) for N desks on that pitch, smoothed
// over 25 ms in ProcessStereo.
func (s *Section) BeginChord(notes []int, vel float32) {
	s.applyChord(notes, vel, false)
}

// JoinChord moves the section to a new chord without re-attacking desks
// that are already sounding: matched desks glide via Voice.Join(note, 0),
// preserving exact carrier phase on common tones. Desks that were idle
// start with a fresh phrase at the section's last velocity.
func (s *Section) JoinChord(notes []int) {
	s.applyChord(notes, 0, true)
}

// Retongue re-articulates every active desk at the given velocity.
func (s *Section) Retongue(vel float32) {
	if s == nil {
		return
	}
	if vel <= 0 {
		vel = 1
	}
	vel = clamp01(vel)
	s.lastVel = vel
	s.phraseAge = 0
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
			d.attackVel = vel
		}
	}
}

// Release begins the release of every desk. cutoff=true is a conducted
// cutoff. Desks stop counting as active immediately. d.targetGain is
// left untouched here so delayed desk tails are not clipped by the
// 25 ms gain ramp: targetGain is only zeroed for dropped voices in
// applyChord, and ProcessStereo silences a desk once its voice
// envelope (or gain) falls below threshold and no release is pending.
// With more than one sounding desk the voice releases are staggered:
// one desk releases at once and the others after stratified,
// phrase-permuted delays (<=85 ms natural, <=28 ms cutoff), executed
// in ProcessStereo.
func (s *Section) Release(cutoff bool) {
	if s == nil {
		return
	}
	// Stratified ranks: permute sounding desks deterministically by
	// (seed, phraseSeq); leader (rank -1) releases at 0, the remaining
	// m desks take ranks 0..m-1 so each lands in its own quantile band.
	var order [MaxSectionDesks]int
	var rankOf [MaxSectionDesks]int
	var keyOf [MaxSectionDesks]float64
	ordN := 0
	for i := 0; i < MaxSectionDesks; i++ {
		rankOf[i] = -1
	}
	for i := 0; i < s.cfg.Desks; i++ {
		if s.desks[i].active || s.desks[i].sounding {
			order[ordN] = i
			ordN++
			keyOf[i] = sectionHash01(s.seed^(s.phraseSeq*0x9e3779b97f4a7c15+0x72656c), sectionDomainReleaseDelay, i)
		}
	}
	for a := 1; a < ordN; a++ {
		for b := a; b > 0 && keyOf[order[b]] < keyOf[order[b-1]]; b-- {
			tmp := order[b]
			order[b] = order[b-1]
			order[b-1] = tmp
		}
	}
	mRemain := ordN - 1
	if mRemain < 0 {
		mRemain = 0
	}
	for pos := 1; pos < ordN; pos++ {
		rankOf[order[pos]] = pos - 1
	}
	for i := 0; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		wasSounding := d.active || d.sounding
		if d.voice != nil && wasSounding {
			if rankOf[i] >= 0 && mRemain > 0 {
				scale := 0.068
						switch s.profile {
						case ProfileMellophone:
							scale = 0.080
						case ProfileTrombone, ProfileSousaphone:
							scale = 0.085
						case ProfileFrenchHorn:
							scale = 0.118
						case ProfileTuba:
							scale = 0.155
						}
				if cutoff {
					scale = 0.028
				}
				u := sectionHash01(s.seed+s.phraseSeq*0x9e3779b97f4a7c15, sectionDomainReleaseDelay^0x51ab, i)
				d.releasePending = true
				d.releaseCutoff = cutoff
				d.releaseDelay = int((float64(rankOf[i]) + 0.2 + float64(0.6*u)) / float64(mRemain) * scale * s.sampleRate)
				// Breath-modulated unwinding: tired desks (reserve well
				// under the fresh 1.0) release slightly earlier, while
				// rested desks (reserve up to 1.06) sustain up to
				// ~75 ms longer. Cutoff releases stay tight (+-10 ms).
				breathAdjMS := clamp((d.breathReserve-1.0)*1250, -40, 75)
				if cutoff {
					breathAdjMS = clamp((d.breathReserve-1.0)*160, -10, 10)
				}
				d.releaseDelay += int(float64(breathAdjMS) * 0.001 * s.sampleRate)
				if d.releaseDelay < 1 {
					d.releaseDelay = 1
				}
			} else {
				d.voice.Release(cutoff)
				d.releasePending = false
				d.releaseDelay = 0
				d.releaseCutoff = cutoff
				d.targetGain = 0
			}
		}
		if wasSounding {
			d.attackPending = false
			d.attackDelay = 0
			d.retonguePending = false
			d.retongueDelay = 0
			d.joinPending = false
			d.joinDelay = 0
			d.joinNote = 0
			d.joinCents = 0
			d.sounding = d.gain >= 0.0001 || d.releasePending || (d.voice != nil && d.voice.ampEnv >= 0.0001)
		}
		d.active = false
		if !d.releasePending {
			d.targetGain = 0
		}
	}
}

// SetExpression stores a phrase expression and applies it to every desk.
// Per-desk effective pressure is then derived in ProcessStereo from the
// stored phrase pressure via pEff.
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

// ProcessStereo sums every desk into left and right with constant-power
// stereo pan, advancing the 64-frame AR(1) tick grid and interpolating
// per-desk pressure/tuning between ticks. It allocates nothing.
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
		for di := 0; di < s.cfg.Desks; di++ {
			d := &s.desks[di]
			// Cross-note breath reserve, updated for every desk on
			// every sample (including silent resting desks skipped
			// below): active desks expend toward 0.56 in proportion
			// to pressSmooth*staminaScale; resting/releasing desks
			// recover toward 1.06.
			if d.active {
				d.restFrames = 0
				stam := d.staminaScale
				if stam <= 0 {
					stam = 1
				}
				res := d.breathReserve
				if res == 0 {
					res = 1.0
				}
				expendA := d.expendAlpha * d.pressSmooth * stam
				if expendA <= 0 {
					// Zero-value desk (no construction alphas): spend
					// on the nominal 3.8 s tau so breath still moves.
					expendA = float32(1-detmath.Exp(-1/(3.8*s.sampleRate))) * d.pressSmooth * stam
				}
				res += float32(expendA * (0.56 - res))
				d.breathReserve = res
			} else {
				d.restFrames++
				res := d.breathReserve
				if res == 0 {
					res = 1.0
				}
				recoverA := d.recoverAlpha
				if recoverA <= 0 {
					recoverA = float32(1 - detmath.Exp(-1/(0.34*s.sampleRate)))
				}
				res += float32(recoverA * (1.06 - res))
				d.breathReserve = res
			}
			if d.voice == nil || (!d.active && !d.sounding) {
				continue
			}
			gainA := s.gainAlpha
			if !d.active && !d.releasePending && s.releaseGainAlpha > 0 {
				gainA = s.releaseGainAlpha
			}
			d.gain += float32(gainA * (d.targetGain - d.gain))
			if d.attackPending {
				if d.attackDelay > 0 {
					d.attackDelay--
				}
				if d.attackDelay == 0 {
					d.attackPending = false
					d.voice.BeginPhrase(d.attackNote, d.attackVel, d.phraseSeed)
					s.applyExpressionToDesk(d)
				}
			}
			if d.joinPending {
				if d.joinDelay > 0 {
					d.joinDelay--
				}
				if d.joinDelay == 0 {
					d.joinPending = false
					d.voice.Join(d.joinNote, d.joinCents)
					s.applyExpressionToDesk(d)
				}
			}
			if d.retonguePending {
				if d.retongueDelay > 0 {
					d.retongueDelay--
				}
				if d.retongueDelay == 0 {
					d.retonguePending = false
					d.voice.Retongue(d.attackVel)
				}
			}
			if d.releasePending {
				if d.releaseDelay > 0 {
					d.releaseDelay--
				}
				if d.releaseDelay == 0 {
					d.releasePending = false
					d.targetGain = 0
					if d.voice != nil {
						d.voice.Release(d.releaseCutoff)
					}
				}
			}
			if !d.active && !d.releasePending && (d.voice.ampEnv < 0.0001 || d.gain < 0.0001) {
				d.gain = 0
				d.sounding = false
				continue
			}
			d.voice.SetPressure(s.pEff(d))
			d.voice.SetEdge(s.edgeEff(d))
			d.cyclePos++
			if d.cyclePos >= d.cycleLen {
				d.cyclePos = 0
				d.jitterVal = float32(float64(sectionNextUnit01(&d.rng)*2)-1) * d.jitterAmp
				d.shimmerVal = 1 + float32(float32(float64(sectionNextUnit01(&d.rng)*2)-1)*d.shimmerAmp)
			}
			d.voice.SetDetuneCents(s.deskResidual(d))
			sample := d.voice.Next() * d.gain * d.shimmerVal * s.phraseDynEnv
			left[i] += float32(sample * d.gainL)
			right[i] += float32(sample * d.gainR)
		}
		// Intra-phrase dynamic contour: 4 distinct musical phrase shapes
		// modulo 4 (gcd(3,4)=1 so 3-chord bars cycle through every shape,
		// landing step 12 on the climax drive).
		{
			targetDyn := float32(1)
			if s.phraseSeq > 0 && s.sampleRate > 0 {
				tSec := float32(s.phraseAge) / float32(s.sampleRate)
				if tSec > 0.90 {
					tSec = 0.90
				}
				// Per-figure crest timing (v26): fig2 crests
				// early (~0.19 s), fig3 dips then crests mid
				// (~0.38 s) with a shorter lyrical taper to
				// 0.85 s, fig1 crests late (~0.62 s) with a
				// mild late ease, and fig4 builds steadily
				// then swells late to crest ~0.80 s, well
				// past fig3 and past the 0.70 s battery
				// accent. The 0.90 s clamp lets the full
				// figures evolve instead of freezing.
				switch s.arcMode {
				case 0: // figure 1: restrained opening, late crest, mild late taper;
					// restated post-cycle tongued phrases (phraseSeq >= 5) crest
					// near 0.30 s and taper decisively across 0.30..0.40 s so a
					// returning statement closes crisply ahead of the final climax
					// without altering opening statements or slurred phrases.
					if s.phraseSeq >= 5 && !s.lastPhraseJoined && s.profile != ProfileSousaphone && s.profile != ProfileTuba {
						if tSec < 0.30 {
							u := tSec / 0.30
							targetDyn = 0.78 + float32(0.24*u)
							s.phraseDynEdge = -0.18 + float32(0.16*u)
						} else {
							// Pull the edge back slightly ahead of the breath.
							// Slurs and low brass keep their longer contour.
							settle := clamp01((tSec - 0.30) / 0.10)
							targetDyn = 1.02 - float32(0.54*settle)
							s.phraseDynEdge = -0.02 - float32(0.44*clamp01((tSec-0.30)/0.065))
						}
					} else {
						uLate := tSec / 0.62
						if uLate > 1 {
							targetDyn = 0.96 - float32(0.06*clamp01((tSec-0.62)/0.23))
							s.phraseDynEdge = -0.08
						} else {
							targetDyn = 0.74 + float32(0.22*uLate)
							s.phraseDynEdge = -0.24 + float32(0.16*uLate)
						}
					}
				case 1: // figure 2 (and Bar 1 Steps[4] phraseSeq>=5 inside fig 3): early crest, then taper
					if s.phraseSeq >= 5 {
						if !s.lastPhraseJoined && s.profile != ProfileSousaphone && s.profile != ProfileTuba {
							// v27 tongued punch: hold crest cleanly to ~0.14 s, then drop sharply.
							if tSec < 0.06 {
								targetDyn = 1.04 + float32(0.10*(tSec/0.06))
							} else if tSec < 0.14 {
								targetDyn = 1.14
							} else {
								settle := clamp01((tSec - 0.14) / 0.14)
								targetDyn = 1.14 - float32(0.64*settle)
							}
							s.phraseDynEdge = 0.18 - float32(0.56*clamp01((tSec-0.13)/0.13))
						} else {
							if tSec < 0.08 {
								targetDyn = 1.00 + float32(0.10*(tSec/0.08))
							} else {
								settle := clamp01((tSec - 0.08) / 0.36)
								targetDyn = 1.10 - float32(0.34*settle)
							}
							fast1 := tSec / 0.35
							if fast1 > 1 {
								fast1 = 1
							}
							s.phraseDynEdge = 0.12 + float32(0.10*fast1) - float32(0.26*clamp01((tSec-0.10)/0.34))
						}
					} else {
						if tSec < 0.18 {
							targetDyn = 0.98 + float32(0.11*(tSec/0.18))
						} else {
							settle := clamp01((tSec - 0.18) / 0.37)
							targetDyn = 1.09 - float32(0.17*settle)
						}
						fast1 := tSec / 0.35
						if fast1 > 1 {
							fast1 = 1
						}
						s.phraseDynEdge = 0.12 + float32(0.12*fast1)
					}
				case 2: // figure 3: deep lyrical dip, mid crest (~0.38 s), shorter taper to 0.85 s
					if tSec < 0.16 {
						dip := tSec / 0.16
						targetDyn = 0.90 - float32(0.20*dip)
						s.phraseDynEdge = -0.02 - float32(0.02*dip)
					} else if tSec < 0.38 {
						rec := (tSec - 0.16) / 0.22
						targetDyn = 0.70 + float32(0.28*rec)
						s.phraseDynEdge = -0.04
					} else {
						taper := clamp01((tSec - 0.38) / 0.47)
						targetDyn = 0.98 - float32(0.26*taper)
						s.phraseDynEdge = -0.04 - float32(0.30*taper)
					}
				case 3: // figure 4: punchy build to 0.40 s, continued late swell cresting ~0.82 s
					uCrest := tSec / 0.40
					if uCrest > 1 {
						uCrest = 1
					}
					lift := clamp01((tSec - 0.40) / 0.42)
					targetDyn = 1.04 + float32(0.28*uCrest) + float32(0.14*lift)
					if lift > 0 {
						s.phraseDynEdge = 0.34 + float32(0.12*lift)
					} else {
						s.phraseDynEdge = 0.14 + float32(0.20*uCrest)
					}
				}
			} else {
				s.phraseDynEdge = 0
			}
			if s.phraseDynEnv == 0 {
				s.phraseDynEnv = 1
			}
			aDyn := s.gainAlpha
			if aDyn <= 0 {
				aDyn = 0.001
			}
			s.phraseDynEnv += float32(aDyn * (targetDyn - s.phraseDynEnv))
		}
		s.tickPos++
		if s.tickPos >= 64 {
			s.tickPos = 0
		}
		s.phraseAge++
	}
}

// ActiveDesks returns how many desks are currently assigned to a pitch.
func (s *Section) ActiveDesks() int {
	if s == nil {
		return 0
	}
	count := 0
	for i := 0; i < s.cfg.Desks; i++ {
		if s.desks[i].active {
			count++
		}
	}
	return count
}

// DeskPitchResiduals writes the current per-desk pitch residual in cents
// (static + slow tuning + embouchure lag + micro-jitter, excluding the
// shared phrase term) for active desks, in desk order, into out. It
// returns the number of values written.
func (s *Section) DeskPitchResiduals(out []float32) int {
	if s == nil || len(out) == 0 {
		return 0
	}
	n := 0
	for i := 0; i < s.cfg.Desks && n < len(out); i++ {
		d := &s.desks[i]
		if d.active {
			out[n] = s.deskResidual(d)
			n++
		}
	}
	return n
}
