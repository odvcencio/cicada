//go:build tinygo

package seq

// FeelEnabled is false in portable (TinyGo) kernels, whose images refuse
// pattern feel.
const FeelEnabled = false

type patternFeel struct{}

// SetFeel does nothing in portable kernels.
func SetFeel(p *Pattern, delayTicks, laneSwing uint16) {}

// HasFeel is always false in portable kernels.
func HasFeel(p *Pattern) bool { return false }

// FeelDelay is always zero in portable kernels.
func FeelDelay(p *Pattern, step int64) int64 { return 0 }

func validateFeel(p *Pattern) error { return nil }

// FeelEqual is always true in portable kernels.
func FeelEqual(a, b *Pattern) bool { return true }
