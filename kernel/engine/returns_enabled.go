//go:build !tinygo

package engine

// returnsEnabled lets TinyGo drop every extra-return call site. Portable images
// refuse a score with more than one reverb return before an engine is built.
const returnsEnabled = true

type extraReturnTapFrame struct {
	ExtraReturns [MaxReturns - 2]Stereo
}

func (t *TapFrame) recordExtraReturn(slot uint8, left, right float32) {
	if slot >= 2 && slot < MaxReturns {
		t.ExtraReturns[slot-2] = Stereo{left, right}
	}
}
