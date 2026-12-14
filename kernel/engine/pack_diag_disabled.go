//go:build tinygo && !band

package engine

import "m31labs.dev/cicada/kernel/voice/drum"

type packDiagMeta struct{}

func initBankDiagMeta(*PackFactory, *drum.SamplerBank) {}

func (v *packVoice) initDiagMeta(*PackFactory) {}

func (v *packVoice) onNoteMiss(err error, _, _ uint8) error { return err }

func (v *packVoice) clearZoneMiss() {}
