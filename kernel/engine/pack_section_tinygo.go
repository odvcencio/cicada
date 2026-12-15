//go:build tinygo

package engine

import (
	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/graph"
)

const packSectionsEnabled = false

// The image writer refuses sections before they reach the portable ABI.
type packSection struct{}

func (packSection) active() bool { return false }
func (packSection) clear(bool)   {}
func (*PackFactory) newSectionVoice(int) (StereoVoice, error) {
	return nil, engineError("native section required")
}
func (*packVoice) playSection(uint8, uint8, graph.Cohort, expression.Articulation) error { return nil }
