package engine

import (
	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/kernel/voice/sample"
)

// PackFactory contains only verified immutable PCM and a bounded instrument
// map. Native, offline and worklet engines each construct their own owner.
type PackFactory struct {
	Zones    []sample.Zone
	Config   sample.InstrumentConfig
	Phrasing sample.Phrasing
	// Players multiplies a pitched gate within the reserved voice pool.
	Players int
	// SamplerName and ManifestPath are optional cold-path diagnostic
	// metadata. They name the sampler and the pack manifest a zone miss
	// came from; they never affect rendering.
	SamplerName  string
	ManifestPath string
}

// NewSamplerBank builds a voice pool that several drum kit lanes share.
func (p *PackFactory) NewSamplerBank(rate int) (*drum.SamplerBank, error) {
	inst, err := sample.NewInstrument(rate, p.Zones, p.Config)
	if err != nil {
		return nil, err
	}
	bank := drum.NewSamplerBank(inst)
	initBankDiagMeta(p, bank)
	return bank, nil
}

func (p *PackFactory) VoiceCount() int { return p.Config.Voices }
func (p *PackFactory) NewStereoVoice(rate int) (StereoVoice, error) {
	if packSectionsEnabled && (p.Players != 0 && p.Players != 1 || p.Phrasing.Enabled()) {
		return p.newSectionVoice(rate)
	}
	inst, err := sample.NewInstrument(rate, p.Zones, p.Config)
	if err != nil {
		return nil, err
	}
	v := &packVoice{instrument: inst}
	v.initDiagMeta(p)
	return v, nil
}

type packVoice struct {
	instrument *sample.Instrument
	section    packSection
	notes      [sample.MaxVoices]packNote
	last       packNote
	packDiagMeta
}

type packNote struct {
	handle sample.Handle
	owner  graph.Cohort
}

func (v *packVoice) NextStereo() (float32, float32) { return v.instrument.NextStereo() }
func (v *packVoice) playable(note, velocity uint8, articulation expression.Articulation) bool {
	return v.instrument.HasArticulatedZone(note, velocity, articulation)
}
func (v *packVoice) NoteOn(note, velocity uint8) error {
	return v.noteOnCohort(note, velocity, graph.Cohort{}, expression.Sustain)
}
func (v *packVoice) noteOnCohort(note, velocity uint8, owner graph.Cohort, articulation expression.Articulation) error {
	if v.section.active() {
		return v.playSection(note, velocity, owner, articulation)
	}
	var preceding sample.Handle
	if sampleExpressionEnabled && articulation == expression.Legato && v.last.owner.Generation == owner.Generation {
		preceding = v.last.handle
	}
	h, err := v.instrument.NoteOnArticulated(note, velocity, articulation, preceding)
	if err != nil {
		return v.onNoteMiss(err, note, velocity)
	}
	if h.ID != 0 {
		// A stolen slot takes its new owner immediately. A late release can
		// only match the original cohort and cannot stop the replacement.
		entry := packNote{handle: h, owner: owner}
		v.notes[h.Slot] = entry
		if sampleExpressionEnabled {
			v.last = entry
		}
	}
	return err
}
func (v *packVoice) setCohortExpression(owner graph.Cohort, params expression.Params) error {
	for _, note := range v.notes {
		if note.handle.ID != 0 && note.owner == owner {
			if err := v.instrument.SetExpression(note.handle, params); err != nil {
				return err
			}
			if !v.section.active() {
				return nil
			}
		}
	}
	return nil
}
func (v *packVoice) NoteOff() { v.releaseCohort(graph.Cohort{}) }
func (v *packVoice) releaseCohort(owner graph.Cohort) {
	for i := range v.notes {
		note := &v.notes[i]
		if note.handle.ID != 0 && note.owner == owner {
			v.instrument.NoteOff(note.handle)
			*note = packNote{}
		}
	}
}
func (v *packVoice) releaseLive() {
	for i := range v.notes {
		note := &v.notes[i]
		if note.handle.ID != 0 && note.owner.Generation == graph.LiveGeneration {
			v.instrument.NoteOff(note.handle)
			*note = packNote{}
		}
	}
	v.section.clear(true)
	if sampleExpressionEnabled && v.last.owner.Generation == graph.LiveGeneration {
		v.last = packNote{}
	}
}
func (v *packVoice) Reset() {
	v.instrument.Reset()
	clear(v.notes[:])
	v.section.clear(false)
	if sampleExpressionEnabled {
		v.last = packNote{}
	}
	v.clearZoneMiss()
}
func (v *packVoice) SelectSlot(uint8, int64, bool) error { return nil }
func (v *packVoice) Play() error                         { return nil }
