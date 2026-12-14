//go:build tinygo && !band

package engine

import (
	"m31labs.dev/cicada/kernel/seq"
)

// Band cues are excluded from the tinygo core kernel (as with the
// marching-band strokes in kernel/seq): every symbol the enabled
// build provides exists here as a zero-cost stub, so callers compile
// unchanged and simply schedule no band cue.

type BandQuantize int

const (
	BandQuantizeBeat BandQuantize = iota
	BandQuantizeBar
)

type BandNoteRelease struct {
	NoteID int64
	CueID  string
	Tick   int64
}

type BandReleaseTail struct {
	CueID   string
	Owner   string
	Start   int64
	End     int64
	NoteIDs []int64
}

type BandTransition struct {
	CueID       string
	ExitTick    int64
	OneShot     bool
	Interrupted bool
	Cutoff      bool
	Restarted   bool
	Released    []BandNoteRelease
	ReleaseTail *BandReleaseTail
}

type BandCueCoordinator struct {
	Meter        seq.MeterMap
	PickupBeats  int
	ReleaseTicks int64
}

func NewBandCueCoordinator(meter seq.MeterMap, pickupBeats int, releaseTicks int64) *BandCueCoordinator {
	return &BandCueCoordinator{Meter: meter, PickupBeats: pickupBeats, ReleaseTicks: releaseTicks}
}

func (c *BandCueCoordinator) PickupTicks() int64                        { return 0 }
func (c *BandCueCoordinator) BarTicks(bar int64) int64                  { return 0 }
func (c *BandCueCoordinator) BeatsInBar(bar int64) int64                { return 0 }
func (c *BandCueCoordinator) BarStart(bar int64) int64                  { return 0 }
func (c *BandCueCoordinator) QuantizeBeat(tick int64) int64             { return tick }
func (c *BandCueCoordinator) QuantizeBar(tick int64) int64              { return tick }
func (c *BandCueCoordinator) Quantize(tick int64, q BandQuantize) int64 { return tick }

func (c *BandCueCoordinator) RequestCue(id string, bars int, atTick int64, q BandQuantize) (int64, int64, bool) {
	return 0, 0, false
}
func (c *BandCueCoordinator) CueNoteOn(noteID int64) bool { return false }
func (c *BandCueCoordinator) Interrupt(tick int64) (BandTransition, bool) {
	return BandTransition{}, false
}
func (c *BandCueCoordinator) AdvanceTo(tick int64) (BandTransition, bool) {
	return BandTransition{}, false
}
func (c *BandCueCoordinator) HoldFermata(tick int64)    {}
func (c *BandCueCoordinator) ReleaseFermata(tick int64) {}
func (c *BandCueCoordinator) Cutoff(tick int64) (BandTransition, bool) {
	return BandTransition{}, false
}
func (c *BandCueCoordinator) Active() (string, int64, int64, int, bool) {
	return "", 0, 0, 0, false
}
func (c *BandCueCoordinator) FermataHeld() bool        { return false }
func (c *BandCueCoordinator) Tails() []BandReleaseTail { return nil }
func (c *BandCueCoordinator) ActiveNotes() []int64     { return nil }
