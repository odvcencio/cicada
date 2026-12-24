//go:build !tinygo || modular || band

package expression

type gestureState struct {
	start float64
	dur   int
	pos   int
	kind  GestureKind
}

func (g *gestureState) active() bool { return g.kind != GestureNone }

// TriggerGesture starts a gesture of durationFrames samples (callers supply
// the frame count for 60-160 ms at their rate). Scoop/Rip/Fall start cents
// away and land at 0; GestureReleaseFall starts at 0 and drops monotonically
// downward by -cents over durationFrames, holding -cents until Reset or
// GestureNone clears it. Magnitude is clamped to 2400 cents. A non-positive
// duration or GestureNone clears any running gesture.
func (s *State) TriggerGesture(kind GestureKind, cents float32, durationFrames int) {
	if kind == GestureNone || durationFrames <= 0 || cents == 0 {
		s.gestureState = gestureState{}
		return
	}
	mag := float64(cents)
	if mag < 0 {
		mag = -mag
	}
	if mag > 2400 {
		mag = 2400
	}
	switch kind {
	case GestureScoop, GestureRip:
		s.gestureState.start = -mag
	case GestureFall, GestureReleaseFall:
		s.gestureState.start = mag
	default:
		s.gestureState = gestureState{}
		return
	}
	s.gestureState.kind, s.gestureState.dur, s.gestureState.pos = kind, durationFrames, 0
}

// nextGesture advances one sample and returns this frame's gesture cents.
// Entry gestures return exact 0 and clear themselves at completion;
// GestureReleaseFall holds -mag until Reset or TriggerGesture(GestureNone, ...).
func (s *State) nextGesture() float64 {
	if s.gestureState.kind == GestureNone || s.gestureState.dur <= 0 {
		return 0
	}
	if s.gestureState.kind == GestureReleaseFall {
		if s.gestureState.pos >= s.gestureState.dur {
			return -s.gestureState.start
		}
		t := float64(s.gestureState.pos) / float64(s.gestureState.dur)
		s.gestureState.pos++
		ease := t * t * (3 - 2*t)
		return -s.gestureState.start * ease
	}
	t := float64(s.gestureState.pos) / float64(s.gestureState.dur)
	s.gestureState.pos++
	if s.gestureState.pos >= s.gestureState.dur {
		s.gestureState = gestureState{}
		return 0
	}
	var ease float64
	if s.gestureState.kind == GestureRip {
		ease = 1 - float64((1-t)*(1-t)) // ease-out: rips up fast, then settles
	} else {
		ease = t * t * (3 - 2*t) // smoothstep
	}
	return s.gestureState.start * (1 - ease)
}
