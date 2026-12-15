//go:build !tinygo

package sample

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/expression"
)

// Identical takes with no detuning expose a phase-locked entrance. At the
// same total mix gain, 16 independent readers should approach 1/16 of the
// power of 16 aligned copies. Average several deterministic entrances.
func TestSeatedJoinedPower(t *testing.T) {
	z := mappedZone(0, 64, 0, 0, 1, false)
	z.Region.LoopStart, z.Region.Crossfade = 1024, 128
	for i := range z.Region.Left {
		z.Region.Left[i] = float32(.5 * math.Sin(2*math.Pi*float64(i)/64))
	}
	const players = 16
	cfg := DefaultInstrumentConfig()
	cfg.Voices = 2 * players
	p := newMapped(t, []Zone{z}, cfg)
	var prior [players]Handle
	play := func() [12]float64 {
		p.Reset()
		prior = [players]Handle{}
		var powers [12]float64
		for n := -1; n < len(powers); n++ {
			for seat, last := range prior {
				h, err := p.NoteOnSeated(60, 127, expression.Legato, last, 1.0/players, 1.0/players)
				if err != nil {
					t.Fatal(err)
				}
				prior[seat] = h
			}
			// Wait past the 36 ms fade. The window spans whole cycles.
			for i := 0; i < 2048; i++ {
				p.NextStereo()
			}
			for i := 0; i < 256; i++ {
				l, _ := p.NextStereo()
				if n >= 0 {
					powers[n] += float64(l) * float64(l) / 256
				}
			}
		}
		return powers
	}
	first := play()
	if first != play() {
		t.Fatal("section changed on reset")
	}
	var sum float64
	for _, power := range first {
		sum += power
	}
	const aligned = .5 * .5 / 2
	ratio := sum / float64(len(first)) / aligned
	t.Logf("joined power relative to unison %.2f dB", 10*math.Log10(ratio))
	if !(ratio > .015 && ratio < .20) {
		t.Fatalf("joined power %g of aligned unison", ratio)
	}
}

func TestSeatedJoinMovesPressureLayersTogether(t *testing.T) {
	soft := mappedZone(.25, 32, 0, 0, 1, false)
	loud := mappedZone(.75, 96, 0, 0, 1, false)
	soft.Region.LoopStart, loud.Region.LoopStart = 800, 800
	soft.Region.Crossfade, loud.Region.Crossfade = 100, 100
	p := newMapped(t, []Zone{soft, loud}, DefaultInstrumentConfig())
	trigger := func(last Handle) Handle {
		h, err := p.NoteOnSeated(60, 32, expression.Legato, last, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	first := trigger(Handle{})
	if got := p.owned(first).attack[0].phase; got != 0 {
		t.Fatalf("cold entrance skipped to %g", got)
	}
	settled(p)
	h := trigger(first)
	b := p.bandVoiceAt(h.Slot)
	if b.nLayers != 1 {
		t.Fatalf("got %d standby layers", b.nLayers)
	}
	pos := p.owned(h).attack[0].phase
	if pos < 900 || pos >= 8192 || b.layers[0].voice.phase != pos {
		t.Fatalf("joined positions %g and %g", pos, b.layers[0].voice.phase)
	}
	p.Reset()
	if got := p.owned(trigger(h)).attack[0].phase; got != 0 {
		t.Fatalf("stale handle skipped the attack to %g", got)
	}
}
