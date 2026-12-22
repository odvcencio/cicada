//go:build !tinygo

package liveplay

import (
	"io"
	"testing"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/kernel/seq"
)

type clockDevice struct {
	cic22FakeDevice
	positions []clap.Transport
}

func (d *clockDevice) RenderAt(pos clap.Transport, events []clap.Event, inL, inR, outL, outR []float32) error {
	d.positions = append(d.positions, pos)
	return d.Render(events, inL, inR, outL, outR)
}

func TestPluginClockFollowsLoopPickup(t *testing.T) {
	p, err := New(meterScore(t, "clock", -12), 48000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	b := NewCLAPBridge()
	dev := &clockDevice{}
	b.slots["bass"] = &clapSlotEntry{track: "bass", mode: CLAPModeEffect, device: dev}
	b.rebuildSnapshotLocked()
	p.SetCLAPBridge(b)
	if err := p.PlayRange(PlaybackRange{StartTick: 5 * seq.PPQ, EndTick: 6 * seq.PPQ, Loop: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(p, make([]byte, 24001*8)); err != nil {
		t.Fatal(err)
	}
	if len(dev.positions) < 2 {
		t.Fatalf("only %d positions", len(dev.positions))
	}
	a, z := dev.positions[0], dev.positions[len(dev.positions)-1]
	if a != z || a.Frame != 120000 || a.Beat != 5 || !a.Playing || a.Tempo != 120 || a.Bar != 1 || a.BarStart != 4 ||
		a.LoopStart != 5 || a.LoopEnd != 6 || a.LoopStartFrame != 120000 || a.LoopEndFrame != 144000 {
		t.Fatalf("loop clock at first block %+v, at restart %+v", a, z)
	}
	if n := testing.AllocsPerRun(200, func() { p.pluginPosition() }); n != 0 {
		t.Fatalf("plugin clock allocated %g times", n)
	}
	t.Logf("positions at pickup and restart match %+v", a)
}
