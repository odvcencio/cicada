//go:build tinygo

package kernelimage

import "m31labs.dev/cicada/kernel/fx"

// The portable kernel's compressor already validates against the portable
// range, so there is nothing more to check.
func validatePortableComp(p *fx.CompParams) error { return nil }
