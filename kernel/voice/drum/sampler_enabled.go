//go:build !tinygo || band

package drum

// samplerLanesEnabled keeps pack-backed kit lanes out of portable (TinyGo)
// kernels, whose images refuse them; native builds and the band kernel play them.
const samplerLanesEnabled = true
