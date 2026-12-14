//go:build tinygo && !band

package graph

const graphAcousticEnabled = false

type voiceAcoustic struct{}

func (v *Voice) resetVoiceAcoustic()                               {}
func (v *Voice) prepareAcousticNoteOn(_ uint8) (bool, uint64)      { return false, 0 }
func (v *Voice) applyAcousticLFOOffset(sample uint64) uint64       { return sample }

type slotAcoustic struct{}

type poolAcoustic struct{}

func (p *Pool) initPoolAcoustic(_ *Program, _ int)            {}
func (p *Pool) SetDCBlockerEnabled(_ bool)                    {}
func (p *Pool) resetPoolDC()                                  {}
func (p *Pool) applyPoolSteal(_ *poolSlot) bool               { return false }
func (p *Pool) applyPoolSlotSeed(_ *poolSlot, _ int, _ Cohort) {}
func (p *Pool) applyPoolNoteOff(_ *poolSlot) bool             { return false }
func (p *Pool) stepAcousticRelease(_ *poolSlot, y float32) (float32, bool) {
	return y, false
}
func (p *Pool) clearSlotReleaseTotal(_ *poolSlot) {}
func (p *Pool) stepAcousticTail(_ *poolSlot, y float32) (float32, bool) {
	return y, false
}
func (p *Pool) finishAcousticTail(_ *poolSlot)        {}
func (p *Pool) applyPoolDC(out float32) float32       { return out }
func (p *Pool) acousticIdle() bool                    { return true }
func (p *Pool) acousticReleaseDenom(_ *poolSlot) int  { return p.releaseFrames }
func (p *Pool) acousticTailFrames(_ *poolSlot) int    { return p.tailFrames }
