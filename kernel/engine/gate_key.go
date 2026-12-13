//go:build !tinygo

package engine

import "slices"

// A gate keyed from another track reads that track before its alignment
// delay, so it sees the key as early as a self-keyed gate sees its own input.
// The gate delays its audio by keyExtra frames more than its lookahead when
// the key track has more insert latency than the gate's own chain has before
// the gate, and delays the key by the rest (Gate.SetKeyDelay). Both are
// computed from the config alone, so the track latency stays a pure function
// of the config (trackInsertLatency).

// gateKeyed reports whether stage is a gate keyed from another track.
func gateKeyed(stage TrackEffectConfig) bool {
	return stage.Kind == TrackEffectGate && stage.Gate != nil && stage.SidechainTrack > 0
}

// prefixLatency is the delay of the stages before index j of a chain.
func prefixLatency(chain []TrackEffectConfig, j, rate int, track *TrackConfig) int {
	prefix := TrackConfig{InsertChain: chain[:j]}
	if track != nil {
		prefix.InsertDrive = track.InsertDrive
	}
	return trackInsertLatency(&prefix, rate)
}

// prepareKeyedGates sets keyExtra on every gate keyed from another track. It
// copies the chains it changes, so the caller's config is left alone.
func prepareKeyedGates(cfg *Config) {
	found := false
	for i := 0; i < cfg.Tracks && !found; i++ {
		found = slices.ContainsFunc(cfg.Track[i].InsertChain, gateKeyed)
	}
	for i := 0; i < len(cfg.GroupBuses) && !found; i++ {
		found = slices.ContainsFunc(cfg.GroupBuses[i].InsertChain, gateKeyed)
	}
	if !found {
		return
	}
	for i := 0; i < cfg.Tracks; i++ {
		cfg.Track[i].InsertChain = slices.Clone(cfg.Track[i].InsertChain)
	}
	cfg.GroupBuses = slices.Clone(cfg.GroupBuses)
	for i := range cfg.GroupBuses {
		cfg.GroupBuses[i].InsertChain = slices.Clone(cfg.GroupBuses[i].InsertChain)
	}
	rate := cfg.SampleRate
	// A key track can itself hold a keyed gate, so repeat until stable. A
	// cycle is refused later; the cap only keeps this loop finite.
	for pass := 0; pass < MaxTracks+1; pass++ {
		changed := false
		set := func(chain []TrackEffectConfig, track *TrackConfig) {
			for j := range chain {
				if !gateKeyed(chain[j]) || chain[j].SidechainTrack > cfg.Tracks {
					continue
				}
				lk := trackInsertLatency(&cfg.Track[chain[j].SidechainTrack-1], rate)
				extra := max(0, lk-prefixLatency(chain, j, rate, track))
				if chain[j].keyExtra != extra {
					chain[j].keyExtra = extra
					changed = true
				}
			}
		}
		for i := 0; i < cfg.Tracks; i++ {
			set(cfg.Track[i].InsertChain, &cfg.Track[i])
		}
		for i := range cfg.GroupBuses {
			set(cfg.GroupBuses[i].InsertChain, nil)
		}
		if !changed {
			return
		}
	}
}

// cfgHasKeyedBusGate reports whether a group bus holds a keyed gate.
func cfgHasKeyedBusGate(cfg *Config) bool {
	for i := range cfg.GroupBuses {
		if slices.ContainsFunc(cfg.GroupBuses[i].InsertChain, gateKeyed) {
			return true
		}
	}
	return false
}

// wireKeyedGates gives each keyed gate its key reader and key delay.
func (e *Engine) wireKeyedGates(cfg *Config) {
	rate := cfg.SampleRate
	found := false
	maxLatency := 0
	for i := 0; i < cfg.Tracks; i++ {
		maxLatency = max(maxLatency, trackInsertLatency(&cfg.Track[i], rate)+e.trackMaxGroupBusLatency(i, cfg.Track[i].GroupBus))
	}
	maxLatency = max(maxLatency, e.maxGroupBusLatency())
	wire := func(chain *trackEffectChain, specs []TrackEffectConfig, track *TrackConfig, base int) {
		if chain == nil {
			return
		}
		for j, spec := range specs {
			if !gateKeyed(spec) || spec.SidechainTrack > cfg.Tracks || j >= chain.count || chain.stages[j].gate == nil {
				continue
			}
			lk := trackInsertLatency(&cfg.Track[spec.SidechainTrack-1], rate)
			delay := base + prefixLatency(specs, j, rate, track) + spec.keyExtra - lk
			s := &chain.stages[j]
			s.gate.SetKeyDelay(delay)
			s.keyTap = e.keyTapAt
			found = true
		}
	}
	for i := 0; i < cfg.Tracks; i++ {
		wire(e.voices[i].chain, cfg.Track[i].InsertChain, &cfg.Track[i], 0)
	}
	for i := range e.groupBuses {
		// The tracks of a bus reach it delayed by the longest latency less the
		// bus's own total, so the key waits that long too.
		wire(e.groupBuses[i].chain, cfg.GroupBuses[i].InsertChain, nil, maxLatency-e.groupBuses[i].totalLatency)
	}
	if found && e.keyTap == nil {
		e.keyTap = make([]Stereo, cfg.Tracks)
	}
}
