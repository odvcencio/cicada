package engine

// parallelSegmentFrames ends before any source or insert control can change.
// Mixer smoothing, returns, transport and ordered reduction stay per-sample.
func (e *Engine) parallelSegmentFrames(remaining int) int {
	count := remaining
	sample := e.transport.Sample()
	clock := e.transport.Clock()
	limitSample := func(boundary int64) {
		if boundary > sample && boundary-sample < int64(count) {
			count = int(boundary - sample)
		}
	}
	limitTick := func(tick int64) { limitSample(clock.SampleAtTick(tick)) }
	for track := 0; track < e.tracks; track++ {
		p := &e.patterns[track]
		if p.eventIndex < p.eventCount {
			limitSample(p.eventStorage()[p.eventIndex].event.Sample)
		}
		d := &e.director[track]
		if d.stop && d.frames != 0 {
			// advanceDirector stops/reset voices before rendering the frame
			// after its final gain step, even with a stopped transport.
			count = min(count, int(d.frames-d.elapsed)+1)
		}
		if e.transport.Playing() {
			if p.chainArmed {
				limitTick(p.chainDue)
			}
			if d.stinger {
				limitTick(d.endTick)
			}
		}
	}
	playing := e.transport.Playing()
	for i := 0; i < e.pendingLen; i++ {
		if t := e.pending[i].Tick; t < 0 {
			if f := int(-t - 1); f > e.renderFrame {
				count = min(count, f-e.renderFrame)
			}
		} else if playing {
			limitTick(t)
		}
	}
	if !playing {
		return max(1, count)
	}
	if e.songMode {
		limitTick(e.songEndTick)
	}
	limitTick(e.transport.NextBarLine())
	if tempo, tick := e.transport.PendingTempo(); tempo != 0 {
		limitTick(tick)
	}
	if frames, ok := e.nextGridFrames(); ok && frames < count {
		count = frames
	}
	if e.automationIndex < len(e.automation) {
		tick := e.automation[e.automationIndex].Tick
		if e.loopSong && e.automationCycle > 0 {
			tick += e.transport.Tick() / e.automationCycle * e.automationCycle
		}
		limitTick(tick)
	}
	return max(1, count)
}
