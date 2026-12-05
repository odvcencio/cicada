//go:build !tinygo || band

package engine

// kitSamplerEnabled keeps pack-backed kit lanes out of portable kernels.
const kitSamplerEnabled = true
