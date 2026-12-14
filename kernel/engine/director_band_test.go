//go:build !tinygo || band

package engine

import (
	"testing"

	"m31labs.dev/cicada/kernel/seq"
)

func bandMeter(t *testing.T, beats, unit int64) seq.MeterMap {
	t.Helper()
	m, err := seq.NewMeterMap([]seq.MeterChange{{Bar: 0, Meter: seq.Meter{Beats: beats, Unit: unit}}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestBandQuantizeMetersAndPickup(t *testing.T) {
	for _, tc := range []struct {
		name              string
		beats, unit       int64
		pickup            int
		beat, bar         int64
		quantizeFrom      int64
		wantBeat, wantBar int64
	}{
		{"6/8", 6, 8, 0, 480, 2880, 481, 960, 2880},
		{"3/4", 3, 4, 0, 960, 2880, 961, 1920, 2880},
		{"7/8", 7, 8, 0, 480, 3360, 481, 960, 3360},
		{"6/8 pickup 2", 6, 8, 2, 480, 2880, 481, 960, 960},
		{"6/8 after pickup", 6, 8, 2, 480, 2880, 961, 960 + 480, 960 + 2880},
	} {
		c := NewBandCueCoordinator(bandMeter(t, tc.beats, tc.unit), tc.pickup, 0)
		if got := c.QuantizeBeat(tc.quantizeFrom); got != tc.wantBeat {
			t.Errorf("%s QuantizeBeat(%d)=%d want %d", tc.name, tc.quantizeFrom, got, tc.wantBeat)
		}
		if got := c.QuantizeBar(tc.quantizeFrom); got != tc.wantBar {
			t.Errorf("%s QuantizeBar(%d)=%d want %d", tc.name, tc.quantizeFrom, got, tc.wantBar)
		}
		if tc.pickup == 0 {
			if c.BarStart(1) != tc.bar || c.BarTicks(0) != tc.bar {
				t.Errorf("%s bar geometry %d/%d want %d", tc.name, c.BarStart(1), c.BarTicks(0), tc.bar)
			}
			if c.QuantizeBeat(tc.beat) != tc.beat || c.QuantizeBar(tc.bar) != tc.bar {
				t.Errorf("%s on-grid ticks must quantize to themselves", tc.name)
			}
		}
	}
	p := NewBandCueCoordinator(bandMeter(t, 6, 8), 2, 0)
	if p.PickupTicks() != 960 || p.BarTicks(0) != 960 || p.BeatsInBar(0) != 2 || p.BarStart(1) != 960 || p.BarTicks(1) != 2880 {
		t.Fatalf("pickup geometry: %d %d %d %d %d", p.PickupTicks(), p.BarTicks(0), p.BeatsInBar(0), p.BarStart(1), p.BarTicks(1))
	}
}

func TestBandThreeBarCueExitsWithoutFourthBar(t *testing.T) {
	c := NewBandCueCoordinator(bandMeter(t, 6, 8), 0, 100)
	start, exit, ok := c.RequestCue("sting", 3, 1, BandQuantizeBar)
	if !ok || start != 2880 || exit != 2880+3*2880 {
		t.Fatalf("3-bar cue: start=%d exit=%d ok=%t", start, exit, ok)
	}
	if _, _, _, bars, ok := c.Active(); !ok || bars != 3 {
		t.Fatalf("active bars=%d ok=%t (must stay explicit 3)", bars, ok)
	}
	if tr, exited := c.AdvanceTo(exit - 1); exited {
		t.Fatalf("exited early at %d: %+v", exit-1, tr)
	}
	tr, exited := c.AdvanceTo(exit)
	if !exited || tr.CueID != "sting" || tr.ExitTick != exit || tr.Restarted {
		t.Fatalf("planned exit: %+v exited=%t", tr, exited)
	}
	if _, _, _, _, ok := c.Active(); ok {
		t.Fatal("cue still active after its 3rd bar (forced 4th bar?)")
	}
	if _, ok := c.AdvanceTo(exit + 2880); ok {
		t.Fatal("cue exited twice")
	}
	if _, _, ok := c.RequestCue("bad", 0, 0, BandQuantizeBeat); ok {
		t.Error("zero-bar cue accepted")
	}
}

func TestBandInterruptEveryBeatOneShotNoDangle(t *testing.T) {
	meter := bandMeter(t, 7, 8)
	for beat := int64(0); beat < 7; beat++ {
		c := NewBandCueCoordinator(meter, 0, 480)
		start, _, ok := c.RequestCue("hit", 3, 0, BandQuantizeBar)
		if !ok || start != 0 {
			t.Fatalf("beat %d start=%d ok=%t", beat, start, ok)
		}
		if !c.CueNoteOn(42) || !c.CueNoteOn(43) {
			t.Fatal("note on failed")
		}
		at := beat*480 + 37 // interrupt request lands inside this beat
		tr, ok := c.Interrupt(at)
		wantExit := (beat + 1) * 480
		if !ok || !tr.OneShot || !tr.Interrupted || tr.Restarted || tr.ExitTick != wantExit {
			t.Fatalf("beat %d interrupt: %+v ok=%t want exit %d", beat, tr, ok, wantExit)
		}
		if len(tr.Released) != 2 || tr.Released[0].NoteID != 42 || tr.Released[1].NoteID != 43 {
			t.Fatalf("beat %d released=%+v (dangling note?)", beat, tr.Released)
		}
		if len(c.ActiveNotes()) != 0 {
			t.Fatalf("beat %d notes still active after exit", beat)
		}
		if _, ok := c.Interrupt(wantExit + 480); ok {
			t.Fatalf("beat %d second interrupt restarted/re-exited", beat)
		}
		if _, _, _, _, ok := c.Active(); ok {
			t.Fatalf("beat %d cue active after one-shot exit", beat)
		}
	}
	// Interrupting exactly on a beat exits on that beat.
	c := NewBandCueCoordinator(meter, 0, 0)
	c.RequestCue("hit", 3, 0, BandQuantizeBar)
	if tr, ok := c.Interrupt(960); !ok || tr.ExitTick != 960 {
		t.Fatalf("on-beat interrupt: %+v %t", tr, ok)
	}
}

func TestBandReleaseTailsSeparatelyOwnedAcrossTransition(t *testing.T) {
	c := NewBandCueCoordinator(bandMeter(t, 3, 4), 0, 1920)
	bar := int64(2880)
	c.RequestCue("out", 3, 0, BandQuantizeBar)
	c.CueNoteOn(7)
	tr, ok := c.Interrupt(100)
	if !ok || tr.ReleaseTail == nil || tr.ReleaseTail.Owner != "out" || tr.ReleaseTail.End != tr.ExitTick+1920 {
		t.Fatalf("tail: %+v ok=%t", tr.ReleaseTail, ok)
	}
	// The next cue starts on the next bar; the old tail keeps sounding
	// under it, still owned by "out", until its own end tick.
	start, _, ok := c.RequestCue("in", 2, bar, BandQuantizeBar)
	if !ok || start != bar {
		t.Fatalf("incoming start=%d ok=%t", start, ok)
	}
	tails := c.Tails()
	if len(tails) != 1 || tails[0].Owner != "out" || tails[0].CueID != "out" || len(tails[0].NoteIDs) != 1 || tails[0].NoteIDs[0] != 7 {
		t.Fatalf("tails across transition: %+v", tails)
	}
	if _, exited := c.AdvanceTo(tails[0].End - 1); exited {
		t.Fatal("incoming cue exited at old tail end")
	}
	if len(c.Tails()) != 1 {
		t.Fatal("tail retired before its end")
	}
	c.AdvanceTo(tails[0].End)
	if len(c.Tails()) != 0 {
		t.Fatal("tail not retired at its end")
	}
	if _, _, _, _, ok := c.Active(); !ok {
		t.Fatal("incoming cue killed by old tail")
	}
}

func TestBandFermataHoldAndConductorCutoff(t *testing.T) {
	c := NewBandCueCoordinator(bandMeter(t, 6, 8), 2, 480)
	bar := int64(2880)
	start, exit, ok := c.RequestCue("hold", 3, 0, BandQuantizeBar)
	if !ok || start != 0 || exit != 960+2*bar {
		t.Fatalf("pickup cue start=%d exit=%d ok=%t", start, exit, ok)
	}
	c.CueNoteOn(9)
	c.HoldFermata(500)
	if !c.FermataHeld() {
		t.Fatal("fermata not held")
	}
	if _, exited := c.AdvanceTo(exit + 5000); exited {
		t.Fatal("cue exited during fermata hold")
	}
	c.ReleaseFermata(1500) // held 1000 ticks: exit shifts by exactly that
	if c.FermataHeld() {
		t.Fatal("fermata still held after release")
	}
	_, shiftedExit := func() (int64, int64) { _, s, e, _, _ := c.Active(); return s, e }()
	if shiftedExit != exit+1000 {
		t.Fatalf("shifted exit=%d want %d (remaining bars preserved)", shiftedExit, exit+1000)
	}
	_ = start
	// Common cutoff: one gesture stops the cue now, releasing its note
	// into its own tail, one-shot.
	tr, ok := c.Cutoff(2000)
	if !ok || !tr.Cutoff || !tr.OneShot || tr.ExitTick != 2000 || tr.Restarted {
		t.Fatalf("cutoff: %+v ok=%t", tr, ok)
	}
	if len(tr.Released) != 1 || tr.Released[0].NoteID != 9 {
		t.Fatalf("cutoff released=%+v", tr.Released)
	}
	if _, ok := c.Cutoff(2480); ok {
		t.Fatal("second cutoff re-exited a dead cue")
	}
	if _, _, _, _, ok := c.Active(); ok {
		t.Fatal("cue active after cutoff")
	}
}
