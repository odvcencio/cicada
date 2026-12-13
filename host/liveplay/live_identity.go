package liveplay

import (
	"math"

	"m31labs.dev/cicada/kernel/cmd"
)

func (p *Player) allocateLiveIdentity() uint16 {
	for {
		p.nextLiveIdentity++
		if p.nextLiveIdentity == 0 || p.nextLiveIdentity == 65535 {
			p.nextLiveIdentity = 1
		}
		used := false
		for i := range p.heldNotes {
			if p.heldOrder[i] != 0 && p.heldNotes[i].KernelID == p.nextLiveIdentity {
				used = true
				break
			}
		}
		if !used {
			return p.nextLiveIdentity
		}
	}
}

func liveExpressionCommand(track uint8, note *noteInput) cmd.Command {
	if note.Vibrato {
		return cmd.Command{Op: cmd.OpNoteVibrato, Track: track, Index: note.KernelID, Arg0: math.Float32bits(note.VibratoDepth), Arg1: math.Float32bits(note.VibratoRate)}
	}
	return cmd.Command{Op: cmd.OpNoteExpression, Track: track, Index: note.KernelID, Arg0: math.Float32bits(note.PitchCents), Arg1: math.Float32bits(note.Pressure), Pad: math.Float32bits(note.Timbre)}
}

func (p *Player) queuedGestureCount() int {
	return int(p.gestures.head.Load() - p.gestures.tail.Load())
}
