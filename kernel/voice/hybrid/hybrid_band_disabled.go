//go:build tinygo && !band

package hybrid

import "m31labs.dev/cicada/kernel/voice/sample"

// The tinygo core build has no recorded-attack layer: AttackLayer keeps the
// band build's surface and counters, but every trigger falls back to the
// modeled voice at zero overhead and MixFrame is a passthrough.

// Error is a hybrid configuration error.
type Error string

func (e Error) Error() string { return string(e) }

// Config mirrors the band build's configuration. See hybrid_band_enabled.go.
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

// AttackLayer is the zero-overhead stub for the tinygo core build. The
// attacks argument of NewAttackLayer is accepted and ignored.
type AttackLayer struct {
	sampleRate    int
	config        Config
	inHandoff     bool
	elapsedFrames int
	handoffFrames int
	rho           float64
	stats         Stats
}

// NewAttackLayer mirrors the band build's constructor and validation.
func NewAttackLayer(sampleRate int, attacks *sample.Instrument, cfg Config) (*AttackLayer, error) {
	_ = attacks
	if sampleRate <= 0 {
		return nil, Error("hybrid attack layer sample rate must be positive")
	}
	cfg = normalizeConfig(cfg)
	return &AttackLayer{sampleRate: sampleRate, config: cfg, rho: float64(cfg.CorrelationRho)}, nil
}

// Trigger always falls back to the modeled voice in this build, except
// that a skipped slur is still counted as a slur.
func (l *AttackLayer) Trigger(note, velocity uint8, isSlur bool, pan float32) (usedAttack bool, suppressSyntheticChiff bool) {
	if l == nil {
		return false, false
	}
	if isSlur && l.config.SlurSkipAttack {
		l.stats.SlursSkipped++
		return false, false
	}
	l.stats.AttackFallbacks++
	return false, false
}

// MixFrame returns the modeled frame unchanged.
func (l *AttackLayer) MixFrame(modelL, modelR float32) (float32, float32) {
	return modelL, modelR
}

// MixBlock copies the modeled block to the outputs over the shortest slice.
func (l *AttackLayer) MixBlock(modelL, modelR, outL, outR []float32) {
	n := min(len(modelL), len(modelR), len(outL), len(outR))
	copy(outL[:n], modelL[:n])
	copy(outR[:n], modelR[:n])
}

// NoteOff is a no-op apart from clearing the (never active) handoff state.
func (l *AttackLayer) NoteOff() {
	if l == nil {
		return
	}
	l.inHandoff = false
	l.elapsedFrames = 0
	l.handoffFrames = 0
}

// Reset clears state and counters, mirroring the band build.
func (l *AttackLayer) Reset() {
	if l == nil {
		return
	}
	l.NoteOff()
	l.stats = Stats{}
}

// Stats returns the counters accumulated since construction or Reset.
func (l *AttackLayer) Stats() Stats {
	if l == nil {
		return Stats{}
	}
	return l.stats
}
