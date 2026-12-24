//go:build tinygo

package liveplay

import "m31labs.dev/cicada/kernel/engine"

type performanceMonitor struct{}

func (*performanceMonitor) prepare(*engine.Engine, int64)              {}
func (*performanceMonitor) push(*Player, []*clapSlotEntry, int, int64) {}

type clapSlotEntry struct{}

type clapRenderState struct {
	taps [blockFrames]struct{}
}

func (p *Player) hasCLAPInstrumentTrack(string) bool    { return false }
func (p *Player) activeCLAPEntries() []*clapSlotEntry   { return nil }
func (p *Player) prepareCLAPEngine([]*clapSlotEntry)    {}
func (p *Player) renderCLAPSlots(int, []*clapSlotEntry) {}
func (p *Player) queueCLAPNote(string, uint8, uint8, bool, uint16) bool {
	return false
}

func (p *Player) releaseAllCLAPNotesForPanic() {}
