//go:build !tinygo

package engine

import (
	"reflect"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
)

// feelNoteOns plays the configuration and returns the tick of every note-on.
func feelNoteOns(t *testing.T, cfg Config, blocks int) []int64 {
	t.Helper()
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.meterRate = 0
	if !e.PushBatch([]cmd.Command{{Op: cmd.OpSelectPattern, Track: 0, Index: 0}, {Op: cmd.OpPlay, Track: 0xff}}) {
		t.Fatal("command batch rejected")
	}
	var left, right [128]float32
	var ticks []int64
	var message cmd.Message
	for block := 0; block < blocks; block++ {
		e.Render(left[:], right[:])
		for e.Poll(&message) {
			if message.Kind == cmd.Fault {
				t.Fatalf("engine fault %d", message.A)
			}
			if message.Kind == cmd.NoteOn {
				ticks = append(ticks, message.Tick)
			}
		}
	}
	return ticks
}

func feelStep(t *testing.T, note uint8) uint32 {
	t.Helper()
	v, err := seq.PackStep(seq.Step{Note: note, Gate: true, Ratchet: 1, Probability: 100, Velocity: 100})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestEngineFeelOnsets(t *testing.T) {
	t.Run("melodic delay and swing", func(t *testing.T) {
		cfg := Config{SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 4, BPMMilli: 120_000, Seed: 4242}
		cfg.Track[0].Kind = VoiceAcid
		pattern := seq.Pattern{Len: 8, SwingPermille: 80, GatePercent: 55, Seed: cfg.Seed}
		seq.SetFeel(&pattern, 10, 0)
		for _, step := range []int{0, 1, 2, 5} {
			pattern.Steps[step] = feelStep(t, 45)
		}
		cfg.Patterns = []PatternBank{{}}
		cfg.Patterns[0].Slots[0] = pattern
		got := feelNoteOns(t, cfg, 400)
		want := []int64{10, 240 + 10 + 19, 480 + 10, 1200 + 10 + 19}
		if len(got) < len(want) || !reflect.DeepEqual(got[:len(want)], want) {
			t.Fatalf("note-on ticks %v, want %v", got, want)
		}
	})
	t.Run("drum lane swing replaces the pattern's", func(t *testing.T) {
		cfg := Config{SampleRate: 48_000, MaxBlock: 128, Tracks: 1, MaxVoices: 12, BPMMilli: 120_000, Seed: 4242}
		cfg.Track[0].Kind = VoiceDrums
		pattern := seq.Pattern{Len: 8, SwingPermille: 80, GatePercent: 55, Seed: cfg.Seed}
		cfg.Patterns = []PatternBank{{}}
		cfg.Patterns[0].Slots[0] = pattern
		cfg.Patterns[0].Drums = new([16][drum.LaneCount]seq.Pattern)
		for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
			cfg.Patterns[0].Drums[0][lane] = pattern
		}
		bd := &cfg.Patterns[0].Drums[0][drum.BD]
		bd.Steps[0], bd.Steps[1] = feelStep(t, uint8(drum.BD)), feelStep(t, uint8(drum.BD))
		seq.SetFeel(bd, 20, 481) // 480 permille of a 240-tick step is 115 ticks
		got := feelNoteOns(t, cfg, 400)
		want := []int64{20, 240 + 20 + 115}
		if len(got) < len(want) || !reflect.DeepEqual(got[:len(want)], want) {
			t.Fatalf("note-on ticks %v, want %v", got, want)
		}
	})
}
