//go:build !tinygo

package kernelimage

import (
	"fmt"

	"m31labs.dev/cicada/kernel/fx"
)

// validatePortableComp refuses a compressor outside the portable kernel's
// range. The encoder runs as host code, where fx.CompParams.Validate takes the
// wider native range, so it checks the portable limits itself.
func validatePortableComp(p *fx.CompParams) error {
	const text = "compressor settings outside the portable range (threshold -40 dB, ratio 20, attack 0.1 ms) are not supported in portable browser images: "
	switch {
	case p.Threshold < fx.CompPortableThresholdMinDB:
		return imageError(text + fmt.Sprintf("threshold is %g dB", p.Threshold))
	case p.Ratio > fx.CompPortableRatioMax:
		return imageError(text + fmt.Sprintf("ratio is %g", p.Ratio))
	case p.AttackMs < fx.CompPortableAttackMinMs:
		return imageError(text + fmt.Sprintf("attack is %g ms", p.AttackMs))
	}
	return nil
}
