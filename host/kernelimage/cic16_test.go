package kernelimage_test

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
)

func TestCIC16PatternCommandsRefuseTimingAndHumanize(t *testing.T) {
	cfg := firstAcidConfig(t)
	loaded := cfg.Patterns[0].Slots[0]
	if loaded.Len == 0 {
		t.Fatal("fixture slot is empty")
	}

	cases := []struct {
		name   string
		mutate func(*seq.Pattern)
		want   string
		loaded bool
	}{
		{name: "replacement nudge", mutate: func(p *seq.Pattern) { seq.SetFeel(p, 6, 0) }, want: "nudge"},
		{name: "replacement lane swing", mutate: func(p *seq.Pattern) { seq.SetFeel(p, 0, 481) }, want: "lane swing"},
		{name: "replacement humanize", mutate: func(p *seq.Pattern) { p.Humanize = 9 }, want: "humanize"},
		{name: "loaded nudge", mutate: func(p *seq.Pattern) { seq.SetFeel(p, 6, 0) }, want: "nudge", loaded: true},
		{name: "loaded lane swing", mutate: func(p *seq.Pattern) { seq.SetFeel(p, 0, 481) }, want: "lane swing", loaded: true},
		{name: "loaded humanize", mutate: func(p *seq.Pattern) { p.Humanize = 9 }, want: "humanize", loaded: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := cfg
			replacement := loaded
			subject := &replacement
			if tc.loaded {
				target.Patterns = append([]engine.PatternBank(nil), cfg.Patterns...)
				subject = &target.Patterns[0].Slots[0]
			}
			tc.mutate(subject)
			if err := subject.Validate(); err != nil {
				t.Fatalf("fixture invalid: %v", err)
			}
			commands, err := kernelimage.PatternCommands(replacement, &target, 0, 0, ^uint32(0))
			if err == nil {
				t.Fatalf("lossy upload accepted with %d commands", len(commands))
			}
			if len(commands) != 0 {
				t.Fatalf("refusal emitted %d commands", len(commands))
			}
			if !strings.Contains(strings.ToLower(err.Error()), tc.want) {
				t.Fatalf("refusal %q does not name field %q", err.Error(), tc.want)
			}
			if !strings.Contains(err.Error(), "track 0") || !strings.Contains(err.Error(), "slot 0") {
				t.Fatalf("refusal %q does not identify track and slot", err.Error())
			}
			if tc.loaded && !strings.Contains(strings.ToLower(err.Error()), "loaded") {
				t.Fatalf("refusal %q does not name the loaded slot as the source", err.Error())
			}
		})
	}
}

func TestCIC16PatternCommandsKeepCarriedTiming(t *testing.T) {
	cfg := firstAcidConfig(t)
	loaded := cfg.Patterns[0].Slots[0]

	commands, err := kernelimage.PatternCommands(loaded, &cfg, 0, 0, ^uint32(0))
	if err != nil || len(commands) == 0 {
		t.Fatalf("supported pattern refused: %v (%d commands)", err, len(commands))
	}

	gridded := loaded
	gridded.StepTicks = 480
	commands, err = kernelimage.PatternCommands(gridded, &cfg, 0, 0, uint32(kernelimage.GridCapability))
	if err != nil {
		t.Fatalf("grid carried by OpSetPatternMeta refused: %v", err)
	}
	found := false
	for _, c := range commands {
		if c.Op == cmd.OpSetPatternMeta && c.Index == 480 {
			found = true
		}
	}
	if !found {
		t.Fatal("upload did not carry the 480-tick grid in OpSetPatternMeta")
	}
}
