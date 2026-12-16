//go:build !tinygo

package engine

import (
	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/voice/sample"
)

const packSectionsEnabled = true

func (p *PackFactory) newSectionVoice(rate int) (StereoVoice, error) {
	config := p.Config
	section, err := preparePackSection(p.Players, &config)
	if err != nil {
		return nil, err
	}
	inst, err := sample.NewInstrument(rate, p.Zones, config)
	if err != nil {
		return nil, err
	}
	if p.Phrasing.Independence != 0 && p.Players < 2 {
		return nil, engineError("independent phrasing requires at least two players")
	}
	if err := inst.SetPhrasing(p.Phrasing); err != nil {
		return nil, err
	}
	v := &packVoice{instrument: inst, section: section}
	v.initDiagMeta(p)
	return v, nil
}

// Each chair remembers its own predecessor for a cross-zone slur. Handles
// carry the sample serial, so reusing a stolen slot cannot join another note.
type packSection struct {
	count       int
	last        [16]packNote
	left, right [16]float64
}

func (s *packSection) active() bool { return s.count > 1 }
func (s *packSection) clear(live bool) {
	for i := 0; i < s.count; i++ {
		if !live || s.last[i].owner.Generation == graph.LiveGeneration {
			s.last[i] = packNote{}
		}
	}
}
func preparePackSection(n int, config *sample.InstrumentConfig) (packSection, error) {
	var s packSection
	if n < 0 || n > len(s.last) || n > config.Voices {
		return s, engineError("invalid pack section size")
	}
	if n < 2 {
		return s, nil
	}
	s.count = n
	h := &config.Humanize
	h.Cents = max(h.Cents, 5.5)
	h.DelayMS = max(h.DelayMS, 18)
	h.Velocity = max(h.Velocity, 3)
	// A coherent unison sums in amplitude, decorrelated players sum in
	// power. Keep some headroom for sustained tones drifting back into phase.
	gain := 4 / float64(n+3)
	for i := 0; i < n; i++ {
		pan := .42 * (float64(2*i)/float64(n-1) - 1)
		s.left[i] = gain * (1 - max(0, pan))
		s.right[i] = gain * (1 + min(0, pan))
	}
	return s, nil
}
func (v *packVoice) playSection(note, velocity uint8, owner graph.Cohort, a expression.Articulation) error {
	s := &v.section
	for i := 0; i < s.count; i++ {
		var prior sample.Handle
		if a == expression.Legato && s.last[i].owner.Generation == owner.Generation {
			prior = s.last[i].handle
		}
		h, err := v.instrument.NoteOnSeated(note, velocity, a, prior, s.left[i], s.right[i])
		if err != nil {
			v.releaseCohort(owner)
			return v.onNoteMiss(err, note, velocity)
		}
		if h.ID != 0 {
			entry := packNote{handle: h, owner: owner}
			v.notes[h.Slot], s.last[i] = entry, entry
		}
	}
	return nil
}
