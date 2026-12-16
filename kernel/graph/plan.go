//go:build !tinygo

package graph

const planned = true

// Keep node numbers stable for automation and state. Constants and the
// sample rate have no per-frame work. SetConstant writes through to values.
type executionPlan struct {
	steps [MaxNodes]uint8
	count uint8
}

func (v *Voice) preparePlan() {
	v.count = 0
	for i := uint8(0); i < v.program.Len; i++ {
		n := &v.program.Nodes[i]
		switch n.Op {
		case SampleRate:
			v.values[i] = v.sampleRate
		case Constant:
			v.values[i] = n.Value
		default:
			v.steps[v.count] = i
			v.count++
		}
	}
}

func (v *Voice) stepCount() uint8      { return v.count }
func (v *Voice) stepAt(pc uint8) uint8 { return v.steps[pc&(MaxNodes-1)] }
