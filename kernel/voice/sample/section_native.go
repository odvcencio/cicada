//go:build !tinygo

package sample

import "m31labs.dev/cicada/kernel/expression"

// NoteOnSeated applies the player's stereo position through both the
// articulated attack and the release of the same sample voice.
func (p *Instrument) NoteOnSeated(note, velocity uint8, a expression.Articulation, prior Handle, left, right float64) (Handle, error) {
	h, err := p.noteOn(note, velocity, left, right, a, prior)
	if err != nil || h.ID == 0 || a != expression.Legato {
		return h, err
	}
	v := &p.voices[h.Slot]
	// Only a successful join replaces the recorded attack with a fade-in.
	// A missing, stolen or expired predecessor still needs the real attack.
	if v.attackMS == 0 {
		return h, nil
	}
	// Starting an entire desk on the same loop sample produces a coherent
	// transient. Enter the sustain at a different position per player, before
	// the first output frame. Use the current humanization state without
	// advancing it, so later attacks and round-robin choices are unchanged.
	phase := .5 + float64(.5*bandHash01(p.random, uint64(note), uint64(velocity), 3))
	for i, z := range v.zones {
		if z >= 0 {
			bandApplyLoopPhase(&v.attack[i], phase)
		}
	}
	// Pressure may bring in a muted dynamic layer mid-slur. Give it the
	// same relative position instead of bringing back the recorded attack.
	if b := p.bandVoiceAt(h.Slot); b != nil {
		for i := 0; i < b.nLayers; i++ {
			reader := &b.layers[i].voice
			if reader.region.Loop {
				reader.phase = float64(reader.region.LoopStart)
				bandApplyLoopPhase(reader, phase)
			}
		}
	}
	return h, nil
}
