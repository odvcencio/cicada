package kernelimage

import (
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/expression"
)

// SamplerExpressionFlag selects the modular kernel for expressive live input.
const SamplerExpressionFlag uint32 = 1 << 4

func hasSamplerExpression(cfg *engine.Config) bool {
	for i := 0; i < cfg.Tracks; i++ {
		if cfg.Track[i].Kind == engine.VoiceSample {
			return true
		}
		if pack, ok := cfg.Track[i].Prepared.(*engine.PackFactory); ok && pack != nil && hasRecordedTechniques(pack) {
			return true
		}
		if cfg.Track[i].Kind == engine.VoicePrepared && i < len(cfg.Patterns) {
			for _, pattern := range cfg.Patterns[i].Slots {
				if pattern.Performance == nil {
					continue
				}
				for _, note := range pattern.Performance.Notes {
					if note.Articulation != expression.Sustain || len(note.Expressions) != 0 {
						return true
					}
				}
			}
		}
	}
	return false
}
