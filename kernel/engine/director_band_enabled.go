//go:build !tinygo || band

package engine

import (
	"m31labs.dev/cicada/kernel/seq"
)

// Band-aware live cue coordinator (CICADA-15).
//
// A live "band cue" is a one-shot cue of an explicit number of bars
// (commonly three) launched by a conductor. Quantization is
// meter-aware: beats and bars come from the song's MeterMap, so a cue
// in 6/8 (six 480-tick beats), 3/4 (three 960-tick beats) or 7/8
// (seven 480-tick beats) lands on that meter's own lines, with an
// optional incomplete pickup bar 0. An explicit 3-bar cue exits after
// exactly those 3 bars: the coordinator never extends a cue to a
// forced 4th bar. A cue may instead be interrupted on any beat: that
// exit is one-shot (it does not restart the cue, and a second
// interrupt finds nothing to stop), and every note the cue started is
// released at the exit tick so nothing dangles. Release tails are
// owned by the cue that started the note, separately from the
// transition: a tail keeps sounding across the exit into whatever
// follows and is retired only at its own end tick. A fermata holds
// the cue clock (the remaining bars are preserved, shifted by the
// hold), and the common conductor cutoff stops the cue at once.

// BandQuantize selects the grid a cue start or interrupt lands on.
type BandQuantize int

const (
	// BandQuantizeBeat lands on the next beat line of the meter.
	BandQuantizeBeat BandQuantize = iota
	// BandQuantizeBar lands on the next bar line of the meter.
	BandQuantizeBar
)

// BandNoteRelease is one note released by a cue exit.
type BandNoteRelease struct {
	NoteID int64
	CueID  string
	Tick   int64
}

// BandReleaseTail is a release tail still sounding after its cue
// exited. Owner is the cue that started the note; the tail is not
// owned by the incoming cue.
type BandReleaseTail struct {
	CueID   string
	Owner   string
	Start   int64
	End     int64
	NoteIDs []int64
}

// BandTransition describes a cue exit (planned, interrupted or cutoff).
type BandTransition struct {
	CueID    string
	ExitTick int64
	// OneShot marks an interrupt/cutoff exit: the cue will not restart.
	OneShot bool
	// Interrupted marks an on-beat interrupt exit.
	Interrupted bool
	// Cutoff marks the common conductor cutoff.
	Cutoff bool
	// Restarted is never set by an exit: exits are terminal.
	Restarted bool
	// Released lists the notes released at ExitTick.
	Released    []BandNoteRelease
	ReleaseTail *BandReleaseTail
}

// BandCueCoordinator schedules band cues over a meter map. The zero
// pickup means bar 0 is a full bar; otherwise bar 0 is the pickup
// (PickupBeats beats) and full bars follow it.
type BandCueCoordinator struct {
	Meter       seq.MeterMap
	PickupBeats int
	// ReleaseTicks is how long a release tail sounds after an exit.
	ReleaseTicks int64

	active    bool
	cueID     string
	start     int64
	exit      int64
	bars      int
	notes     []int64
	tails     []BandReleaseTail
	fermata   bool
	fermataAt int64
	cutOff    bool
}

// NewBandCueCoordinator builds a coordinator for meter. releaseTicks
// <= 0 means tails end at the exit tick. It never rewrites an
// explicit cue length.
func NewBandCueCoordinator(meter seq.MeterMap, pickupBeats int, releaseTicks int64) *BandCueCoordinator {
	if pickupBeats < 0 {
		pickupBeats = 0
	}
	if int64(pickupBeats) > meter.BeatsInBar(0) {
		pickupBeats = int(meter.BeatsInBar(0))
	}
	if releaseTicks < 0 {
		releaseTicks = 0
	}
	return &BandCueCoordinator{Meter: meter, PickupBeats: pickupBeats, ReleaseTicks: releaseTicks}
}

// PickupTicks returns the pickup bar's length in ticks (0 if none).
func (c *BandCueCoordinator) PickupTicks() int64 {
	if c.PickupBeats <= 0 {
		return 0
	}
	return int64(c.PickupBeats) * c.Meter.BeatTicks(0)
}

// BarTicks returns the effective length of zero-based bar.
func (c *BandCueCoordinator) BarTicks(bar int64) int64 {
	if bar == 0 && c.PickupBeats > 0 {
		return c.PickupTicks()
	}
	return c.Meter.BarTicks(bar)
}

// BeatsInBar returns the beat count of zero-based bar.
func (c *BandCueCoordinator) BeatsInBar(bar int64) int64 {
	if bar == 0 && c.PickupBeats > 0 {
		return int64(c.PickupBeats)
	}
	return c.Meter.BeatsInBar(bar)
}

// BarStart returns the effective tick where zero-based bar begins.
func (c *BandCueCoordinator) BarStart(bar int64) int64 {
	if bar <= 0 {
		return 0
	}
	if c.PickupBeats > 0 {
		return c.PickupTicks() + c.Meter.BarStart(bar-1)
	}
	return c.Meter.BarStart(bar)
}

// barAndOffset locates tick in effective bars.
func (c *BandCueCoordinator) barAndOffset(tick int64) (bar, offset int64) {
	pickup := c.PickupTicks()
	if pickup > 0 && tick < pickup {
		return 0, tick
	}
	mt := tick
	if pickup > 0 {
		mt = tick - pickup
	}
	b, off := c.Meter.BarAt(mt)
	if pickup > 0 {
		return b + 1, off
	}
	return b, off
}

// QuantizeBeat returns the first beat line at or after tick.
func (c *BandCueCoordinator) QuantizeBeat(tick int64) int64 {
	bar, offset := c.barAndOffset(tick)
	beat := c.Meter.BeatTicks(bar)
	next := (offset + beat - 1) / beat * beat
	return c.BarStart(bar) + next
}

// QuantizeBar returns the first bar line at or after tick.
func (c *BandCueCoordinator) QuantizeBar(tick int64) int64 {
	bar, offset := c.barAndOffset(tick)
	if offset == 0 {
		return tick
	}
	return c.BarStart(bar + 1)
}

// Quantize lands tick on the requested grid.
func (c *BandCueCoordinator) Quantize(tick int64, q BandQuantize) int64 {
	if q == BandQuantizeBar {
		return c.QuantizeBar(tick)
	}
	return c.QuantizeBeat(tick)
}

// RequestCue starts cue id sounding for exactly bars bars (bars must
// be positive; an explicit 3 stays 3) from the next grid point at or
// after atTick. It returns the start tick and the planned exit tick
// (start of the bar after the cue's last bar). Starting a cue while
// one is active replaces it: the old cue's notes are released into a
// separately owned tail at the new start tick.
func (c *BandCueCoordinator) RequestCue(id string, bars int, atTick int64, q BandQuantize) (start, exit int64, ok bool) {
	if id == "" || bars <= 0 {
		return 0, 0, false
	}
	start = c.Quantize(atTick, q)
	if c.active {
		// Retire the incumbent into its own tail at the new start.
		c.exitCue(start, true, false)
	}
	bar, _ := c.barAndOffset(start)
	plan := c.BarStart(bar + int64(bars))
	c.active, c.cueID, c.start, c.exit, c.bars = true, id, start, plan, bars
	c.notes = nil
	c.fermata, c.cutOff = false, false
	return start, plan, true
}

// CueNoteOn records a note started by the active cue. It returns
// false when no cue is active (a note cannot belong to a dead cue).
func (c *BandCueCoordinator) CueNoteOn(noteID int64) bool {
	if !c.active {
		return false
	}
	c.notes = append(c.notes, noteID)
	return true
}

// exitCue ends the active cue at tick as a one-shot transition.
func (c *BandCueCoordinator) exitCue(tick int64, interrupted, cutoff bool) BandTransition {
	tr := BandTransition{CueID: c.cueID, ExitTick: tick, OneShot: true, Interrupted: interrupted, Cutoff: cutoff}
	for _, n := range c.notes {
		tr.Released = append(tr.Released, BandNoteRelease{NoteID: n, CueID: c.cueID, Tick: tick})
	}
	if len(c.notes) > 0 && c.ReleaseTicks > 0 {
		tail := BandReleaseTail{CueID: c.cueID, Owner: c.cueID, Start: tick, End: tick + c.ReleaseTicks, NoteIDs: append([]int64(nil), c.notes...)}
		c.tails = append(c.tails, tail)
		cp := tail
		tr.ReleaseTail = &cp
	}
	c.active = false
	c.cueID = ""
	c.notes = nil
	c.fermata = false
	return tr
}

// Interrupt exits the active cue on the next beat at or after tick:
// a clean one-shot exit with no restart and no dangling note. It
// returns false when no cue is active (so a second interrupt on the
// next beat is a no-op, never a restart).
func (c *BandCueCoordinator) Interrupt(tick int64) (BandTransition, bool) {
	if !c.active {
		return BandTransition{}, false
	}
	return c.exitCue(c.QuantizeBeat(tick), true, false), true
}

// AdvanceTo moves the coordinator clock to tick, retiring tails whose
// end has passed and exiting the active cue at its planned tick when
// reached (an explicit 3-bar cue exits after its third bar). During
// a fermata the cue clock is held: nothing exits. It returns the
// transition when a cue exited on this advance.
func (c *BandCueCoordinator) AdvanceTo(tick int64) (BandTransition, bool) {
	// Retire finished tails; live tails survive transitions.
	kept := c.tails[:0]
	for _, tail := range c.tails {
		if tail.End > tick {
			kept = append(kept, tail)
		}
	}
	c.tails = kept
	if !c.active || c.fermata {
		return BandTransition{}, false
	}
	if tick >= c.exit {
		return c.exitCue(c.exit, false, false), true
	}
	return BandTransition{}, false
}

// HoldFermata freezes the cue clock at tick. AdvanceTo during the
// hold never exits the cue.
func (c *BandCueCoordinator) HoldFermata(tick int64) {
	if !c.active || c.fermata {
		return
	}
	c.fermata, c.fermataAt = true, tick
}

// ReleaseFermata ends the hold at tick, shifting the cue's planned
// exit (and start) by the held span so the remaining bars are
// preserved exactly.
func (c *BandCueCoordinator) ReleaseFermata(tick int64) {
	if !c.fermata {
		return
	}
	held := tick - c.fermataAt
	if held > 0 && c.active {
		c.start += held
		c.exit += held
	}
	c.fermata = false
}

// Cutoff is the common conductor cutoff: the active cue stops at tick
// for every section at once, as a one-shot exit. It returns false
// when no cue is active.
func (c *BandCueCoordinator) Cutoff(tick int64) (BandTransition, bool) {
	if !c.active {
		return BandTransition{}, false
	}
	c.cutOff = true
	return c.exitCue(tick, false, true), true
}

// Active reports the active cue id, its start and planned exit.
func (c *BandCueCoordinator) Active() (id string, start, exit int64, bars int, ok bool) {
	if !c.active {
		return "", 0, 0, 0, false
	}
	return c.cueID, c.start, c.exit, c.bars, true
}

// FermataHeld reports whether a fermata hold is in effect.
func (c *BandCueCoordinator) FermataHeld() bool { return c.fermata && c.active }

// Tails returns the still-sounding release tails, each owned by the
// cue that started its notes.
func (c *BandCueCoordinator) Tails() []BandReleaseTail {
	return append([]BandReleaseTail(nil), c.tails...)
}

// ActiveNotes returns the notes the active cue still holds.
func (c *BandCueCoordinator) ActiveNotes() []int64 {
	if !c.active {
		return nil
	}
	return append([]int64(nil), c.notes...)
}
