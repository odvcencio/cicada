package engine

// StereoProcessor is host-prepared audio state. Constructors and asset loading
// run before Engine.New. Process, Reset and Fault must allocate no memory and
// must not perform I/O, lock, or call back into the host. One engine owns each
// processor instance. Project images deliberately reject prepared processors;
// WASM hosts load the optional mix/convolution companion modules separately.
type StereoProcessor interface {
	Process(float32, float32) (float32, float32)
	Reset()
	Fault() bool
	LatencyFrames() int
}

// MasterProcessorLatencyFrames is the extra latency introduced by an opt-in
// prepared master processor. Existing track insert and limiter latency is
// independent and unchanged.
func (e *Engine) MasterProcessorLatencyFrames() int {
	if e.masterProcessor == nil {
		return 0
	}
	return e.masterProcessor.LatencyFrames()
}

// resetSignalHistory clears every signal-processing history: the safety
// limiter, spatial taps, the prepared master processor, delay/tape/reverb
// buffers, extra returns, group buses and the music compressor. A full
// Reset and an OpSeek both start from a destination with no audible past,
// so both call this; seeking from a loud passage into silence must not
// replay pre-seek samples, tails or gain reduction. Authored controls and
// transport reconstruction stay with the callers: Reset re-creates the
// transport and re-applies tempo, and a seek instead rebuilds the
// destination timeline. Callers must apply any tempo a Reset inside this
// routine depends on before calling it (see Reset's tape handling).
// Reset methods allocate no memory, and neither does this routine.
func (e *Engine) resetSignalHistory() {
	e.limiter.Reset()
	e.spatial.music.Reset()
	e.spatial.sfx.Reset()
	if e.masterProcessor != nil {
		e.masterProcessor.Reset()
	}
	if e.delayA != nil {
		e.delayA.Reset()
	}
	if tapeEnabled && e.tapeA != nil {
		e.tapeA.Reset()
	}
	if e.reverbB != nil {
		e.reverbB.Reset()
	}
	if returnsEnabled {
		e.resetExtraReturns()
	}
	if groupBusesEnabled {
		e.resetGroupBuses()
	}
	if e.compMusic != nil {
		e.compMusic.Reset()
	}
}
