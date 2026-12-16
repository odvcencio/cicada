//go:build tinygo

package sample

// The image encoder rejects native phrasing settings before playback.
type Phrasing struct{}

func (Phrasing) Enabled() bool { return false }
