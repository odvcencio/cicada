//go:build tinygo && !modular && !band

package expression

type gestureState struct{}

func (gestureState) active() bool                             { return false }
func (*State) TriggerGesture(GestureKind, float32, int)       {}
func (*State) nextGesture() float64                           { return 0 }
