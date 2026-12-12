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
	"os/exec"
	"path/filepath"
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

// Slot hosts a single CLAP plugin instance inside an isolated, persistent
// cicada-clap-worker --stream subprocess.
type Slot struct {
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

	stageMu sync.Mutex
	staged  []Event

	cachedParams map[uint32]float64
	lastState    []byte

	reqScratch []byte
	repScratch []byte
	txPayload  []byte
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
	absPlugin, err := filepath.Abs(cfg.PluginPath)
	if err != nil {
		return nil, err
	}
	pin, err := claphost.FileSHA256(absPlugin)
	if err != nil {
		return nil, fmt.Errorf("read plugin: %w", err)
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
	return s, nil
}

func (s *Slot) startProcessLocked(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	s.stderr.Reset()
	cmd := exec.Command(s.worker, "--stream")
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
	s.state = StateReady

	if err := s.openAndConfigureLocked(); err != nil {
		s.killProcessLocked()
		return err
	}
	return nil
}

func (s *Slot) openAndConfigureLocked() error {
	pathBytes := []byte(s.cfg.PluginPath)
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
	return s.info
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
	if len(s.staged) >= maxStreamEvents {
		s.droppedEvents.Add(1)
		return false
	}
	s.staged = append(s.staged, ev)
	return true
}

// DroppedEvents reports events rejected or dropped by this slot's
// staging and render queues (excess attacks beyond the stream limit).
func (s *Slot) DroppedEvents() uint64 {
	return s.droppedEvents.Load()
}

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
	n := len(s.staged)
	var out []Event
	if n > 0 {
		out = make([]Event, n+len(extra))
		copy(out, s.staged)
		copy(out[n:], extra)
		s.staged = s.staged[:0]
	} else {
		out = extra
	}
	s.stageMu.Unlock()
	return out
}

// SetParam validates and sends a parameter value change immediately to the worker.
func (s *Slot) SetParam(paramID uint32, value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fmt.Errorf("parameter value must be finite")
	}
	var payload [16]byte
	binary.LittleEndian.PutUint32(payload[0:4], 1)
	binary.LittleEndian.PutUint32(payload[4:8], paramID)
	binary.LittleEndian.PutUint64(payload[8:16], math.Float64bits(value))

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.rpcLocked(opSetParam, payload[:]); err != nil {
		return err
	}
	s.cachedParams[paramID] = value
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
		}
	}
	return nil
}

// Render processes one fixed-size stereo float32 block through the persistent
// CLAP worker. inL/inR may be nil for instruments without audio input.
func (s *Slot) Render(events []Event, inL, inR, outL, outR []float32) error {
	frames := len(outL)
	if frames == 0 || len(outR) != frames {
		return fmt.Errorf("output stereo buffers must be non-empty and equal length")
	}
	hasInput := inL != nil || inR != nil
	if hasInput && (len(inL) != frames || len(inR) != frames) {
		return fmt.Errorf("input stereo buffers must match output frame count %d", frames)
	}

	allEvents := s.drainStaged(events)
	if len(allEvents) > maxStreamEvents {
		allEvents = s.fitStreamEvents(allEvents)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if frames > s.info.MaxFrames {
		return fmt.Errorf("frame count %d exceeds configured max_frames %d", frames, s.info.MaxFrames)
	}
	for _, ev := range allEvents {
		if ev.Kind == EventParam {
			s.cachedParams[ev.ID] = ev.Value
		}
	}

	need := 12 + len(allEvents)*wireEventBytes
	if hasInput {
		need += frames * 8
	}
	if cap(s.txPayload) < need {
		s.txPayload = make([]byte, need)
	}
	payload := s.txPayload[:need]
	binary.LittleEndian.PutUint32(payload[0:4], uint32(frames))
	var flags uint32
	if hasInput {
		flags |= 1
	}
	binary.LittleEndian.PutUint32(payload[4:8], flags)
	binary.LittleEndian.PutUint32(payload[8:12], uint32(len(allEvents)))
	off := 12
	for _, ev := range allEvents {
		encodeWireEvent(payload[off:off+wireEventBytes], ev)
		off += wireEventBytes
	}
	if hasInput {
		for i := 0; i < frames; i++ {
			binary.LittleEndian.PutUint32(payload[off+i*8:], math.Float32bits(inL[i]))
			binary.LittleEndian.PutUint32(payload[off+i*8+4:], math.Float32bits(inR[i]))
		}
	}

	rep, err := s.rpcLocked(opRender, payload)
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
	return nil
}

func isMIDIAttack(ev Event) bool {
	return ev.Kind == EventMIDI && ev.MIDI[0]&0xf0 == 0x90 && ev.MIDI[2] > 0
}

// fitStreamEvents reduces a batch to maxStreamEvents without losing a
// release: note-offs and parameter events are mandatory and keep their
// relative order, excess attacks are dropped (and counted), and any
// mandatory events beyond the limit are re-staged for the next block.
func (s *Slot) fitStreamEvents(events []Event) []Event {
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
	kept := make([]Event, 0, maxStreamEvents)
	var overflow []Event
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
	if len(overflow) > 0 {
		s.stageMu.Lock()
		s.staged = append(overflow, s.staged...)
		s.stageMu.Unlock()
	}
	return kept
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
	s.stageMu.Lock()
	s.staged = s.staged[:0]
	s.stageMu.Unlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.rpcLocked(opReset, nil)
	return err
}

// Restart replaces a crashed or running worker process with a clean instance
// and restores any previously captured state and cached parameter tweaks.
func (s *Slot) Restart(ctx context.Context) error {
	s.stageMu.Lock()
	s.staged = s.staged[:0]
	s.stageMu.Unlock()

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
	return nil
}

// Close shuts down the persistent CLAP worker cleanly and releases all pipes.
func (s *Slot) Close() error {
	s.stageMu.Lock()
	s.staged = nil
	s.stageMu.Unlock()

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
