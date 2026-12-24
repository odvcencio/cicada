//go:build !tinygo || modular || band

package sample

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/expression"
)

// Band features (cross-zone phrase legato, held-note layer morphing,
// spectral-tilt timbre, section desks and configurable choke damping) live
// only in this build. The tinygo core build compiles the empty stubs in
// instrument_band_disabled.go instead, and every hook in instrument.go is
// guarded by sampleBandEnabled so the core pays no rich-logic cost.
const sampleBandEnabled = true

// BandConfig tunes phrase joins and hand chokes. Zero fields select the
// defaults (36 ms joins, 120 ms breath gaps, legacy 2 ms choke).
type BandConfig struct {
	// JoinMS is the legato crossfade length, 20-70 ms when set.
	JoinMS float64
	// BreathGapMS is the silence between phrases in a breath, 80-180 ms.
	BreathGapMS float64
	// ChokeDampMS is the hand-choke damp time, 15-40 ms when set.
	ChokeDampMS float64
	// ReleaseOnChoke plays the recorded release sample while choking.
	ReleaseOnChoke bool
}

func (c BandConfig) Validate() error {
	for _, v := range []float64{c.JoinMS, c.BreathGapMS, c.ChokeDampMS} {
		if !finite(v) {
			return validationError("band config must be finite")
		}
	}
	if c.JoinMS != 0 && (c.JoinMS < 20 || c.JoinMS > 70) ||
		c.BreathGapMS != 0 && (c.BreathGapMS < 80 || c.BreathGapMS > 180) ||
		c.ChokeDampMS != 0 && (c.ChokeDampMS < 15 || c.ChokeDampMS > 40) {
		return validationError("band config value out of range")
	}
	return nil
}

// SectionDeskConfig describes a persistent section of identical desks
// playing one written note. Zero spreads select defaults (8 ms timing,
// 5 cents detune, 0.6 pan spread).
type SectionDeskConfig struct {
	Desks int
	// TimingSpreadMS is the +/- timing residual budget, at most 14 ms.
	TimingSpreadMS float32
	// DetuneCents is the +/- per-desk detune budget, at most 8 cents.
	DetuneCents float32
	// PanSpread seats desks across +/-PanSpread (at most 1) with a
	// mono-safe law: the unused channel stays at unity.
	PanSpread float32
	// AccentTighten (0-0.9) shrinks the timing spread on accented notes.
	AccentTighten float32
	// Seed makes every desk trace reproducible.
	Seed uint64
}

func (c SectionDeskConfig) Validate() error {
	if c.Desks < 1 || c.Desks > 16 {
		return validationError("section desk count out of range")
	}
	vals := []float32{c.TimingSpreadMS, c.DetuneCents, c.PanSpread, c.AccentTighten}
	for _, v := range vals {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v < 0 {
			return validationError("section desk config must be finite and nonnegative")
		}
	}
	return nil
}

type bandLayer struct {
	voice    Voice
	release  Voice
	zoneIdx  int
	relZone  int
	layer    uint8
	center   int
	base     float64
	relBase  float64
	hasRel   bool
	loopDone bool
}

// Key packs can contain up to 16 recorded velocity centres. Larger held
// maps need a reader for every centre to preserve the attack and phase during
// pressure morphs. Allocate the additional readers only for such maps.
const maxBandVelocityLayers = 16

type bandVoiceExtended struct {
	centers                    [maxBandVelocityLayers]uint8
	weights, base, releaseBase [maxBandVelocityLayers]float64
	zones, releaseZones        [maxBandVelocityLayers]int
	layers                     []bandLayer
}

type bandVoice struct {
	extended        *bandVoiceExtended
	phrase          notePhrase
	pressurePresent bool
	pressureTgt     float64
	pressureCur     float64
	initPressure    float64
	pressAlpha      float64
	timbreTgt       float64
	timbreCur       float64
	tiltAlpha       float64
	tiltAudioAlpha  float64
	tiltL, tiltR    float64
	base            [2]float64
	initGain        [2]float64
	centers         [4]uint8
	centerIndex     [2]int
	nCenters        int
	layers          [3]bandLayer
	nLayers         int
	layersReady     bool
	noteAge         int
	scale0          float64
	scale1          float64
	relOn           bool
	relAge          int
	delayFrames     int
	detuneCents     float64
	pan             float64
	morphW          [4]float64
	planZone        [4]int
	planBase        [4]float64
	relZonePlan     [4]int
	relBasePlan     [4]float64
	relBaseMain     [2]float64
	relCenterIndex  [2]int
	loopPhase       float64
	loopPhasePend   bool
	loopDone        [2]bool
}

func (b *bandVoice) bandCenters() []uint8 {
	if b.extended != nil {
		return b.extended.centers[:]
	}
	return b.centers[:]
}
func (b *bandVoice) bandWeights() []float64 {
	if b.extended != nil {
		return b.extended.weights[:]
	}
	return b.morphW[:]
}
func (b *bandVoice) bandZones() []int {
	if b.extended != nil {
		return b.extended.zones[:]
	}
	return b.planZone[:]
}
func (b *bandVoice) bandBases() []float64 {
	if b.extended != nil {
		return b.extended.base[:]
	}
	return b.planBase[:]
}
func (b *bandVoice) bandReleaseZones() []int {
	if b.extended != nil {
		return b.extended.releaseZones[:]
	}
	return b.relZonePlan[:]
}
func (b *bandVoice) bandReleaseBases() []float64 {
	if b.extended != nil {
		return b.extended.releaseBase[:]
	}
	return b.relBasePlan[:]
}
func (b *bandVoice) bandLayers() []bandLayer {
	if b.extended != nil {
		return b.extended.layers
	}
	return b.layers[:]
}

// bandCenterGroup is one round-robin group's takes at one velocity centre:
// zones[position] is the instrument zone index, pre-indexed at load.
type bandCenterGroup struct {
	group uint8
	count uint8
	zones [32]int
}

// bandCenter is one sorted velocity centre and its RR groups.
type bandCenter struct {
	layer  uint8
	groups []bandCenterGroup
}

// bandNoteIndex is the immutable take plan for one note: sorted attack and
// release centres, each resolving to its RR takes. Lookups are bounded
// slices already built at construction; no callback builds them.
type bandNoteIndex struct {
	attack  []bandCenter
	release []bandCenter
	held    bool
}

type bandState struct {
	phrasing    Phrasing
	cfg         BandConfig
	voices      []bandVoice
	notes       [128]bandNoteIndex
	techniques  [expression.Tremolo - expression.Pizzicato + 1]*[128]bandNoteIndex
	ensembleSeq uint64
	stealCount  uint64
}

// bandInit pre-allocates every band voice and the note-to-centre take index
// at construction, so no render, morph or ensemble callback allocates or
// searches zones. Held maps support up to maxBandVelocityLayers centres.
func (p *Instrument) bandInit() error {
	p.band = &bandState{voices: make([]bandVoice, len(p.voices))}
	b := p.band
	for zi, z := range p.zones {
		notes := &b.notes
		if z.Articulation.Recorded() {
			idx := z.Articulation - expression.Pizzicato
			if b.techniques[idx] == nil {
				b.techniques[idx] = new([128]bandNoteIndex)
			}
			notes = b.techniques[idx]
		}
		for note := int(z.KeyLow); note <= int(z.KeyHigh); note++ {
			centers := &notes[note].attack
			if z.Release {
				centers = &notes[note].release
			} else if !z.OneShot {
				notes[note].held = true
			}
			ci := -1
			for i := range *centers {
				if (*centers)[i].layer == z.Layer {
					ci = i
					break
				}
			}
			if ci < 0 {
				*centers = append(*centers, bandCenter{layer: z.Layer})
				ci = len(*centers) - 1
			}
			c := &(*centers)[ci]
			gi := -1
			for i := range c.groups {
				if c.groups[i].group == z.Group {
					gi = i
					break
				}
			}
			if gi < 0 {
				g := bandCenterGroup{group: z.Group, count: z.Count}
				for i := range g.zones {
					g.zones[i] = -1
				}
				c.groups = append(c.groups, g)
				gi = len(c.groups) - 1
			}
			c.groups[gi].zones[z.Position] = zi
		}
	}
	if err := sortTakePlan(&b.notes); err != nil {
		return err
	}
	for _, notes := range b.techniques {
		if notes != nil {
			if err := sortTakePlan(notes); err != nil {
				return err
			}
		}
	}
	maxCenters := func(notes *[128]bandNoteIndex) int {
		n := 0
		for _, note := range notes {
			n = max(n, len(note.attack))
		}
		return n
	}
	n := maxCenters(&b.notes)
	for _, notes := range b.techniques {
		if notes != nil {
			n = max(n, maxCenters(notes))
		}
	}
	if n > len(bandVoice{}.centers) {
		for i := range b.voices {
			b.voices[i].extended = &bandVoiceExtended{layers: make([]bandLayer, n-1)}
		}
	}
	return nil
}

// Each playing technique has its own velocity centres. Pressure changes
// and release samples must stay on the map used by the attack.
func sortTakePlan(notes *[128]bandNoteIndex) error {
	for note := range notes {
		// A kit may have eight different strikes on the same key. A one-shot
		// with no release map takes its full velocity choice at note-on and
		// needs no held-pressure morph plan. Never truncate its velocity map.
		if !notes[note].held && len(notes[note].release) == 0 && len(notes[note].attack) > 4 {
			notes[note].attack = nil
			continue
		}
		for _, centers := range [][]bandCenter{notes[note].attack, notes[note].release} {
			if len(centers) > maxBandVelocityLayers {
				return validationError("band morphing supports at most sixteen velocity layers per note")
			}
			for i := 1; i < len(centers); i++ {
				for j := i; j > 0 && centers[j].layer < centers[j-1].layer; j-- {
					centers[j], centers[j-1] = centers[j-1], centers[j]
				}
			}
			for i := range centers {
				g := centers[i].groups
				for k := 1; k < len(g); k++ {
					for j := k; j > 0 && g[j].group < g[j-1].group; j-- {
						g[j], g[j-1] = g[j-1], g[j]
					}
				}
			}
		}
	}
	return nil
}

// bandPlan resolves one centre's intended RR take for a voice cycle,
// preferring the voice's own group and otherwise the lowest group. It is
// the single immutable take plan morphing, releases and ensembles share.
func (n *bandNoteIndex) bandPlan(release bool, layer uint8, preferGroup uint8, cycle uint64) (int, bool) {
	centers := n.attack
	if release {
		centers = n.release
	}
	for i := range centers {
		if centers[i].layer != layer {
			continue
		}
		groups := centers[i].groups
		g := &groups[0]
		for j := range groups {
			if groups[j].group == preferGroup {
				g = &groups[j]
				break
			}
		}
		if g.count == 0 {
			return -1, false
		}
		zi := g.zones[cycle%uint64(g.count)]
		return zi, zi >= 0
	}
	return -1, false
}

// bandEnsure returns the construction-time band state. It never allocates:
// NewInstrument pre-allocates it via bandInit, so render callbacks that
// reach this point only read it.
func (p *Instrument) bandEnsure() *bandState {
	return p.band
}

func (p *Instrument) bandRecordSteal() {
	if p.band != nil {
		p.band.stealCount++
	}
}

func (p *Instrument) bandStealCount() uint64 {
	if p.band == nil {
		return 0
	}
	return p.band.stealCount
}

func (p *Instrument) bandSlot(v *instrumentVoice) int {
	for i := range p.voices {
		if &p.voices[i] == v {
			return i
		}
	}
	return -1
}

func (p *Instrument) bandVoiceAt(slot int) *bandVoice {
	if p.band == nil || slot < 0 || slot >= len(p.band.voices) {
		return nil
	}
	return &p.band.voices[slot]
}

// SetBandConfig validates and stores the band configuration.
func (p *Instrument) SetBandConfig(cfg BandConfig) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if p.band == nil {
		if err := p.bandInit(); err != nil {
			return err
		}
	}
	p.band.cfg = cfg
	return nil
}

// BandConfig returns the effective band configuration: InstrumentConfig
// band fields provide defaults, SetBandConfig values override them.
func (p *Instrument) BandConfig() BandConfig {
	cfg := BandConfig{
		JoinMS: p.config.JoinMS, BreathGapMS: p.config.BreathGapMS,
		ChokeDampMS: p.config.ChokeDampMS, ReleaseOnChoke: p.config.ReleaseOnChoke,
	}
	if p.band != nil {
		if p.band.cfg.JoinMS != 0 {
			cfg.JoinMS = p.band.cfg.JoinMS
		}
		if p.band.cfg.BreathGapMS != 0 {
			cfg.BreathGapMS = p.band.cfg.BreathGapMS
		}
		if p.band.cfg.ChokeDampMS != 0 {
			cfg.ChokeDampMS = p.band.cfg.ChokeDampMS
		}
		cfg.ReleaseOnChoke = cfg.ReleaseOnChoke || p.band.cfg.ReleaseOnChoke
	}
	return cfg
}

func clampBand(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (p *Instrument) bandJoinMS() float64 {
	if v := p.BandConfig().JoinMS; v != 0 {
		return clampBand(v, 20, 70)
	}
	return 36
}

func (p *Instrument) bandBreathMS() float64 {
	if v := p.BandConfig().BreathGapMS; v != 0 {
		return clampBand(v, 80, 180)
	}
	return 120
}

func (p *Instrument) bandChokeMS() float64 {
	if v := p.BandConfig().ChokeDampMS; v != 0 {
		return clampBand(v, 15, 40)
	}
	return 2
}

func (p *Instrument) bandReset() {
	if p.band == nil {
		return
	}
	for i := range p.band.voices {
		extended := p.band.voices[i].extended
		p.band.voices[i] = bandVoice{extended: extended}
	}
	p.band.ensembleSeq = 0
}

func (p *Instrument) bandReleaseStart(v *instrumentVoice) {
	if bv := p.bandVoiceAt(p.bandSlot(v)); bv != nil {
		bv.relOn, bv.relAge = true, v.age
	}
}

// bandReleaseGrace reports whether a released voice is still inside the
// join window, so an abutting NoteOff -> NoteOn can still phrase-legato
// instead of reattacking.
func (p *Instrument) bandReleaseGrace(v *instrumentVoice) bool {
	if p.band == nil {
		return false
	}
	bv := p.bandVoiceAt(p.bandSlot(v))
	if bv == nil || !bv.relOn {
		return false
	}
	elapsed := v.age - bv.relAge
	return elapsed >= 0 && float64(elapsed) <= p.bandJoinMS()*float64(p.rate)/1000
}

// bandCrossZoneOK allows a phrase join into a neighbouring zone when the
// outgoing voice sustains in a loop (the incoming take starts at its loop).
func (p *Instrument) bandCrossZoneOK(old *instrumentVoice, _ [2]int) bool {
	return p.loopedLayers(old.zones)
}

func (p *Instrument) bandJoinStopRelease(old *instrumentVoice) {
	for j := range old.release {
		old.release[j].NoteOff()
	}
}

// bandChokeRelease optionally starts the recorded release sample under a
// hand choke; the attack amp still damps on the choke curve.
func (p *Instrument) bandChokeRelease(old *instrumentVoice) {
	if !p.BandConfig().ReleaseOnChoke || old.releaseStarted {
		return
	}
	zs, weights, scale, ok := p.selectZones(old.note, old.velocity, true, old.cycle, p.zones[old.zones[0]].Articulation)
	if !ok {
		return
	}
	for i, index := range zs {
		if index < 0 {
			continue
		}
		z := p.zones[index]
		old.release[i].configure(p.rate, z.Region)
		old.release[i].taps = p.config.FilterTaps
		old.release[i].params = Params{Gain: 1, FineTuneCents: p.config.TuneCents + z.TuneCents + old.tuneCents}
		_ = old.release[i].NoteOn(old.note, 127)
		old.releaseGain[i] = weights[i] * z.Gain * p.config.Gain * scale[0] / scale[1]
	}
	old.releaseStarted = true
}

// bandPhraseJoin crossfades old into v over JoinMS. It is the band path for
// Legato/Slur joins that instrument.go's core join did not already take.
func (p *Instrument) bandPhraseJoin(old, v *instrumentVoice) {
	join := p.bandJoinMS()
	old.off, old.deferred, old.releaseMS = true, false, join
	old.amp.stage, old.amp.age, old.amp.start = 3, 0, old.amp.level
	p.bandJoinStopRelease(old)
	v.attackMS, v.delay = join, 0
}

func (p *Instrument) bandAfterNoteOn(slot int, v *instrumentVoice, articulation expression.Articulation, preceding Handle) {
	bv := p.bandVoiceAt(slot)
	if bv == nil {
		return
	}
	extended := bv.extended
	*bv = bandVoice{
		extended:  extended,
		timbreTgt: .5, timbreCur: .5,
		pressAlpha: 1 - detmath.Exp(-1/(float64(p.rate)*.03)),
		tiltAlpha:  1 - detmath.Exp(-1/(float64(p.rate)*.02)),
		// Audio-rate tilt shelf coefficient (about 1.5 kHz), separate from
		// the 20 ms timbre control smoother above.
		tiltAudioAlpha: 1 - detmath.Exp(-2*math.Pi*1500/float64(p.rate)),
	}
	bv.centerIndex = [2]int{-1, -1}
	bv.relCenterIndex = [2]int{-1, -1}
	clear(bv.bandBases())
	clear(bv.bandReleaseBases())
	for i := range bv.bandZones() {
		bv.bandZones()[i], bv.bandReleaseZones()[i] = -1, -1
	}
	// Centres come from the immutable load-time index, already sorted:
	// note -> sorted layer centres -> RR group and positions. In
	// recorded-dynamics mode (explicit or inferred in p.recorded) the
	// index covers every layer playing the note regardless of velocity
	// range; otherwise the same plan is the legacy fallback source.
	technique := articulation.Attack()
	plan := &p.band.notes[v.note]
	if technique.Recorded() {
		plan = &p.band.techniques[technique-expression.Pizzicato][v.note]
	}
	for _, c := range plan.attack {
		if bv.nCenters >= len(bv.bandCenters()) {
			break
		}
		bv.bandCenters()[bv.nCenters] = c.layer
		bv.nCenters++
	}
	// Full-gain (weight 1) gains for the two selected layers.
	_, _, scale, ok := p.selectZones(v.note, v.velocity, false, v.cycle, technique)
	if ok && scale[1] != 0 {
		bv.scale0, bv.scale1 = scale[0], scale[1]
		for j, index := range v.zones {
			if index >= 0 {
				bv.base[j] = p.zones[index].Gain * p.config.Gain * scale[0] / scale[1]
			}
		}
	}
	// Start any later pressure morph from the triggered velocity's layer
	// position so engaging it never steps the level.
	if bv.nCenters > 1 {
		lo, hi := float64(bv.bandCenters()[0]), float64(bv.bandCenters()[bv.nCenters-1])
		if hi > lo {
			bv.initPressure = (float64(v.velocity) - lo) / (hi - lo)
			if bv.initPressure < 0 {
				bv.initPressure = 0
			} else if bv.initPressure > 1 {
				bv.initPressure = 1
			}
		}
	}
	bv.pressureCur, bv.pressureTgt = bv.initPressure, bv.initPressure
	centerOf := func(layer uint8) int {
		for i := 0; i < bv.nCenters; i++ {
			if bv.bandCenters()[i] == layer {
				return i
			}
		}
		return -1
	}
	for j, index := range v.zones {
		if index >= 0 {
			bv.centerIndex[j] = centerOf(p.zones[index].Layer)
		}
	}
	// Resolve the immutable take plan for every centre now, at NoteOn:
	// both neighbours of the triggered velocity (including the missing
	// neighbour when velocity lands exactly on a centre, and when there
	// are only two centres) share this one plan, and every centre's
	// release take is resolved from the release index too.
	preferGroup := uint8(0)
	for _, index := range v.zones {
		if index >= 0 {
			preferGroup = p.zones[index].Group
			break
		}
	}
	_, _, relScale, relOk := p.selectZones(v.note, v.velocity, true, v.cycle, technique)
	for i := 0; i < bv.nCenters; i++ {
		if zi, found := plan.bandPlan(false, bv.bandCenters()[i], preferGroup, v.cycle); found && bv.scale1 != 0 {
			bv.bandZones()[i] = zi
			bv.bandBases()[i] = p.zones[zi].Gain * p.config.Gain * bv.scale0 / bv.scale1
		}
		if zi, found := plan.bandPlan(true, bv.bandCenters()[i], preferGroup, v.cycle); found {
			bv.bandReleaseZones()[i] = zi
			s0, s1 := bv.scale0, bv.scale1
			if relOk && relScale[1] != 0 {
				s0, s1 = relScale[0], relScale[1]
			}
			if s1 != 0 {
				bv.bandReleaseBases()[i] = p.zones[zi].Gain * p.config.Gain * s0 / s1
			}
		}
	}
	// Articulation phrase handling beyond the core Legato/Staccato joins.
	old := p.owned(preceding)
	if preceding.Slot == slot {
		old = nil
	}
	joinMS := p.bandJoinMS()
	switch articulation {
	case expression.Legato:
		if old != nil && old.releaseMS == 36 && old.off {
			old.releaseMS = joinMS
			v.attackMS = joinMS
		}
	case expression.Slur:
		if old != nil && old.delay == 0 && p.loopedLayers(old.zones) && !old.choked {
			p.bandReleaseStart(old)
			p.bandPhraseJoin(old, v)
		}
	case expression.Breath:
		if old != nil && !old.choked {
			gap := p.bandBreathMS()
			old.off, old.deferred, old.releaseMS = true, false, gap
			old.amp.stage, old.amp.age, old.amp.start = 3, 0, old.amp.level
			p.bandReleaseStart(old)
			gapFrames := int(gap * float64(p.rate) / 1000)
			if gapFrames > v.delay {
				v.delay = gapFrames
			}
			bv.delayFrames = gapFrames
		}
	case expression.Marcato:
		if v.attackMS == 0 {
			v.attackMS = 2
		}
		for j := range v.gain {
			v.gain[j] *= 1.2
			bv.base[j] *= 1.2
		}
		for j := range bv.bandBases() {
			bv.bandBases()[j] *= 1.2
			bv.bandReleaseBases()[j] *= 1.2
		}
	case expression.Tenuto:
		if p.config.Amp.Release > v.releaseMS {
			v.releaseMS = p.config.Amp.Release
		}
	case expression.Cutoff:
		v.releaseMS = 15
	}
	if p.band.phrasing.Enabled() {
		bv.phrase.start(p.band.phrasing, p.rate, p.random, slot, v, v.attackMS != 0 && (articulation == expression.Legato || articulation == expression.Slur))
	}
	// Extra morph layers start here, at NoteOn, from the take plan: they
	// hear the recorded attack with the main layers (never a seek past
	// it, never a replayed attack when morphing engages), including the
	// missing neighbour at an exact centre and the second centre of a
	// two-centre note. Their initial gains are the triggered velocity's,
	// restored when expression resets.
	p.bandPrepareExtraLayers(v, bv)
	// Extra readers must keep advancing even before pressure arrives.
	v.needsBandMix = bv.nLayers > 0 || bv.phrase.active()
	bv.initGain = v.gain
}

func (p *Instrument) bandPrepareExtraLayers(v *instrumentVoice, bv *bandVoice) {
	bv.layersReady = true
	bv.nLayers = 0
	if bv.nCenters <= 1 || bv.scale1 == 0 {
		return
	}
	// Every centre that is not already a main layer gets a reader here,
	// at NoteOn, from the take plan (planZone/planBase): the missing
	// neighbour at an exact centre, the far centres of a multi-centre
	// note, and the second centre when nCenters == 2. Readers start at
	// the region start with the mains, so morphing never seeks past a
	// recorded attack and never replays one.
	for ci := 0; ci < bv.nCenters; ci++ {
		main := false
		for _, index := range v.zones {
			if index >= 0 && p.zones[index].Layer == bv.bandCenters()[ci] {
				main = true
				break
			}
		}
		if main || bv.bandZones()[ci] < 0 || bv.nLayers >= len(bv.bandLayers()) {
			continue
		}
		z := p.zones[bv.bandZones()[ci]]
		layer := &bv.bandLayers()[bv.nLayers]
		*layer = bandLayer{zoneIdx: bv.bandZones()[ci], relZone: bv.bandReleaseZones()[ci], layer: z.Layer, center: ci, base: bv.bandBases()[ci], relBase: bv.bandReleaseBases()[ci]}
		layer.voice.configure(p.rate, z.Region)
		layer.voice.taps = p.config.FilterTaps
		layer.voice.params = Params{Gain: 1, FineTuneCents: p.config.TuneCents + z.TuneCents + v.tuneCents}
		if err := layer.voice.NoteOn(v.note, 127); err == nil {
			bv.nLayers++
		}
	}
}

// bandBeforeRender applies the morph weights for this frame BEFORE any
// layer reader is read: it advances the pressure smoother, resolves both
// neighbours of the current pressure from the take plan, and writes the
// main layers' gains (and, during release, their release gains). Extra
// layers are read in bandMix with the same weights.
func (p *Instrument) bandBeforeRender(slot int, v *instrumentVoice) {
	bv := p.bandVoiceAt(slot)
	bv.pressureCur += float64((bv.pressureTgt - bv.pressureCur) * bv.pressAlpha)
	if math.Abs(bv.pressureTgt-bv.pressureCur) < 1e-9 {
		bv.pressureCur = bv.pressureTgt
	}
	bv.morphWeights(bv.pressureCur)
	for j, index := range v.zones {
		if index >= 0 && bv.centerIndex[j] >= 0 {
			v.gain[j] = bv.base[j] * bv.bandWeights()[bv.centerIndex[j]]
		}
	}
	if v.releaseStarted {
		for j := range v.releaseGain {
			if bv.relCenterIndex[j] >= 0 {
				v.releaseGain[j] = bv.relBaseMain[j] * bv.bandWeights()[bv.relCenterIndex[j]]
			}
		}
	}
}

// bandReleaseLayers routes the release uniformly to every morph layer:
// each extra reader starts its planned release take (same centre, same
// RR position from the take plan) when one exists, and the main release
// gains are recorded at full weight so bandBeforeRender can morph them.
func (p *Instrument) bandReleaseLayers(v *instrumentVoice) {
	if !v.releaseStarted {
		return
	}
	bv := p.bandVoiceAt(p.bandSlot(v))
	if bv == nil {
		return
	}
	centerOf := func(layer uint8) int {
		for i := 0; i < bv.nCenters; i++ {
			if bv.bandCenters()[i] == layer {
				return i
			}
		}
		return -1
	}
	zs, weights, scale, ok := p.selectZones(v.note, v.velocity, true, v.cycle, p.zones[v.zones[0]].Articulation)
	if ok && scale[1] != 0 {
		for j, index := range zs {
			if index < 0 {
				continue
			}
			bv.relCenterIndex[j] = centerOf(p.zones[index].Layer)
			full := p.zones[index].Gain * p.config.Gain * scale[0] / scale[1]
			bv.relBaseMain[j] = full
			if weights[j] != 0 {
				v.releaseGain[j] = full * weights[j]
			}
		}
	}
	for i := 0; i < bv.nLayers; i++ {
		layer := &bv.bandLayers()[i]
		if layer.relZone < 0 {
			continue
		}
		z := p.zones[layer.relZone]
		layer.release = Voice{}
		layer.release.configure(p.rate, z.Region)
		layer.release.taps = p.config.FilterTaps
		layer.release.params = Params{Gain: 1, FineTuneCents: p.config.TuneCents + z.TuneCents + v.tuneCents}
		if err := layer.release.NoteOn(v.note, 127); err == nil {
			layer.hasRel = true
		}
	}
}

// bandLegatoRetune retunes every extra morph reader with the mains,
// preparing copies first so a failure publishes nothing.
func (p *Instrument) bandLegatoRetune(v *instrumentVoice, note uint8, cents float64) error {
	bv := p.bandVoiceAt(p.bandSlot(v))
	if bv == nil {
		return nil
	}
	// Validate every retune on a copy before publishing any of them.
	for i := 0; i < bv.nLayers; i++ {
		layer := &bv.bandLayers()[i]
		prepared := layer.voice
		z := p.zones[layer.zoneIdx]
		if err := prepared.Retune(note, p.config.TuneCents+z.TuneCents+cents); err != nil {
			return err
		}
	}
	for i := 0; i < bv.nLayers; i++ {
		layer := &bv.bandLayers()[i]
		z := p.zones[layer.zoneIdx]
		_ = layer.voice.Retune(note, p.config.TuneCents+z.TuneCents+cents)
	}
	return nil
}

// bandForwardExpression delivers the cleaned pitch/vibrato params to every
// extra morph reader (attack, and release when it has started), so bends
// and vibrato reach all layers uniformly. Pressure and timbre stay owned
// by the band morph and tilt.
func (p *Instrument) bandForwardExpression(v *instrumentVoice, clean expression.Params) {
	bv := p.bandVoiceAt(p.bandSlot(v))
	if bv == nil {
		return
	}
	for i := 0; i < bv.nLayers; i++ {
		_ = bv.bandLayers()[i].voice.SetExpression(clean)
		if bv.bandLayers()[i].hasRel {
			_ = bv.bandLayers()[i].release.SetExpression(clean)
		}
	}
}

// bandSetExpression records band pressure/timbre for a held (or releasing)
// note and returns the params the core Voice should receive: pitch and
// vibrato reach the readers, pressure is owned by the layer morph and timbre by
// the tilt filter, so neither raises the voice-level timbre error.
func (p *Instrument) bandSetExpression(v *instrumentVoice, params expression.Params) (expression.Params, error) {
	if err := params.Validate(); err != nil {
		return params, err
	}
	bv := p.bandVoiceAt(p.bandSlot(v))
	if bv == nil || !params.Set {
		if bv != nil {
			// A reset restores the triggered velocity's layer weights and
			// pressure position cleanly, and clears the explicit-pressure bit.
			v.morphOn, bv.pressurePresent = false, false
			bv.pressureTgt, bv.pressureCur = bv.initPressure, bv.initPressure
			bv.timbreTgt = .5
			clear(bv.bandWeights())
			v.gain = bv.initGain
			p.bandForwardExpression(v, params)
		}
		return params, nil
	}
	// Any explicit (Set) params carry an explicit pressure, including
	// Pressure == 0: it morphs to the softest layer instead of being
	// ignored until pressure happens to exceed zero. Extra readers were
	// prepared at NoteOn; the prepare call is only a fallback here.
	bv.pressurePresent = true
	if bv.nCenters > 1 {
		v.morphOn = true
		if !bv.layersReady {
			p.bandPrepareExtraLayers(v, bv)
		}
	}
	bv.pressureTgt = float64(params.Pressure)
	bv.timbreTgt = float64(params.Timbre)
	// Once enabled, keep the tilt smoother running through a reset.
	v.needsBandMix = v.needsBandMix || bv.nLayers > 0 || bv.timbreTgt != .5
	clean := params
	clean.Pressure, clean.Timbre = 0, .5
	clean.VibratoRateHz = bv.phrase.vibratoRate(clean.VibratoRateHz)
	p.bandForwardExpression(v, clean)
	return clean, nil
}

// morphWeights returns triangular weights over bv.bandCenters() for pressure.
func (bv *bandVoice) morphWeights(pressure float64) []float64 {
	w := bv.bandWeights()
	clear(w)
	if bv.nCenters == 0 {
		return w
	}
	if pressure < 0 {
		pressure = 0
	} else if pressure > 1 {
		pressure = 1
	}
	ev := float64(bv.bandCenters()[0]) + float64(pressure*float64(bv.bandCenters()[bv.nCenters-1]-bv.bandCenters()[0]))
	if ev <= float64(bv.bandCenters()[0]) {
		w[0] = 1
		return w
	}
	if ev >= float64(bv.bandCenters()[bv.nCenters-1]) {
		w[bv.nCenters-1] = 1
		return w
	}
	for i := 0; i+1 < bv.nCenters; i++ {
		lo, hi := float64(bv.bandCenters()[i]), float64(bv.bandCenters()[i+1])
		if ev >= lo && ev <= hi && hi > lo {
			t := (ev - lo) / (hi - lo)
			w[i], w[i+1] = 1-t, t
			return w
		}
	}
	return w
}

// bandMix reads the extra morph layers for one voice frame and applies
// the spectral tilt. Morph weights were applied to the main layers before
// their readers ran (bandBeforeRender); extra readers are read every
// frame from NoteOn so their phase tracks the note with no seek and no
// replayed attack, contributing zero while morphing is off. During the
// release, an extra layer with a planned release take switches to it.
func (p *Instrument) bandMix(slot int, v *instrumentVoice, l, r float64) (float64, float64) {
	bv := p.bandVoiceAt(slot)
	if bv == nil {
		return l, r
	}
	bv.noteAge++
	// Post-attack sustain phase offset (ensemble desks): only once a
	// reader has played past its loop start is its phase moved inside
	// the loop, so the recorded attack is never skipped.
	if bv.loopPhasePend {
		// Retire this one-shot job only after the last reader has crossed
		// its own attack, including silent neighbours used for pressure.
		bv.loopPhasePend = false
		for j := 0; j < 2; j++ {
			if !bv.loopDone[j] && v.zones[j] >= 0 {
				voice := &v.attack[j]
				bv.loopDone[j] = bandApplyLoopPhase(voice, bv.loopPhase)
				bv.loopPhasePend = bv.loopPhasePend || !bv.loopDone[j]
			}
		}
		for i := 0; i < bv.nLayers; i++ {
			layer := &bv.bandLayers()[i]
			if !layer.loopDone {
				layer.loopDone = bandApplyLoopPhase(&layer.voice, bv.loopPhase)
				bv.loopPhasePend = bv.loopPhasePend || !layer.loopDone
			}
		}
	}
	for i := 0; i < bv.nLayers; i++ {
		layer := &bv.bandLayers()[i]
		if layer.center < 0 {
			continue
		}
		w := bv.bandWeights()[layer.center]
		if v.releaseStarted && layer.hasRel {
			a, b := layer.release.NextStereo()
			fade := min(1, float64(v.releaseAge+1)/float64(p.rate/500))
			g := layer.relBase * w * fade
			extraL := float64(float64(a) * g)
			extraR := float64(float64(b) * g)
			l += extraL
			r += extraR
			continue
		}
		a, b := layer.voice.NextStereo()
		g := layer.base * w * v.amp.level
		l += float64(float64(a) * g)
		r += float64(float64(b) * g)
	}
	shade := 0.0
	if bv.phrase.active() {
		var gain float64
		gain, shade = bv.phrase.shape(&p.band.phrasing, bv, v.off)
		l, r = float64(l*gain), float64(r*gain)
	}
	if shade == 0 && bv.timbreCur == .5 && bv.timbreTgt == .5 {
		if !bv.loopPhasePend && bv.nLayers == 0 && !bv.phrase.active() {
			v.needsBandMix = false
		}
		return l, r
	}
	// The 20 ms smoother governs the timbre control only. The audio tilt
	// below is a separate about-1.5 kHz shelf: its one-pole lowpass state
	// uses tiltAudioAlpha, so DC passes at unity (gain compensated) and
	// the band above about 1.5 kHz is shelved by k.
	bv.timbreCur += float64((bv.timbreTgt - bv.timbreCur) * bv.tiltAlpha)
	if math.Abs(bv.timbreTgt-bv.timbreCur) < 1e-9 {
		bv.timbreCur = bv.timbreTgt
	}
	k := float64((bv.timbreCur - .5) * 1.5)
	if shade != 0 {
		k = max(-.8, min(.8, k+shade))
	}
	if k == 0 {
		return l, r
	}
	audioAlpha := bv.tiltAudioAlpha
	if audioAlpha == 0 {
		audioAlpha = bv.tiltAlpha
	}
	bv.tiltL += float64((l - bv.tiltL) * audioAlpha)
	bv.tiltR += float64((r - bv.tiltR) * audioAlpha)
	l += float64(k * (l - bv.tiltL))
	r += float64(k * (r - bv.tiltR))
	return l, r
}

// bandApplyLoopPhase moves a reader that has reached its loop start to a
// seeded position inside the loop. It returns true when the reader needs
// no more work. A one-shot never needs a phase offset.
func bandApplyLoopPhase(voice *Voice, phase float64) bool {
	region := voice.region
	if !region.Loop {
		return true
	}
	if voice.phase < float64(region.LoopStart) {
		return false
	}
	length := region.LoopEnd - region.LoopStart - region.Crossfade
	if length <= 1 {
		return true
	}
	if phase < 0 {
		phase = 0
	} else if phase > 1 {
		phase = 1
	}
	// Round the offset before adding the loop origin on FMA-capable CPUs.
	offset := float64(phase * float64(length-1))
	voice.phase = float64(region.LoopStart+region.Crossfade) + offset
	return true
}

func bandHash01(seed uint64, a, b, salt uint64) float64 {
	x := seed ^ (a+1)*0x9e3779b97f4a7c15 ^ (b+1)*0xbf58476d1ce4e5b9 ^ salt*0x94d049bb133111eb
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	x ^= x >> 31
	return float64(float64(float64(x>>11)/float64(uint64(1)<<53))*2) - 1 // [-1,1)
}

// NoteOnEnsembleInto starts one written note on every desk of a section,
// writing handles into dst (which must hold at least cfg.Desks entries)
// and returning dst[:n]. It allocates nothing on the success path: timing
// residuals live in a fixed stack scratch, and the band voices were
// pre-allocated at construction. The cohort is reserved atomically before
// any desk starts: destination size, voice count and attack-zone coverage
// are checked up front, so a rejected ensemble advances no round-robin
// counter and starts no partial cohort. Each desk keeps a persistent,
// seeded trace: centred timing residuals (tightened on accents),
// per-desk detune, an independent take, a post-attack loop phase offset
// (the recorded attack always plays; the offset applies only inside the
// loop, after the loop start), mono-safe stereo seating, and energy
// normalization 1/sqrt(N + rho*N*(N-1)) with rho=0.5. Handles are
// returned in desk order.
func (p *Instrument) NoteOnEnsembleInto(dst []Handle, note, velocity uint8, cfg SectionDeskConfig, accent bool) ([]Handle, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if note > 127 || velocity == 0 || velocity > 127 {
		return nil, validationError("sample note or velocity out of range")
	}
	if len(dst) < cfg.Desks {
		return nil, validationError("ensemble destination is too small")
	}
	if cfg.Desks > len(p.voices) {
		return nil, validationError("ensemble desks exceed the instrument voice count")
	}
	if p.recorded {
		if _, _, ok := p.AttackVelocityRange(note); !ok {
			return nil, validationError("sample note has no attack zone")
		}
	} else if !p.HasAttackZone(note, velocity) {
		return nil, validationError("sample note has no attack zone")
	}
	spread := float64(cfg.TimingSpreadMS)
	if spread == 0 {
		spread = 8
	} else if spread > 14 {
		spread = 14
	}
	if accent {
		tight := float64(cfg.AccentTighten)
		if tight == 0 {
			tight = .4
		}
		if tight > .9 {
			tight = .9
		}
		spread *= 1 - tight
	}
	detune := float64(cfg.DetuneCents)
	if detune == 0 {
		detune = 5
	} else if detune > 8 {
		detune = 8
	}
	panSpread := float64(cfg.PanSpread)
	if panSpread == 0 {
		panSpread = .6
	} else if panSpread > 1 {
		panSpread = 1
	}
	if p.band == nil {
		if err := p.bandInit(); err != nil {
			return nil, err
		}
	}
	b := p.band
	seq := b.ensembleSeq
	b.ensembleSeq++
	var residuals [16]float64
	mean := 0.0
	for i := 0; i < cfg.Desks; i++ {
		residuals[i] = float64(bandHash01(cfg.Seed, uint64(i), seq, 1) * spread)
		mean += residuals[i]
	}
	mean /= float64(cfg.Desks)
	// Energy normalization for N partially correlated (rho) desks.
	const ensembleRho = .5
	norm := 1 / math.Sqrt(float64(cfg.Desks)+float64(ensembleRho*float64(cfg.Desks)*float64(cfg.Desks-1)))
	var scratch [16]Handle
	n := 0
	for i := 0; i < cfg.Desks; i++ {
		h, err := p.NoteOn(note, velocity)
		if err != nil {
			copy(dst, scratch[:n])
			return dst[:n], err
		}
		if h.ID == 0 {
			continue
		}
		v := p.owned(h)
		if v == nil {
			continue
		}
		bv := p.bandVoiceAt(h.Slot)
		// Centred offsets: residuals are mean-removed with no positive
		// spread bias added back, so the earliest desk sits on the
		// written downbeat and negative offsets clamp to it.
		delayMS := 0.0
		if cfg.Desks > 1 {
			delayMS = residuals[i] - mean
		}
		if delayMS < 0 {
			delayMS = 0
		}
		delayFrames := int(delayMS * float64(p.rate) / 1000)
		v.delay += delayFrames
		if bv != nil {
			bv.delayFrames = delayFrames
			bv.detuneCents = bandHash01(cfg.Seed, uint64(i), seq, 2) * detune
		}
		cents := 0.0
		if bv != nil {
			cents = bv.detuneCents
		}
		if cents != 0 {
			for j, index := range v.zones {
				if index >= 0 {
					_ = v.attack[j].Retune(note, v.attack[j].params.FineTuneCents+cents)
				}
			}
			v.tuneCents += cents
		}
		// Mono-safe seating with the engine pan sign: positive pan seats
		// right (left attenuates, right stays at unity relative level),
		// negative pan seats left. Energy normalization scales both.
		pos := 0.0
		if cfg.Desks > 1 {
			pos = (float64(i)/float64(cfg.Desks-1)*2 - 1) * panSpread
		}
		if bv != nil {
			bv.pan = pos
		}
		if pos > 0 {
			v.mixL *= 1 - float64(.5*pos)
		} else if pos < 0 {
			v.mixR *= 1 + float64(.5*pos)
		}
		v.mixL *= norm
		v.mixR *= norm
		// Independent loop phase, applied post-attack inside the loop by
		// bandMix. Seeking here would skip the recorded attack, so the
		// desk starts at the region start like every other voice.
		if bv != nil {
			bv.loopPhase = float64(bandHash01(cfg.Seed, uint64(i), seq, 3)*.5) + .5
			bv.loopPhasePend = true
			v.needsBandMix = true
		}
		scratch[n] = h
		n++
	}
	copy(dst, scratch[:n])
	return dst[:n], nil
}

// NoteOnEnsemble is NoteOnEnsembleInto with a freshly allocated handle
// slice, kept for callers that do not own a destination buffer.
func (p *Instrument) NoteOnEnsemble(note, velocity uint8, cfg SectionDeskConfig, accent bool) ([]Handle, error) {
	var scratch [16]Handle
	filled, err := p.NoteOnEnsembleInto(scratch[:], note, velocity, cfg, accent)
	if len(filled) == 0 {
		return nil, err
	}
	handles := make([]Handle, len(filled))
	copy(handles, filled)
	return handles, err
}

// CrossZoneLegato phrases h into a new note, even across a recorded zone
// boundary: a looped predecessor crossfades into the new take over JoinMS
// (within the release grace window) instead of failing or reattacking.
// cents is a small fine-tune offset applied to the new note.
func (p *Instrument) CrossZoneLegato(h Handle, note uint8, cents float64) (Handle, error) {
	old := p.owned(h)
	if old == nil || !finite(cents) || math.Abs(cents) > 100 {
		return Handle{}, validationError("invalid sample legato handle or tuning")
	}
	velocity := old.velocity
	nh, err := p.NoteOnArticulated(note, velocity, expression.Legato, h)
	if err != nil {
		return Handle{}, err
	}
	if nh.ID == 0 {
		return Handle{}, validationError("sample note has no attack zone")
	}
	nv := p.owned(nh)
	if nv == nil {
		return nh, nil
	}
	if cents != 0 {
		for j, index := range nv.zones {
			if index >= 0 {
				_ = nv.attack[j].Retune(note, nv.attack[j].params.FineTuneCents+cents)
			}
		}
		if bv := p.bandVoiceAt(nh.Slot); bv != nil {
			for i := 0; i < bv.nLayers; i++ {
				_ = bv.bandLayers()[i].voice.Retune(note, bv.bandLayers()[i].voice.params.FineTuneCents+cents)
			}
		}
		nv.tuneCents += cents
	}
	// If the core join did not take (release grace expired, non-looped
	// take), still phrase across with the band crossfade rather than
	// leaving the predecessor ringing under the new note.
	if nh.Slot != h.Slot && old.active && !old.off && !old.choked {
		p.bandReleaseStart(old)
		p.bandPhraseJoin(old, nv)
	}
	return nh, nil
}
