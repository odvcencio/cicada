package sample

import (
	"math"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/expression"
)

// Envelope times are milliseconds; Sustain is linear amplitude. Zero times
// are allowed, but the instrument always uses a 2 ms onset/steal ramp.
type Envelope struct {
	Attack, Decay, Sustain, Release float64
}

// Zone is one recorded take. Layer is its velocity centre (1..127). Regions
// in a round-robin group share Group, Layer, key/velocity ranges and Count;
// Position is zero based. Release zones play on dampening, after pedal-up.
type Zone struct {
	ChokeGroup uint8
	OneShot    bool
	// ChokeSustain lets a cymbal join a choke group without damping older hits.
	// A dedicated zone in the same group with ChokeSustain false damps them.
	ChokeSustain                               bool
	Articulation                               expression.Articulation
	Region                                     Region
	KeyLow, KeyHigh, VelocityLow, VelocityHigh uint8
	Layer                                      uint8
	Group                                      uint8
	Position, Count                            uint8
	Release                                    bool
	Gain, TuneCents                            float64
	// Priority ranks steal preference: lower values are stolen first.
	// Zero is the default priority of ordinary voices.
	Priority uint8
	// Protected voices are stolen only when every candidate is protected
	// (chimes and ringing low-bass tails set this to survive saturation).
	Protected bool
}

type Humanize struct {
	DelayMS, Velocity, Cents float64
	Seed                     uint64 `json:"Seed,string"`
}

type InstrumentConfig struct {
	Voices      int
	Amp, Filter Envelope
	// Cutoff is the lowest filter frequency. FilterDepth adds Hz at envelope 1.
	// A zero Cutoff bypasses the filter entirely.
	Cutoff, FilterDepth, Gain, TuneCents float64
	Humanize                             Humanize
	// Band phrase/choke defaults (band builds only; see BandConfig).
	// Zero selects the band defaults. SetBandConfig overrides these.
	JoinMS, BreathGapMS, ChokeDampMS float64
	ReleaseOnChoke                   bool
	// FilterTaps selects the resampler filter family: 0 (the default) is the
	// full family of 96 to 768 taps, 48 and 32 are the short families for
	// band instruments (see FilterTaps48). A short family refuses a note
	// whose playback ratio exceeds 2.
	FilterTaps int `json:",omitempty"`
	// RecordedDynamics explicitly selects the recorded-dynamics velocity
	// law (see RecordedDynamics). Nil keeps the legacy inference from zone
	// gains as the fallback.
	RecordedDynamics *bool `json:",omitempty"`
}

func DefaultInstrumentConfig() InstrumentConfig {
	return InstrumentConfig{Voices: 16, Amp: Envelope{Attack: 2, Sustain: 1, Release: 180}, Filter: Envelope{Sustain: 1}, Gain: 1}
}

type envState struct {
	level, start float64
	age, stage   int
}

func (e *envState) next(p Envelope, rate int, off bool) float64 {
	if off && e.stage != 3 {
		e.stage, e.age, e.start = 3, 0, e.level
	}
	switch e.stage {
	case 0:
		n := max(1, int(max(2, p.Attack)*float64(rate)/1000))
		e.age++
		e.level = float64(e.age) / float64(n)
		if e.age >= n {
			e.level = 1
			e.stage, e.age = 1, 0
		}
	case 1:
		n := max(1, int(p.Decay*float64(rate)/1000))
		e.age++
		e.level = 1 + (p.Sustain-1)*float64(e.age)/float64(n)
		if e.age >= n {
			e.level = p.Sustain
			e.stage, e.age = 2, 0
		}
	case 2:
		e.level = p.Sustain
	case 3:
		n := max(1, int(p.Release*float64(rate)/1000))
		e.age++
		e.level = e.start * max(0, 1-float64(e.age)/float64(n))
	}
	return e.level
}

type instrumentVoice struct {
	cycle                                 uint64
	releaseAge                            int
	choked                                bool
	attack                                [2]Voice
	release                               [2]Voice
	zones                                 [2]int
	id                                    uint64
	note, velocity                        uint8
	tuneCents                             float64
	gain                                  [2]float64
	releaseGain                           [2]float64
	amp, filter                           envState
	attackMS, releaseMS                   float64
	active, off, deferred, releaseStarted bool
	morphOn, needsBandMix                 bool
	delay, age                            int
	cutoffLow, cutoffHigh                 float64
	filterL, filterR                      float64
	lastL, lastR, tailL, tailR            float32
	tail                                  int
	// mixL and mixR scale the voice's output. NoteOn sets both to one.
	mixL, mixR float64
}

// Instrument owns bounded two-layer note slots and two release layers per
// slot. Construction prepares immutable zones; callbacks never load assets.
type Instrument struct {
	zones  []Zone
	voices []instrumentVoice
	config InstrumentConfig
	rate   int
	serial uint64
	random uint64
	rr     [256]uint64
	pedal  bool
	// recorded is true when the pack's recordings carry its dynamics (see
	// RecordedDynamics), so velocity does not scale them again between
	// recorded layers (see velocityScale).
	recorded bool
	// band holds band/modular state; nil in the tinygo core build. Its type
	// and logic live in instrument_band_enabled.go (empty in the core).
	band *bandState
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }
func validEnvelope(p Envelope) bool {
	return finite(p.Attack) && finite(p.Decay) && finite(p.Sustain) && finite(p.Release) && p.Attack >= 0 && p.Attack <= 30000 && p.Decay >= 0 && p.Decay <= 30000 && p.Release >= 0 && p.Release <= 30000 && p.Sustain >= 0 && p.Sustain <= 1
}

func NewInstrument(rate int, zones []Zone, config InstrumentConfig) (*Instrument, error) {
	if err := validateRate(rate); err != nil {
		return nil, err
	}
	h := config.Humanize
	if len(zones) == 0 || len(zones) > 4096 || config.Voices < 1 || config.Voices > MaxVoices || !ValidFilterTaps(config.FilterTaps) || !validEnvelope(config.Amp) || !validEnvelope(config.Filter) || !finite(config.Gain) || config.Gain < 0 || config.Gain > 16 || !finite(config.TuneCents) || math.Abs(config.TuneCents) > 1200 || !finite(config.Cutoff) || config.Cutoff < 0 || config.Cutoff > float64(rate)/2 || !finite(config.FilterDepth) || config.FilterDepth < 0 || config.FilterDepth > float64(rate)/2 || !finite(h.DelayMS) || h.DelayMS < 0 || h.DelayMS > 100 || !finite(h.Velocity) || h.Velocity < 0 || h.Velocity > 32 || !finite(h.Cents) || h.Cents < 0 || h.Cents > 100 {
		return nil, validationError("invalid sample instrument configuration")
	}
	recorded := RecordedDynamics(zones)
	if sampleBandEnabled && config.RecordedDynamics != nil {
		recorded = *config.RecordedDynamics
	}
	p := &Instrument{rate: rate, config: config, zones: append([]Zone(nil), zones...), voices: make([]instrumentVoice, config.Voices), random: h.Seed, recorded: recorded}
	for i, z := range p.zones {
		if kernel.RecordedArticulations && z.Articulation != expression.Sustain && !z.Articulation.Recorded() {
			return nil, validationError("invalid recorded sample technique")
		}
		if err := z.Region.Validate(); err != nil {
			return nil, err
		}
		if z.KeyLow > z.KeyHigh || z.KeyHigh > 127 || z.VelocityLow < 1 || z.VelocityLow > z.VelocityHigh || z.VelocityHigh > 127 || z.Layer < z.VelocityLow || z.Layer > z.VelocityHigh || z.Count < 1 || z.Count > 32 || z.Position >= z.Count || !finite(z.Gain) || z.Gain < 0 || z.Gain > 16 || !finite(z.TuneCents) || math.Abs(z.TuneCents) > 1200 || z.Release && z.Region.Loop {
			return nil, validationError("invalid sample instrument zone")
		}
		// Check complete cycles and identical mapping for every layer. Ambiguous
		// overlapping groups are rejected rather than depending on input order.
		seen := uint32(0)
		for _, o := range p.zones {
			// Counters are indexed by group, so separate techniques cannot
			// share one even when the layers have different centres.
			if kernel.RecordedArticulations && o.Group == z.Group && o.Articulation != z.Articulation {
				return nil, validationError("recorded techniques need separate round robin groups")
			}
			if z.Release != o.Release || z.Group != o.Group || z.Layer != o.Layer {
				continue
			}
			if o.KeyLow != z.KeyLow || o.KeyHigh != z.KeyHigh || o.VelocityLow != z.VelocityLow || o.VelocityHigh != z.VelocityHigh || o.Count != z.Count || o.ChokeGroup != z.ChokeGroup || o.OneShot != z.OneShot || o.ChokeSustain != z.ChokeSustain || seen&(1<<o.Position) != 0 {
				return nil, validationError("inconsistent or duplicate round robin zone")
			}
			seen |= 1 << o.Position
		}
		if seen != uint32((uint64(1)<<z.Count)-1) {
			return nil, validationError("incomplete sample round robin cycle")
		}
		for j := 0; j < i; j++ {
			o := p.zones[j]
			if kernel.RecordedArticulations && o.Articulation != z.Articulation {
				continue
			}
			if o.Release == z.Release && o.Group != z.Group && max(o.KeyLow, z.KeyLow) <= min(o.KeyHigh, z.KeyHigh) && max(o.VelocityLow, z.VelocityLow) <= min(o.VelocityHigh, z.VelocityHigh) {
				return nil, validationError("overlapping sample groups")
			}
		}
		// Admit the whole key zone plus maximum humanization before publication.
		var v Voice
		v.configure(rate, z.Region)
		v.taps = config.FilterTaps
		for _, key := range []uint8{z.KeyLow, z.KeyHigh} {
			for _, sign := range []float64{-1, 1} {
				v.params.FineTuneCents = float64(config.TuneCents+z.TuneCents) + float64(sign*h.Cents)
				if _, err := v.playbackRatio(key); err != nil {
					return nil, err
				}
			}
		}
	}
	if !sampleShortFilters || config.FilterTaps == FilterTapsFull {
		prepareBanks()
	} else {
		prepareFamily(config.FilterTaps)
	}
	if sampleBandEnabled {
		if err := p.bandInit(); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (p *Instrument) jitter() float64 {
	p.random += 0x9e3779b97f4a7c15
	x := p.random
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	x ^= x >> 31
	return float64(float64(float64(x>>11)/float64(uint64(1)<<53))*2) - 1
}

// RecordedDynamics reports whether a pack's recordings carry its dynamics:
// every zone that sounds shares one gain, within one part in a million. Such
// a pack plays each recorded layer at its recorded level (velocityScale). A
// pack whose zones carry differing gains has shaped its velocity response
// against the velocity/127 multiplier and keeps it. Zero-gain zones are choke
// commands and make no sound, so they do not count.
func RecordedDynamics(zones []Zone) bool {
	common := 0.0
	for _, z := range zones {
		switch {
		case z.Gain == 0:
		case common == 0:
			common = z.Gain
		case math.Abs(z.Gain-common) > common*1e-6:
			return false
		}
	}
	return true
}

// selectZones selects the neighbouring velocity centres, then the recorded
// take in each centre. Linear amplitude weights preserve correlated layers.
// The level of each selected take is weight * gain * scale[0] / scale[1];
// velocityScale explains the scale.
//
// A pack with recorded dynamics counts the layers of the note, not of the
// velocity: it blends the neighbouring centres of every layer that plays the
// note, whatever its velocity range or group, so the level stays continuous
// where ranges split. Other packs choose among the zones whose range holds
// the velocity.
func (p *Instrument) selectZones(note, velocity uint8, release bool, cycle uint64, technique expression.Articulation) ([2]int, [2]float64, [2]float64, bool) {
	indices := [2]int{-1, -1}
	weights := [2]float64{1, 0}
	low, high := -1, -1
	softest, loudest := uint8(0), uint8(0)
	for i, z := range p.zones {
		if kernel.RecordedArticulations && z.Articulation != technique {
			continue
		}
		if z.Release != release || note < z.KeyLow || note > z.KeyHigh || z.Position != uint8(cycle%uint64(z.Count)) {
			continue
		}
		if !p.recorded && (velocity < z.VelocityLow || velocity > z.VelocityHigh) {
			continue
		}
		if softest == 0 || z.Layer < softest {
			softest = z.Layer
		}
		loudest = max(loudest, z.Layer)
		if z.Layer <= velocity && (low < 0 || z.Layer > p.zones[low].Layer) {
			low = i
		}
		if z.Layer >= velocity && (high < 0 || z.Layer < p.zones[high].Layer) {
			high = i
		}
	}
	if low < 0 {
		low = high
	}
	if high < 0 {
		high = low
	}
	if low < 0 {
		return indices, weights, [2]float64{}, false
	}
	indices[0] = low
	if low != high {
		indices[1] = high
		weights[1] = float64(int(velocity)-int(p.zones[low].Layer)) / float64(int(p.zones[high].Layer)-int(p.zones[low].Layer))
		weights[0] = 1 - weights[1]
	}
	// A release follows its note's attack law: the recorded law when the
	// attack has two or more layers, velocity/127 when it has one.
	layered := softest != loudest
	if release {
		layered = p.attackLayered(note, technique)
	}
	return indices, weights, p.velocityScale(velocity, softest, layered), true
}

// attackLayered reports whether the attack zones that play note sit at two
// or more velocity centres. A pack with recorded dynamics counts the layers of
// the note, whatever their velocity ranges.
func (p *Instrument) attackLayered(note uint8, technique expression.Articulation) bool {
	first, found := uint8(0), false
	for _, z := range p.zones {
		if kernel.RecordedArticulations && z.Articulation != technique {
			continue
		}
		if z.Release || note < z.KeyLow || note > z.KeyHigh {
			continue
		}
		if !found {
			first, found = z.Layer, true
		} else if z.Layer != first {
			return true
		}
	}
	return false
}

// velocityScale is the level that velocity adds to the selected takes, as a
// numerator and a denominator, so that the old rule keeps its exact arithmetic.
//
// When the pack's recordings carry its dynamics and the note has two or more
// recorded layers, the layers set the level: each take plays at its recorded
// level at its centre velocity, the crossfade between two centres moves the
// level from one recording to the next, and the loudest take plays at its
// recorded level above its centre. Below the softest centre velocity scales
// the softest take in proportion to velocity/centre, so the level is
// continuous at that centre. A release takes its note's attack law: when the
// attack has two or more layers, a release with one recorded layer plays at
// min(1, velocity/centre), so it keeps its balance with an attack that plays
// at its recorded level.
//
// Otherwise the level is velocity/127: an attack with one recorded layer has
// no other dynamics (and its release follows it), and a pack whose zone gains
// differ has shaped its own velocity response against this multiplier
// (cicada-keys-pack, for example, sets each zone's gain to 127/centre).
// layered reports whether the note's attack has two or more layers.
func (p *Instrument) velocityScale(velocity, softest uint8, layered bool) [2]float64 {
	if !p.recorded || !layered {
		return [2]float64{float64(velocity), 127}
	}
	if velocity < softest {
		return [2]float64{float64(velocity), float64(softest)}
	}
	return [2]float64{1, 1}
}

// HasAttackZone reports whether an attack zone maps the note at its velocity.
// It reads only the immutable zone map and can be used to admit live input.
func (p *Instrument) HasAttackZone(note, velocity uint8) bool {
	return p.HasArticulatedZone(note, velocity, expression.Sustain)
}

// HasArticulatedZone also accepts legato and staccato on ordinary packs.
func (p *Instrument) HasArticulatedZone(note, velocity uint8, a expression.Articulation) bool {
	return a.ValidPerformance() && AttackGroup(p.zones, note, velocity, a.Attack()) >= 0
}

// AttackGroup is shared by score admission, live input and voice selection.
func AttackGroup(zones []Zone, note, velocity uint8, technique expression.Articulation) int {
	for _, z := range zones {
		if kernel.RecordedArticulations && z.Articulation != technique {
			continue
		}
		if !z.Release && note >= z.KeyLow && note <= z.KeyHigh && velocity >= z.VelocityLow && velocity <= z.VelocityHigh {
			return int(z.Group)
		}
	}
	return -1
}

// AttackVelocityRange reports the lowest and highest velocity at which an
// attack zone plays note. ok is false when no attack zone covers note.
func (p *Instrument) AttackVelocityRange(note uint8) (low, high uint8, ok bool) {
	for _, z := range p.zones {
		if kernel.RecordedArticulations && z.Articulation != expression.Sustain {
			continue
		}
		if z.Release || note < z.KeyLow || note > z.KeyHigh {
			continue
		}
		if !ok || z.VelocityLow < low {
			low = z.VelocityLow
		}
		if !ok || z.VelocityHigh > high {
			high = z.VelocityHigh
		}
		ok = true
	}
	return low, high, ok
}

// NoteOnSeeded makes humanization independent of unrelated trigger order.
// Use a shared game-event ID as the seed. Round-robin cycles still follow the
// ordered trigger stream; the default random stream is left unchanged.
func (p *Instrument) NoteOnSeeded(note, velocity uint8, seed uint64) (Handle, error) {
	previous := p.random
	p.random = seed
	handle, err := p.NoteOn(note, velocity)
	p.random = previous
	return handle, err
}

func (p *Instrument) NoteOn(note, velocity uint8) (Handle, error) {
	return p.NoteOnMix(note, velocity, 1, 1)
}

// NoteOnMix starts a note whose output is scaled by gainL and gainR. A drum kit
// uses it to give each lane its own level and balance from one shared voice pool,
// so that the pack's choke groups still span the lanes.
func (p *Instrument) NoteOnMix(note, velocity uint8, gainL, gainR float64) (Handle, error) {
	return p.noteOn(note, velocity, gainL, gainR, expression.Sustain, Handle{})
}

// NoteOnArticulated joins a preceding looped voice or uses a short release.
// The gate length and the selected dynamic layers still follow the score.
func (p *Instrument) NoteOnArticulated(note, velocity uint8, articulation expression.Articulation, preceding Handle) (Handle, error) {
	return p.noteOn(note, velocity, 1, 1, articulation, preceding)
}

func (p *Instrument) noteOn(note, velocity uint8, gainL, gainR float64, articulation expression.Articulation, preceding Handle) (Handle, error) {
	if note > 127 || velocity > 127 || p.serial == ^uint64(0) {
		return Handle{}, validationError("sample note, velocity or ID out of range")
	}
	if velocity == 0 {
		return Handle{}, nil
	}
	// Locate group before drawing randomness or advancing round robin state.
	technique := articulation.Attack()
	group := AttackGroup(p.zones, note, velocity, technique)
	if group < 0 {
		return Handle{}, validationError("sample note has no attack zone")
	}
	h := p.config.Humanize
	vel := uint8(max(1, min(127, int(math.Round(float64(velocity)+float64(p.jitter()*h.Velocity))))))
	// Humanization cannot escape a mapped velocity range. A pack with recorded
	// dynamics blends layers across groups, so it checks the range itself.
	zs, weights, scale, ok := p.selectZones(note, vel, false, p.rr[group], technique)
	if !ok || !p.recorded && p.zones[zs[0]].Group != uint8(group) || p.recorded && !p.HasArticulatedZone(note, vel, technique) {
		vel = velocity
		zs, weights, scale, _ = p.selectZones(note, vel, false, p.rr[group], technique)
	}
	cents := p.jitter() * h.Cents
	delay := int((p.jitter() + 1) * .5 * h.DelayMS * float64(p.rate) / 1000)
	choke := p.zones[zs[0]].ChokeGroup
	if choke != 0 && !p.zones[zs[0]].ChokeSustain {
		for i := range p.voices {
			old := &p.voices[i]
			if old.active && p.zones[old.zones[0]].ChokeGroup == choke {
				old.off, old.choked, old.deferred = true, true, false
				if sampleBandEnabled {
					old.amp.start = old.amp.level
					old.amp.stage = 3
					old.amp.age = 0
					p.bandChokeRelease(old)
					for j := range old.release {
						old.release[j].NoteOff()
					}
				}
			}
		}
		// Zero-gain choke zones are commands and need no playback slot.
		silent := true
		for _, index := range zs {
			if index >= 0 && p.zones[index].Gain != 0 {
				silent = false
			}
		}
		if silent {
			p.rr[group]++
			return Handle{}, nil
		}
	}
	slot := -1
	for i := range p.voices {
		v := &p.voices[i]
		if !v.active && v.tail == 0 {
			slot = i
			break
		}
		if slot < 0 || (sampleBandEnabled && p.stealPreferred(v, &p.voices[slot])) || (!sampleBandEnabled && (v.off && !p.voices[slot].off || v.off == p.voices[slot].off && (v.off && v.amp.level < p.voices[slot].amp.level || !v.off && v.id < p.voices[slot].id))) {
			slot = i
		}
	}
	v := &p.voices[slot]
	joined := false
	if sampleExpressionEnabled && articulation == expression.Legato && slot != preceding.Slot {
		if old := p.owned(preceding); old != nil && old.delay == 0 &&
			(!kernel.RecordedArticulations || p.zones[old.zones[0]].Articulation == technique) &&
			(!old.releaseStarted || sampleBandEnabled && p.bandReleaseGrace(old)) &&
			(!old.off || old.amp.age <= p.rate/50 || sampleBandEnabled && p.bandReleaseGrace(old)) &&
			p.loopedLayers(old.zones) && (p.loopedLayers(zs) || sampleBandEnabled && p.bandCrossZoneOK(old, zs)) {
			const joinMS = 36
			old.off, old.deferred, old.releaseMS = true, false, joinMS
			old.amp.stage, old.amp.age, old.amp.start = 3, 0, old.amp.level
			if sampleBandEnabled {
				p.bandJoinStopRelease(old)
			}
			joined = true
		}
	}
	tl, tr, tail := v.lastL, v.lastR, 0
	if v.active || v.tail > 0 {
		tail = p.rate / 500
		if sampleBandEnabled {
			p.bandRecordSteal()
		}
	}
	*v = instrumentVoice{active: true, note: note, velocity: vel, tuneCents: cents, zones: zs, delay: delay, cycle: p.rr[group], tailL: tl, tailR: tr, tail: tail, mixL: gainL, mixR: gainR}
	if sampleExpressionEnabled {
		if joined {
			v.attackMS, v.delay = 36, 0
		} else if articulation == expression.Staccato {
			v.releaseMS = min(42, max(1, p.config.Amp.Release))
		}
	}
	p.serial++
	v.id = p.serial
	v.cutoffLow = 1 - detmath.Exp(-2*math.Pi*p.config.Cutoff/float64(p.rate))
	v.cutoffHigh = 1 - detmath.Exp(-2*math.Pi*min(float64(p.rate)*.45, p.config.Cutoff+p.config.FilterDepth)/float64(p.rate))
	for i, index := range zs {
		if index < 0 {
			continue
		}
		z := p.zones[index]
		if sampleExpressionEnabled && z.Region.Loop {
			if joined {
				z.Region.Start = z.Region.LoopStart
			} else if articulation == expression.Staccato {
				z.Region.Start = min(z.Region.LoopStart, z.Region.Start+z.Region.SampleRate/30)
			}
		}
		v.attack[i].configure(p.rate, z.Region)
		v.attack[i].taps = p.config.FilterTaps
		v.attack[i].params = Params{Gain: 1, FineTuneCents: float64(p.config.TuneCents+z.TuneCents) + float64(cents)}
		_ = v.attack[i].NoteOn(note, 127)
		v.gain[i] = weights[i] * z.Gain * p.config.Gain * scale[0] / scale[1]
	}
	if sampleBandEnabled {
		p.bandAfterNoteOn(slot, v, articulation, preceding)
	}
	p.rr[group]++
	return Handle{Slot: slot, ID: v.id}, nil
}

func (p *Instrument) loopedLayers(layers [2]int) bool {
	for _, index := range layers {
		if index >= 0 && !p.zones[index].Region.Loop {
			return false
		}
	}
	return true
}

// RatioClampCount reports how many live voice frames were clamped to the
// active filter family's maximum ratio (see Voice.RatioClampCount).
func (p *Instrument) RatioClampCount() uint64 {
	var n uint64
	for i := range p.voices {
		for j := 0; j < 2; j++ {
			n += p.voices[i].attack[j].RatioClampCount()
			n += p.voices[i].release[j].RatioClampCount()
		}
	}
	return n
}

// StealCount reports how many active voices have been stolen for new notes.
func (p *Instrument) StealCount() uint64 { return p.bandStealCount() }

func (p *Instrument) zoneOf(v *instrumentVoice) Zone {
	if v == nil || v.zones[0] < 0 || v.zones[0] >= len(p.zones) {
		return Zone{}
	}
	return p.zones[v.zones[0]]
}

// stealPreferred reports whether candidate v should be stolen instead of the
// current slot holder: unprotected and lower-priority voices first, then the
// legacy preference (releasing over held, quieter releases, older held
// notes), with non-bass preferred over ringing low-bass tails.
func (p *Instrument) stealPreferred(v, cur *instrumentVoice) bool {
	if sampleBandEnabled {
		zv, zc := p.zoneOf(v), p.zoneOf(cur)
		if zv.Protected != zc.Protected {
			return !zv.Protected
		}
		if zv.Priority != zc.Priority {
			return zv.Priority < zc.Priority
		}
	}
	if v.off != cur.off {
		return v.off
	}
	if sampleBandEnabled && v.off && (v.note >= 48) != (cur.note >= 48) {
		return v.note >= 48
	}
	if v.off {
		return v.amp.level < cur.amp.level
	}
	return v.id < cur.id
}

// SetExpression updates the recorded layers of one note, including a note
// whose gate has been released while its envelope or release sample still
// sounds, so pitch bend and vibrato continue into the release tail.
func (p *Instrument) SetExpression(h Handle, params expression.Params) error {
	v := p.owned(h)
	if v == nil {
		return nil
	}
	if !sampleBandEnabled {
		if v.off {
			return nil
		}
		for i, index := range v.zones {
			if index >= 0 {
				if err := v.attack[i].SetExpression(params); err != nil {
					return err
				}
			}
		}
		return nil
	}
	clean, err := p.bandSetExpression(v, params)
	if err != nil {
		return err
	}
	attack := !v.off || v.amp.stage == 3 || v.releaseStarted
	for i, index := range v.zones {
		if index < 0 {
			continue
		}
		if attack {
			if err := v.attack[i].SetExpression(clean); err != nil {
				return err
			}
		}
		if v.releaseStarted && v.release[i].Active() {
			if err := v.release[i].SetExpression(clean); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *Instrument) owned(h Handle) *instrumentVoice {
	if h.Slot < 0 || h.Slot >= len(p.voices) || h.ID == 0 || p.voices[h.Slot].id != h.ID || !p.voices[h.Slot].active {
		return nil
	}
	return &p.voices[h.Slot]
}

func (p *Instrument) releaseNote(v *instrumentVoice) {
	if v.off {
		return
	}
	v.off = true
	v.deferred = false
	if sampleBandEnabled {
		p.bandReleaseStart(v)
	}
	if v.delay > 0 {
		v.active = false
		return
	}
	// Match the attack's cycle, so release timbre belongs to the same take.
	var technique expression.Articulation
	if kernel.RecordedArticulations {
		technique = p.zones[v.zones[0]].Articulation
	}
	zs, weights, scale, ok := p.selectZones(v.note, v.velocity, true, v.cycle, technique)
	if ok {
		for i, index := range zs {
			if index < 0 {
				continue
			}
			z := p.zones[index]
			v.release[i].configure(p.rate, z.Region)
			v.release[i].taps = p.config.FilterTaps
			v.release[i].params = Params{Gain: 1, FineTuneCents: p.config.TuneCents + z.TuneCents + v.tuneCents}
			_ = v.release[i].NoteOn(v.note, 127)
			v.releaseGain[i] = weights[i] * z.Gain * p.config.Gain * scale[0] / scale[1]
		}
		v.releaseStarted = true
	}
	if sampleBandEnabled {
		p.bandReleaseLayers(v)
	}
}

func (p *Instrument) NoteOff(h Handle) bool {
	v := p.owned(h)
	if v == nil {
		return false
	}
	if p.zones[v.zones[0]].OneShot && (!sampleExpressionEnabled || v.releaseMS == 0) {
		return true
	}
	if p.pedal {
		v.deferred = true
	} else {
		p.releaseNote(v)
	}
	return true
}
func (p *Instrument) Sustain(down bool) {
	p.pedal = down
	if !down {
		for i := range p.voices {
			if p.voices[i].deferred {
				p.releaseNote(&p.voices[i])
			}
		}
	}
}

// Legato preserves sample phase and envelopes inside the existing key zone.
// Cross-zone transitions require a new note or recorded transition samples.
func (p *Instrument) Legato(h Handle, note uint8, cents float64) error {
	v := p.owned(h)
	if v == nil || v.off || !finite(cents) || math.Abs(cents) > 100 {
		return validationError("invalid sample legato handle or tuning")
	}
	for _, index := range v.zones {
		if index < 0 {
			continue
		}
		z := p.zones[index]
		if note < z.KeyLow || note > z.KeyHigh {
			return validationError("legato crosses a recorded sample zone")
		}
	}
	// Prepare both layers before publishing any pitch change.
	attack := v.attack
	for i, index := range v.zones {
		if index < 0 {
			continue
		}
		z := p.zones[index]
		if err := attack[i].Retune(note, p.config.TuneCents+z.TuneCents+cents); err != nil {
			return err
		}
	}
	if sampleBandEnabled {
		if err := p.bandLegatoRetune(v, note, cents); err != nil {
			return err
		}
	}
	v.attack, v.note, v.tuneCents = attack, note, cents
	return nil
}

func (p *Instrument) Reset() {
	for i := range p.voices {
		p.voices[i] = instrumentVoice{}
	}
	p.rr = [256]uint64{}
	p.random = p.config.Humanize.Seed
	p.pedal = false
	if sampleBandEnabled {
		p.bandReset()
	}
}
func (p *Instrument) ActiveVoices() int {
	n := 0
	for i := range p.voices {
		if p.voices[i].active || p.voices[i].tail > 0 {
			n++
		}
	}
	return n
}
func (p *Instrument) NextStereo() (float32, float32) {
	var sumL, sumR float64
	for i := range p.voices {
		v := &p.voices[i]
		if sampleBandEnabled && !v.active && v.tail == 0 {
			// An idle slot adds nothing. Its output is zero, as the mix of a
			// zero would give, so the next steal declicks from silence.
			v.lastL, v.lastR = 0, 0
			continue
		}
		var l, r float64
		if v.active && v.delay > 0 {
			v.delay--
		} else if v.active {
			// The sustain level is fixed for the life of this note. Resume
			// advancing the envelope on the first release frame.
			amp := v.amp.level
			if !sampleBandEnabled || v.amp.stage != 2 || v.off {
				ampParams := p.config.Amp
				if sampleExpressionEnabled {
					if v.attackMS != 0 {
						ampParams.Attack = v.attackMS
					}
					if v.releaseMS != 0 {
						ampParams.Release = v.releaseMS
					}
				}
				if v.choked {
					ampParams.Release = 2
					if sampleBandEnabled {
						ampParams.Release = p.bandChokeMS()
					}
				}
				amp = v.amp.next(ampParams, p.rate, v.off)
			}
			if sampleBandEnabled && v.morphOn {
				p.bandBeforeRender(i, v)
			}
			attackActive, releaseActive := false, false
			for j := 0; j < 2; j++ {
				if v.zones[j] >= 0 {
					a, b := v.attack[j].NextStereo()
					l += float64(float64(a) * v.gain[j] * amp)
					r += float64(float64(b) * v.gain[j] * amp)
					attackActive = attackActive || v.attack[j].Active()
				}
				if v.releaseStarted {
					a, b := v.release[j].NextStereo()
					fade := min(1, float64(v.releaseAge+1)/float64(p.rate/500))
					l += float64(float64(a) * v.releaseGain[j] * fade)
					r += float64(float64(b) * v.releaseGain[j] * fade)
					releaseActive = releaseActive || v.release[j].Active()
				}
			}
			if sampleBandEnabled && v.needsBandMix {
				l, r = p.bandMix(i, v, l, r)
			}
			if p.config.Cutoff > 0 {
				filter := v.filter.next(p.config.Filter, p.rate, v.off)
				alpha := v.cutoffLow + float64((v.cutoffHigh-v.cutoffLow)*filter)
				v.filterL += float64((l - v.filterL) * alpha)
				v.filterR += float64((r - v.filterR) * alpha)
				l, r = v.filterL, v.filterR
			}
			v.age++
			if v.releaseStarted {
				v.releaseAge++
			}
			if !releaseActive && (!attackActive || v.off && amp == 0) {
				v.active = false
				v.filterL, v.filterR = 0, 0
			}
		}
		// lastL and lastR hold the voice's output after its own mix. The declick tail
		// of a stolen voice is that old output, so it must not pass through the new
		// voice's mix.
		// The conversions round the products, so l + tail*fade fuses as it did
		// before the mix existed and a unity mix stays bit-identical on arm64.
		outL, outR := float64(l*v.mixL), float64(r*v.mixR)
		if v.tail > 0 {
			fade := float64(v.tail) / float64(p.rate/500)
			outL += float64(float64(v.tailL) * fade)
			outR += float64(float64(v.tailR) * fade)
			v.tail--
		}
		v.lastL, v.lastR = float32(outL), float32(outR)
		sumL += float64(v.lastL)
		sumR += float64(v.lastR)
	}
	return float32(sumL), float32(sumR)
}
func (p *Instrument) Render(left, right []float32) {
	if len(left) != len(right) {
		panic("sample instrument channel lengths differ")
	}
	for i := range left {
		left[i], right[i] = p.NextStereo()
	}
}
