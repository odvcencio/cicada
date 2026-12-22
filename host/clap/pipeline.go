//go:build !tinygo

package clap

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// PipelineMode selects the fallback used when a due reply is missing:
// effects fall back to the aligned dry input of the due block, instruments
// (which have no dry input on their plugin path) fall back to silence.
type PipelineMode uint8

const (
	PipelineInstrument PipelineMode = iota
	PipelineEffect
)

// RenderFunc runs on the pipeline's dedicated worker goroutine. It
// renders one block from the preallocated slot buffers into the
// preallocated output buffers. It must never be called from the audio
// callback; in production it performs the blocking worker RPC.
type RenderFunc func(events []Event, inL, inR, outL, outR []float32) error

type timedRenderFunc func(Transport, []Event, []float32, []float32, []float32, []float32) error

// PipelineConfig bounds a Pipeline. All buffers are allocated once from
// these values: steady-state Submit calls neither allocate nor lock.
type PipelineConfig struct {
	MaxFrames     int
	Blocks        int // ring slots (in flight + queued), must exceed LatencyBlocks
	LatencyBlocks int // fixed delay in blocks; 0 means 1
	MaxEvents     int
	Mode          PipelineMode
	Render        RenderFunc
	renderAt      timedRenderFunc
}

// PipelineStats is a snapshot of the pipeline counters. Underruns counts
// due blocks answered with fallback audio; StaleReplies counts late
// replies discarded instead of played; DroppedBlocks counts submissions
// the bounded rings could not accept.
type PipelineStats struct {
	Submitted     uint64 `json:"submitted"`
	Delivered     uint64 `json:"delivered"`
	Underruns     uint64 `json:"underruns"`
	StaleReplies  uint64 `json:"stale_replies"`
	DroppedBlocks uint64 `json:"dropped_blocks"`
	DroppedEvents uint64 `json:"dropped_events"`
	WorkerErrors  uint64 `json:"worker_errors"`
}

// PipelineBlock is one callback submission. FramePos and Generation ride
// with the block so late replies can be recognised and discarded. If
// DueDryL/DueDryR are non-nil they are filled with the dry input of the
// due block (the block whose audio this call returns).
//
// Mixing contracts (choose exactly one; both give the wet audio at the
// due position, but they place the plugin track differently in time):
//
//   - Undelayed mix: the mix already holds the current block's dry
//     audio, so subtract the current block's dry from the wet reply
//     (mix += wet - currentDry). The plugin's track then plays
//     PipelineLatencyFrames late relative to the undelayed tracks.
//   - Delayed mix: delay the whole mix by PipelineLatencyFrames, so the
//     mix holds the due block's dry audio, and subtract that due dry
//     (mix += wet - dueDry, using DueDryL/DueDryR). Every track is then
//     delayed by the same amount and stays sample-aligned.
//
// A missing reply falls back at the due position with the same latency
// as a delivered one (aligned dry for effects, silence for instruments),
// so no block is ever heard twice.
type PipelineBlock struct {
	transport  Transport
	Events     []Event
	InL, InR   []float32 // dry input; for instruments pass the tap dry here and the worker still receives nil
	OutL, OutR []float32
	DueDryL    []float32
	DueDryR    []float32
	FramePos   int64
	Generation uint64
}

// PipelineSubmitResult reports what a Submit call did. Delivered means
// OutL/OutR hold the wet reply for the due block. Enqueued means the
// submitted block was accepted by the worker ring. When neither holds,
// OutL/OutR hold fallback audio (aligned dry for effects, silence for
// instruments) for the due position.
type PipelineSubmitResult struct {
	Delivered bool
	Enqueued  bool
}

// EventAdmission is the CIC-27g single-admission-budget seam. Admission
// is part of reservation: ReserveBlock calls TryAdmit with the full
// submission width (MaxEvents) before any caller (carry) state can
// advance, and PublishReservation returns the unused portion
// (admitted - published) immediately. The pipeline calls Release with
// the published event count once the worker completes the block (see
// workerLoop), so every admitted event is released exactly once.
// AbortReservation (and a leaked reservation superseded by the next
// ReserveBlock) releases the full admitted width. PublishReservation
// therefore cannot fail on admission after the caller has drained
// carry state. nil (the default) admits everything up to MaxEvents.
type EventAdmission interface {
	TryAdmit(events int) bool
	Release(events int)
}

// PipelineReservation is an opaque handle to one reserved pipeline slot.
// ReserveBlock returns it by value; exactly one may be outstanding at a
// time (single callback goroutine). Publish it once, or Abort it.
type PipelineReservation struct {
	slot      int32 // -1: valid block but no free slot / admission declined
	seq       uint64
	frames    int
	valid     bool // false: invalid block (fallback already written)
	delivered bool
	admitted  int // budget taken by ReserveBlock (submission width)
}

// spscRing is a fixed-capacity single-producer/single-consumer ring of
// slot indexes. The producer owns tail, the consumer owns head; the
// atomic tail store after writing a slot publishes it to the consumer.
type spscRing struct {
	buf  []uint32
	mask uint32
	head atomic.Uint32
	tail atomic.Uint32
}

func newSPSCRing(capacityAtLeast int) spscRing {
	capacity := uint32(2)
	for capacity < uint32(capacityAtLeast) {
		capacity <<= 1
	}
	return spscRing{buf: make([]uint32, capacity), mask: capacity - 1}
}

func (r *spscRing) push(v uint32) bool {
	tail := r.tail.Load()
	if tail-r.head.Load() >= uint32(len(r.buf)) {
		return false
	}
	r.buf[tail&r.mask] = v
	r.tail.Store(tail + 1)
	return true
}

func (r *spscRing) pop() (uint32, bool) {
	head := r.head.Load()
	if head == r.tail.Load() {
		return 0, false
	}
	v := r.buf[head&r.mask]
	r.head.Store(head + 1)
	return v, true
}

func (r *spscRing) peek() (uint32, bool) {
	head := r.head.Load()
	if head == r.tail.Load() {
		return 0, false
	}
	return r.buf[head&r.mask], true
}

func (r *spscRing) empty() bool { return r.head.Load() == r.tail.Load() }

type pipelineSlot struct {
	transport  Transport
	seq        uint64
	framePos   int64
	generation uint64
	frames     int
	eventCount int
	// admitted/admission record the budget ReserveBlock actually took
	// for this slot (0/nil when none was installed then), so the
	// worker releases exactly that -- never budget a later-installed
	// admission never granted. Written by the callback before the
	// request-ring push that publishes the slot to the worker.
	admitted   int
	admission  EventAdmission
	ok         bool
	events     []Event
	inL, inR   []float32
	outL, outR []float32
}

type renderFuncHolder struct {
	fn RenderFunc
	at timedRenderFunc
}

type admissionHolder struct{ b EventAdmission }

// Pipeline is a bounded asynchronous block pipeline for one plugin
// worker. Submit is the callback-side operation: it is called from a
// single callback goroutine, performs only bounded work (one block
// copy, ring pushes/pops), never locks, never allocates in steady
// state, and never waits for the worker. All blocking work (the render
// RPC) happens on the goroutine started by Start.
//
// The pipeline latency is fixed at LatencyBlocks blocks: the audio
// returned by the Submit call for sequence N is the worker's reply for
// sequence N-LatencyBlocks, or aligned fallback if that reply is
// missing, failed, stale, or from an older generation.
type Pipeline struct {
	cfg PipelineConfig

	slots   []pipelineSlot
	reqRing spscRing
	repRing spscRing

	renderFn     atomic.Pointer[renderFuncHolder]
	notify       chan struct{}
	done         chan struct{}
	exited       chan struct{}
	closeOnce    sync.Once
	started      atomic.Bool
	workerActive atomic.Uint32

	// Callback-owned state (Submit goroutine only).
	cbNext     uint64
	freeSlots  []uint32
	histMask   uint64
	dryHistL   [][]float32
	dryHistR   [][]float32
	framesHist []int

	// Callback-owned managed-reservation state (single outstanding
	// reservation; see ReserveBlock). openSlot is -1 when none is open.
	openSlot      int32
	openAdmitted  int
	openAdmission EventAdmission

	// admission, when set via SetAdmissionBudget, gates managed
	// reservations (CIC-27g seam: route PushEvents/SetParam through the
	// same budget while managed async playback is active). Stored in
	// an atomic.Pointer: the control goroutine writes it while the
	// worker goroutine reads the current budget.
	admission atomic.Pointer[admissionHolder]

	submitted     atomic.Uint64
	delivered     atomic.Uint64
	underruns     atomic.Uint64
	staleReplies  atomic.Uint64
	droppedBlocks atomic.Uint64
	droppedEvents atomic.Uint64
	workerErrors  atomic.Uint64
}

// NewPipeline allocates every buffer the pipeline will ever use.
func NewPipeline(cfg PipelineConfig) (*Pipeline, error) {
	if cfg.Render == nil && cfg.renderAt == nil {
		return nil, errors.New("pipeline render func is required")
	}
	if cfg.MaxFrames == 0 {
		cfg.MaxFrames = 512
	}
	if cfg.MaxFrames < 1 || cfg.MaxFrames > maxStreamFrames {
		return nil, fmt.Errorf("pipeline max frames %d out of range [1..%d]", cfg.MaxFrames, maxStreamFrames)
	}
	if cfg.Blocks == 0 {
		cfg.Blocks = 4
	}
	if cfg.Blocks < 2 {
		return nil, fmt.Errorf("pipeline blocks %d must be at least 2", cfg.Blocks)
	}
	if cfg.LatencyBlocks == 0 {
		cfg.LatencyBlocks = 1
	}
	if cfg.LatencyBlocks < 0 || cfg.LatencyBlocks >= cfg.Blocks {
		return nil, fmt.Errorf("pipeline latency blocks %d must be in [0..%d)", cfg.LatencyBlocks, cfg.Blocks)
	}
	if cfg.MaxEvents == 0 {
		cfg.MaxEvents = maxStreamEvents
	}
	if cfg.MaxEvents < 1 || cfg.MaxEvents > maxStreamEvents {
		return nil, fmt.Errorf("pipeline max events %d out of range [1..%d]", cfg.MaxEvents, maxStreamEvents)
	}
	p := &Pipeline{
		cfg:     cfg,
		reqRing: newSPSCRing(cfg.Blocks),
		repRing: newSPSCRing(cfg.Blocks),
		notify:  make(chan struct{}, 1),
		done:    make(chan struct{}),
		exited:  make(chan struct{}),
	}
	p.renderFn.Store(&renderFuncHolder{fn: cfg.Render, at: cfg.renderAt})
	p.openSlot = -1
	p.slots = make([]pipelineSlot, cfg.Blocks)
	for i := range p.slots {
		s := &p.slots[i]
		s.events = make([]Event, cfg.MaxEvents)
		s.inL = make([]float32, cfg.MaxFrames)
		s.inR = make([]float32, cfg.MaxFrames)
		s.outL = make([]float32, cfg.MaxFrames)
		s.outR = make([]float32, cfg.MaxFrames)
	}
	p.freeSlots = make([]uint32, cfg.Blocks)
	for i := range p.freeSlots {
		p.freeSlots[i] = uint32(cfg.Blocks - 1 - i)
	}
	histCap := uint64(cfg.Blocks + 2)
	// Round history length up to a power of two for masking.
	h := uint64(2)
	for h < histCap {
		h <<= 1
	}
	p.histMask = h - 1
	p.dryHistL = make([][]float32, h)
	p.dryHistR = make([][]float32, h)
	for i := range p.dryHistL {
		p.dryHistL[i] = make([]float32, cfg.MaxFrames)
		p.dryHistR[i] = make([]float32, cfg.MaxFrames)
	}
	p.framesHist = make([]int, h)
	return p, nil
}

// Start launches the dedicated worker goroutine.
func (p *Pipeline) Start() error {
	if !p.started.CompareAndSwap(false, true) {
		return errors.New("pipeline already started")
	}
	go p.workerLoop()
	return nil
}

// SetRenderFunc swaps the worker render function. It is the restart seam
// for a crashed or replaced worker: call it from a control goroutine,
// then submissions continue against the new function.
func (p *Pipeline) SetRenderFunc(fn RenderFunc) {
	if fn == nil {
		return
	}
	p.renderFn.Store(&renderFuncHolder{fn: fn})
}

// Close stops the worker goroutine after its current block. It blocks
// until that block's render function returns, so a render function
// blocked on a dead worker must be released by its owner first (closing
// the worker pipes does this for the real CLAP worker). Close is a
// control-plane operation, never a callback operation.
func (p *Pipeline) Close() {
	p.closeOnce.Do(func() { close(p.done) })
	if p.started.Load() {
		<-p.exited
	}
}

func (p *Pipeline) workerLoop() {
	defer close(p.exited)
	for {
		select {
		case <-p.done:
			return
		case <-p.notify:
		}
		for {
			// Stop after the current block once Close begins instead of
			// draining the whole ring: a block enqueued just before Close
			// must not keep the worker (or Close) busy indefinitely.
			select {
			case <-p.done:
				return
			default:
			}
			p.workerActive.Add(1)
			idx, ok := p.reqRing.pop()
			if !ok {
				p.workerActive.Add(^uint32(0))
				break
			}
			slot := &p.slots[idx]
			holder := p.renderFn.Load()
			var inL, inR []float32
			if p.cfg.Mode == PipelineEffect {
				inL = slot.inL[:slot.frames]
				inR = slot.inR[:slot.frames]
			}
			var err error
			if holder != nil && holder.at != nil {
				err = holder.at(slot.transport, slot.events[:slot.eventCount], inL, inR,
					slot.outL[:slot.frames], slot.outR[:slot.frames])
			} else if holder == nil || holder.fn == nil {
				err = errors.New("pipeline has no render func")
			} else {
				err = holder.fn(slot.events[:slot.eventCount], inL, inR,
					slot.outL[:slot.frames], slot.outR[:slot.frames])
			}
			slot.ok = err == nil
			if slot.admission != nil {
				rel := slot.admitted
				if slot.eventCount < rel {
					rel = slot.eventCount
				}
				if rel > 0 {
					slot.admission.Release(rel)
				}
				slot.admitted = 0
				slot.admission = nil
			}
			if err != nil {
				p.workerErrors.Add(1)
				for i := 0; i < slot.frames; i++ {
					slot.outL[i], slot.outR[i] = 0, 0
				}
			}
			for !p.repRing.push(idx) {
				// Reply ring capacity covers every slot, so this is
				// unreachable unless slot accounting broke; never
				// stall the worker forever on it.
				select {
				case <-p.done:
					p.workerActive.Add(^uint32(0))
					return
				default:
					runtime.Gosched()
				}
			}
			p.workerActive.Add(^uint32(0))
		}
	}
}

// WaitIdle reports whether the worker has drained every queued block
// (replies may still be waiting for their due callback). It is a
// control-plane helper for tests and teardown, not for the callback.
func (p *Pipeline) WaitIdle(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if p.reqRing.empty() && p.workerActive.Load() == 0 {
			return true
		}
		if !time.Now().Before(deadline) {
			return p.reqRing.empty() && p.workerActive.Load() == 0
		}
		time.Sleep(200 * time.Microsecond)
	}
}

func (p *Pipeline) signalWorker() {
	select {
	case p.notify <- struct{}{}:
	default:
	}
}

func clearFrames(dst []float32) {
	for i := range dst {
		dst[i] = 0
	}
}

func copyBlock(dst, src []float32) {
	n := len(src)
	if len(dst) < n {
		n = len(dst)
	}
	copy(dst, src[:n])
	if len(dst) > n {
		clearFrames(dst[n:])
	}
}

// SetAdmissionBudget installs the CIC-27g admission seam (see
// EventAdmission). Control-plane only; nil admits everything.
func (p *Pipeline) SetAdmissionBudget(b EventAdmission) {
	if b == nil {
		p.admission.Store(nil)
		return
	}
	p.admission.Store(&admissionHolder{b: b})
}

func (p *Pipeline) admissionBudget() EventAdmission {
	if h := p.admission.Load(); h != nil {
		return h.b
	}
	return nil
}

// releaseAdmission returns n events of admission budget, if any.
func (p *Pipeline) releaseAdmission(n int) {
	p.releaseAdmissionTo(p.admissionBudget(), n)
}

func (p *Pipeline) releaseAdmissionTo(b EventAdmission, n int) {
	if b != nil && n > 0 {
		b.Release(n)
	}
}

// ReserveBlock is the managed submission operation's first half. It runs
// the same due-reply/fallback handling as Submit (writing OutL/OutR and
// any DueDry), records the block's dry history, advances the sequence,
// and - when a slot is free - reserves it before any caller state
// (carry ledger) advances. The returned reservation reports:
//
//   - valid=false: the block was invalid; fallback audio was written
//     where possible and the sequence did not advance (as in Submit).
//   - slot=-1 with valid=true: no slot was free or the admission
//     budget declined the full submission width; the block will not be
//     enqueued, so the caller must retain its events (carry) untouched.
//     Admission is consulted here, before any carry state moves, so a
//     decline can never strand events DrainInto already consumed.
//   - slot>=0: fill ReservationEvents(res) (the reserved slot's event
//     buffer), then PublishReservation exactly once, or AbortReservation
//     to return the slot without consuming anything.
//
// ReserveBlock must be called from the single callback goroutine, with
// at most one reservation outstanding. It performs bounded work and
// allocates nothing in steady state.
func (p *Pipeline) ReserveBlock(block PipelineBlock) (PipelineReservation, bool) {
	frames := len(block.OutL)
	if frames == 0 || len(block.OutR) != frames || frames > p.cfg.MaxFrames ||
		(block.InL != nil && len(block.InL) != frames) ||
		(block.InR != nil && len(block.InR) != frames) ||
		(block.DueDryL != nil && len(block.DueDryL) < frames) ||
		(block.DueDryR != nil && len(block.DueDryR) < frames) {
		p.droppedBlocks.Add(1)
		if frames > p.cfg.MaxFrames && len(block.OutR) == frames &&
			(block.InL == nil || len(block.InL) == frames) &&
			(block.InR == nil || len(block.InR) == frames) {
			if p.cfg.Mode == PipelineEffect && block.InL != nil {
				copyBlock(block.OutL, block.InL)
				copyBlock(block.OutR, block.InR)
			} else {
				clearFrames(block.OutL)
				clearFrames(block.OutR)
			}
		}
		return PipelineReservation{slot: -1}, false
	}
	p.submitted.Add(1)
	seq := p.cbNext
	histIdx := seq & p.histMask
	if block.InL != nil {
		copy(p.dryHistL[histIdx], block.InL)
	} else {
		clearFrames(p.dryHistL[histIdx][:frames])
	}
	if block.InR != nil {
		copy(p.dryHistR[histIdx], block.InR)
	} else {
		clearFrames(p.dryHistR[histIdx][:frames])
	}
	p.framesHist[histIdx] = frames

	res := PipelineReservation{slot: -1, seq: seq, frames: frames, valid: true}
	latency := uint64(p.cfg.LatencyBlocks)
	if seq >= latency {
		dueSeq := seq - latency
		dueIdx := dueSeq & p.histMask
		dueFrames := p.framesHist[dueIdx]
		if block.DueDryL != nil {
			copyBlock(block.DueDryL[:frames], p.dryHistL[dueIdx][:dueFrames])
		}
		if block.DueDryR != nil {
			copyBlock(block.DueDryR[:frames], p.dryHistR[dueIdx][:dueFrames])
		}
		res.delivered = p.dueReply(block, dueSeq, block.Generation)
		if !res.delivered {
			p.underruns.Add(1)
			if p.cfg.Mode == PipelineEffect {
				copyBlock(block.OutL, p.dryHistL[dueIdx][:dueFrames])
				copyBlock(block.OutR, p.dryHistR[dueIdx][:dueFrames])
			} else {
				clearFrames(block.OutL)
				clearFrames(block.OutR)
			}
		}
	} else {
		clearFrames(block.OutL)
		clearFrames(block.OutR)
		if block.DueDryL != nil {
			clearFrames(block.DueDryL[:frames])
		}
		if block.DueDryR != nil {
			clearFrames(block.DueDryR[:frames])
		}
	}

	// A previously unclosed reservation must not leak its slot (or
	// its admission budget).
	if p.openSlot >= 0 {
		p.freeSlots = append(p.freeSlots, uint32(p.openSlot))
		p.openSlot = -1
		p.releaseAdmissionTo(p.openAdmission, p.openAdmitted)
		p.openAdmitted = 0
		p.openAdmission = nil
	}
	adm := p.admissionBudget()
	if len(p.freeSlots) == 0 {
		p.droppedBlocks.Add(1)
	} else if adm != nil && !adm.TryAdmit(p.cfg.MaxEvents) {
		// Admission is part of reservation: declined here, before
		// any carry state advances, so DrainInto can never consume
		// events that publication then drops.
		p.droppedBlocks.Add(1)
	} else {
		if adm != nil {
			res.admitted = p.cfg.MaxEvents
			p.openAdmitted = p.cfg.MaxEvents
			p.openAdmission = adm
		}
		idx := p.freeSlots[len(p.freeSlots)-1]
		p.freeSlots = p.freeSlots[:len(p.freeSlots)-1]
		slot := &p.slots[idx]
		slot.seq = seq
		slot.framePos = block.FramePos
		slot.generation = block.Generation
		slot.frames = frames
		slot.admitted = res.admitted
		slot.admission = adm
		p.openSlot = int32(idx)
		res.slot = int32(idx)
	}
	p.cbNext++
	return res, res.slot >= 0
}

// ReservationEvents returns the reserved slot's event buffer (capacity
// MaxEvents) to fill before PublishReservation. It returns nil when the
// reservation holds no slot. The slice is valid only until Publish or
// Abort.
func (p *Pipeline) ReservationEvents(res PipelineReservation) []Event {
	if !res.valid || res.slot < 0 {
		return nil
	}
	return p.slots[res.slot].events[:p.cfg.MaxEvents]
}

// PublishReservation is the managed submission's second half: copy events
// into the reserved slot (capped at MaxEvents, excess counted as in
// Submit), copy the block's dry input, clear the slot output, and push
// the slot onto the worker ring exactly once. Admission was already
// taken by ReserveBlock, so publication cannot fail on admission after
// DrainInto consumed carry state; it returns false only for a stale
// reservation or a failed worker-ring push. The unused admission
// (admitted - published) is returned here; the published count is
// returned by the worker loop on completion. In the normal managed
// flow the caller fills ReservationEvents via the carry and publishes
// the filled prefix, so the copy is onto itself.
func (p *Pipeline) PublishReservation(res PipelineReservation, block PipelineBlock, events []Event) bool {
	if !res.valid || res.slot < 0 || res.slot != p.openSlot {
		return false
	}
	frames := res.frames
	slot := &p.slots[res.slot]
	n := copy(slot.events, events)
	if len(events) > n {
		p.droppedEvents.Add(uint64(len(events) - n))
		n = p.cfg.MaxEvents
	}
	slot.eventCount = n
	slot.transport = block.transport
	if block.InL != nil {
		copy(slot.inL, block.InL)
	} else {
		clearFrames(slot.inL[:frames])
	}
	if block.InR != nil {
		copy(slot.inR, block.InR)
	} else {
		clearFrames(slot.inR[:frames])
	}
	clearFrames(slot.outL[:frames])
	clearFrames(slot.outR[:frames])
	idx := uint32(res.slot)
	p.openSlot = -1
	admitted := p.openAdmitted
	if admitted == 0 {
		admitted = res.admitted
	}
	adm := p.openAdmission
	p.openAdmitted = 0
	p.openAdmission = nil
	// The worker releases min(slot.admitted, published) on completion;
	// publish returns only the unused remainder of what ReserveBlock
	// took (never more than slot.admitted).
	slot.admitted = admitted
	slot.admission = adm
	if p.reqRing.push(idx) {
		unused := admitted - n
		if unused < 0 {
			unused = 0
		}
		p.releaseAdmissionTo(adm, unused)
		p.signalWorker()
		return true
	}
	p.releaseAdmissionTo(adm, admitted)
	slot.admitted = 0
	slot.admission = nil
	p.freeSlots = append(p.freeSlots, idx)
	p.droppedBlocks.Add(1)
	return false
}

// AbortReservation returns the reserved slot and its full admission
// budget without publishing. Nothing was consumed on the worker side;
// in the managed flow the caller aborts only reservations it has not
// drained carry state for (admission decline is already handled by
// ReserveBlock returning no slot).
func (p *Pipeline) AbortReservation(res PipelineReservation) {
	if res.slot < 0 || res.slot != p.openSlot {
		return
	}
	admitted := p.openAdmitted
	if admitted == 0 {
		admitted = res.admitted
	}
	adm := p.openAdmission
	p.openAdmitted = 0
	p.openAdmission = nil
	p.releaseAdmissionTo(adm, admitted)
	p.slots[res.slot].admitted = 0
	p.slots[res.slot].admission = nil
	p.freeSlots = append(p.freeSlots, uint32(res.slot))
	p.openSlot = -1
}

// Submit is the bounded callback-side operation. See PipelineBlock and
// PipelineSubmitResult. It must be called from a single callback
// goroutine; with that discipline it performs no locking and no
// allocation in steady state. Managed playback should prefer
// ReserveBlock/PublishReservation so carry ledger advances exactly for
// published events.
func (p *Pipeline) Submit(block PipelineBlock) PipelineSubmitResult {
	res, reserved := p.ReserveBlock(block)
	if !res.valid {
		return PipelineSubmitResult{}
	}
	result := PipelineSubmitResult{Delivered: res.delivered}
	if reserved {
		result.Enqueued = p.PublishReservation(res, block, block.Events)
	}
	return result
}

// dueReply consumes the reply for dueSeq if it is the head of the reply
// ring, discarding any older or outdated replies ahead of it. A reply
// from the future (seq > dueSeq, possible after dropped blocks) is left
// queued for its own due call.
func (p *Pipeline) dueReply(block PipelineBlock, dueSeq uint64, generation uint64) bool {
	for {
		idx, ok := p.repRing.peek()
		if !ok {
			return false
		}
		slot := &p.slots[idx]
		if slot.seq > dueSeq {
			return false // future block: not due yet; leave it queued
		}
		stale := slot.seq < dueSeq || slot.generation != generation
		if stale {
			p.repRing.pop()
			p.freeSlots = append(p.freeSlots, idx)
			p.staleReplies.Add(1)
			continue
		}
		p.repRing.pop()
		p.freeSlots = append(p.freeSlots, idx)
		if !slot.ok {
			return false
		}
		copyBlock(block.OutL, slot.outL[:slot.frames])
		copyBlock(block.OutR, slot.outR[:slot.frames])
		p.delivered.Add(1)
		return true
	}
}

// LatencyBlocks returns the fixed pipeline delay in blocks.
func (p *Pipeline) LatencyBlocks() int { return p.cfg.LatencyBlocks }

// LatencyFrames returns the fixed pipeline delay in frames for a uniform
// callback block size of blockFrames frames.
func (p *Pipeline) LatencyFrames(blockFrames int) int {
	if blockFrames <= 0 {
		blockFrames = p.cfg.MaxFrames
	}
	return p.cfg.LatencyBlocks * blockFrames
}

// Stats returns a snapshot of the pipeline counters.
func (p *Pipeline) Stats() PipelineStats {
	return PipelineStats{
		Submitted:     p.submitted.Load(),
		Delivered:     p.delivered.Load(),
		Underruns:     p.underruns.Load(),
		StaleReplies:  p.staleReplies.Load(),
		DroppedBlocks: p.droppedBlocks.Load(),
		DroppedEvents: p.droppedEvents.Load(),
		WorkerErrors:  p.workerErrors.Load(),
	}
}
