//go:build !tinygo

package clap

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"m31labs.dev/cicada/host/claphost"
)

// SlotState reports the lifecycle status of a persistent CLAP worker slot.
type SlotState uint8

const (
	StateReady SlotState = iota
	StateCrashed
	StateClosed
)

func (s SlotState) String() string {
	switch s {
	case StateReady:
		return "ready"
	case StateCrashed:
		return "crashed"
	case StateClosed:
		return "closed"
	default:
		return "unknown"
	}
}

type boundedStderr struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (b *boundedStderr) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max <= 0 {
		b.max = 8192
	}
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = append(b.buf[:0], b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *boundedStderr) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}

func (b *boundedStderr) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = b.buf[:0]
}

// slotWorkerHandle is the close/kill surface for a running worker,
// reachable without s.mu so Close can unblock a hung worker RPC (which
// holds s.mu) before waiting for the pipeline goroutine.
type slotWorkerHandle struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
	proc   *os.Process
}

// carryStagingCapacity bounds QueueEvent staging for both paths.
const carryStagingCapacity = maxStreamEvents

// stagingRing is a bounded producer-serialized event ring. Producers
// publish under Slot.stageMu; the async callback consumes a published
// snapshot without locking (single consumer). The synchronous path
// drains under stageMu.
type stagingRing struct {
	buf  []Event
	mask uint32
	head atomic.Uint32
	tail atomic.Uint32
}

func (r *stagingRing) init(capacity int) {
	if r.buf != nil {
		return
	}
	n := uint32(2)
	for n < uint32(capacity) {
		n <<= 1
	}
	r.buf = make([]Event, n)
	r.mask = n - 1
	r.head.Store(0)
	r.tail.Store(0)
}

// queue publishes ev; caller must hold stageMu. False when full.
func (r *stagingRing) queue(ev Event) bool {
	if r.buf == nil {
		return false
	}
	tail := r.tail.Load()
	if tail-r.head.Load() >= uint32(len(r.buf)) {
		return false
	}
	r.buf[tail&r.mask] = ev
	r.tail.Store(tail + 1)
	return true
}

// copyTo copies the published prefix into dst without locking (async
// callback, single consumer) and advances the consumer head.
func (r *stagingRing) copyTo(dst []Event) int {
	if r.buf == nil {
		return 0
	}
	head := r.head.Load()
	n := r.tail.Load() - head
	if uint32(len(dst)) < n {
		n = uint32(len(dst))
	}
	for i := uint32(0); i < n; i++ {
		dst[i] = r.buf[(head+i)&r.mask]
	}
	r.head.Store(head + n)
	return int(n)
}

func (r *stagingRing) clear() {
	if r.buf == nil {
		return
	}
	r.head.Store(r.tail.Load())
}

func (s *Slot) clearStaged() {
	s.stageMu.Lock()
	s.stageRing.clear()
	s.stageMu.Unlock()
}

// initAsyncCarry builds the staging ring, shared carry and callback
// scratch. OpenSlot calls it at open; hand-built slots (tests) get the
// same constructor treatment on first async use rather than callback-
// time growth of individual buffers.
func (s *Slot) initAsyncCarry() {
	if s.carry != nil {
		return
	}
	s.stageRing.init(carryStagingCapacity)
	// Size the parameter table from the fetched catalog so a catalog
	// at or beyond the default capacity cannot fill every cell at
	// open and starve runtime inserts of their recovery cells:
	// max(default, 2*len(catalog)), capped at maxSlotCarryParams.
	paramCapacity := defaultCarryParams
	if n := 2 * len(s.carryParamIDs); n > paramCapacity {
		paramCapacity = n
	}
	if paramCapacity > maxSlotCarryParams {
		paramCapacity = maxSlotCarryParams
	}
	s.carry = newCarryForSlot(CarryConfig{
		VoiceCapacity: s.cfg.AsyncVoices,
		CLAPNotes:     s.info.CLAPNotes,
		ParamCapacity: paramCapacity,
		ParamIDs:      s.carryParamIDs,
	})
	s.asyncIn = make([]Event, defaultCarryMaxIncoming)
}

// Slot hosts a single CLAP plugin instance inside an isolated, persistent
// cicada-clap-worker --stream subprocess.
type Slot struct {
	// Only worker/control paths under mu write these. The audio callback
	// observes the controls of the last successful block without an RPC.
	performance             atomic.Uint64
	edits                   uint64
	insertMu                sync.Mutex
	chain                   atomic.Pointer[insertChain]
	isInsert, insertsClosed bool

	mu     sync.Mutex
	cfg    SlotConfig
	worker string
	info   SlotInfo

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr *boundedStderr

	state         SlotState
	lastCrash     string
	crashCount    atomic.Uint64
	droppedEvents atomic.Uint64

	// stageMu serializes control-side producers publishing into the
	// staging ring (and the synchronous drain). The async callback
	// never locks it: it snapshots the published ring prefix.
	stageMu   sync.Mutex
	stageRing stagingRing

	cachedParams  map[uint32]float64
	automation    []claphost.AutomationLane
	macroBindings []MacroBinding
	lastState     []byte

	reqScratch []byte
	repScratch []byte
	txPayload  []byte

	// Asynchronous pipeline (nil in synchronous/offline mode). Created
	// once by OpenSlot when SlotConfig.Async is set; pipelineGen is
	// bumped on Reset/Restart so in-flight replies are discarded.
	pipeline      *Pipeline
	pipelineGen   atomic.Uint64
	pluginLatency atomic.Uint32
	asyncFramePos int64
	// carry is the shared carry (carry.go), owned by the single async
	// callback goroutine. asyncIn is its combined staging+caller
	// scratch, preallocated at open.
	carry   *Carry
	asyncIn []Event
	// carryParamIDs is the plugin parameter catalog fetched on the
	// control plane at OpenSlot (see OpenSlot) and pre-registered in
	// the carry. Nil when the plugin reports no parameters or the
	// fetch failed; runtime inserts are then chain-bounded by
	// paramUpsert.
	carryParamIDs []uint32
	// asyncResetRequested is posted by Reset/Restart (any goroutine) and
	// consumed by renderAsync, which drops attacks still queued in the
	// carry FIFO (releases and parameters stay).
	asyncResetRequested atomic.Bool
	workerHandle        atomic.Pointer[slotWorkerHandle]

	renderHist   [32]atomic.Uint64
	renderBlocks atomic.Uint64
	renderMaxNS  atomic.Int64
}

// SlotJitterStats reports per-block worker RPC render timing and async pipeline counters.
type SlotJitterStats struct {
	Blocks                uint64  `json:"blocks"`
	P50US                 float64 `json:"p50_us"`
	P95US                 float64 `json:"p95_us"`
	P99US                 float64 `json:"p99_us"`
	MaxUS                 float64 `json:"max_us"`
	PipelineUnderruns     uint64  `json:"pipeline_underruns,omitempty"`
	PipelineStaleReplies  uint64  `json:"pipeline_stale_replies,omitempty"`
	PipelineDroppedBlocks uint64  `json:"pipeline_dropped_blocks,omitempty"`
	PipelineWorkerErrors  uint64  `json:"pipeline_worker_errors,omitempty"`
}

func (s *Slot) recordRenderDuration(d time.Duration) {
	ns := d.Nanoseconds()
	if ns < 0 {
		ns = 0
	}
	bucket := 0
	if d >= time.Microsecond {
		bucket = bits.Len64(uint64(d) / uint64(time.Microsecond))
		if bucket >= len(s.renderHist) {
			bucket = len(s.renderHist) - 1
		}
	}
	s.renderHist[bucket].Add(1)
	s.renderBlocks.Add(1)
	for {
		cur := s.renderMaxNS.Load()
		if ns <= cur || s.renderMaxNS.CompareAndSwap(cur, ns) {
			return
		}
	}
}

// JitterStats returns a lock-free snapshot of worker RPC render timing and
// asynchronous pipeline underrun/error counters.
func (s *Slot) JitterStats() SlotJitterStats {
	if s == nil {
		return SlotJitterStats{}
	}
	var buckets [32]uint64
	var total uint64
	for i := range s.renderHist {
		v := s.renderHist[i].Load()
		buckets[i] = v
		total += v
	}
	out := SlotJitterStats{
		Blocks: total,
		MaxUS:  float64(s.renderMaxNS.Load()) / float64(time.Microsecond),
	}
	if total > 0 {
		pct := func(p float64) float64 {
			target := uint64(math.Ceil(float64(total) * p))
			if target == 0 {
				target = 1
			}
			var cum uint64
			for i, v := range buckets {
				cum += v
				if cum >= target {
					return float64(uint64(1) << i)
				}
			}
			return float64(uint64(1) << (len(buckets) - 1))
		}
		out.P50US = pct(0.50)
		out.P95US = pct(0.95)
		out.P99US = pct(0.99)
	}
	if s.pipeline != nil {
		ps := s.pipeline.Stats()
		out.PipelineUnderruns = ps.Underruns
		out.PipelineStaleReplies = ps.StaleReplies
		out.PipelineDroppedBlocks = ps.DroppedBlocks
		out.PipelineWorkerErrors = ps.WorkerErrors
	}
	return out
}

// OpenSlot starts a persistent cicada-clap-worker --stream subprocess, opens the
// requested CLAP plugin, and configures it for audio block streaming.
func OpenSlot(ctx context.Context, cfg SlotConfig) (*Slot, error) {
	if strings.TrimSpace(cfg.PluginPath) == "" {
		return nil, fmt.Errorf("plugin path is required")
	}
	worker, err := claphost.FindWorker(cfg.WorkerPath)
	if err != nil {
		return nil, err
	}
	absPlugin, err := claphost.ResolvePluginPath(cfg.PluginPath)
	if err != nil {
		return nil, err
	}
	pin, err := claphost.FileSHA256(absPlugin)
	if err != nil {
		return nil, fmt.Errorf("read plugin: %w", err)
	}
	if cfg.ExpectedSHA256 != "" && pin != cfg.ExpectedSHA256 {
		return nil, fmt.Errorf("the plugin changed before opening")
	}
	if cfg.SampleRate == 0 {
		cfg.SampleRate = claphost.SampleRate
	}
	if cfg.SampleRate < 8000 || cfg.SampleRate > 192000 {
		return nil, fmt.Errorf("sample rate %d out of range [8000..192000]", cfg.SampleRate)
	}
	if cfg.MaxFrames == 0 {
		cfg.MaxFrames = 512
	}
	if cfg.MaxFrames < 1 || cfg.MaxFrames > maxStreamFrames {
		return nil, fmt.Errorf("max frames %d out of range [1..%d]", cfg.MaxFrames, maxStreamFrames)
	}
	cfg.PluginPath = absPlugin
	cfg.WorkerPath = worker

	s := &Slot{
		cfg:          cfg,
		worker:       worker,
		stderr:       &boundedStderr{max: 8192},
		cachedParams: make(map[uint32]float64),
		info: SlotInfo{
			PluginPath:   absPlugin,
			PluginSHA256: pin,
			SampleRate:   cfg.SampleRate,
			MaxFrames:    cfg.MaxFrames,
		},
	}
	if err := s.startProcessLocked(ctx); err != nil {
		return nil, err
	}
	if cfg.Async {
		mode := PipelineInstrument
		if s.info.HasAudioIn {
			mode = PipelineEffect
		}
		pipe, err := NewPipeline(PipelineConfig{
			MaxFrames: cfg.MaxFrames, Blocks: cfg.PipelineBlocks,
			LatencyBlocks: cfg.PipelineLatencyBlocks, MaxEvents: maxStreamEvents,
			Mode: mode,
			renderAt: func(pos Transport, events []Event, inL, inR, outL, outR []float32) error {
				s.mu.Lock()
				defer s.mu.Unlock()
				return s.renderAtLocked(pos, events, inL, inR, outL, outR)
			},
		})
		if err != nil {
			_ = s.Close()
			return nil, err
		}
		s.pipeline = pipe
		s.pipelineGen.Store(1)
		// Fetch the parameter catalog on the control plane (the
		// plugin is configured by now) so the carry's chain check
		// and hash-seed rescue run at construction, not per-callback.
		// Only plugins reporting parameters are queried; on any
		// fetch error the carry starts catalog-free and paramUpsert
		// refuses runtime inserts past the chain limit.
		if s.info.HasParams {
			if params, err := s.GetParams(); err == nil {
				ids := make([]uint32, len(params))
				for i, pv := range params {
					ids[i] = pv.ID
				}
				s.carryParamIDs = ids
			}
		}
		s.initAsyncCarry()
		if err := pipe.Start(); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	return s, nil
}

func (s *Slot) startProcessLocked(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	s.stderr.Reset()
	exe, path, err := claphost.StreamWorker(ctx, s.worker, s.cfg.PluginPath)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "--stream")
	cmd.Stderr = s.stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("clap worker stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("clap worker stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return fmt.Errorf("start clap worker: %w", err)
	}
	s.cmd = cmd
	s.stdin = stdin
	s.stdout = stdout
	s.workerHandle.Store(&slotWorkerHandle{stdin: stdin, stdout: stdout, proc: cmd.Process})
	s.state = StateReady

	if err := s.openAndConfigureLocked(path); err != nil {
		s.killProcessLocked()
		return err
	}
	return nil
}

func (s *Slot) openAndConfigureLocked(path string) error {
	pathBytes := []byte(path)
	idBytes := []byte(s.cfg.PluginID)
	openReq := make([]byte, 8+len(pathBytes)+len(idBytes))
	binary.LittleEndian.PutUint32(openReq[0:4], uint32(len(pathBytes)))
	copy(openReq[4:4+len(pathBytes)], pathBytes)
	binary.LittleEndian.PutUint32(openReq[4+len(pathBytes):8+len(pathBytes)], uint32(len(idBytes)))
	copy(openReq[8+len(pathBytes):], idBytes)

	rep, err := s.rpcLocked(opOpen, openReq)
	if err != nil {
		return err
	}
	if len(rep) < 20 {
		return fmt.Errorf("malformed open reply from clap worker")
	}
	flags := binary.LittleEndian.Uint32(rep[0:4])
	inCh := int(binary.LittleEndian.Uint32(rep[4:8]))
	outCh := int(binary.LittleEndian.Uint32(rep[8:12]))
	paramCount := int(binary.LittleEndian.Uint32(rep[12:16]))
	actualIDLen := int(binary.LittleEndian.Uint32(rep[16:20]))
	if 20+actualIDLen != len(rep) {
		return fmt.Errorf("malformed plugin ID in clap open reply")
	}
	actualID := string(rep[20:])

	var cfgReq [12]byte
	binary.LittleEndian.PutUint32(cfgReq[0:4], uint32(s.cfg.SampleRate))
	binary.LittleEndian.PutUint32(cfgReq[4:8], uint32(s.cfg.MaxFrames))
	if s.cfg.Offline {
		binary.LittleEndian.PutUint32(cfgReq[8:12], 1)
	}
	cfgRep, err := s.rpcLocked(opConfigure, cfgReq[:])
	if err != nil {
		return err
	}
	if len(cfgRep) != 12 {
		return fmt.Errorf("malformed configure reply from clap worker")
	}
	latency := binary.LittleEndian.Uint32(cfgRep[0:4])
	inCh = int(binary.LittleEndian.Uint32(cfgRep[4:8]))
	outCh = int(binary.LittleEndian.Uint32(cfgRep[8:12]))

	s.info.PluginID = actualID
	s.info.HasNoteIn = flags&(1<<0) != 0
	s.info.HasAudioIn = flags&(1<<1) != 0
	s.info.HasState = flags&(1<<2) != 0
	s.info.HasParams = flags&(1<<3) != 0
	s.info.CLAPNotes = flags&(1<<4) != 0
	s.info.InputChannels = inCh
	s.info.OutputChannels = outCh
	s.info.ParamCount = paramCount
	s.info.LatencyFrames = latency
	s.pluginLatency.Store(latency)
	s.info.SampleRate = s.cfg.SampleRate
	s.info.MaxFrames = s.cfg.MaxFrames
	return nil
}

func (s *Slot) rpcLocked(opcode uint32, payload []byte) ([]byte, error) {
	if s.state == StateClosed {
		return nil, ErrSlotClosed
	}
	if s.state == StateCrashed {
		return nil, fmt.Errorf("%w: %s", ErrWorkerCrashed, s.lastCrash)
	}
	if s.stdin == nil || s.stdout == nil {
		return nil, s.handleCrashLocked(errors.New("worker pipes unavailable"))
	}
	if err := writeRequestFrame(s.stdin, &s.reqScratch, opcode, payload); err != nil {
		return nil, s.handleCrashLocked(err)
	}
	repOp, status, repPayload, err := readReplyFrame(s.stdout, &s.repScratch)
	if err != nil {
		return nil, s.handleCrashLocked(err)
	}
	if repOp != opcode {
		return nil, s.handleCrashLocked(fmt.Errorf("unexpected opcode %d for %d", repOp, opcode))
	}
	if status != 0 {
		msg := strings.TrimSpace(string(repPayload))
		if msg == "" {
			msg = fmt.Sprintf("clap worker error %d", status)
		}
		return nil, errors.New(msg)
	}
	return repPayload, nil
}

func (s *Slot) handleCrashLocked(cause error) error {
	if s.state == StateClosed {
		return ErrSlotClosed
	}
	s.killProcessLocked()
	msg := cause.Error()
	if tail := s.stderr.String(); tail != "" {
		msg = fmt.Sprintf("%s (%s)", msg, tail)
	}
	s.state = StateCrashed
	if s.isInsert {
		// Until restart, this effect passes audio through immediately.
		s.pluginLatency.Store(0)
	}
	s.lastCrash = msg
	s.crashCount.Add(1)
	return fmt.Errorf("%w: %s", ErrWorkerCrashed, msg)
}

func (s *Slot) killProcessLocked() {
	if s.stdin != nil {
		_ = s.stdin.Close()
		s.stdin = nil
	}
	if s.stdout != nil {
		_ = s.stdout.Close()
		s.stdout = nil
	}
	if s.cmd != nil {
		if s.cmd.Process != nil {
			done := make(chan error, 1)
			go func(c *exec.Cmd) { done <- c.Wait() }(s.cmd)
			select {
			case <-done:
			case <-time.After(150 * time.Millisecond):
				_ = s.cmd.Process.Kill()
				<-done
			}
		}
		s.cmd = nil
	}
}

// Info returns the opened plugin metadata and stream configuration.
func (s *Slot) Info() SlotInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	info := s.info
	info.LatencyFrames += s.insertLatency()
	return info
}

// State returns the current lifecycle state of the worker slot.
func (s *Slot) State() SlotState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// CrashCount returns the total number of detected worker crashes on this slot.
func (s *Slot) CrashCount() uint64 {
	return s.crashCount.Load()
}

// LastError returns the most recent crash description if the slot crashed.
func (s *Slot) LastError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastCrash
}

// PID returns the worker OS process ID, or 0 if not running.
func (s *Slot) PID() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd != nil && s.cmd.Process != nil {
		return s.cmd.Process.Pid
	}
	return 0
}

// QueueEvent stages an event without blocking on worker IPC. Staged events are
// flushed in the next Render call. It reports false (and counts the drop)
// when the staging queue is full, instead of silently discarding.
func (s *Slot) QueueEvent(ev Event) bool {
	s.stageMu.Lock()
	defer s.stageMu.Unlock()
	if s.stageRing.buf == nil {
		// Zero-value slots (tests) have no constructor; build the ring
		// on the control side here rather than growing it later.
		s.stageRing.init(carryStagingCapacity)
	}
	if !s.stageRing.queue(ev) {
		s.droppedEvents.Add(1)
		return false
	}
	return true
}

// DroppedEvents reports events rejected or dropped by this slot's
// staging and render queues (excess attacks beyond the stream limit).
func (s *Slot) DroppedEvents() uint64 {
	return s.droppedEvents.Load()
}

// PerformanceStamp changes with successful parameter writes, rendered
// macro values and changes to the insert chain. It is not a device ID.
func (s *Slot) PerformanceStamp() uint64 { return s.performance.Load() }

// QueueParam stages a live parameter change for the next rendered block.
func (s *Slot) QueueParam(paramID uint32, value float64) bool {
	return s.QueueEvent(Event{Kind: EventParam, ID: paramID, Value: value})
}

// QueueMIDI stages a 3-byte MIDI event for the next rendered block.
func (s *Slot) QueueMIDI(frameOffset uint32, status, data1, data2 byte, noteID uint32) bool {
	return s.QueueEvent(Event{
		Kind:        EventMIDI,
		FrameOffset: frameOffset,
		ID:          noteID,
		MIDI:        [3]byte{status, data1, data2},
	})
}

func (s *Slot) drainStaged(extra []Event) []Event {
	s.stageMu.Lock()
	defer s.stageMu.Unlock()
	if s.stageRing.buf == nil {
		return extra
	}
	head := s.stageRing.head.Load()
	n := int(s.stageRing.tail.Load() - head)
	if n == 0 {
		return extra
	}
	out := make([]Event, 0, n+len(extra))
	for i := 0; i < n; i++ {
		out = append(out, s.stageRing.buf[(head+uint32(i))&s.stageRing.mask])
	}
	s.stageRing.clear()
	out = append(out, extra...)
	return out
}

// SetParam validates and sends a parameter value change immediately to the worker.
func (s *Slot) SetParam(paramID uint32, value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fmt.Errorf("parameter value must be finite")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bindingLocked(paramID) >= 0 {
		return fmt.Errorf("parameter %d follows a macro. Unbind it before editing", paramID)
	}
	for _, lane := range s.automation {
		if lane.ParamID == paramID {
			return fmt.Errorf("parameter %d is automated. Edit or clear its lane first", paramID)
		}
	}
	return s.setParamLocked(paramID, value)
}

func (s *Slot) setParamLocked(paramID uint32, value float64) error {
	var payload [16]byte
	binary.LittleEndian.PutUint32(payload[0:4], 1)
	binary.LittleEndian.PutUint32(payload[4:8], paramID)
	binary.LittleEndian.PutUint64(payload[8:16], math.Float64bits(value))

	if _, err := s.rpcLocked(opSetParam, payload[:]); err != nil {
		return err
	}
	s.cachedParams[paramID] = value
	s.edits++
	return nil
}

// PushEvents delivers a batch of MIDI or parameter events to the worker queue.
func (s *Slot) PushEvents(events []Event) error {
	if len(events) == 0 {
		return nil
	}
	if len(events) > maxStreamEvents {
		return fmt.Errorf("event count %d exceeds limit %d", len(events), maxStreamEvents)
	}
	buf := make([]byte, 4+len(events)*wireEventBytes)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(events)))
	for i, ev := range events {
		encodeWireEvent(buf[4+i*wireEventBytes:4+(i+1)*wireEventBytes], ev)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.rpcLocked(opPushEvents, buf); err != nil {
		return err
	}
	for _, ev := range events {
		if ev.Kind == EventParam {
			s.cachedParams[ev.ID] = ev.Value
			s.edits++
		}
	}
	return nil
}

// renderBlockLocked is the former body of Render: one synchronous RPC
// round trip. The caller must hold s.mu (the synchronous Render and the
// pipeline worker goroutine both do). Keeping it separate is what moves
// the RPC off the callback in async mode without changing the wire
// protocol or offline behavior.
func (s *Slot) renderBlockLocked(events []Event, inL, inR, outL, outR []float32) error {
	return s.renderAtLocked(Transport{}, events, inL, inR, outL, outR)
}

func (s *Slot) renderAtLocked(pos Transport, events []Event, inL, inR, outL, outR []float32) error {
	frames := len(outL)
	if frames > s.cfg.MaxFrames {
		return fmt.Errorf("frame count %d exceeds configured max_frames %d", frames, s.cfg.MaxFrames)
	}
	for _, ev := range events {
		if ev.Kind == EventParam {
			s.cachedParams[ev.ID] = ev.Value
		}
	}
	hasInput := inL != nil || inR != nil
	var controls [claphost.MaxAutomationLanes]Event
	n := s.macroEvents(pos, controls[:max(0, min(len(controls), maxStreamEvents-len(events)))])
	need := 12 + (n+len(events))*wireEventBytes
	if pos.Tempo != 0 {
		need += claphost.TransportBytes
	}
	if hasInput {
		need += frames * 8
	}
	if cap(s.txPayload) < need {
		s.txPayload = make([]byte, need)
	}
	payload := s.txPayload[:need]
	binary.LittleEndian.PutUint32(payload[0:4], uint32(frames))
	var flags uint32
	if pos.Tempo != 0 {
		flags |= 2
		pos.Encode(payload[need-claphost.TransportBytes:])
	}
	if hasInput {
		flags |= 1
	}
	binary.LittleEndian.PutUint32(payload[4:8], flags)
	binary.LittleEndian.PutUint32(payload[8:12], uint32(n+len(events)))
	off := 12
	for _, ev := range controls[:n] {
		encodeWireEvent(payload[off:off+wireEventBytes], ev)
		off += wireEventBytes
	}
	for _, ev := range events {
		encodeWireEvent(payload[off:off+wireEventBytes], ev)
		off += wireEventBytes
	}
	if hasInput {
		for i := 0; i < frames; i++ {
			binary.LittleEndian.PutUint32(payload[off+i*8:], math.Float32bits(inL[i]))
			binary.LittleEndian.PutUint32(payload[off+i*8+4:], math.Float32bits(inR[i]))
		}
	}

	start := time.Now()
	rep, err := s.rpcLocked(opRender, payload)
	s.recordRenderDuration(time.Since(start))
	if err != nil {
		return err
	}
	if len(rep) != frames*8 {
		return s.handleCrashLocked(fmt.Errorf("unexpected PCM reply bytes: got %d want %d", len(rep), frames*8))
	}
	for i := 0; i < frames; i++ {
		outL[i] = math.Float32frombits(binary.LittleEndian.Uint32(rep[i*8:]))
		outR[i] = math.Float32frombits(binary.LittleEndian.Uint32(rep[i*8+4:]))
	}
	s.renderInserts(pos, outL, outR)
	stamp := s.edits
	for _, ev := range controls[:n] {
		stamp = stamp*31 + uint64(ev.ID) + math.Float64bits(ev.Value)
	}
	for _, ev := range events {
		if ev.Kind == EventParam {
			s.edits++
			stamp++
		}
	}
	if chain := s.chain.Load(); chain != nil {
		for _, fx := range chain.effects {
			stamp = stamp*31 + fx.ID
			if !fx.Bypass {
				stamp = stamp*31 + 1 + fx.Slot.PerformanceStamp()
			}
		}
	}
	s.performance.Store(stamp)
	return nil
}

// Render processes one fixed-size stereo float32 block through the persistent
// CLAP worker. inL/inR may be nil for instruments without audio input.
//
// In synchronous mode (the default, used by offline freeze) Render blocks
// on the worker RPC and the output is this block's wet signal. In
// asynchronous mode (SlotConfig.Async) Render is the bounded callback
// operation: it enqueues the block for the pipeline worker goroutine and
// returns, filling outL/outR with the due block's wet reply or aligned
// fallback (dry input for effects, silence for instruments). Async Render
// must be called from a single callback goroutine; QueueEvent may still
// be called from other goroutines. Async Render never returns a worker
// error: failures surface as fallback audio plus the pipeline counters.
func (s *Slot) Render(events []Event, inL, inR, outL, outR []float32) error {
	return s.RenderAt(Transport{}, events, inL, inR, outL, outR)
}

// RenderAt snapshots the playhead together with audio and events. A delayed
// worker must never observe the position of a later callback.
func (s *Slot) RenderAt(pos Transport, events []Event, inL, inR, outL, outR []float32) error {
	frames := len(outL)
	if frames == 0 || len(outR) != frames {
		return fmt.Errorf("output stereo buffers must be non-empty and equal length")
	}
	hasInput := inL != nil || inR != nil
	if hasInput && (len(inL) != frames || len(inR) != frames) {
		return fmt.Errorf("input stereo buffers must match output frame count %d", frames)
	}

	// Compare against cfg (immutable after OpenSlot), never s.info:
	// Restart rewrites s.info under s.mu on another goroutine.
	if frames > s.cfg.MaxFrames {
		return fmt.Errorf("frame count %d exceeds configured max_frames %d", frames, s.cfg.MaxFrames)
	}
	if pipe := s.pipeline; pipe != nil {
		return s.renderAsync(pipe, pos, events, inL, inR, outL, outR, frames)
	}

	allEvents := s.drainStaged(events)
	if len(allEvents) > maxStreamEvents {
		allEvents = s.fitStreamEvents(allEvents)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	return s.renderAtLocked(pos, allEvents, inL, inR, outL, outR)
}

// renderAsync is the callback-side path of Render in async mode. It
// never locks: staged events are taken as a snapshot of the bounded
// staging ring (producers publish under stageMu; the callback only
// reads the published tail), then the shared carry ingests staged +
// caller events in musical order and drains into the reserved pipeline
// slot. Reservation happens before any carry state advances, so a
// dropped (unreserved) block consumes nothing. Carry budgets and the
// pipeline submission width are independent.
func (s *Slot) renderAsync(pipe *Pipeline, pos Transport, events []Event, inL, inR, outL, outR []float32, frames int) error {
	if s.carry == nil {
		s.initAsyncCarry()
	}
	if s.asyncResetRequested.Swap(false) {
		s.droppedEvents.Add(uint64(s.carry.DropQueuedAttacks()))
	}
	block := PipelineBlock{
		transport: pos,
		InL:       inL, InR: inR, OutL: outL, OutR: outR,
		FramePos: s.asyncFramePos, Generation: s.pipelineGen.Load(),
	}
	res, reserved := pipe.ReserveBlock(block)
	s.asyncFramePos += int64(frames)

	in := s.asyncIn
	stagedN := s.stageRing.copyTo(in)
	s.carry.BeginBlock()
	// One logical ingest over staged + caller events: chunking the
	// caller slice through this scratch would sort each chunk on its
	// own and lose musical order (hence the latest parameter value)
	// across chunk boundaries. ingestTwo sorts the concatenation
	// without copying the caller slice.
	s.carry.ingestTwo(in[:stagedN], events, frames)
	sink := pipe.ReservationEvents(res)
	n := s.carry.DrainInto(sink)
	if reserved {
		// Admission (if installed) was taken by ReserveBlock before
		// any carry state advanced, and the reserved slot guarantees
		// ring room, so publication cannot fail here; if it ever
		// did, the slot is aborted rather than leaked.
		if !pipe.PublishReservation(res, block, sink[:n]) {
			pipe.AbortReservation(res)
		}
	}
	return nil
}

// Pipeline returns the slot's asynchronous pipeline, or nil in
// synchronous mode.
func (s *Slot) Pipeline() *Pipeline { return s.pipeline }

// PipelineLatencyFrames is the total fixed live latency in frames for a
// uniform callback block size: the plugin's own latency plus the
// pipeline delay. A mixer compensating a parallel dry path must delay
// the dry signal by this many frames.
func (s *Slot) PipelineLatencyFrames(blockFrames int) uint32 {
	latency := s.pluginLatency.Load() + s.insertLatency()
	if s.pipeline != nil {
		latency += uint32(s.pipeline.LatencyFrames(blockFrames))
	}
	return latency
}

// AdvancePipelineGeneration discards every in-flight pipeline reply:
// blocks rendered before the bump are stale and will be answered with
// fallback audio instead of being played. Reset and Restart advance the
// generation themselves.
func (s *Slot) AdvancePipelineGeneration() uint64 {
	if s.pipeline == nil {
		return 0
	}
	return s.pipelineGen.Add(1)
}

// fitStreamEvents reduces a batch to maxStreamEvents without losing a
// release: note-offs and parameter events are mandatory and keep their
// relative order, excess attacks are dropped (and counted), and any
// mandatory events beyond the limit are re-staged for the next block.
func (s *Slot) fitStreamEvents(events []Event) []Event {
	kept := make([]Event, 0, maxStreamEvents)
	var overflow []Event
	kept, overflow = s.fitStreamEventsCore(events, kept, overflow)
	if len(overflow) > 0 {
		s.stageMu.Lock()
		if s.stageRing.buf == nil {
			s.stageRing.init(carryStagingCapacity)
		}
		for _, ev := range overflow {
			if !s.stageRing.queue(ev) {
				s.droppedEvents.Add(1)
			}
		}
		s.stageMu.Unlock()
	}
	return kept
}

// fitStreamEventsCore is fitStreamEvents with caller-supplied output
// buffers (preallocated on the callback path). It returns the kept
// events and any mandatory overflow; the caller decides where overflow
// goes next (re-staged into the staging ring).
func (s *Slot) fitStreamEventsCore(events []Event, kept []Event, overflow []Event) ([]Event, []Event) {
	mandatory := 0
	for _, ev := range events {
		if !isMIDIAttack(ev) {
			mandatory++
		}
	}
	attackBudget := maxStreamEvents - mandatory
	if attackBudget < 0 {
		attackBudget = 0
	}
	attacks := 0
	for _, ev := range events {
		if isMIDIAttack(ev) {
			if attacks < attackBudget {
				attacks++
				kept = append(kept, ev)
			} else {
				s.droppedEvents.Add(1)
			}
			continue
		}
		if len(kept) < maxStreamEvents {
			kept = append(kept, ev)
		} else {
			overflow = append(overflow, ev)
		}
	}
	return kept, overflow
}

// SaveState captures the plugin's opaque CLAP state bytes.
func (s *Slot) SaveState() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep, err := s.rpcLocked(opSaveState, nil)
	if err != nil {
		return nil, err
	}
	cp := bytes.Clone(rep)
	s.lastState = cp
	return bytes.Clone(cp), nil
}

// LoadState restores a previously saved CLAP state blob into the worker.
func (s *Slot) LoadState(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.rpcLocked(opLoadState, data); err != nil {
		return err
	}
	s.lastState = bytes.Clone(data)
	return nil
}

// GetParams queries the current scalar values of all parameters on the worker.
func (s *Slot) GetParams() ([]ParamValue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getParamsLocked()
}

func (s *Slot) getParamsLocked() ([]ParamValue, error) {
	rep, err := s.rpcLocked(opGetParams, nil)
	if err != nil {
		return nil, err
	}
	if len(rep) < 4 {
		return nil, fmt.Errorf("malformed get_params reply")
	}
	count := int(binary.LittleEndian.Uint32(rep[0:4]))
	if 4+count*12 != len(rep) {
		return nil, fmt.Errorf("malformed get_params reply length")
	}
	out := make([]ParamValue, count)
	for i := 0; i < count; i++ {
		entry := rep[4+i*12:]
		out[i] = ParamValue{
			ID:    binary.LittleEndian.Uint32(entry[0:4]),
			Value: math.Float64frombits(binary.LittleEndian.Uint64(entry[4:12])),
		}
	}
	return out, nil
}

// Reset clears plugin voices and delay lines without closing the worker.
func (s *Slot) Reset() error {
	s.AdvancePipelineGeneration()
	s.asyncResetRequested.Store(true)
	s.clearStaged()

	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.rpcLocked(opReset, nil)
	if chain := s.chain.Load(); chain != nil {
		for _, fx := range chain.effects {
			err = errors.Join(err, fx.Slot.Reset())
		}
	}
	return err
}

// Restart replaces a crashed or running worker process with a clean instance
// and restores any previously captured state and cached parameter tweaks.
func (s *Slot) Restart(ctx context.Context) error {
	s.AdvancePipelineGeneration()
	s.asyncResetRequested.Store(true)
	s.clearStaged()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == StateClosed {
		return ErrSlotClosed
	}
	s.killProcessLocked()
	if err := s.startProcessLocked(ctx); err != nil {
		return err
	}
	s.lastCrash = ""
	if s.lastState != nil && s.info.HasState {
		if _, err := s.rpcLocked(opLoadState, s.lastState); err != nil {
			return err
		}
	}
	if len(s.cachedParams) > 0 && s.info.HasParams {
		buf := make([]byte, 4+len(s.cachedParams)*12)
		binary.LittleEndian.PutUint32(buf[0:4], uint32(len(s.cachedParams)))
		i := 0
		for id, val := range s.cachedParams {
			off := 4 + i*12
			binary.LittleEndian.PutUint32(buf[off:off+4], id)
			binary.LittleEndian.PutUint64(buf[off+4:off+12], math.Float64bits(val))
			i++
		}
		if _, err := s.rpcLocked(opSetParam, buf); err != nil {
			return err
		}
	}
	if len(s.automation) > 0 {
		if err := s.sendAutomationLocked(s.automation); err != nil {
			return s.handleCrashLocked(err)
		}
	}
	return nil
}

// closeWorkerPipesAndKill unblocks any in-flight worker RPC without
// taking s.mu (which that RPC holds): it closes the worker pipes and
// kills the process through the atomic handle stored at process start.
// The field fallback serves slots constructed without a process start
// (tests); production slots always have a handle.
func (s *Slot) closeWorkerPipesAndKill() {
	if h := s.workerHandle.Load(); h != nil {
		if h.stdin != nil {
			_ = h.stdin.Close()
		}
		if h.stdout != nil {
			_ = h.stdout.Close()
		}
		if h.proc != nil {
			_ = h.proc.Kill()
		}
		return
	}
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	if s.stdout != nil {
		_ = s.stdout.Close()
	}
}

// Close shuts down the persistent CLAP worker cleanly and releases all pipes.
//
// Ordering: the worker pipes are closed (and the process killed) before
// waiting for the pipeline goroutine, whose current render may be
// blocked reading a hung worker; Pipeline.Close's precondition is that
// the owner releases the render first. The pipeline pointer is kept:
// reassigning it would race an async Render on the callback goroutine,
// and Submit on the stopped pipeline answers with fallback audio.
func (s *Slot) Close() error {
	s.closeInserts()
	s.clearStaged()

	if s.pipeline != nil {
		pipeExited := false
		select {
		case <-s.pipeline.exited:
			pipeExited = true
		default:
		}
		if !pipeExited {
			// Give an in-flight block a brief grace period to finish (and
			// the synchronous shutdown below to stay graceful); a worker
			// still busy after that is hung for our purposes.
			deadline := time.Now().Add(300 * time.Millisecond)
			for (s.pipeline.workerActive.Load() > 0 || !s.pipeline.reqRing.empty()) && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			// Close the pipeline in a goroutine and wait bounded: a
			// block enqueued after the idle sample above can still hang
			// the worker, so kill the worker whether or not a block was
			// in flight at the sample, then wait bounded again instead
			// of forever.
			closedPipe := make(chan struct{})
			go func() {
				s.pipeline.Close()
				close(closedPipe)
			}()
			select {
			case <-closedPipe:
			case <-time.After(250 * time.Millisecond):
				s.closeWorkerPipesAndKill()
				select {
				case <-closedPipe:
				case <-time.After(750 * time.Millisecond):
				}
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == StateClosed {
		return nil
	}
	if s.state == StateReady && s.stdin != nil && s.stdout != nil {
		_ = writeRequestFrame(s.stdin, &s.reqScratch, opShutdown, nil)
		// Wait briefly for shutdown ack before force-closing.
		done := make(chan struct{})
		go func(r io.Reader) {
			var scratch []byte
			_, _, _, _ = readReplyFrame(r, &scratch)
			close(done)
		}(s.stdout)
		select {
		case <-done:
		case <-time.After(300 * time.Millisecond):
		}
	}
	s.state = StateClosed
	s.killProcessLocked()
	return nil
}
