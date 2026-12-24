//go:build !tinygo || band

// Package hybrid implements the Tier 2-E AttackLayer: a recorded attack
// (a sample.Instrument) is equal-power crossfaded into a modeled voice over
// a short handoff, so the modeled voice can suppress its synthetic chiff
// once a real recorded attack has been triggered. The crossfade uses a
// correlation-compensated norm so partially correlated attack/model signals
// neither dip nor bump excessively. All runtime paths are allocation-free
// and use only detmath for transcendental math, keeping renders bit-stable
// across architectures.
package hybrid

import (
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/voice/sample"
)

const hybridPi = 3.14159265358979323846

// Error is a hybrid configuration error.
type Error string

func (e Error) Error() string { return string(e) }

// Config tunes the attack handoff. Zero or negative HandoffMS selects
// 45 ms (clamped to [30, 90] when positive), zero or negative
// LowBassHandoffMS selects 75 ms (clamped to [45, 90] when positive, used
// for MIDI notes <= 45), and zero or negative (or NaN) CorrelationRho
// selects 0.25 (clamped to at most 0.99 when positive). SlurSkipAttack is
// kept exactly as set.
type Config struct {
	HandoffMS        float32
	LowBassHandoffMS float32
	CorrelationRho   float32
	SlurSkipAttack   bool
}

// Stats counts attack-layer outcomes since construction or the last Reset.
type Stats struct {
	AttackHits      uint64
	AttackFallbacks uint64
	SlursSkipped    uint64
}

func normalizeConfig(cfg Config) Config {
	if cfg.HandoffMS != cfg.HandoffMS || cfg.HandoffMS <= 0 {
		cfg.HandoffMS = 45
	} else if cfg.HandoffMS < 30 {
		cfg.HandoffMS = 30
	} else if cfg.HandoffMS > 90 {
		cfg.HandoffMS = 90
	}
	if cfg.LowBassHandoffMS != cfg.LowBassHandoffMS || cfg.LowBassHandoffMS <= 0 {
		cfg.LowBassHandoffMS = 75
	} else if cfg.LowBassHandoffMS < 45 {
		cfg.LowBassHandoffMS = 45
	} else if cfg.LowBassHandoffMS > 90 {
		cfg.LowBassHandoffMS = 90
	}
	if cfg.CorrelationRho != cfg.CorrelationRho || cfg.CorrelationRho <= 0 {
		cfg.CorrelationRho = 0.25
	} else if cfg.CorrelationRho > 0.99 {
		cfg.CorrelationRho = 0.99
	}
	return cfg
}

// AttackLayer owns an optional recorded-attack instrument and crossfades it
// into the modeled signal supplied frame by frame. One audio owner must
// call its methods.
type AttackLayer struct {
	attacks       *sample.Instrument
	sampleRate    int
	config        Config
	inHandoff     bool
	attackHandle  sample.Handle
	hasAttack     bool
	elapsedFrames int
	handoffFrames int
	rho           float64
	stats         Stats
}

// NewAttackLayer creates an AttackLayer for sampleRate (which must be
// positive). attacks may be nil, in which case every trigger falls back to
// the modeled voice. cfg is normalized as documented on Config.
func NewAttackLayer(sampleRate int, attacks *sample.Instrument, cfg Config) (*AttackLayer, error) {
	if sampleRate <= 0 {
		return nil, Error("hybrid attack layer sample rate must be positive")
	}
	cfg = normalizeConfig(cfg)
	return &AttackLayer{
		attacks:    attacks,
		sampleRate: sampleRate,
		config:     cfg,
		rho:        float64(cfg.CorrelationRho),
	}, nil
}

// handoffMSForNote returns the handoff length for note: LowBassHandoffMS
// for MIDI <= 45, HandoffMS for MIDI >= 57, and a smooth linear
// interpolation between them in between.
func handoffMSForNote(note uint8, cfg Config) float64 {
	if note <= 45 {
		return float64(cfg.LowBassHandoffMS)
	}
	if note >= 57 {
		return float64(cfg.HandoffMS)
	}
	factor := float64(57-int(note)) / 12
	return float64(cfg.HandoffMS) + float64(factor*(float64(cfg.LowBassHandoffMS)-float64(cfg.HandoffMS)))
}

// Trigger starts a recorded attack for note/velocity when one is mapped.
// pan is in [-1, 1] (out-of-range and NaN values are clamped to the nearest
// endpoint / centre) and uses the mono-safe law gainL=min(1,1-pan),
// gainR=min(1,1+pan) also used by the drum sampler, so centre stays unity
// in both channels.
//
// On a slur with SlurSkipAttack set, or when no attack zone maps the note
// (nil instrument included), it records the corresponding counter and
// returns (false, false): the modeled voice plays alone and keeps its
// synthetic chiff. On a successful attack it returns (true, true): the
// modeled voice should suppress its synthetic chiff.
func (l *AttackLayer) Trigger(note, velocity uint8, isSlur bool, pan float32) (usedAttack bool, suppressSyntheticChiff bool) {
	if l == nil {
		return false, false
	}
	if isSlur && l.config.SlurSkipAttack {
		l.stats.SlursSkipped++
		return false, false
	}
	if l.attacks == nil || note > 127 || velocity == 0 || !l.attacks.HasAttackZone(note, velocity) {
		l.stats.AttackFallbacks++
		return false, false
	}
	p := float64(pan)
	if p != p {
		p = 0
	}
	if p < -1 {
		p = -1
	} else if p > 1 {
		p = 1
	}
	gainL := min(1, 1-p)
	gainR := min(1, 1+p)
	// Stop any attack still sounding from a previous trigger so its voice
	// cannot linger under the new one.
	if l.hasAttack {
		l.attacks.NoteOff(l.attackHandle)
		l.hasAttack = false
		l.attackHandle = sample.Handle{}
	}
	handle, err := l.attacks.NoteOnMix(note, velocity, gainL, gainR)
	if err != nil {
		l.stats.AttackFallbacks++
		l.inHandoff = false
		l.elapsedFrames = 0
		l.handoffFrames = 0
		return false, false
	}
	l.attackHandle = handle
	l.hasAttack = handle.ID != 0
	l.rho = float64(l.config.CorrelationRho)
	frames := int(handoffMSForNote(note, l.config)*float64(l.sampleRate)/1000 + 0.5)
	if frames < 1 {
		frames = 1
	}
	l.handoffFrames = frames
	l.elapsedFrames = 0
	l.inHandoff = true
	l.stats.AttackHits++
	return true, true
}

// finishHandoff ends the crossfade without a click: at t=1 the attack
// weight is already zero, so stopping the attack voice is inaudible.
func (l *AttackLayer) finishHandoff() {
	if l.hasAttack {
		if l.attacks != nil {
			l.attacks.NoteOff(l.attackHandle)
		}
		l.hasAttack = false
		l.attackHandle = sample.Handle{}
	}
	l.inHandoff = false
}

// MixFrame blends one modeled stereo frame with the recorded attack while
// a handoff is in progress, and returns the modeled frame unchanged
// otherwise. The blend is a correlation-compensated equal-power crossfade;
// once the handoff completes the modeled frame is returned directly.
func (l *AttackLayer) MixFrame(modelL, modelR float32) (float32, float32) {
	if l == nil || !l.inHandoff || l.attacks == nil {
		return modelL, modelR
	}
	if l.handoffFrames <= 0 {
		l.finishHandoff()
		return modelL, modelR
	}
	atkL, atkR := l.attacks.NextStereo()
	l.elapsedFrames++
	if l.elapsedFrames >= l.handoffFrames {
		l.finishHandoff()
		return modelL, modelR
	}
	t := float64(l.elapsedFrames) / float64(l.handoffFrames)
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	a := detmath.Cos(0.5 * hybridPi * t)
	b := detmath.Sin(0.5 * hybridPi * t)
	corrNorm := 1.0 / detmath.Pow(1.0+float64(2.0*l.rho*a*b), 0.5)
	return float32(float64(a*corrNorm*float64(atkL)) + float64(b*corrNorm*float64(modelL))),
		float32(float64(a*corrNorm*float64(atkR)) + float64(b*corrNorm*float64(modelR)))
}

// MixBlock is MixFrame over blocks. It processes the shortest of the four
// slices, so mismatched lengths never panic and trailing modeled samples
// beyond the shortest output are left unprocessed.
func (l *AttackLayer) MixBlock(modelL, modelR, outL, outR []float32) {
	n := min(len(modelL), len(modelR), len(outL), len(outR))
	for i := 0; i < n; i++ {
		outL[i], outR[i] = l.MixFrame(modelL[i], modelR[i])
	}
}

// NoteOff stops the recorded attack (if any) and cancels any handoff in
// progress; the modeled voice is unaffected.
func (l *AttackLayer) NoteOff() {
	if l == nil {
		return
	}
	if l.hasAttack && l.attacks != nil {
		l.attacks.NoteOff(l.attackHandle)
	}
	l.hasAttack = false
	l.attackHandle = sample.Handle{}
	l.inHandoff = false
	l.elapsedFrames = 0
	l.handoffFrames = 0
}

// Reset stops the attack, resets the owned instrument, cancels any
// handoff, and clears the counters, returning the layer to its freshly
// constructed state.
func (l *AttackLayer) Reset() {
	if l == nil {
		return
	}
	l.NoteOff()
	if l.attacks != nil {
		l.attacks.Reset()
	}
	l.stats = Stats{}
}

// Stats returns the counters accumulated since construction or Reset.
func (l *AttackLayer) Stats() Stats {
	if l == nil {
		return Stats{}
	}
	return l.stats
}
