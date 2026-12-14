//go:build tinygo && !band

package graph

// Zero stub for the tinygo kernel without the band tag: crowd synthesis is
// omitted entirely, so it adds no code to the wasm image. Programs using
// Crowd are rejected by ValidateProgram when crowdEnabled is false.
const crowdEnabled = false

type crowdState struct{}

func (v *Voice) initCrowdStates(_ *Program) {}

func (v *Voice) nextCrowd(_ *nodeState, _, _, _ float32) float32 { return 0 }

func (v *Voice) nextBandpass(_ *nodeState, _, _, _ float32) float32 { return 0 }

func (v *Voice) resetCrowdNode(_ *nodeState) {}

func (v *Voice) resetAllCrowd() {}

func (v *Voice) copyCrowdFrom(_ *Voice) {}

func (v *Voice) flushCrowdNode(_ *nodeState) {}
