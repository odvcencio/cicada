//go:build tinygo && (modular || band)

package sample

type notePhrase struct{}

func (*notePhrase) start(Phrasing, int, uint64, int, *instrumentVoice, bool) {}
func (*notePhrase) active() bool                                             { return false }
func (*notePhrase) shape(*Phrasing, *bandVoice, bool) (float64, float64)     { return 1, 0 }

func (*notePhrase) vibratoRate(hz float32) float32 { return hz }
