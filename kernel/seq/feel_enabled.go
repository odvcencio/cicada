//go:build !tinygo

package seq

// FeelEnabled keeps pattern feel (nudge and lane swing) out of portable
// (TinyGo) kernels, whose images refuse it; native builds apply it.
const FeelEnabled = true

// patternFeel holds the timing offsets a pattern adds to its steps.
type patternFeel struct {
	// DelayTicks delays every step. It is never negative: the project
	// compiler turns an early nudge into a later start for the other patterns.
	DelayTicks uint16 `json:",omitempty"`
	// LaneSwing is the lane's swing permille plus one. Zero means "use
	// SwingPermille".
	LaneSwing uint16 `json:",omitempty"`
}

// SetFeel sets the pattern's delay in ticks and its lane swing (permille plus
// one, or zero for the pattern's swing).
func SetFeel(p *Pattern, delayTicks, laneSwing uint16) {
	p.DelayTicks, p.LaneSwing = delayTicks, laneSwing
}

// HasFeel reports whether the pattern carries a delay or a lane swing.
func HasFeel(p *Pattern) bool {
	return p.DelayTicks != 0 || p.LaneSwing != 0
}

// FeelDelay returns how many ticks a step starts after its grid line: the
// pattern's delay, plus the swing delay on an odd step. It uses integer
// arithmetic only.
func FeelDelay(p *Pattern, step int64) int64 {
	delay := int64(p.DelayTicks)
	if step&1 != 0 {
		swing := int64(p.SwingPermille)
		if p.LaneSwing != 0 {
			swing = int64(p.LaneSwing) - 1
		}
		delay += (p.GridTicks()*swing + 500) / 1000
	}
	return delay
}

func validateFeel(p *Pattern) error {
	if p.LaneSwing > 501 {
		return validationError("lane swing must be 0 to 500 permille")
	}
	if !HasFeel(p) {
		return nil
	}
	if p.Performance != nil {
		return validationError("a performance cannot contain pattern feel")
	}
	grid := p.GridTicks()
	if FeelDelay(p, 1) >= grid || FeelDelay(p, 0) >= grid {
		return validationError("pattern feel delays a step past the next step")
	}
	return nil
}

// FeelEqual reports whether two patterns store the same feel.
func FeelEqual(a, b *Pattern) bool { return a.patternFeel == b.patternFeel }
