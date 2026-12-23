//go:build !tinygo

package liveplay

import (
	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/host/claphost"
	"m31labs.dev/cicada/kernel/seq"
)

// pluginClock is owned by the audio reader. Compute the project sample at a
// seek only once. The device clock keeps increasing across loop restarts.
type pluginClock struct {
	publication          uint64
	anchor               seq.Clock
	projectFrame         int64
	loop                 *PlaybackRange
	startFrame, endFrame int64
}

func (p *Player) pluginPosition() clap.Transport {
	e, meter, clock := p.current.Engine, p.current.meterMap, p.clock
	if meter == nil || e == nil || clock.SampleRate == 0 {
		return clap.Transport{}
	}
	c := &p.clap.timing
	if c.publication != p.current.publication {
		*c = pluginClock{publication: p.current.publication}
	}
	if c.anchor != clock {
		if c.anchor.SampleRate != 0 && clock.AnchorTick >= c.anchor.AnchorTick && c.anchor.SampleAtTick(clock.AnchorTick) == clock.AnchorSample {
			c.projectFrame += clock.AnchorSample - c.anchor.AnchorSample
		} else {
			c.projectFrame = e.FramesBetweenTicks(0, clock.AnchorTick)
		}
		c.anchor = clock
	}
	pos := claphost.TransportAt(*meter, p.bar, clock, p.sample, c.projectFrame+(p.sample-clock.AnchorSample))
	pos.Playing = e.Playing()
	if names := p.current.trackNames; names != nil && len(names.macros) > 0 {
		pos.MacroNames = &names.macroNames
		for i := 0; i < min(len(names.macros), len(pos.MacroValues)); i++ {
			pos.MacroValues[i], _ = e.MacroValue(i)
		}
	}
	if r := p.playbackRange; r != nil && r.Loop {
		if c.loop != r {
			c.loop = r
			c.startFrame = e.FramesBetweenTicks(0, r.StartTick)
			c.endFrame = e.FramesBetweenTicks(0, r.EndTick)
		}
		pos.LoopStart = float64(r.StartTick) / float64(seq.PPQ)
		pos.LoopEnd = float64(r.EndTick) / float64(seq.PPQ)
		pos.LoopStartFrame, pos.LoopEndFrame = c.startFrame, c.endFrame
	}
	return pos
}

type timedDevice interface {
	RenderAt(clap.Transport, []clap.Event, []float32, []float32, []float32, []float32) error
}

func renderPlugin(dev clapSlotDevice, pos clap.Transport, events []clap.Event, inL, inR, outL, outR []float32) error {
	if d, ok := dev.(timedDevice); ok {
		return d.RenderAt(pos, events, inL, inR, outL, outR)
	}
	return dev.Render(events, inL, inR, outL, outR)
}
