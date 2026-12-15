//go:build !tinygo

package sample

import "m31labs.dev/cicada/kernel/expression"

// NoteOnSeated applies the player's stereo position through both the
// articulated attack and the release of the same sample voice.
func (p *Instrument) NoteOnSeated(note, velocity uint8, a expression.Articulation, prior Handle, left, right float64) (Handle, error) {
	return p.noteOn(note, velocity, left, right, a, prior)
}
