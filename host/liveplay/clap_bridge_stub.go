//go:build tinygo

package liveplay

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
