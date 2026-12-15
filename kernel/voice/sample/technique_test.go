package sample

import (
	"testing"

	"m31labs.dev/cicada/kernel/expression"
)

func TestTechniqueKeepsTakesPressureAndReleasesSeparate(t *testing.T) {
	var zones []Zone
	for g, a := range []expression.Articulation{expression.Sustain, expression.Spiccato, expression.Pizzicato, expression.Tremolo} {
		for _, release := range []bool{false, true} {
			for _, layer := range []uint8{32, 96} {
				for take := uint8(0); take < 2; take++ {
					z := mappedZone(float32(g+1)/8, layer, uint8(g), take, 2, release)
					z.Articulation = a
					zones = append(zones, z)
				}
			}
		}
	}
	p := newMapped(t, zones, DefaultInstrumentConfig())
	for _, step := range []struct {
		a    expression.Articulation
		take uint8
	}{{expression.Pizzicato, 0}, {expression.Spiccato, 0}, {expression.Legato, 0}, {expression.Pizzicato, 1}, {expression.Tremolo, 0}, {expression.Staccato, 1}} {
		h, err := p.NoteOnArticulated(60, 32, step.a, Handle{})
		if err != nil {
			t.Fatal(err)
		}
		v := &p.voices[h.Slot]
		if z := p.zones[v.zones[0]]; z.Articulation != step.a.Attack() || z.Position != step.take {
			t.Fatalf("%s selected %s take %d", step.a, z.Articulation, z.Position)
		}
		if err := p.SetExpression(h, expression.Params{Set: true, Pressure: 1, Timbre: .5}); err != nil {
			t.Fatal(err)
		}
		settled(p)
		p.NoteOff(h)
		bv := p.bandVoiceAt(h.Slot)
		for _, indices := range [][4]int{bv.planZone, bv.relZonePlan} {
			for _, i := range indices[:2] {
				if i < 0 || p.zones[i].Articulation != step.a.Attack() || p.zones[i].Position != step.take {
					t.Fatalf("%s crossed a technique or take boundary at zone %d", step.a, i)
				}
			}
		}
	}
}

func TestRecordedTechniqueRefusesMissingNotesAndSharedGroups(t *testing.T) {
	a := mappedZone(.1, 64, 0, 0, 1, false)
	b := mappedZone(.2, 64, 1, 0, 1, false)
	b.Articulation, b.KeyLow = expression.Pizzicato, 60
	p := newMapped(t, []Zone{a, b}, DefaultInstrumentConfig())
	if p.HasArticulatedZone(59, 100, expression.Pizzicato) || !p.HasAttackZone(59, 100) {
		t.Fatal("wrong key map")
	}
	if _, err := p.NoteOnArticulated(60, 100, expression.Tremolo, Handle{}); err == nil {
		t.Fatal("unrecorded technique played a sustain")
	}
	b.Group = a.Group
	if _, err := NewInstrument(48000, []Zone{a, b}, DefaultInstrumentConfig()); err == nil {
		t.Fatal("two techniques share a take counter")
	}
}

func TestRecordedTechniqueAllocs(t *testing.T) {
	a := mappedZone(.1, 64, 0, 0, 1, false)
	b := mappedZone(.2, 64, 1, 0, 1, false)
	b.Articulation = expression.Tremolo
	p := newMapped(t, []Zone{a, b}, DefaultInstrumentConfig())
	allocs := testing.AllocsPerRun(100, func() {
		h, err := p.NoteOnArticulated(60, 91, expression.Tremolo, Handle{})
		if err != nil {
			panic(err)
		}
		p.NextStereo()
		p.NoteOff(h)
		p.NextStereo()
	})
	if allocs != 0 {
		t.Fatalf("technique switch allocated %g objects", allocs)
	}
}

func TestOneShotKitKeepsEightVelocityLayers(t *testing.T) {
	var zones []Zone
	for i := 0; i < 8; i++ {
		z := mappedZone(.1, uint8(i*16+8), 1, 0, 1, false)
		z.OneShot, z.Region.Loop, z.Region.LoopEnd = true, false, 0
		zones = append(zones, z)
	}
	p := newMapped(t, zones, DefaultInstrumentConfig())
	for i, z := range zones {
		h, err := p.NoteOnArticulated(60, z.Layer, expression.Sustain, Handle{})
		if err != nil {
			t.Fatal(err)
		}
		if got := p.voices[h.Slot].zones[0]; got != i {
			t.Fatalf("velocity %d selected zone %d, want %d", z.Layer, got, i)
		}
	}
}
