//go:build !tinygo || band

package engine

import "m31labs.dev/cicada/kernel/voice/drum"

// errPackZoneMissing is the static render-path error for an attack-zone miss.
// Per-note detail lives on the voice (missingNote/missingVelocity), so a miss
// allocates nothing; MissingZoneDiagnostic formats it off the audio thread.
var errPackZoneMissing = engineError("sample pack note has no attack zone")

type packDiagMeta struct {
	samplerName     string
	manifestPath    string
	missingNote     uint8
	missingVelocity uint8
	missingZone     bool
}

func initBankDiagMeta(p *PackFactory, bank *drum.SamplerBank) {
	bank.SamplerName = p.SamplerName
	bank.ManifestPath = p.ManifestPath
}

func (v *packVoice) initDiagMeta(p *PackFactory) {
	v.samplerName = p.SamplerName
	v.manifestPath = p.ManifestPath
}

func (v *packVoice) onNoteMiss(err error, note, velocity uint8) error {
	if !v.instrument.HasAttackZone(note, velocity) {
		v.missingNote, v.missingVelocity, v.missingZone = note, velocity, true
		return errPackZoneMissing
	}
	return err
}

func (v *packVoice) clearZoneMiss() {
	v.missingNote, v.missingVelocity, v.missingZone = 0, 0, false
}
