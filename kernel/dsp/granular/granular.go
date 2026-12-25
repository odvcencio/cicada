//go:build !tinygo

// Package granular implements a deterministic, Hann-windowed polyphonic
// granular synthesizer voice with built-in harmonic textures and optional
// external sample buffers.
package granular

import (
	"math"
	"sync"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// MaxVoices is the maximum simultaneous polyphonic notes per Voice.
const MaxVoices = 6

const (
	maxGrains     = 32
	sourceSamples = 32768
	hannSize      = 1024

	// sourceCycles is the number of whole cycles of the fundamental stored in
	// each built-in source buffer, and sourceRefRate is the rate at which the
	// buffer was designed. Together they fix the exact fundamental.
	sourceCycles  = 179.0
	sourceRefRate = 48000.0
	// sourceHz is the exact fundamental of the built-in sources
	// (179 * 48000 / 32768 = 262.207... Hz). It is not C4.
	sourceHz = sourceCycles * sourceRefRate / sourceSamples
	// a4Hz is the pitch of MIDI note 69.
	a4Hz = 440.0
)

type Error string

func (e Error) Error() string { return string(e) }

// SourcePreset selects a built-in harmonic/texture source buffer.
type SourcePreset uint8

const (
	SourceShimmer SourcePreset = iota
	SourceChoir
	SourceGlass
	SourceWarm
	SourceAir
	SourceCloud
	SourceTapePad
	SourceCrystal
	SourceSubDrone
	SourceVocalHalo
	SourceCount
)

var SourceNames = [SourceCount]string{
	"shimmer",
	"choir",
	"glass",
	"warm",
	"air",
	"cloud",
	"tape_pad",
	"crystal",
	"sub_drone",
	"vocal_halo",
}

// String returns the canonical name of the source preset.
func (s SourcePreset) String() string {
	if s < SourceCount {
		return SourceNames[s]
	}
	return "unknown"
}

// ParseSource parses a granular source preset name.
func ParseSource(name string) (SourcePreset, bool) {
	for i, n := range SourceNames {
		if n == name {
			return SourcePreset(i), true
		}
	}
	return 0, false
}

// Params configures the granular voice. Time values are in seconds except
// GrainMS (milliseconds).
type Params struct {
	Source   SourcePreset
	Density  float64 // 1..60 grains/sec
	GrainMS  float64 // 10..400 ms
	Position float64 // 0..1 scan position
	Spray    float64 // 0..1 deterministic position/timing jitter
	Pitch    float64 // -24..24 semitones
	Spread   float64 // 0..1 stereo spread
	Attack   float64 // 0.001..10 s
	Decay    float64 // 0.005..10 s
	Sustain  float64 // 0..1
	Release  float64 // 0.005..10 s
	Gain     float64 // 0..2 linear output trim
}

// DefaultParams returns lush, musical granular defaults.
func DefaultParams() Params {
	return Params{
		Source:   SourceShimmer,
		Density:  16,
		GrainMS:  80,
		Position: 0.35,
		Spray:    0.25,
		Pitch:    0,
		Spread:   0.65,
		Attack:   0.04,
		Decay:    0.4,
		Sustain:  0.85,
		Release:  0.45,
		Gain:     0.8,
	}
}

// Validate checks that all parameters are finite and in range.
func (p Params) Validate() error {
	for _, v := range [...]float64{p.Density, p.GrainMS, p.Position, p.Spray, p.Pitch, p.Spread, p.Attack, p.Decay, p.Sustain, p.Release, p.Gain} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return Error("granular parameter must be finite")
		}
	}
	if p.Source >= SourceCount {
		return Error("granular source preset is out of range")
	}
	if p.Density < 1 || p.Density > 60 {
		return Error("granular density is out of range")
	}
	if p.GrainMS < 10 || p.GrainMS > 400 {
		return Error("granular grain_ms is out of range")
	}
	if p.Position < 0 || p.Position > 1 {
		return Error("granular position is out of range")
	}
	if p.Spray < 0 || p.Spray > 1 {
		return Error("granular spray is out of range")
	}
	if p.Pitch < -24 || p.Pitch > 24 {
		return Error("granular pitch is out of range")
	}
	if p.Spread < 0 || p.Spread > 1 {
		return Error("granular spread is out of range")
	}
	if p.Attack < 0.001 || p.Attack > 10 || p.Decay < 0.005 || p.Decay > 10 || p.Sustain < 0 || p.Sustain > 1 || p.Release < 0.005 || p.Release > 10 {
		return Error("granular envelope parameter is out of range")
	}
	if p.Gain < 0 || p.Gain > 2 {
		return Error("granular gain is out of range")
	}
	return nil
}

type sourceBank struct {
	sources  [SourceCount][sourceSamples]float32
	shimWarm [sourceSamples]float32
	shimPure [sourceSamples]float32
	hann     [hannSize + 1]float32
}

var (
	bankOnce sync.Once
	bankData *sourceBank
)

func getSourceBank() *sourceBank {
	bankOnce.Do(func() {
		bankData = buildSourceBank()
	})
	return bankData
}

func xorshift64(s uint64) uint64 {
	if s == 0 {
		s = 0x9e3779b97f4a7c15
	}
	s ^= s << 13
	s ^= s >> 7
	s ^= s << 17
	return s
}

func randUnit(s *uint64) float64 {
	*s = xorshift64(*s)
	// Map top 24 bits to [-1, 1) with integer centering so no float subtraction follows multiply.
	centered := int64((*s>>40)&0xffffff) - 0x800000
	return float64(centered) / float64(0x800000)
}

func buildSourceBank() *sourceBank {
	b := new(sourceBank)
	// Precompute Hann window table (0 at endpoints, 1 at center).
	for i := 0; i <= hannSize; i++ {
		u := float64(i) / float64(hannSize)
		b.hann[i] = float32(0.5 * (1.0 - detmath.Cos(2*math.Pi*u)))
	}
	b.hann[0] = 0
	b.hann[hannSize] = 0

	// Build periodic, seamlessly loopable texture buffers whose fundamental is
	// exactly sourceHz at sourceRefRate (179 whole cycles in 32768 samples).
	const baseCycles = sourceCycles
	for preset := SourcePreset(0); preset < SourceCount; preset++ {
		if preset >= SourceCloud {
			buildStudioSource(preset, &b.sources[preset])
			continue
		}
		rng := uint64(0x517cc1b727220a95) ^ uint64(preset+1)*0x9e3779b97f4a7c15
		maxAbs := 0.0
		// First generate smooth filtered noise texture for air/breath presets.
		var noise [sourceSamples]float64
		lp := 0.0
		bp := 0.0
		for s := 0; s < sourceSamples; s++ {
			n := randUnit(&rng)
			lp += float64(0.18 * (float64(n) - lp))
			bp += float64(0.08 * (lp - bp))
			noise[s] = lp - bp
		}

		for s := 0; s < sourceSamples; s++ {
			t := float64(s) / float64(sourceSamples)
			ang := 2 * math.Pi * baseCycles * t
			ang2 := 4 * math.Pi * baseCycles * t
			var sample float64
			switch preset {
			case SourceShimmer:
				// Fundamental + octave + fifth + double octave with slow position shimmer.
				evolve := 0.45 + float64(0.55*detmath.Sin(math.Pi*t))
				sample = float64(0.55*detmath.Sin(ang)) +
					float64(0.42*detmath.Cos(ang2)) +
					float64(float64(0.28*evolve)*detmath.Sin(float64(3.0*ang)+1.1)) +
					float64(float64(0.24*evolve)*detmath.Sin(float64(4.0*ang)+0.7)) +
					float64(float64(0.14*evolve)*detmath.Sin(float64(6.0*ang)+2.1))
			case SourceChoir:
				// Rich vocal formant stack evolving smoothly along position 0..1.
				f1 := detmath.Sin(ang) + float64(0.65*detmath.Cos(ang2))
				f2 := detmath.Sin(float64(3.0*ang)+0.8) + float64(0.45*detmath.Sin(float64(4.0*ang)+1.5))
				f3 := detmath.Sin(float64(5.0*ang)+1.9) + float64(0.35*detmath.Sin(float64(7.0*ang)+0.2))
				morph := 0.5 + float64(0.5*detmath.Cos(2*math.Pi*t))
				sample = float64(0.55*f1) + float64(float64(0.32*(1.0-float64(0.4*morph)))*f2) + float64(float64(0.18*morph)*f3) + float64(0.08*noise[s])
			case SourceGlass:
				// Bell-like crystalline harmonic/inharmonic upper partials.
				phase2 := float64((s*2)%sourceSamples) / float64(sourceSamples)
				env := 0.35 + float64(0.65*detmath.Exp(-float64(3.0*phase2)))
				sample = float64(0.45*detmath.Sin(ang)) +
					float64(float64(0.38*env)*detmath.Cos(ang2)) +
					float64(float64(0.30*env)*detmath.Sin(float64(5.0*ang)+1.2)) +
					float64(float64(0.22*env)*detmath.Sin(float64(7.0*ang)+2.4)) +
					float64(float64(0.15*env)*detmath.Sin(float64(11.0*ang)+0.9))
			case SourceWarm:
				// Warm analog-style low-mid harmonic cluster with slow filter-like evolution.
				bright := 0.3 + float64(0.7*t)
				for h := 1; h <= 10; h++ {
					fh := float64(h)
					weight := detmath.Exp(-float64(0.28*fh)*float64(1.3-float64(0.7*bright))) / fh
					sample += float64(weight * detmath.Sin(float64(fh*ang)+float64(fh*0.21)))
				}
			case SourceAir:
				// Ethereal airy mist: soft fundamental + fifth + bandpassed breath noise.
				sample = float64(0.38*detmath.Sin(ang)) +
					float64(0.22*detmath.Cos(ang2)) +
					float64(0.14*detmath.Sin(float64(3.0*ang)+1.4)) +
					float64(0.65*noise[s])
			}
			b.sources[preset][s] = float32(sample)
			a := math.Abs(sample)
			if a > maxAbs {
				maxAbs = a
			}
		}
		if maxAbs > 1e-6 {
			inv := float32(0.8 / maxAbs)
			for s := 0; s < sourceSamples; s++ {
				b.sources[preset][s] *= inv
			}
		}
	}
	buildStudioShimmerTables(&b.shimWarm, &b.shimPure)
	return b
}

type envStage uint8

const (
	envIdle envStage = iota
	envAttack
	envDecay
	envSustain
	envRelease
)

type noteVoice struct {
	active     bool
	held       bool
	note       uint8
	velocity   float32
	age        uint64
	env        float64
	stage      envStage
	spawnPhase float64
	nextJitter float64
	rng        uint64
}

type grain struct {
	active     bool
	voiceIdx   int
	source     SourcePreset
	age        uint64
	readPos    float64
	readInc    float64
	winPhase   float64
	winInc     float64
	panL, panR float64
	amp        float64
}

// Voice is a deterministic, polyphonic Hann-windowed granular synthesizer.
type Voice struct {
	sampleRate float64
	bank       *sourceBank

	// Optional external audio buffer (nil uses built-in source presets).
	extL, extR  []float32
	extRate     float64
	extRootNote uint8

	params       Params
	targetParams Params
	paramAlpha   float64
	smoothing    bool

	// Smoothed continuous parameters
	density  float64
	grainMS  float64
	position float64
	spray    float64
	pitch    float64
	spread   float64
	gain     float64

	attackStep   float64
	decayCoeff   float64
	releaseCoeff float64
	sustainLevel float64

	voices     [MaxVoices]noteVoice
	grains     [maxGrains]grain
	clock      uint64
	grainClock uint64
	flushCount uint32
	fault      bool
	studio     studioState
}

// New constructs a granular Voice at sampleRate (44100, 48000, or 96000).
func New(sampleRate int, p Params) (*Voice, error) {
	if sampleRate != 44100 && sampleRate != 48000 && sampleRate != 96000 {
		return nil, Error("granular sample rate must be 44100, 48000, or 96000")
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	v := &Voice{
		sampleRate: float64(sampleRate),
		bank:       getSourceBank(),
	}
	v.initStudio(sampleRate)
	_ = v.SetParams(p)
	v.Reset()
	return v, nil
}

// SetBuffer installs an external mono or stereo sample buffer as grain source.
// Passing nil restores the built-in source presets.
func (v *Voice) SetBuffer(left, right []float32, sampleRate int, rootNote uint8) error {
	if len(left) == 0 {
		v.extL, v.extR, v.extRate, v.extRootNote = nil, nil, 0, 60
		return nil
	}
	if sampleRate <= 0 {
		return Error("granular buffer sample rate must be positive")
	}
	if len(right) != 0 && len(right) != len(left) {
		return Error("granular stereo buffer channels must have equal length")
	}
	for i, s := range left {
		if math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
			return Error("granular buffer sample must be finite")
		}
		if len(right) > 0 {
			rs := right[i]
			if math.IsNaN(float64(rs)) || math.IsInf(float64(rs), 0) {
				return Error("granular buffer sample must be finite")
			}
		}
	}
	v.extL = left
	if len(right) > 0 {
		v.extR = right
	} else {
		v.extR = left
	}
	v.extRate = float64(sampleRate)
	v.extRootNote = rootNote
	return nil
}

// Fault reports whether a numerical fault occurred.
func (v *Voice) Fault() bool { return v.fault }

// Params returns the current target parameters.
func (v *Voice) Params() Params { return v.targetParams }

// Reset silences all notes and clears all active grains deterministically.
func (v *Voice) Reset() {
	for i := range v.voices {
		v.voices[i] = noteVoice{}
	}
	for i := range v.grains {
		v.grains[i] = grain{}
	}
	v.clock = 0
	v.grainClock = 0
	v.flushCount = 0
	v.fault = false
	v.density = v.targetParams.Density
	v.grainMS = v.targetParams.GrainMS
	v.position = v.targetParams.Position
	v.spray = v.targetParams.Spray
	v.pitch = v.targetParams.Pitch
	v.spread = v.targetParams.Spread
	v.gain = v.targetParams.Gain
	v.params = v.targetParams
	v.smoothing = false
	v.resetStudio()
}

// SetParams applies parameters immediately without glide.
func (v *Voice) SetParams(p Params) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if v.studioActive() && !v.isIdleForStudioSnap() {
		v.params = p
		v.targetParams = p
		v.paramAlpha = v.studio.smooth
		v.smoothing = true
		v.updateEnvelopeRates(p)
		return nil
	}
	v.params = p
	v.targetParams = p
	v.density = p.Density
	v.grainMS = p.GrainMS
	v.position = p.Position
	v.spray = p.Spray
	v.pitch = p.Pitch
	v.spread = p.Spread
	v.gain = p.Gain
	v.smoothing = false
	v.updateEnvelopeRates(p)
	return nil
}

// SetParamsTarget updates target parameters with one-pole smoothing alpha.
func (v *Voice) SetParamsTarget(p Params, alpha float64) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if math.IsNaN(alpha) || math.IsInf(alpha, 0) || alpha <= 0 || alpha >= 1 {
		return v.SetParams(p)
	}
	v.params = p
	v.targetParams = p
	v.paramAlpha = alpha
	v.smoothing = true
	v.updateEnvelopeRates(p)
	return nil
}

func (v *Voice) updateEnvelopeRates(p Params) {
	v.attackStep = 1.0 / math.Max(1.0, p.Attack*v.sampleRate)
	v.decayCoeff = detmath.Exp(-4.605170186 / math.Max(1.0, p.Decay*v.sampleRate))
	v.releaseCoeff = detmath.Exp(-4.605170186 / math.Max(1.0, p.Release*v.sampleRate))
	v.sustainLevel = p.Sustain
}

// NoteOn triggers a MIDI note (0..127) with velocity (0..127).
func (v *Voice) NoteOn(note, velocity uint8, slide bool) error {
	if note > 127 {
		return Error("granular note out of range")
	}
	if velocity == 0 {
		v.NoteOff(note)
		return nil
	}
	vel := float32(velocity) / 127.0
	if vel < 0.05 {
		vel = 0.05
	}
	v.clock++

	if slide {
		best := -1
		var bestAge uint64
		for i := range v.voices {
			if v.voices[i].active && v.voices[i].held && v.voices[i].age >= bestAge {
				best = i
				bestAge = v.voices[i].age
			}
		}
		if best >= 0 {
			v.voices[best].note = note
			v.voices[best].velocity = vel
			v.voices[best].age = v.clock
			return nil
		}
	}

	idx := v.allocateVoice(note)
	nv := &v.voices[idx]
	// Retire grains owned by the stolen slot so no stale note bleeds.
	if nv.active {
		for g := range v.grains {
			if v.grains[g].active && v.grains[g].voiceIdx == idx {
				v.grains[g].active = false
			}
		}
		if v.studioActive() {
			v.retireStudioGrains(idx)
		}
	}
	v.studio.noteFirstGrain[idx] = false
	nv.active = true
	nv.held = true
	nv.note = note
	nv.velocity = vel
	nv.age = v.clock
	nv.stage = envAttack
	nv.env = 0
	nv.spawnPhase = 1.0 // Launch initial grain on first sample.
	nv.nextJitter = 1.0
	// Deterministic PRNG seed derived from voice index, note, and note clock.
	nv.rng = xorshift64(uint64(idx+1)*0x9e3779b97f4a7c15 ^ uint64(note+1)*0xbf58476d1ce4e5b9 ^ v.clock*0x94d049bb133111eb)
	return nil
}

// NoteOff releases all active voices playing note.
func (v *Voice) NoteOff(note uint8) {
	for i := range v.voices {
		if v.voices[i].active && v.voices[i].note == note && v.voices[i].held {
			v.voices[i].held = false
			v.voices[i].stage = envRelease
		}
	}
}

// AllNotesOff releases every held note.
func (v *Voice) AllNotesOff() {
	for i := range v.voices {
		if v.voices[i].active && v.voices[i].held {
			v.voices[i].held = false
			v.voices[i].stage = envRelease
		}
	}
}

func (v *Voice) allocateVoice(note uint8) int {
	for i := range v.voices {
		if !v.voices[i].active {
			return i
		}
	}
	for i := range v.voices {
		if v.voices[i].note == note {
			return i
		}
	}
	bestRel := -1
	bestEnv := 2.0
	for i := range v.voices {
		if !v.voices[i].held && v.voices[i].env < bestEnv {
			bestRel = i
			bestEnv = v.voices[i].env
		}
	}
	if bestRel >= 0 {
		return bestRel
	}
	oldest := 0
	for i := 1; i < len(v.voices); i++ {
		if v.voices[i].age < v.voices[oldest].age {
			oldest = i
		}
	}
	return oldest
}

// builtinReadInc returns the read increment, in source samples per output
// sample, that plays a built-in source at the pitch of note plus pitch
// semitones: noteHz / sourceHz * (sourceRefRate / sampleRate). The source's
// fundamental is sourceHz, so the increment does not assume any root note.
func builtinReadInc(note uint8, pitch, sampleRate float64) float64 {
	noteHz := a4Hz * detmath.Exp2((float64(int(note)-69)+pitch)/12.0)
	return noteHz / sourceHz * (sourceRefRate / sampleRate)
}

func (v *Voice) spawnGrain(voiceIdx int) {
	nv := &v.voices[voiceIdx]
	slot := -1
	for i := range v.grains {
		if !v.grains[i].active {
			slot = i
			break
		}
	}
	if slot < 0 {
		// Steal oldest grain.
		oldest := 0
		for i := 1; i < len(v.grains); i++ {
			if v.grains[i].age < v.grains[oldest].age {
				oldest = i
			}
		}
		slot = oldest
	}

	bufLen := sourceSamples
	external := len(v.extL) > 0
	if external {
		bufLen = len(v.extL)
	}

	posJitter := float64(float64(0.35*v.spray) * float64(randUnit(&nv.rng)))
	pos := float64(v.position) + posJitter
	pos -= math.Floor(pos)
	readPos := pos * float64(bufLen)

	var readInc float64
	if external {
		// External buffer: the note plays at its root note, and the buffer's own
		// rate is corrected for the output rate.
		semitones := float64(int(nv.note)-int(v.extRootNote)) + v.pitch
		readInc = (v.extRate / v.sampleRate) * detmath.Exp2(semitones/12.0)
	} else {
		readInc = builtinReadInc(nv.note, v.pitch, v.sampleRate)
	}

	grainSamples := math.Max(16.0, (v.grainMS*0.001)*v.sampleRate)
	winInc := 1.0 / grainSamples

	pan := 0.5 + float64(float64(0.5*v.spread)*float64(randUnit(&nv.rng)))
	if pan < 0 {
		pan = 0
	} else if pan > 1 {
		pan = 1
	}

	preset := v.targetParams.Source
	if preset >= SourceCount {
		preset = SourceShimmer
	}

	if v.studioActive() {
		pan = v.applyStudioPan(pan)
		v.maybeSpawnShimmerGrain(voiceIdx, pos, readInc, grainSamples, external, bufLen, preset)
	}

	v.grainClock++
	v.grains[slot] = grain{
		active:   true,
		voiceIdx: voiceIdx,
		source:   preset,
		age:      v.grainClock,
		readPos:  readPos,
		readInc:  readInc,
		winPhase: 0,
		winInc:   winInc,
		panL:     math.Sqrt(1.0 - pan),
		panR:     math.Sqrt(pan),
		amp:      float64(nv.velocity),
	}
}

// NextStereo renders one deterministic stereo frame.
func (v *Voice) NextStereo() (float32, float32) {
	if v.fault {
		return 0, 0
	}
	studioOn := v.studioActive()
	if studioOn {
		v.stepStudioSmoothers()
	}
	if v.smoothing {
		a := v.paramAlpha
		invA := 1.0 - a
		v.density = float64(invA*v.density) + float64(a*v.targetParams.Density)
		v.grainMS = float64(invA*v.grainMS) + float64(a*v.targetParams.GrainMS)
		v.position = float64(invA*v.position) + float64(a*v.targetParams.Position)
		v.spray = float64(invA*v.spray) + float64(a*v.targetParams.Spray)
		v.pitch = float64(invA*v.pitch) + float64(a*v.targetParams.Pitch)
		v.spread = float64(invA*v.spread) + float64(a*v.targetParams.Spread)
		v.gain = float64(invA*v.gain) + float64(a*v.targetParams.Gain)
		if math.Abs(v.density-v.targetParams.Density) < 1e-4 &&
			math.Abs(v.grainMS-v.targetParams.GrainMS) < 1e-3 &&
			math.Abs(v.position-v.targetParams.Position) < 1e-6 &&
			math.Abs(v.spray-v.targetParams.Spray) < 1e-6 &&
			math.Abs(v.pitch-v.targetParams.Pitch) < 1e-4 &&
			math.Abs(v.spread-v.targetParams.Spread) < 1e-6 &&
			math.Abs(v.gain-v.targetParams.Gain) < 1e-6 {
			v.density = v.targetParams.Density
			v.grainMS = v.targetParams.GrainMS
			v.position = v.targetParams.Position
			v.spray = v.targetParams.Spray
			v.pitch = v.targetParams.Pitch
			v.spread = v.targetParams.Spread
			v.gain = v.targetParams.Gain
			v.smoothing = false
		}
	}

	// Advance voice envelopes and spawn grains.
	baseSpawnInc := v.density / v.sampleRate
	for i := range v.voices {
		nv := &v.voices[i]
		if !nv.active {
			continue
		}
		switch nv.stage {
		case envAttack:
			nv.env += v.attackStep
			if nv.env >= 1.0 {
				nv.env = 1.0
				nv.stage = envDecay
			}
		case envDecay:
			nv.env = v.sustainLevel + float64((nv.env-v.sustainLevel)*v.decayCoeff)
			if nv.env <= v.sustainLevel+1e-6 {
				nv.env = v.sustainLevel
				nv.stage = envSustain
			}
		case envSustain:
			nv.env = v.sustainLevel
		case envRelease:
			nv.env *= v.releaseCoeff
			if nv.env < 1e-6 {
				nv.env = 0
				nv.active = false
				nv.stage = envIdle
				continue
			}
		default:
			nv.active = false
			continue
		}

		nv.spawnPhase += float64(baseSpawnInc * nv.nextJitter)
		if nv.spawnPhase >= 1.0 {
			nv.spawnPhase -= 1.0
			if nv.spawnPhase >= 1.0 {
				nv.spawnPhase = 0
			}
			v.spawnGrain(i)
			jitter := 1.0 + float64(float64(0.35*v.spray)*float64(randUnit(&nv.rng)))
			if jitter < 0.25 {
				jitter = 0.25
			}
			nv.nextJitter = 1.0 / jitter
		}
	}

	legacyPreset := v.targetParams.Source
	if legacyPreset >= SourceCount {
		legacyPreset = SourceShimmer
	}
	useExt := len(v.extL) > 0
	bufLen := sourceSamples
	if useExt {
		bufLen = len(v.extL)
	}

	var outL, outR float64
	for i := range v.grains {
		g := &v.grains[i]
		if !g.active {
			continue
		}
		if g.winPhase >= 1.0 {
			g.active = false
			continue
		}
		// Hann window lookup with linear interpolation.
		wPos := float64(g.winPhase * float64(hannSize))
		wIdx := int(wPos)
		if wIdx >= hannSize {
			wIdx = hannSize - 1
		}
		wFrac := float32(float64(wPos) - float64(wIdx))
		wInv := float32(1.0 - wFrac)
		win := float64(float32(v.bank.hann[wIdx]*wInv) + float32(v.bank.hann[wIdx+1]*wFrac))

		// Source buffer read with linear interpolation.
		rPos := g.readPos
		if rPos >= float64(bufLen) {
			rPos = math.Mod(rPos, float64(bufLen))
		}
		idx0 := int(rPos)
		if idx0 >= bufLen {
			idx0 = 0
		}
		idx1 := idx0 + 1
		if idx1 >= bufLen {
			idx1 = 0
		}
		rFrac := float32(rPos - float64(idx0))
		rInv := float32(1.0 - rFrac)

		var sL, sR float64
		if useExt {
			sL = float64(float32(v.extL[idx0]*rInv) + float32(v.extL[idx1]*rFrac))
			sR = float64(float32(v.extR[idx0]*rInv) + float32(v.extR[idx1]*rFrac))
		} else {
			srcPreset := legacyPreset
			if studioOn {
				srcPreset = g.source
			}
			src := &v.bank.sources[srcPreset]
			s := float64(float32(src[idx0]*rInv) + float32(src[idx1]*rFrac))
			sL, sR = s, s
		}

		envAmp := float64(win*g.amp) * v.voices[g.voiceIdx].env
		outL += float64(float64(sL*envAmp) * g.panL)
		outR += float64(float64(sR*envAmp) * g.panR)

		g.readPos += g.readInc
		if g.readPos >= float64(bufLen) {
			g.readPos -= float64(bufLen)
		}
		g.winPhase += g.winInc
		if g.winPhase >= 1.0 {
			g.active = false
		}
	}

	if studioOn {
		outL, outR = v.mixStudioShimmer(outL, outR, useExt, bufLen)
	}

	// Normalize by expected overlap factor sqrt(max(1, density * grainSec)).
	overlap := v.density * (v.grainMS * 0.001)
	if overlap < 1.0 {
		overlap = 1.0
	}
	norm := 0.7 / math.Sqrt(overlap)
	scale := float64(norm * v.gain)
	outL *= scale
	outR *= scale

	if studioOn {
		outL, outR = v.processStudioPost(outL, outR)
	}

	if math.IsNaN(outL) || math.IsInf(outL, 0) || math.IsNaN(outR) || math.IsInf(outR, 0) {
		v.fault = true
		return 0, 0
	}

	v.flushCount++
	if v.flushCount >= subnormal.SweepFrames {
		v.flushCount = 0
		for i := range v.voices {
			v.voices[i].env = subnormal.Flush64(v.voices[i].env)
		}
		if studioOn {
			v.flushStudioSubnormals()
		}
	}

	return subnormal.Flush(float32(outL)), subnormal.Flush(float32(outR))
}
