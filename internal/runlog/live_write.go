package runlog

import (
	"encoding/json"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// LiveQueue is the number of lines a Live holds for its writer. A line that
// finds the queue full is dropped and counted.
const LiveQueue = 64

// EndWait is how long End waits for the queue to drain.
const EndWait = 250 * time.Millisecond

// Live writes the live lines of one Studio or play session to live.jsonl.
//
// The caller never waits for the disk. Each Live has one writer goroutine and
// a queue of LiveQueue lines: Start, Health and Glitch encode the line, put
// it on the queue and return. When the queue is full the line is dropped and
// counted, and the count goes out as dropped_lines on the next health line
// and on the end line. The writer goroutine checks the store (off switch,
// folders, links), rotates and appends, with the rules of the run log. It is
// started by the first line, and ends in End, so call End when the session
// ends. A write that hangs on a stuck file system holds that one goroutine
// and nothing else: later lines are dropped.
type Live struct {
	o      Options
	id     string
	liveID string
	kind   string

	startDevice Device // the device given at the start; the start line keeps it
	actor       string
	binary      Binary

	store      Store
	storeOK    bool
	startScore *Score // the score given at the start; the start line keeps it

	smu    sync.Mutex
	score  *Score // the latest score, for lines without their own
	device Device // the latest device, for lines without their own

	mu      sync.Mutex // guards closed, started and the send on queue
	closed  bool
	started bool
	queue   chan []byte
	done    chan struct{}

	pending atomic.Int64 // lines queued or being written
	dropped atomic.Uint64
}

// NewLive opens a live session. kind is "studio" or "play". sessionID is the
// id the caller already uses (Studio's own); when empty, 16 random hex
// characters. score may be nil. The store is chosen as for a run: the project
// of the score, else the user store. Every line also carries live_id, made
// here, so two live sessions with one session id stay apart. NewLive writes
// nothing.
func NewLive(o Options, kind, sessionID string, score *Score, device Device) *Live {
	o = o.fill()
	l := &Live{o: o, kind: kind, device: device, startDevice: device, queue: make(chan []byte, LiveQueue), done: make(chan struct{})}
	l.id = sessionID
	if l.id == "" {
		l.id = newID(o)
	}
	l.liveID = newID(o)
	scorePath := ""
	if score != nil {
		scorePath = score.Path
	}
	if store, err := ResolveStore(o, scorePath); err == nil {
		l.store, l.storeOK = store, true
	}
	l.startScore = l.convertScore(score)
	l.score = l.startScore
	build := o.Build()
	revision := build.Revision
	if len(revision) > 12 {
		revision = revision[:12]
	}
	l.binary = Binary{Version: build.Version, Revision: revision, Modified: build.Modified, SoundRevision: build.SoundRevision}
	l.actor = cutUTF8(o.Getenv("CICADA_ACTOR"), MaxNameBytes)
	if l.actor == "" {
		l.actor = kind
	}
	return l
}

// convertScore copies a score and fits its path to the store.
func (l *Live) convertScore(score *Score) *Score {
	if score == nil {
		return nil
	}
	sc := *score
	if l.storeOK {
		cwd, _ := l.o.Getwd()
		home, _ := l.o.Home()
		sc.Path = storePath(l.store, cwd, sc.Path, home)
	}
	return &sc
}

// ID is the session id every line carries.
func (l *Live) ID() string { return l.id }

// LiveID is the id of this Live, in every line as live_id.
func (l *Live) LiveID() string { return l.liveID }

// SetScore records the score now playing. The watcher calls it after an
// engine swap, so a glitch or end line without its own score names the
// revision that was playing. The start line keeps the score given at the
// start.
func (l *Live) SetScore(score *Score) {
	sc := l.convertScore(score)
	l.smu.Lock()
	l.score = sc
	l.smu.Unlock()
}

// SetDevice records the audio device now in use. Studio has no device when
// its session starts, so the watcher calls this when one opens, and again if
// it changes. The end line and every glitch line without its own device carry
// the latest one; the start line keeps what was given at the start. It is
// safe from any goroutine and does not block.
func (l *Live) SetDevice(device Device) {
	l.smu.Lock()
	l.device = device
	l.smu.Unlock()
}

func (l *Live) currentDevice() Device {
	l.smu.Lock()
	defer l.smu.Unlock()
	return l.device
}

func (l *Live) currentScore() *Score {
	l.smu.Lock()
	defer l.smu.Unlock()
	return l.score
}

// Dropped is the number of dropped lines not yet reported in a line.
func (l *Live) Dropped() uint64 { return l.dropped.Load() }

func (l *Live) now(at string) string {
	if at != "" {
		return at
	}
	return l.o.Now().UTC().Format(timeFormat)
}

// Start writes the session's start line.
func (l *Live) Start() {
	l.enqueue(&LiveSession{
		Schema: LiveSessionSchema, ID: newID(l.o), At: l.now(""), Session: l.id, LiveID: l.liveID, Actor: l.actor, Binary: l.binary,
		Phase: "start", Kind: l.kind, Score: l.startScore, Device: l.startDevice,
	}, nil)
}

// Health writes one health sample. Schema, Session, LiveID and DroppedLines
// are set here. When At is empty it is the start of the window: now minus
// window_s (design section 2.1).
func (l *Live) Health(h Health) {
	h.Schema, h.Session, h.LiveID = HealthSchema, l.id, l.liveID
	if h.At == "" {
		at := l.o.Now()
		if w := float64(h.WindowS); w > 0 && !math.IsInf(w, 0) && !math.IsNaN(w) {
			at = at.Add(-time.Duration(w * float64(time.Second)))
		}
		h.At = at.UTC().Format(timeFormat)
	}
	reported := l.dropped.Swap(0)
	h.DroppedLines = reported
	l.enqueue(&h, func() { l.dropped.Add(reported) })
}

// Glitch writes one glitch event. Schema, ID, Session and LiveID are set
// here; At is set when empty, and Score is the latest score when nil.
func (l *Live) Glitch(g Glitch) {
	g.Schema, g.Session, g.LiveID, g.At, g.ID = GlitchSchema, l.id, l.liveID, l.now(g.At), newID(l.o)
	if g.Score == nil {
		g.Score = l.currentScore()
	}
	if g.Device == (Device{}) {
		g.Device = l.currentDevice()
	}
	g.normalize()
	if data, err := json.Marshal(&g); err == nil && len(data) > MaxLineBytes {
		// Over the cap: keep the event, drop the context lists.
		g.Recent, g.LoadBefore = []Recent{}, []Num{}
	}
	l.enqueue(&g, nil)
}

// End writes the end line, waits at most EndWait for the queue to drain, and
// stops the writer. After End every call does nothing.
func (l *Live) End(e SessionEnd) {
	exit := e.Exit
	if exit == "" {
		exit = "clean"
	}
	req := e.Requests
	req.normalize()
	line := &LiveSession{
		Schema: LiveSessionSchema, ID: newID(l.o), At: l.now(""), Session: l.id, LiveID: l.liveID, Actor: l.actor, Binary: l.binary,
		Phase: "end", Kind: l.kind, Score: l.currentScore(), Device: l.currentDevice(),
		DurationS: &e.DurationS, PlayS: &e.PlayS, Totals: &e.Totals, Glitches: &e.Glitches,
		Load: &e.Load, EditsWritten: &e.EditsWritten, Requests: &req, Exit: exit,
	}
	line.DroppedLines = l.dropped.Swap(0)
	data, err := json.Marshal(line)

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true // no producer can send after this: they check under mu
	l.mu.Unlock()

	deadline := time.NewTimer(EndWait)
	defer deadline.Stop()
	if err == nil && len(data) <= MaxLineBytes {
		l.startWriter() // End may be the first call
		l.pending.Add(1)
		select {
		case l.queue <- data:
		case <-deadline.C:
			l.pending.Add(-1)
			l.dropped.Add(1)
		}
	}
	close(l.queue)
	l.mu.Lock()
	running := l.started
	l.mu.Unlock()
	if running {
		select {
		case <-l.done:
		case <-deadline.C:
		}
	}
}

// Flush waits until the queue is written, or the timeout passes, and reports
// whether it is empty. Tests use it; End does the same for the watcher.
func (l *Live) Flush(timeout time.Duration) bool {
	end := time.Now().Add(timeout)
	for l.pending.Load() > 0 {
		if time.Now().After(end) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
	return true
}

// enqueue encodes a line and puts it on the queue without waiting. If the
// queue is full the line is dropped, counted, and undo (if any) runs.
func (l *Live) enqueue(v any, undo func()) {
	data, err := json.Marshal(v)
	if err != nil {
		debugf(l.o, err)
		return
	}
	if len(data) > MaxLineBytes {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	l.startWriterLocked()
	l.pending.Add(1)
	select {
	case l.queue <- data:
	default:
		l.pending.Add(-1)
		l.dropped.Add(1)
		if undo != nil {
			undo()
		}
	}
}

func (l *Live) startWriter() {
	l.mu.Lock()
	l.startWriterLocked()
	l.mu.Unlock()
}

func (l *Live) startWriterLocked() {
	if l.started {
		return
	}
	l.started = true
	go l.run()
}

// run is the writer goroutine. It is the only place that touches the disk.
func (l *Live) run() {
	defer close(l.done)
	for data := range l.queue {
		l.writeOne(data)
		l.pending.Add(-1)
	}
}

func (l *Live) writeOne(data []byte) {
	defer func() {
		if v := recover(); v != nil {
			debugf(l.o, fmt.Errorf("panic: %v", v))
		}
	}()
	if !l.storeOK || EnvOff(l.o) {
		return
	}
	if on, _ := l.store.Status(l.o); !on {
		return
	}
	if err := l.store.Append(l.o, LiveFile, data); err != nil {
		debugf(l.o, err)
	}
}
