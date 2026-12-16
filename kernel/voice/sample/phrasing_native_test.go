//go:build !tinygo

package sample

import (
	"m31labs.dev/cicada/kernel/expression"
	"math"
	"testing"
)

func TestRecordedPressureSingleLayer(t *testing.T) {
	p := newMapped(t, []Zone{mappedZone(.5, 64, 0, 0, 1, false)}, DefaultInstrumentConfig())
	baseline := settledLevel(t, p, 100, false)
	if err := p.SetPhrasing(Phrasing{PressureDepth: 1}); err != nil {
		t.Fatal(err)
	}
	if result := settledLevel(t, p, 100, false); result != baseline {
		t.Fatalf("no gesture: %.8g, originally %.8g", result, baseline)
	}
	p.Reset()
	h, err := p.NoteOn(60, 100)
	if err != nil {
		t.Fatal(err)
	}
	gesture := func(value float32) {
		if err := p.SetExpression(h, expression.Params{Set: true, Pressure: value, Timbre: .5}); err != nil {
			t.Fatal(err)
		}
	}
	gesture(0)
	soft := float64(settled(p))
	gesture(1)
	next := float64(settled(p))
	for i := 0; i < 60; i++ {
		settled(p)
	}
	open := float64(settled(p))
	if !(soft > 0 && soft < baseline*.25 && next > soft && next < baseline*.4 && math.Abs(open-baseline) < .002) {
		t.Fatalf("pressure response: %v -> %v -> %v, expected %v", soft, next, open, baseline)
	}
	for _, bad := range []Phrasing{{PressureDepth: math.NaN()}, {Independence: -1}, {Breath: 1.1}} {
		if p.SetPhrasing(bad) == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestRecordedBreathJoins(t *testing.T) {
	z := mappedZone(.4, 64, 0, 0, 1, false)
	z.Region.LoopStart, z.Region.Crossfade = 512, 64
	p := newMapped(t, []Zone{z}, DefaultInstrumentConfig())
	if err := p.SetPhrasing(Phrasing{Breath: 1}); err != nil {
		t.Fatal(err)
	}
	first, err := p.NoteOnArticulated(60, 96, expression.Marcato, Handle{})
	if err != nil {
		t.Fatal(err)
	}
	settled(p)
	if a := p.bandVoiceAt(first.Slot).phrase.air; !(a > 0 && a < .2) {
		t.Fatalf("no breath on detached attack: %g", a)
	}
	for i := 0; i < 64; i++ {
		settled(p)
	}
	joined, err := p.NoteOnArticulated(61, 96, expression.Legato, first)
	if err != nil {
		t.Fatal(err)
	}
	b := p.bandVoiceAt(joined.Slot)
	if b.phrase.air != 1 {
		t.Fatal("slur repeated the detached breath")
	}
	settled(p)
	p.NoteOff(joined)
	settled(p)
	if !(b.phrase.air < 1 && b.phrase.air > .8) {
		t.Fatalf("breath did not taper: %g", b.phrase.air)
	}
}

func TestRecordedIndependentPhrasing(t *testing.T) {
	p := newMapped(t, []Zone{mappedZone(.5, 64, 0, 0, 1, false)}, DefaultInstrumentConfig())
	if err := p.SetPhrasing(Phrasing{Independence: 1, PressureDepth: .5, Breath: .7}); err != nil {
		t.Fatal(err)
	}
	play := func() [4]float64 {
		p.Reset()
		var seats [2]*bandVoice
		for i := range seats {
			h, err := p.NoteOnSeated(60, 100, expression.Sustain, Handle{}, .5, .5)
			if err != nil {
				t.Fatal(err)
			}
			seats[i] = p.bandVoiceAt(h.Slot)
		}
		for i := 0; i < 90; i++ {
			settled(p)
		}
		a, b := seats[0].phrase.movement, seats[1].phrase.movement
		for i := 0; i < 270; i++ {
			settled(p)
		}
		return [4]float64{a, b, seats[0].phrase.movement, seats[1].phrase.movement}
	}
	got := play()
	if got[0] == got[1] || got[0] == got[2] || got[1] == got[3] || got != play() {
		t.Fatalf("expected independent repeatable curves: %v", got)
	}
	if n := testing.AllocsPerRun(20, func() { settled(p) }); n != 0 {
		t.Fatalf("allocated %g times", n)
	}
}

func BenchmarkRecordedPhrasing(b *testing.B) {
	for _, tc := range []struct {
		name string
		cfg  Phrasing
	}{{"original", Phrasing{}}, {"shaped", Phrasing{PressureDepth: .8, Breath: .6, Independence: .75}}} {
		b.Run(tc.name, func(b *testing.B) {
			c := DefaultInstrumentConfig()
			c.Voices = 16
			p, err := NewInstrument(48000, []Zone{mappedZone(.5, 64, 0, 0, 1, false)}, c)
			if err != nil {
				b.Fatal(err)
			}
			if err := p.SetPhrasing(tc.cfg); err != nil {
				b.Fatal(err)
			}
			for i := 0; i < 16; i++ {
				h, err := p.NoteOnSeated(60, 96, expression.Sustain, Handle{}, .0625, .0625)
				if err != nil {
					b.Fatal(err)
				}
				if err = p.SetExpression(h, expression.Params{Set: true, Timbre: .5, Pressure: .64}); err != nil {
					b.Fatal(err)
				}
			}
			var l, r [128]float32
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				p.Render(l[:], r[:])
			}
		})
	}
}

func TestRecordedVibratoSharesRateAcrossLayersNotPlayers(t *testing.T) {
	cfg := DefaultInstrumentConfig()
	cfg.Voices = 4
	p := newMapped(t, []Zone{mappedZone(.25, 32, 0, 0, 1, false), mappedZone(.7, 96, 0, 0, 1, false)}, cfg)
	play := func(amount float64) [2]float32 {
		p.Reset()
		if err := p.SetPhrasing(Phrasing{Independence: amount}); err != nil {
			t.Fatal(err)
		}
		var rates [2]float32
		for i := range rates {
			h, err := p.NoteOnSeated(60, 32, expression.Sustain, Handle{}, .5, .5)
			if err != nil {
				t.Fatal(err)
			}
			b := p.bandVoiceAt(h.Slot)
			if b.nLayers != 1 {
				t.Fatalf("want an idle second layer, got %d", b.nLayers)
			}
			control := expression.Params{Set: true, Timbre: .5, Pressure: .4, VibratoRateHz: 5, VibratoDepthCents: 12}
			for k := 0; k < 2; k++ {
				if err := p.SetExpression(h, control); err != nil {
					t.Fatal(err)
				}
				reader := p.owned(h).attack[0].expression
				if k == 0 {
					rates[i] = reader.VibratoRateHz
				}
				if rates[i] != reader.VibratoRateHz || rates[i] != b.layers[0].voice.expression.VibratoRateHz || reader.VibratoDepthCents != 12 || reader.PitchCents != 0 {
					t.Fatalf("layer pitch or rate changed: %+v", reader.Params)
				}
				renderFrames(p, 64)
				control.Pressure = .9
			}
			if rates[i] < 4.575 || rates[i] > 5.425 || b.phrase.vibratoRate(0) != 0 || b.phrase.vibratoRate(100) > 100 {
				t.Fatal("out-of-range vibrato")
			}
			if err := p.SetExpression(h, expression.Params{}); err != nil || p.owned(h).attack[0].expression.VibratoRateHz != 0 {
				t.Fatal("reset retained vibrato")
			}
		}
		return rates
	}
	if got := play(0); got != [2]float32{5, 5} {
		t.Fatalf("changed neutral playback: %v", got)
	}
	if got := play(1); got[0] == got[1] || got != play(1) {
		t.Fatalf("rates must be distinct and repeatable: %v", got)
	}
}
