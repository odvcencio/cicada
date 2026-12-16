//go:build tinygo

package graph

// Keep the compact interpreter and its original voice size on TinyGo.
const planned = false

type executionPlan struct{}

func (v *Voice) preparePlan()          {}
func (v *Voice) stepCount() uint8      { return v.program.Len }
func (v *Voice) stepAt(pc uint8) uint8 { return pc }
