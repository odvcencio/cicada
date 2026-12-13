package main

import (
	"bufio"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"runtime/metrics"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/internal/audiobackend"
	"m31labs.dev/cicada/internal/runlog"
	"m31labs.dev/cicada/kernel/cmd"
)

// The live record of playback: what Studio and "cicada play" write to the
// telemetry store and what GET /api/health reports. The render thread only
// counts (host/liveplay, atomics); everything here runs on the watcher's
// goroutine, once every 500 ms, or on an HTTP goroutine.

const (
	studioHealthSchema = "cicada.studio_health.v1"

	// liveSampleKeep is how many 500 ms samples the ring holds (60 s).
	liveSampleKeep = 120
	// liveGlitchKeep is how many glitches /api/health lists.
	liveGlitchKeep = 20
	// liveLoadBefore is how many earlier samples a glitch names.
	liveLoadBefore = 10
	// liveRecentSpan and liveRecentKeep bound the transport events a glitch names.
	liveRecentSpan = 2 * time.Second
	liveRecentKeep = 3
	// liveHealthWindow is the play time of one health line.
	liveHealthWindow = 10 * time.Second
	// liveTickEvery is the period of the watcher's sample.
	liveTickEvery = 500 * time.Millisecond
)

// studioLiveInput is one reading of the player and the device. The transport
// builds it under its lock; the monitor never touches either again.
type studioLiveInput struct {
	At      time.Time
	Playing bool
	// Gen, DeviceID and StreamSwaps tell the monitor that a counter restarted: a
	// new player, a reopened device, or a new sample-stream engine each count
	// again from 0. All three are plain numbers, so the monitor keeps no
	// reference to a stopped player, device or engine.
	Gen         uint64
	DeviceID    uint64
	StreamSwaps uint64
	// Stream names the late command's track. The monitor uses it during the
	// call and does not keep it.
	Stream *liveplay.Player
	Health liveplay.Health

	HasDevice     bool
	Device        runlog.Device
	Callbacks     uint64
	Dropouts      uint64
	DeviceLate    uint64
	CallbackMaxUS float64
	StreamMissing uint64 // frames the sample stream could not supply

	Bar, Beat, Tick int
	SampleFrame     int64
	TempoMilli      int
	Tracks          int
}

// liveSample is one 500 ms reading, kept in the ring. Its counts are the
// change since the sample before.
type liveSample struct {
	At                  time.Time
	Playing             bool
	Bar, Beat           int
	TempoMilli          int
	LoadMean, LoadMax   float64
	Blocks              uint64
	Overloads           uint64
	LateCommands        uint64
	Callbacks           uint64
	Dropouts            uint64
	DeviceLate          uint64
	StreamMissingFrames uint64
	CallbackMaxUS       float64
	GCCycles            uint64
	GCPauseMaxMS        float64
}

// liveGlitch is a glitch as /api/health lists it.
type liveGlitch struct {
	At            time.Time
	Source        string
	Count         int
	Bar, Beat     int
	Tick          int
	ScoreRevision string
	TempoMilli    int
	LoadBefore    []runlog.Num
	LoadAt        float64
	Late          *runlog.Late
	Recent        []runlog.Recent
	GC            runlog.GCStats
}

// liveGC reads the garbage collector's figures from runtime/metrics. It never
// calls runtime.ReadMemStats, which stops every goroutine, the audio callback
// included. After the first read, a read allocates nothing.
type liveGC struct {
	samples []metrics.Sample
	prev    []uint64
	cycles  uint64
	started bool
}

func newLiveGC() *liveGC {
	return &liveGC{samples: []metrics.Sample{{Name: "/gc/cycles/total:gc-cycles"}, {Name: "/gc/pauses:seconds"}}}
}

// read returns the collections and the longest pause (ms, an upper bound at
// the histogram's resolution) since the last read.
func (g *liveGC) read() (cycles uint64, pauseMaxMS float64) {
	metrics.Read(g.samples)
	var nowCycles uint64
	if g.samples[0].Value.Kind() == metrics.KindUint64 {
		nowCycles = g.samples[0].Value.Uint64()
	}
	if g.samples[1].Value.Kind() != metrics.KindFloat64Histogram {
		g.cycles = nowCycles
		return 0, 0
	}
	hist := g.samples[1].Value.Float64Histogram()
	if !g.started || len(g.prev) != len(hist.Counts) {
		if len(g.prev) != len(hist.Counts) {
			g.prev = make([]uint64, len(hist.Counts))
		}
		copy(g.prev, hist.Counts)
		g.cycles, g.started = nowCycles, true
		return 0, 0
	}
	for i := len(hist.Counts) - 1; i >= 0; i-- {
		if hist.Counts[i] > g.prev[i] {
			upper := hist.Buckets[i+1]
			if math.IsInf(upper, 1) {
				upper = hist.Buckets[i]
			}
			pauseMaxMS = upper * 1000
			break
		}
	}
	copy(g.prev, hist.Counts)
	if nowCycles >= g.cycles {
		cycles = nowCycles - g.cycles
	}
	g.cycles = nowCycles
	return cycles, pauseMaxMS
}

// studioLive records one live session. It is safe for concurrent use. A nil
// *studioLive does nothing, so a test that builds a transport by hand needs no
// monitor.
type studioLive struct {
	mu        sync.Mutex
	kind      string
	sessionID string
	opts      runlog.Options
	now       func() time.Time
	history   *studioHistory
	requests  *studioRequests

	live    *runlog.Live // nil until begin
	limiter *runlog.GlitchLimiter
	started time.Time
	ended   bool
	gc      *liveGC

	score    runlog.Score
	device   runlog.Device
	hasDev   bool
	lastIn   studioLiveInput // the last reading, without its Stream
	have     bool            // the player baseline below is valid
	haveDev  bool            // the device baseline below is valid
	prevPlay bool
	prevAt   time.Time

	// reader takes one last reading of the live counters, for end. The
	// transport or the play record sets it before any concurrency.
	reader func() (studioLiveInput, bool)

	// What the last tick read, to take the change from.
	prevH       liveplay.Health
	prevC       runlog.Counters
	prevGen     uint64
	prevDevice  uint64
	prevSwaps   uint64
	prevMissing uint64

	ring     [liveSampleKeep]liveSample
	ringN    int // samples ever pushed
	glitches [liveGlitchKeep]liveGlitch
	glitchN  int // glitches ever recorded

	total  liveAccum
	window liveAccum

	editsWritten int
	exit         string // "clean" unless setExit says otherwise
}

// liveAccum sums the change of every counter over a span: the session, or one
// health window.
type liveAccum struct {
	c        runlog.Counters
	hist     [liveplay.LoadBuckets]uint64
	loadSum  float64
	loadMax  float64
	cbMaxUS  float64
	gcCycles uint64
	gcPause  float64
	playS    float64
}

func (a *liveAccum) reset() { *a = liveAccum{} }

func (a *liveAccum) loadStats() runlog.LoadStats {
	return runlog.LoadSummary(liveplay.LoadEdges[:], a.hist[:], a.loadSum, a.loadMax)
}

func addCounters(a *runlog.Counters, d runlog.Counters) {
	a.Blocks += d.Blocks
	a.Overloads += d.Overloads
	a.LateCommands += d.LateCommands
	a.Callbacks += d.Callbacks
	a.Dropouts += d.Dropouts
	a.DeviceLate += d.DeviceLate
	a.Underruns += d.Underruns
	a.StreamMissingFrames += d.StreamMissingFrames
	a.DroppedNotifications += d.DroppedNotifications
}

// newStudioLive makes a monitor. It writes nothing until begin.
func newStudioLive(kind, sessionID string, opts runlog.Options) *studioLive {
	m := &studioLive{kind: kind, sessionID: sessionID, opts: opts, now: time.Now, requests: &studioRequests{}, gc: newLiveGC()}
	if opts.Now != nil {
		m.now = opts.Now
	}
	m.limiter = runlog.NewGlitchLimiter(func() time.Time { return m.now() })
	return m
}

// begin opens the telemetry session and writes its start line. device may be
// the zero value before any audio device exists.
func (m *studioLive) begin(scorePath, revision string, device *runlog.Device) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.live != nil || m.ended {
		return
	}
	m.score = runlog.Score{Path: scorePath, Revision: revision}
	if device != nil {
		m.device, m.hasDev = *device, true
	}
	m.started = m.now()
	m.live = runlog.NewLive(m.opts, m.kind, m.sessionID, &runlog.Score{Path: scorePath, Revision: revision}, m.device)
	m.live.Start()
}

// setScore names the score now playing: the start of a stream, or an edit that
// landed (an engine swap).
func (m *studioLive) setScore(path, revision string) {
	if m == nil || revision == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.score = runlog.Score{Path: path, Revision: revision}
	if m.live != nil {
		m.live.SetScore(&runlog.Score{Path: path, Revision: revision})
	}
}

// setExit says how the session ended: "signal" or "error". The default is "clean".
func (m *studioLive) setExit(exit string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.exit = exit
	m.mu.Unlock()
}

func (m *studioLive) editWritten() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.editsWritten++
	m.mu.Unlock()
}

// sub is a - b that never goes below 0.
func sub(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}

// streamSwapsAndMissing reads the engine swap number and the missing-frame
// counter that belongs to that engine. The counter is the engine's, so a swap
// between the two reads would pair the old number with the new engine's count.
// It reads the number before and after the counter and reads again when it
// changed (a swap is rare, so the second pass is nearly always the last).
func streamSwapsAndMissing(swaps, missing func() uint64) (uint64, uint64) {
	for i := 0; ; i++ {
		before := swaps()
		count := missing()
		if after := swaps(); after == before || i == 3 {
			return after, count
		}
	}
}

// tick takes one 500 ms reading: it keeps a sample, turns a counter that rose
// into a glitch event, and writes a health line when 10 s of playback have
// passed or playback stopped. A tick that writes no line allocates nothing; the
// tick that writes a health line (one in twenty while playing) allocates a few
// times to encode it.
func (m *studioLive) tick(in studioLiveInput) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickLocked(in)
}

func (m *studioLive) tickLocked(in studioLiveInput) {
	if m.ended {
		return
	}
	if m.have && m.prevPlay && in.Gen != m.prevGen {
		// A new stream is ticking and the old one was never flushed (its
		// watcher is late). Close the old window from the old stream's last
		// reading first, so its last stretch is written and the stopped gap
		// does not count as play time.
		m.stopLocked(m.lastIn)
	}
	newStream := !m.have || in.Gen != m.prevGen
	prevH, prevC, prevMissing := m.prevH, m.prevC, m.prevMissing
	if newStream {
		prevH = liveplay.Health{}
		prevC.Blocks, prevC.Overloads, prevC.LateCommands = 0, 0, 0
	}
	if newStream || in.StreamSwaps != m.prevSwaps {
		prevMissing = 0 // the counter belongs to the engine, which a swap replaces
	}
	cur := runlog.Counters{
		Blocks: in.Health.Blocks, Overloads: in.Health.Overloads, LateCommands: in.Health.LateCommands,
		StreamMissingFrames: in.StreamMissing,
	}
	if in.HasDevice {
		// A device is new only when its identity changes; one that stays open
		// across a stop keeps its baseline.
		if !m.haveDev || in.DeviceID != m.prevDevice {
			prevC.Callbacks, prevC.Dropouts, prevC.DeviceLate = 0, 0, 0
		}
		cur.Callbacks, cur.Dropouts, cur.DeviceLate = in.Callbacks, in.Dropouts, in.DeviceLate
	} else {
		cur.Callbacks, cur.Dropouts, cur.DeviceLate = prevC.Callbacks, prevC.Dropouts, prevC.DeviceLate
	}
	prevC.StreamMissingFrames = prevMissing
	delta := runlog.Window(prevC, cur)

	// The load over this tick, from the histogram's change.
	restart := in.Health.Blocks < prevH.Blocks
	var hist [liveplay.LoadBuckets]uint64
	loadSum := in.Health.LoadSum - prevH.LoadSum
	if restart {
		prevH = liveplay.Health{}
		loadSum = in.Health.LoadSum
	}
	top := -1
	for i := range hist {
		hist[i] = sub(in.Health.LoadCounts[i], prevH.LoadCounts[i])
		if hist[i] > 0 {
			top = i
		}
	}
	if loadSum < 0 {
		loadSum = 0
	}
	loadMean, loadMax := 0.0, 0.0
	if top >= 0 {
		switch {
		case in.Health.LoadMax > prevH.LoadMax:
			loadMax = in.Health.LoadMax // a new largest load: exact
		case top < len(liveplay.LoadEdges):
			loadMax = math.Min(liveplay.LoadEdges[top], in.Health.LoadMax) // an upper bound
		default:
			loadMax = in.Health.LoadMax
		}
	}
	// The counters are read one after another while the render thread keeps
	// writing, so one reading can be a block ahead of another: a block's
	// overload can be counted before the block itself, and the sum or the
	// histogram can be ahead of the largest load. Clamp the window so that
	// overloads never exceed blocks and the mean never exceeds the maximum; the
	// next reading corrects the difference.
	if delta.Overloads > delta.Blocks {
		delta.Overloads = delta.Blocks
	}
	if delta.Blocks == 0 {
		loadSum = 0
	} else {
		if loadMax > 0 && loadSum > float64(delta.Blocks)*loadMax {
			loadSum = float64(delta.Blocks) * loadMax
		}
		loadMean = loadSum / float64(delta.Blocks)
	}
	gcCycles, gcPause := m.gc.read()

	sample := liveSample{
		At: in.At, Playing: in.Playing, Bar: in.Bar, Beat: in.Beat, TempoMilli: in.TempoMilli,
		LoadMean: loadMean, LoadMax: loadMax,
		Blocks: delta.Blocks, Overloads: delta.Overloads, LateCommands: delta.LateCommands,
		Callbacks: delta.Callbacks, Dropouts: delta.Dropouts, DeviceLate: delta.DeviceLate,
		StreamMissingFrames: delta.StreamMissingFrames, CallbackMaxUS: in.CallbackMaxUS,
		GCCycles: gcCycles, GCPauseMaxMS: gcPause,
	}

	// A glitch names the 10 samples before this one, so look before pushing.
	sources := [...]struct {
		name string
		n    uint64
	}{
		{"engine_overload", delta.Overloads}, {"late_command", delta.LateCommands},
		{"device_dropout", delta.Dropouts}, {"device_late", delta.DeviceLate},
		{"stream_missing", delta.StreamMissingFrames},
	}
	for _, s := range sources {
		if s.n == 0 {
			continue
		}
		if count, ok := m.limiter.Offer(s.name, int(min(s.n, math.MaxInt32))); ok {
			m.glitchLocked(s.name, count, in, &sample)
		}
	}

	m.ring[m.ringN%liveSampleKeep] = sample
	m.ringN++

	// Sums over the session and over the health window.
	dt := 0.0
	if m.have && m.prevPlay && in.Gen == m.prevGen { // play time is between two readings of one stream
		if d := in.At.Sub(m.prevAt).Seconds(); d > 0 && d < 5 {
			dt = d
		}
	}
	for _, a := range []*liveAccum{&m.total, &m.window} {
		addCounters(&a.c, delta)
		for i := range hist {
			a.hist[i] += hist[i]
		}
		a.loadSum += loadSum
		a.loadMax = math.Max(a.loadMax, loadMax)
		a.cbMaxUS = math.Max(a.cbMaxUS, in.CallbackMaxUS)
		a.gcCycles += gcCycles
		a.gcPause = math.Max(a.gcPause, gcPause)
		a.playS += dt
	}
	m.prevH, m.prevGen, m.prevSwaps, m.prevMissing = in.Health, in.Gen, in.StreamSwaps, in.StreamMissing
	m.prevC = cur
	wasPlaying := m.prevPlay
	m.have, m.prevAt, m.prevPlay = true, in.At, in.Playing
	if in.HasDevice {
		if m.live != nil && (!m.hasDev || in.Device != m.device) {
			m.live.SetDevice(in.Device) // the device opened or changed: later lines carry it
		}
		m.haveDev, m.prevDevice = true, in.DeviceID
		m.device, m.hasDev = in.Device, true
	}
	m.lastIn = in
	m.lastIn.Stream = nil // keep no reference to the player

	if m.window.playS >= liveHealthWindow.Seconds()-1e-6 || (wasPlaying && !in.Playing && (m.window.playS > 0 || m.window.c.Blocks > 0)) {
		m.healthLocked(in)
	}
}

// glitchLocked writes one glitch event and keeps it for /api/health.
func (m *studioLive) glitchLocked(source string, count int, in studioLiveInput, sample *liveSample) {
	before := make([]runlog.Num, 0, liveLoadBefore)
	for i := min(liveLoadBefore, m.ringN, liveSampleKeep); i >= 1; i-- {
		before = append(before, runlog.Num(m.ring[(m.ringN-i)%liveSampleKeep].LoadMean))
	}
	g := runlog.Glitch{
		Source: source, Count: count,
		Pos:        runlog.GlitchPosition{Bar: in.Bar, Beat: in.Beat, Tick: in.Tick, SampleFrame: in.SampleFrame},
		TempoMilli: in.TempoMilli, Device: m.deviceFor(in), Tracks: in.Tracks,
		LoadBefore: before, LoadAt: runlog.Num(sample.LoadMax),
		GC: runlog.GCStats{Cycles: sample.GCCycles, PauseMaxMS: runlog.Num(sample.GCPauseMaxMS)},
	}
	if m.history != nil {
		g.Recent = m.history.recentEvents(in.At, liveRecentSpan, liveRecentKeep)
	}
	if source == "late_command" && in.Health.LateCommands > 0 {
		last := in.Health.LastLate
		late := &runlog.Late{Op: liveOpName(last.Op), TicksLate: int(min(last.TicksLate(), math.MaxInt32))}
		if last.Track != 0xff && in.Stream != nil {
			late.Track = in.Stream.TrackID(last.Track)
		}
		g.Late = late
	}
	if m.live != nil {
		m.live.Glitch(g)
	}
	kept := liveGlitch{
		At: in.At, Source: source, Count: count, Bar: in.Bar, Beat: in.Beat, Tick: in.Tick,
		ScoreRevision: m.score.Revision, TempoMilli: in.TempoMilli, LoadBefore: before, LoadAt: sample.LoadMax,
		Late: g.Late, Recent: g.Recent, GC: g.GC,
	}
	m.glitches[m.glitchN%liveGlitchKeep] = kept
	m.glitchN++
}

func (m *studioLive) deviceFor(in studioLiveInput) runlog.Device {
	if in.HasDevice {
		return in.Device
	}
	return m.device
}

// healthLocked writes the health line of the window so far and starts the next.
func (m *studioLive) healthLocked(in studioLiveInput) {
	w := &m.window
	if w.playS <= 0 && w.c.Blocks == 0 { // nothing played in the window
		w.reset()
		return
	}
	if m.live != nil {
		m.live.Health(runlog.Health{
			WindowS: runlog.Num(w.playS),
			Pos:     runlog.HealthPosition{Bar: in.Bar, Beat: in.Beat, TempoMilli: in.TempoMilli},
			Load:    w.loadStats(), Counters: w.c, CallbackMaxUS: runlog.Num(w.cbMaxUS),
			GC: runlog.GCStats{Cycles: w.gcCycles, PauseMaxMS: runlog.Num(w.gcPause)},
		})
	}
	w.reset()
}

// flush ends playback of one stream: it reads the counters one last time, so
// the last half second is counted, writes the window and marks playback
// stopped. The device baseline stays, so a device that stays open across a stop
// does not report its old counters again. It does nothing unless gen is the
// generation the monitor is reading, which keeps an old watcher from touching
// the window of a stream that replaced it. stream may be nil.
func (m *studioLive) flush(gen uint64, stream *liveplay.Player) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ended || !m.have || m.prevGen != gen {
		return
	}
	in := m.lastIn
	if stream != nil {
		in.Stream = stream
		in.Health = stream.Health()
		in.StreamSwaps, in.StreamMissing = streamSwapsAndMissing(stream.StreamSwaps, func() uint64 { return stream.StreamStats().MissingFrames })
		in.At = m.now()
	}
	m.stopLocked(in)
}

// flushReading ends playback of the stream that in belongs to, from a reading
// the caller took while the stream was still open. It does nothing unless in
// names the generation the monitor is reading; a flush that came first leaves
// the baseline at the same counters, so this one adds nothing.
func (m *studioLive) flushReading(in studioLiveInput) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ended || !m.have || m.prevGen != in.Gen {
		return
	}
	m.stopLocked(in)
}

// stopLocked reads in as the last reading of its stream, with playback
// stopped, and writes the window. The stream's baseline stays (m.have and
// m.prevGen), so a later reading of the same stream adds only what changed
// since this one, and a stream that closed is not counted again from 0. The
// device baseline stays too.
func (m *studioLive) stopLocked(in studioLiveInput) {
	in.Playing = false
	m.tickLocked(in)
	m.healthLocked(m.lastIn)
	m.prevPlay = false
}

// end writes what the limiter still holds, the last health window and the end
// line, and stops the writer. exit is "clean", "signal" or "error"; empty takes
// what setExit said, else "clean".
func (m *studioLive) end(exit string) {
	if m == nil {
		return
	}
	// One last reading first, outside the lock: the reader takes the
	// transport's lock, which is taken before the monitor's elsewhere.
	if m.reader != nil {
		if in, ok := m.reader(); ok {
			in.Playing = false
			m.tick(in)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ended {
		return
	}
	m.ended = true
	if exit == "" {
		exit = m.exit
	}
	if exit == "" {
		exit = "clean"
	}
	in := m.lastIn
	for _, h := range m.limiter.Flush() {
		var sample liveSample
		if m.ringN > 0 {
			sample = m.ring[(m.ringN-1)%liveSampleKeep]
		}
		m.glitchLocked(h.Source, h.Count, in, &sample)
	}
	m.healthLocked(in)
	if m.live == nil {
		return
	}
	totals := runlog.Totals{Counters: m.total.c, CallbackMaxUS: runlog.Num(m.total.cbMaxUS),
		GC: runlog.GCStats{Cycles: m.total.gcCycles, PauseMaxMS: runlog.Num(m.total.gcPause)}}
	m.live.End(runlog.SessionEnd{
		DurationS: runlog.Num(m.now().Sub(m.started).Seconds()), PlayS: runlog.Num(m.total.playS),
		Totals: totals, Glitches: m.glitchN, Load: m.total.loadStats(),
		EditsWritten: m.editsWritten, Requests: m.requests.summary(), Exit: exit,
	})
}

// liveOpNames names the engine's commands, built once from the engine's own
// operation constants.
var liveOpNames = map[uint16]string{
	uint16(cmd.OpPlay): "play", uint16(cmd.OpStop): "stop", uint16(cmd.OpSeek): "seek",
	uint16(cmd.OpSetTempo): "set_tempo", uint16(cmd.OpSetParam): "set_param", uint16(cmd.OpSetStep): "set_step",
	uint16(cmd.OpSetPatternLen): "set_pattern_len", uint16(cmd.OpSetPatternMeta): "set_pattern_meta",
	uint16(cmd.OpSelectPattern): "select_pattern", uint16(cmd.OpLaunchScene): "launch_scene",
	uint16(cmd.OpSetChain): "set_chain", uint16(cmd.OpNoteOn): "note_on", uint16(cmd.OpNoteOff): "note_off",
	uint16(cmd.OpSetLayerMask): "set_layer_mask", uint16(cmd.OpMeterRate): "meter_rate",
	uint16(cmd.OpDefineMacro): "define_macro", uint16(cmd.OpSetMacro): "set_macro", uint16(cmd.OpSetLayers): "set_layers",
	uint16(cmd.OpSetLayerMasks): "set_layer_masks", uint16(cmd.OpSetPhraseBars): "set_phrase_bars",
	uint16(cmd.OpSetChordStep): "set_chord_step", uint16(cmd.OpSetState): "set_state",
	uint16(cmd.OpTriggerStinger): "trigger_stinger", uint16(cmd.OpNoteExpression): "note_expression",
	uint16(cmd.OpSetTrackPosition): "set_track_position", uint16(cmd.OpSetListenerPosition): "set_listener_position",
	uint16(cmd.OpSetListenerRotation): "set_listener_rotation", uint16(cmd.OpSetSceneBinding): "set_scene_binding",
	uint16(cmd.OpBindNoteGroup): "bind_note_group", uint16(cmd.OpSetLiveGroup): "set_live_group",
	uint16(cmd.OpNoteVibrato): "note_vibrato",
}

// liveOpName names a kernel command in a late-command glitch.
func liveOpName(op uint16) string {
	if name, ok := liveOpNames[op]; ok {
		return name
	}
	return fmt.Sprintf("op_%d", op)
}

// ---- The document of GET /api/health -------------------------------------

type studioHealthPosition struct {
	Bar        int `json:"bar"`
	Beat       int `json:"beat"`
	TempoMilli int `json:"tempo_milli"`
}

type studioHealthLoad struct {
	Mean runlog.Num `json:"mean"`
	Max  runlog.Num `json:"max"`
}

// studioHealthSample is one 500 ms sample. Its counts are the change since the
// sample before.
type studioHealthSample struct {
	At       string               `json:"at"`
	Playing  bool                 `json:"playing"`
	Position studioHealthPosition `json:"position"`
	Load     studioHealthLoad     `json:"load"`
	runlog.Counters
	CallbackMaxUS runlog.Num     `json:"callback_max_us"`
	GC            runlog.GCStats `json:"gc"`
}

type studioHealthTotals struct {
	runlog.Totals
	PlayS    runlog.Num       `json:"play_s"`
	Glitches int              `json:"glitches"`
	Load     runlog.LoadStats `json:"load"`
}

type studioHealthGlitch struct {
	At            string          `json:"at"`
	Source        string          `json:"source"`
	Count         int             `json:"count"`
	Bar           int             `json:"bar"`
	Beat          int             `json:"beat"`
	Tick          int             `json:"tick"`
	ScoreRevision string          `json:"score_revision"`
	TempoMilli    int             `json:"tempo_milli"`
	LoadBefore    []runlog.Num    `json:"load_before"`
	LoadAt        runlog.Num      `json:"load_at"`
	Late          *runlog.Late    `json:"late,omitempty"`
	Recent        []runlog.Recent `json:"recent"`
	GC            runlog.GCStats  `json:"gc"`
}

type studioHealthAudioTiming struct {
	CallbackTime        audiobackend.TimingSummary `json:"callback_time"`
	WakeLate            audiobackend.TimingSummary `json:"wake_late"`
	WakeInterval        audiobackend.TimingSummary `json:"wake_interval"`
	CallbackLoopAllocs  uint64                     `json:"callback_loop_allocs,omitempty"`
	EngineLatencyFrames int                        `json:"engine_latency_frames"`
	EngineLatencyMS     runlog.Num                 `json:"engine_latency_ms"`
}

// studioHealthDocument is cicada.studio_health.v1.
type studioHealthDocument struct {
	Schema      string                   `json:"schema"`
	OK          bool                     `json:"ok"`
	Session     string                   `json:"session"`
	Current     *studioHealthSample      `json:"current"`
	History     []studioHealthSample     `json:"history"`
	Totals      studioHealthTotals       `json:"totals"`
	Device      *runlog.Device           `json:"device"`
	Glitches    []studioHealthGlitch     `json:"glitches"`
	AudioTiming *studioHealthAudioTiming `json:"audio_timing,omitempty"`
	Plugins     []liveplay.CLAPSlotStatus `json:"plugins,omitempty"`
	Loopback    *capture.LoopbackResult  `json:"loopback,omitempty"`
}

func healthTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func (s liveSample) document() studioHealthSample {
	return studioHealthSample{
		At: healthTime(s.At), Playing: s.Playing,
		Position: studioHealthPosition{Bar: s.Bar, Beat: s.Beat, TempoMilli: s.TempoMilli},
		Load:     studioHealthLoad{Mean: runlog.Num(s.LoadMean), Max: runlog.Num(s.LoadMax)},
		Counters: runlog.Counters{
			Blocks: s.Blocks, Overloads: s.Overloads, LateCommands: s.LateCommands, Callbacks: s.Callbacks,
			Dropouts: s.Dropouts, DeviceLate: s.DeviceLate, StreamMissingFrames: s.StreamMissingFrames,
		},
		CallbackMaxUS: runlog.Num(s.CallbackMaxUS),
		GC:            runlog.GCStats{Cycles: s.GCCycles, PauseMaxMS: runlog.Num(s.GCPauseMaxMS)},
	}
}

// document builds cicada.studio_health.v1. Before any playback it is valid:
// no current sample, an empty history and zero totals.
func (m *studioLive) document() studioHealthDocument {
	doc := studioHealthDocument{Schema: studioHealthSchema, OK: true, History: []studioHealthSample{}, Glitches: []studioHealthGlitch{}}
	if m == nil {
		return doc
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	doc.Session = m.sessionID
	n := min(m.ringN, liveSampleKeep)
	for i := n; i >= 1; i-- {
		doc.History = append(doc.History, m.ring[(m.ringN-i)%liveSampleKeep].document())
	}
	if n > 0 {
		last := doc.History[len(doc.History)-1]
		doc.Current = &last
	}
	doc.Totals = studioHealthTotals{
		Totals: runlog.Totals{Counters: m.total.c, CallbackMaxUS: runlog.Num(m.total.cbMaxUS),
			GC: runlog.GCStats{Cycles: m.total.gcCycles, PauseMaxMS: runlog.Num(m.total.gcPause)}},
		PlayS: runlog.Num(m.total.playS), Glitches: m.glitchN, Load: m.total.loadStats(),
	}
	if m.hasDev {
		dev := m.device
		doc.Device = &dev
	}
	for i := min(m.glitchN, liveGlitchKeep); i >= 1; i-- {
		g := m.glitches[(m.glitchN-i)%liveGlitchKeep]
		recent := g.Recent
		if recent == nil {
			recent = []runlog.Recent{}
		}
		doc.Glitches = append(doc.Glitches, studioHealthGlitch{
			At: healthTime(g.At), Source: g.Source, Count: g.Count, Bar: g.Bar, Beat: g.Beat, Tick: g.Tick,
			ScoreRevision: g.ScoreRevision, TempoMilli: g.TempoMilli, LoadBefore: g.LoadBefore, LoadAt: runlog.Num(g.LoadAt),
			Late: g.Late, Recent: recent, GC: g.GC,
		})
	}
	return doc
}

func (s *studio) healthState(w http.ResponseWriter, _ *http.Request) {
	doc := s.live.document()
	if s.transport != nil {
		s.transport.mu.Lock()
		var snap studioAudioSnapshot
		hasAudio := s.transport.audio != nil
		if hasAudio {
			snap = s.transport.audio.Snapshot()
		}
		var engineLat int
		var rate int
		if s.transport.stream != nil {
			engineLat = s.transport.stream.LatencyFrames()
		}
		rate = s.transport.sampleRate
		if rate == 0 && snap.SampleRate > 0 {
			rate = snap.SampleRate
		}
		if s.transport.lastLoopback != nil {
			cp := *s.transport.lastLoopback
			doc.Loopback = &cp
		}
		s.transport.mu.Unlock()

		if snap.Callbacks > 0 || (hasAudio && engineLat > 0) {
			var latMS float64
			if rate > 0 && engineLat > 0 {
				latMS = float64(engineLat) * 1000 / float64(rate)
			}
			t := &studioHealthAudioTiming{
				CallbackLoopAllocs:  snap.CallbackLoopAllocs,
				EngineLatencyFrames: engineLat,
				EngineLatencyMS:     runlog.Num(latMS),
			}
			if snap.CallbackTime != nil {
				t.CallbackTime = *snap.CallbackTime
			}
			if snap.WakeLate != nil {
				t.WakeLate = *snap.WakeLate
			}
			if snap.WakeInterval != nil {
				t.WakeInterval = *snap.WakeInterval
			}
			doc.AudioTiming = t
		}
	}
	if v, ok := studioPluginManagers.Load(s); ok {
		if mgr := v.(*studioPluginManager); mgr != nil && mgr.bridge != nil {
			statuses := mgr.bridge.Status()
			if len(statuses) > 0 {
				doc.Plugins = make([]liveplay.CLAPSlotStatus, 0, len(statuses))
				for _, st := range statuses {
					doc.Plugins = append(doc.Plugins, st)
				}
				sort.Slice(doc.Plugins, func(i, j int) bool {
					return doc.Plugins[i].Track < doc.Plugins[j].Track
				})
			}
		}
	}
	studioJSON(w, http.StatusOK, doc)
}

// ---- Requests -------------------------------------------------------------

// studioRequests counts the HTTP requests of a Studio session: how many,
// how many failed (status 500 and above) and the 3 slowest routes. It keeps
// the route pattern, never a path, a query or a body. The count is atomic; the
// short lock is taken only when a request is among the slowest.
type studioRequests struct {
	clock  func() time.Time // nil: time.Now; a test injects one
	count  atomic.Int64
	errors atomic.Int64
	floor  atomic.Int64 // nanoseconds of the 3rd slowest, once 3 are kept
	mu     sync.Mutex
	slow   []runlog.Route
}

const liveSlowRoutes = 3

func (r *studioRequests) done(route string, status int, elapsed time.Duration, timed bool) {
	r.count.Add(1)
	if status >= 500 {
		r.errors.Add(1)
	}
	if !timed || int64(elapsed) <= r.floor.Load() {
		return
	}
	ms := runlog.Num(float64(elapsed) / float64(time.Millisecond))
	r.mu.Lock()
	defer r.mu.Unlock()
	found := false
	for i := range r.slow {
		if r.slow[i].Route == route {
			if ms > r.slow[i].MS {
				r.slow[i].MS = ms
			}
			found = true
		}
	}
	if !found {
		r.slow = append(r.slow, runlog.Route{Route: route, MS: ms})
	}
	for i := 1; i < len(r.slow); i++ { // insertion sort, longest first
		for j := i; j > 0 && r.slow[j].MS > r.slow[j-1].MS; j-- {
			r.slow[j], r.slow[j-1] = r.slow[j-1], r.slow[j]
		}
	}
	if len(r.slow) > liveSlowRoutes {
		r.slow = r.slow[:liveSlowRoutes]
	}
	if len(r.slow) == liveSlowRoutes {
		r.floor.Store(int64(float64(r.slow[liveSlowRoutes-1].MS) * float64(time.Millisecond)))
	}
}

func (r *studioRequests) summary() runlog.Requests {
	if r == nil {
		return runlog.Requests{Slowest: []runlog.Route{}}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return runlog.Requests{Count: int(r.count.Load()), Errors: int(r.errors.Load()), Slowest: append([]runlog.Route{}, r.slow...)}
}

// wrap counts the requests of next. A connection that is upgraded (the live
// sockets) is counted but not timed: it stays open for the whole session.
func (r *studioRequests) wrap(next http.Handler) http.Handler {
	if r == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		now := r.clock
		if now == nil {
			now = time.Now
		}
		start := now()
		sw := &statusWriter{ResponseWriter: w}
		defer func() {
			route := req.Pattern
			if route == "" {
				route = "unmatched"
			}
			status := sw.status
			if status == 0 {
				status = http.StatusOK
			}
			if v := recover(); v != nil {
				r.done(route, http.StatusInternalServerError, now().Sub(start), true)
				panic(v)
			}
			r.done(route, status, now().Sub(start), !sw.hijacked && !sw.flushed)
		}()
		next.ServeHTTP(sw, req)
	})
}

// statusWriter notes the status code and keeps the optional interfaces of the
// writer it wraps (flush, hijack), which the live sockets need.
type statusWriter struct {
	http.ResponseWriter
	status   int
	hijacked bool
	flushed  bool
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(p []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(p)
}

func (s *statusWriter) Flush() { _ = s.FlushError() }

// FlushError flushes and returns the writer's own error, so
// http.NewResponseController(w).Flush reports a failed flush (a handler that
// sets a write deadline relies on it). A response that has flushed is a stream
// or a long answer, so it is counted but no longer timed.
func (s *statusWriter) FlushError() error {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	s.flushed = true
	return http.NewResponseController(s.ResponseWriter).Flush()
}

// Hijack hands the connection over, as the live sockets need. The request is
// then counted but not timed.
func (s *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := s.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	conn, rw, err := hijacker.Hijack()
	if err == nil {
		s.hijacked = true
		if s.status == 0 {
			s.status = http.StatusSwitchingProtocols
		}
	}
	return conn, rw, err
}

// Unwrap lets http.NewResponseController reach the real writer.
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// ---- Readings -------------------------------------------------------------

// liveDeviceInfo is the device description for a session line. It holds the
// audio library and the audio API, never the name of a device.
func liveDeviceFromSnapshot(s studioAudioSnapshot) runlog.Device {
	return runlog.Device{
		Backend: s.BackendName, Host: s.Host, SampleRate: s.SampleRate, PeriodFrames: s.PeriodFrames,
		RequestedPeriodFrames: s.RequestedPeriodFrames, OutputLatencyMS: runlog.Num(s.OutputLatencyMS), AudioPriority: s.AudioPriority,
	}
}

func liveDeviceFromFormat(f audiobackend.Format, requestedFrames int) runlog.Device {
	return runlog.Device{
		Backend: string(f.Backend), Host: f.Host, SampleRate: f.SampleRate, PeriodFrames: f.FramesPerPeriod,
		RequestedPeriodFrames: requestedFrames, OutputLatencyMS: runlog.Num(float64(f.Latency) / float64(time.Millisecond)), AudioPriority: f.Priority,
	}
}

// liveInputForStream reads the player's counters and position. frame is the
// newest transport frame from the telemetry publisher.
func liveInputForStream(at time.Time, gen uint64, stream *liveplay.Player, frame liveplay.TransportFrame, haveFrame bool) studioLiveInput {
	in := studioLiveInput{At: at, Gen: gen, Stream: stream, Health: stream.Health(), Tracks: stream.Tracks(), TempoMilli: int(stream.BPMMilli())}
	in.StreamSwaps, in.StreamMissing = streamSwapsAndMissing(stream.StreamSwaps, func() uint64 { return stream.StreamStats().MissingFrames })
	if haveFrame {
		in.Bar, in.Beat, in.Tick, in.SampleFrame = int(frame.Bar), int(frame.Beat), int(frame.Tick), frame.SampleFrame
		if frame.TempoMilli > 0 {
			in.TempoMilli = int(frame.TempoMilli)
		}
	}
	return in
}

// recentKind turns the ring's event kind into the one a glitch names: an edit
// that landed is an engine swap.
func recentKind(kind string, swap bool) string {
	if swap {
		return "engine_swap"
	}
	return strings.ReplaceAll(kind, "-", "_")
}

// ---- cicada play ----------------------------------------------------------

// playRecord is the live record of one "cicada play" run.
type playRecord struct {
	live   *studioLive
	stream *liveplay.Player
	audio  audiobackend.Stream
	pub    *liveplay.Publisher
	device runlog.Device
}

// newPlayRecord opens the telemetry session of a play run and writes its start
// line. A nil result is never returned: with telemetry off the session writes
// nothing.
func newPlayRecord(path string, stream *liveplay.Player, audio audiobackend.Stream, format audiobackend.Format) *playRecord {
	device := liveDeviceFromFormat(format, liveBlockFrames)
	r := &playRecord{
		live: newStudioLive("play", os.Getenv("CICADA_SESSION"), runlog.Options{}), stream: stream, audio: audio,
		pub: liveplay.NewPublisher(), device: device,
	}
	stream.SetPublisher(r.pub)
	revision := ""
	if source, err := os.ReadFile(path); err == nil {
		revision = studioRevision(source)
	}
	r.live.begin(path, revision, &device)
	r.live.reader = r.reading
	return r
}

// tick takes one reading. The watcher goroutine calls it every 500 ms.
func (r *playRecord) tick() {
	if r == nil {
		return
	}
	in, _ := r.reading()
	r.live.tick(in)
}

// reading reads the player and the device once.
func (r *playRecord) reading() (studioLiveInput, bool) {
	r.stream.PublishTelemetry()
	frame, haveFrame := r.pub.Transport()
	in := liveInputForStream(time.Now(), 1, r.stream, frame, haveFrame)
	in.Playing = true
	in.DeviceID, in.HasDevice, in.Device = 1, true, r.device
	stats := r.audio.Stats()
	in.Callbacks, in.Dropouts, in.DeviceLate = stats.Callbacks, stats.Dropouts, stats.Late
	in.CallbackMaxUS = float64(stats.CallbackMax) / float64(time.Microsecond)
	return in, true
}
