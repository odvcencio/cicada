package kernelimage_test

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
)

func TestEncodeRefusesPatternFeel(t *testing.T) {
	const want = "portable images have no pattern nudge or lane swing"
	cfg := firstAcidConfig(t)
	if _, err := kernelimage.Encode(cfg); err != nil {
		t.Fatalf("baseline refused: %v", err)
	}
	slotCfg, laneCfg := firstAcidConfig(t), firstAcidConfig(t)
	slotDone, laneDone := false, false
	for track := range slotCfg.Patterns {
		for slot := range slotCfg.Patterns[track].Slots {
			if slotCfg.Patterns[track].Slots[slot].Len == 0 || slotDone || slotCfg.Patterns[track].Drums != nil {
				continue
			}
			seq.SetFeel(&slotCfg.Patterns[track].Slots[slot], 6, 0)
			slotDone = true
		}
		if drums := laneCfg.Patterns[track].Drums; drums != nil && !laneDone {
			for slot := range drums {
				if laneCfg.Patterns[track].Slots[slot].Len != 0 {
					seq.SetFeel(&drums[slot][drum.SD], 0, 481)
					laneDone = true
					break
				}
			}
		}
	}
	if !slotDone || !laneDone {
		t.Fatalf("fixture has no pattern to change: slot %v lane %v", slotDone, laneDone)
	}
	_, slotErr := kernelimage.Encode(slotCfg)
	_, laneErr := kernelimage.Encode(laneCfg)
	for name, err := range map[string]error{"slot pattern": slotErr, "drum lane": laneErr} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", name, err, want)
		}
	}
}
