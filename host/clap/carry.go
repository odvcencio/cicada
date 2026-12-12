//go:build !tinygo

package clap

import (
	"errors"
	"fmt"
)

// Shared carry: ordered FIFO + reserved releases + recovery state.
//
// This replaces the old in-place collapse passes. An attack acquires a
// release record when it is committed to a worker request (never before,
// never after). The record holds the synthesised release for that attack
// until a real matching release replaces it. Overflow therefore costs
// musical detail (unsubmitted attacks, intermediate automation) but never
// the means to stop an admitted note: a release's storage was reserved at
// attack commit, an unmatched release consumes no record, a parameter or
// controller value owns fixed storage updated in place, and every table
// is built by NewCarry so the callback allocates nothing.
//
// Modes:
//   - Ordered: events queue in a FIFO and drain oldest-first. Below
//     capacity the worker-visible stream equals the input stream in
//     musical order (stable by (offset, arrival)), subject only to
//     rebasing overdue events to offset 0 ahead of current events.
//   - Recovery (entered once when the FIFO would exceed its capacity or
//     an attack cannot acquire a record): walk the unsent FIFO once in
//     order, drop never-submitted attacks, match releases against down
//     records (marking them releaseDue with the actual release stored),
//     retain the latest value of every parameter / whitelisted absolute
//     controller, then discard the FIFO. While recovering, incoming
//     attacks are suppressed, releases claim down records, and values
//     update their cells in place. Draining sends due releases first,
//     then dirty values; a successful drain consumes exactly what it
//     published. Recovery ends when both queues are empty. Discarding an
//     order-dependent (non-whitelisted) controller in recovery escalates
//     to a panic: every down record becomes releaseDue with its stored
//     synthesised release, counted in Stats.Panics.
//
// CIC-27f integration (host/liveplay moving CLAPPipeline onto this API):
//
//	p := clap.NewPipeline(cfg)                 // or the Slot's pipeline
//	c := clap.NewCarry(clap.CarryConfig{...})  // CLAPNotes from the device
//	// per callback (single goroutine):
//	res, reserved := p.ReserveBlock(block)     // due audio + slot reserved
//	c.BeginBlock()
//	c.Ingest(events, frames)                   // musical-order ingest
//	sink := p.ReservationEvents(res)           // nil-safe when !reserved
//	n := c.DrainInto(sink)
//	p.PublishReservation(res, block, sink[:n]) // publish exactly once
//	// panic path: c.ReleaseAll() then keep draining empty blocks.
//	// reset seam: c.DropQueuedAttacks() discards never-submitted attacks
//	//   while keeping queued releases/parameters (Slot.Reset consumption).
//
// Keep Pipeline.Submit for the existing transport tests; managed async
// playback must use ReserveBlock/PublishReservation so note ownership
// advances exactly for the events the reserved slot publishes. Worker
// admission is taken as part of reservation (ReserveBlock calls
// TryAdmit for the full submission width before any carry state
// advances and returns the unused budget at PublishReservation), so a
// declined admission leaves the carry untouched for that block and
// PublishReservation cannot fail on admission after DrainInto has
// consumed carry state. AbortReservation likewise only depends on the
// reservation having been taken before DrainInto ran.
//
// Seams left for CIC-27g (worker admission budget + ordered reset
// barrier): Pipeline.SetAdmissionBudget gates ReserveBlock for managed
// submissions, and Carry.ForgetAllRecords / DropQueuedAttacks
// are the documented barrier operations to sequence at the barrier point
// before any post-reset attack is published. Do not call them elsewhere.
//
// Identity: raw MIDI identities are (channel, key); native CLAP notes
// (CarryConfig.CLAPNotes) are (channel, key, effective ID) where the
// worker maps ID 0 to key+1. Each admitted attack owns a separate record;
// a matching release claims the oldest down record for its identity.
// With CLAPNotes set, attacks and releases whose ID exceeds
// 0x7FFFFFFF are declined at ingest (counted in Stats.InvalidIDs):
// worker.c casts the ID to int32, where 0xFFFFFFFF would become the
// -1 wildcard and any ID >= 2^31 a negative, invalid CLAP note ID.
//
// All Carry methods are callback-goroutine only except the read-only
// Stats/Work snapshots. No method allocates after NewCarry.

const (
	defaultCarryOrderedCapacity = 3968
	defaultCarryVoices          = 128
	defaultCarryParams          = 4096
	defaultCarryMaxIncoming     = 8192
	defaultCarryMaxFrames       = 4096
	maxCarryVoices              = 8192
	// maxSlotCarryParams caps the Slot carry's catalog-sized parameter
	// table (see Slot.initAsyncCarry). For a 4096-parameter plugin the
	// table doubles 4096 -> 8192 cells, adding 151552 bytes on
	// amd64/arm64 (4096 paramCells x 24B + 8192 bucket int32s +
	// 4096 dirtyBits + 4096 dirtyQ uint32s).
	maxSlotCarryParams = 16384
	// maxCarryParamChain bounds bucket-chain length in the parameter
	// catalog; a catalog whose longest chain exceeds it under both hash
	// seeds is refused at construction (ErrCarryParamCatalogChainTooLong).
	maxCarryParamChain = 32
	carryHashSeedAlt   = 0x243f6a8885a308d3
)

// ErrCarryParamCatalogChainTooLong is panicked by NewCarry when the
// pre-registered parameter catalog's longest bucket chain exceeds
// maxCarryParamChain under both the default and the alternate hash
// seed. It is the named refusal for an adversarial catalog that would
// otherwise make callback-time parameter lookups unbounded.
var ErrCarryParamCatalogChainTooLong = errors.New("clap: parameter catalog longest chain exceeds limit under both hash seeds")

// CarryConfig bounds a Carry. Zero fields take the defaults above. The
// ordered FIFO capacity and the submission width are independent: a
// pipeline may publish fewer events per block than the FIFO holds.
type CarryConfig struct {
	OrderedCapacity int
	VoiceCapacity   int
	ParamCapacity   int
	ParamIDs        []uint32 // catalog pre-registered at construction
	CLAPNotes       bool
	MaxIncoming     int // bucket-order scratch bound per Ingest slice
	MaxFrames       int // offset-bucket bound (frames are clamped to it)
}

// CarryStats is a snapshot of carry counters.
type CarryStats struct {
	DroppedAttacks  uint64 `json:"dropped_attacks"`
	DroppedEvents   uint64 `json:"dropped_events"`
	DeclinedAttacks uint64 `json:"declined_attacks"`
	OrphanReleases  uint64 `json:"orphan_releases"`
	Panics          uint64 `json:"panics"`
	Escalations     uint64 `json:"escalations"`
	PedalReleases   uint64 `json:"pedal_releases"`
	InvalidIDs      uint64 `json:"invalid_ids"`
	Recoveries      uint64 `json:"recoveries"`
	RefusedParams   uint64 `json:"refused_params"`
}

type carryMode uint8

const (
	carryOrdered carryMode = iota
	carryRecovery
)

const (
	recFree uint8 = iota
	recDown
	recDue
)

type releaseRecord struct {
	state    uint8
	release  Event // synthesised at acquire; replaced by the real release on claim
	ident    uint64
	nextDown int32 // per-identity FIFO of down records
	nextDue  int32 // due-release queue
}

type Carry struct {
	cfg CarryConfig

	mode     carryMode
	blockSeq uint32

	// ordered FIFO (circular)
	fifo      []Event
	fifoEpoch []uint32
	fifoHead  int
	fifoCount int

	// release records
	records   []releaseRecord
	freeStack []int32
	downN     int
	dueN      int
	dueHead   int32
	dueTail   int32

	// note identity index (carry_index.go)
	noteBuckets   []int32
	identityNodes []identityNode
	freeNodes     []int32

	// parameter catalog + controllers (carry_index.go)
	paramBuckets []int32
	paramCells   []paramCell
	paramCount   int
	ctrlCells    []ctrlCell

	// dirty queue (params then controllers, dense indexes)
	dirtyQ     []uint32
	dirtyHead  int
	dirtyCount int
	dirtyBits  []bool

	// stable counting buckets for sample offsets
	offHeads []int32
	offTails []int32
	offLinks []int32

	panicUsed bool
	stats     CarryStats
	work      uint64

	// hashSeed selects the bucket hash (0 = default seed). It only
	// changes during NewCarry catalog admission, before any note
	// identity is inserted, so every live chain stays consistent.
	hashSeed uint64

	// Committed pedal state: one latch bit per pedal CC (64, 66, 67, 69)
	// per channel, updated when a pedal-down/up is published in ordered
	// mode. Panic/ReleaseAll queue a pedal-up per latched pedal.
	pedalLatched [16]uint8
	pedalQ       [16 * 4]Event
	pedalQHead   int
	pedalQCount  int
}

// NewCarry allocates every table the carry will ever use.
func NewCarry(cfg CarryConfig) *Carry {
	if cfg.OrderedCapacity <= 0 {
		cfg.OrderedCapacity = defaultCarryOrderedCapacity
	}
	if cfg.VoiceCapacity <= 0 {
		cfg.VoiceCapacity = defaultCarryVoices
	}
	if cfg.VoiceCapacity > maxCarryVoices {
		cfg.VoiceCapacity = maxCarryVoices
	}
	if cfg.ParamCapacity <= 0 {
		cfg.ParamCapacity = defaultCarryParams
	}
	if cfg.MaxIncoming <= 0 {
		cfg.MaxIncoming = defaultCarryMaxIncoming
	}
	if cfg.MaxFrames <= 0 {
		cfg.MaxFrames = defaultCarryMaxFrames
	}
	// Keep the size relations the old chunk-boundary safety argument
	// relied on, now as a fast-path guarantee: the bucket scratch holds
	// at least one full pipeline submission width, and the FIFO never
	// exceeds the scratch Ingest sorts in one pass. Oversized inputs
	// are still handled in full musical order by ingestTwo's per-offset
	// scan, so these clamps bound work, not correctness.
	if cfg.MaxIncoming < maxStreamEvents {
		cfg.MaxIncoming = maxStreamEvents
	}
	if cfg.OrderedCapacity > cfg.MaxIncoming {
		cfg.OrderedCapacity = cfg.MaxIncoming
	}
	c := &Carry{cfg: cfg, dueHead: -1, dueTail: -1}
	c.fifo = make([]Event, cfg.OrderedCapacity)
	c.fifoEpoch = make([]uint32, cfg.OrderedCapacity)
	c.records = make([]releaseRecord, cfg.VoiceCapacity)
	c.freeStack = make([]int32, cfg.VoiceCapacity)
	for i := range c.records {
		c.records[i].state = recFree
		c.records[i].nextDown = -1
		c.records[i].nextDue = -1
		c.freeStack[len(c.freeStack)-1-i] = int32(i)
	}
	nb := pow2AtLeast(2 * cfg.VoiceCapacity)
	c.noteBuckets = make([]int32, nb)
	for i := range c.noteBuckets {
		c.noteBuckets[i] = -1
	}
	c.identityNodes = make([]identityNode, cfg.VoiceCapacity)
	c.freeNodes = make([]int32, cfg.VoiceCapacity)
	for i := range c.identityNodes {
		c.identityNodes[i].next = -1
		c.identityNodes[i].headRec = -1
		c.identityNodes[i].tailRec = -1
		c.freeNodes[len(c.freeNodes)-1-i] = int32(i)
	}
	pb := pow2AtLeast(2 * cfg.ParamCapacity)
	c.paramBuckets = make([]int32, pb)
	for i := range c.paramBuckets {
		c.paramBuckets[i] = -1
	}
	c.paramCells = make([]paramCell, cfg.ParamCapacity)
	c.ctrlCells = make([]ctrlCell, carryControllerCells)
	c.dirtyBits = make([]bool, cfg.ParamCapacity+carryControllerCells)
	c.dirtyQ = make([]uint32, cfg.ParamCapacity+carryControllerCells+16)
	c.offHeads = make([]int32, cfg.MaxFrames)
	c.offTails = make([]int32, cfg.MaxFrames)
	for i := range c.offHeads {
		c.offHeads[i] = -1
		c.offTails[i] = -1
	}
	c.offLinks = make([]int32, cfg.MaxIncoming)
	for _, id := range cfg.ParamIDs {
		c.RegisterParam(id)
	}
	if c.longestParamChain() > maxCarryParamChain {
		// Retry once under the alternate hash seed before refusing.
		c.resetParamIndex()
		c.hashSeed = carryHashSeedAlt
		for _, id := range cfg.ParamIDs {
			c.RegisterParam(id)
		}
		if longest := c.longestParamChain(); longest > maxCarryParamChain {
			panic(fmt.Errorf("%w: longest chain %d > %d", ErrCarryParamCatalogChainTooLong, longest, maxCarryParamChain))
		}
	}
	return c
}

// newCarryForSlot builds the Slot's carry from a fetched parameter
// catalog. A catalog whose chains exceed the limit under both seeds
// (an adversarial plugin) falls back to no catalog: runtime inserts
// are then bounded by paramUpsert's per-bucket chain refusal.
func newCarryForSlot(cfg CarryConfig) (c *Carry) {
	defer func() {
		if r := recover(); r != nil {
			err, ok := r.(error)
			if !ok || !errors.Is(err, ErrCarryParamCatalogChainTooLong) {
				panic(r)
			}
			cfg.ParamIDs = nil
			c = NewCarry(cfg)
		}
	}()
	return NewCarry(cfg)
}

// RegisterParam pre-registers a catalog parameter ID. It is a
// construction-time operation (before the first BeginBlock); it reports
// false when the catalog is already full.
func (c *Carry) RegisterParam(id uint32) bool {
	if c.paramLookup(id) >= 0 {
		return true
	}
	return c.paramUpsertMode(id, 0, false, false)
}

// Stats returns a snapshot of the carry counters.
func (c *Carry) Stats() CarryStats { return c.stats }

// Work returns the cumulative callback work counter (ingest steps, bucket
// walks and record scans). Tests assert deltas across one callback.
func (c *Carry) Work() uint64 { return c.work }

// InRecovery reports whether the carry is in recovery mode.
func (c *Carry) InRecovery() bool { return c.mode == carryRecovery }

// idle reports quiescence for draining: ordered mode with nothing queued.
// Down records may remain (deliberately held notes stay held).
func (c *Carry) idle() bool {
	return c.mode == carryOrdered && c.fifoCount == 0 && c.dueHead < 0 && c.dirtyCount == 0 && c.pedalQCount == 0
}

func (c *Carry) downCount() int { return c.downN }
func (c *Carry) dueCount() int  { return c.dueN }

func (c *Carry) identityKey(ev Event) uint64 {
	id := ev.ID
	if c.cfg.CLAPNotes {
		if id == 0 {
			id = uint32(ev.MIDI[1]) + 1
		}
	} else {
		id = 0
	}
	return packIdentity(id, ev.MIDI[1], ev.MIDI[0]&0x0f)
}

func isMIDIAttack(ev Event) bool {
	return ev.Kind == EventMIDI && ev.MIDI[0]&0xf0 == 0x90 && ev.MIDI[2] > 0
}

func isMIDIRelease(ev Event) bool {
	return ev.Kind == EventMIDI && (ev.MIDI[0]&0xf0 == 0x80 || (ev.MIDI[0]&0xf0 == 0x90 && ev.MIDI[2] == 0))
}

func synthRelease(ev Event) Event {
	return Event{Kind: EventMIDI, ID: ev.ID, MIDI: [3]byte{0x80 | (ev.MIDI[0] & 0x0f), ev.MIDI[1], 0}}
}

// ---- dirty queue --------------------------------------------------------

func (c *Carry) enqueueDirty(idx uint32) {
	if c.dirtyBits[idx] {
		return
	}
	c.dirtyBits[idx] = true
	tail := c.dirtyHead + c.dirtyCount
	c.dirtyQ[tail%len(c.dirtyQ)] = idx
	c.dirtyCount++
}

func (c *Carry) popDirty() uint32 {
	idx := c.dirtyQ[c.dirtyHead%len(c.dirtyQ)]
	c.dirtyHead++
	c.dirtyCount--
	c.dirtyBits[idx] = false
	return idx
}

func (c *Carry) dirtyEvent(idx uint32) Event {
	if int(idx) < len(c.paramCells) {
		cell := c.paramCells[idx]
		return Event{Kind: EventParam, ID: cell.id, Value: cell.value}
	}
	return c.ctrlEvent(int(idx) - len(c.paramCells))
}

// ---- FIFO ---------------------------------------------------------------

func (c *Carry) pushFIFO(ev Event) {
	tail := (c.fifoHead + c.fifoCount) % len(c.fifo)
	c.fifo[tail] = ev
	c.fifoEpoch[tail] = c.blockSeq
	c.fifoCount++
}

func (c *Carry) peekFIFO() (Event, uint32) {
	return c.fifo[c.fifoHead], c.fifoEpoch[c.fifoHead]
}

func (c *Carry) popFIFO() (Event, uint32) {
	ev, epoch := c.peekFIFO()
	c.fifoHead = (c.fifoHead + 1) % len(c.fifo)
	c.fifoCount--
	return ev, epoch
}

// ---- records ------------------------------------------------------------

func (c *Carry) acquireRecord(ev Event) int32 {
	if len(c.freeStack) == 0 {
		return -1
	}
	last := len(c.freeStack) - 1
	rec := c.freeStack[last]
	c.freeStack = c.freeStack[:last]
	r := &c.records[rec]
	r.state = recDown
	r.ident = c.identityKey(ev)
	r.release = synthRelease(ev)
	r.nextDown = -1
	r.nextDue = -1
	node := c.identityNodeFor(r.ident, true)
	if node >= 0 {
		nd := &c.identityNodes[node]
		if nd.tailRec >= 0 {
			c.records[nd.tailRec].nextDown = rec
		} else {
			nd.headRec = rec
		}
		nd.tailRec = rec
	}
	c.downN++
	return rec
}

func (c *Carry) freeRecord(rec int32) {
	c.records[rec].state = recFree
	c.records[rec].nextDown = -1
	c.records[rec].nextDue = -1
	c.freeStack = append(c.freeStack, rec)
}

// claimOldestDown unlinks and returns the oldest down record for key, or -1.
func (c *Carry) claimOldestDown(key uint64) int32 {
	node := c.identityNodeFor(key, false)
	if node < 0 {
		return -1
	}
	nd := &c.identityNodes[node]
	rec := nd.headRec
	if rec < 0 {
		return -1
	}
	nd.headRec = c.records[rec].nextDown
	if nd.headRec < 0 {
		nd.tailRec = -1
	}
	c.records[rec].nextDown = -1
	c.releaseIdentityNodeIfEmpty(node)
	return rec
}

func (c *Carry) appendDue(rec int32) {
	c.records[rec].nextDue = -1
	if c.dueTail >= 0 {
		c.records[c.dueTail].nextDue = rec
	} else {
		c.dueHead = rec
	}
	c.dueTail = rec
}

// clearIdentityIndex empties the note-identity index. All down records
// must already have been transitioned (marked due or freed) by the caller.
func (c *Carry) clearIdentityIndex() {
	for i := range c.noteBuckets {
		c.noteBuckets[i] = -1
	}
	c.freeNodes = c.freeNodes[:0]
	for i := range c.identityNodes {
		c.identityNodes[i].headRec = -1
		c.identityNodes[i].tailRec = -1
		c.identityNodes[i].next = -1
		c.freeNodes = append(c.freeNodes, int32(len(c.identityNodes)-1-i))
	}
}

func (c *Carry) markAllDownDue() {
	c.work += uint64(len(c.records))
	for i := range c.records {
		if c.records[i].state == recDown {
			c.records[i].state = recDue
			c.records[i].nextDown = -1
			c.downN--
			c.dueN++
			c.appendDue(int32(i))
		}
	}
	// No down records remain, so no identity list may point at the
	// records just moved to the due queue.
	c.clearIdentityIndex()
}

func (c *Carry) triggerPanic() {
	if c.panicUsed {
		return
	}
	c.panicUsed = true
	c.stats.Panics++
	c.stats.Escalations++
	c.markAllDownDue()
	c.queuePedalReleases()
}

// ---- pedals ---------------------------------------------------------------

var carryPedalCCs = [4]byte{64, 66, 67, 69}

func pedalBit(cc byte) uint8 {
	switch cc {
	case 64:
		return 1 << 0
	case 66:
		return 1 << 1
	case 67:
		return 1 << 2
	case 69:
		return 1 << 3
	}
	return 0
}

// trackPedal records committed pedal state for a published ordered-mode
// event. Values >= 64 latch the pedal down; below 64 releases it.
func (c *Carry) trackPedal(ev Event) {
	if ev.Kind != EventMIDI || ev.MIDI[0]&0xf0 != 0xB0 {
		return
	}
	bit := pedalBit(ev.MIDI[1])
	if bit == 0 {
		return
	}
	ch := ev.MIDI[0] & 0x0f
	if ev.MIDI[2] >= 64 {
		c.pedalLatched[ch] |= bit
	} else {
		c.pedalLatched[ch] &^= bit
	}
}

// queuePedalReleases queues one pedal-up (CCn=0) per latched pedal,
// clearing each latch so a repeated panic/release cannot queue it
// twice. Draining emits them right after the due note releases.
func (c *Carry) queuePedalReleases() {
	for ch := 0; ch < 16; ch++ {
		// A pedal-down for CC64/66/67/69 still pending as a dirty
		// ctrl cell must not be published after this panic's
		// pedal-up: zero it so the up is the last pedal value.
		for _, cc := range carryPedalCCs {
			idx := ch*258 + int(cc)
			if c.dirtyBits[len(c.paramCells)+idx] && c.ctrlCells[idx].b2 >= 64 {
				c.ctrlCells[idx].b2 = 0
			}
		}
		bits := c.pedalLatched[ch]
		if bits == 0 {
			continue
		}
		for i, cc := range carryPedalCCs {
			if bits&(1<<uint(i)) == 0 {
				continue
			}
			idx := (c.pedalQHead + c.pedalQCount) % len(c.pedalQ)
			c.pedalQ[idx] = Event{Kind: EventMIDI, MIDI: [3]byte{0xB0 | byte(ch), cc, 0}}
			c.pedalQCount++
			c.stats.PedalReleases++
			c.work++
		}
		c.pedalLatched[ch] = 0
	}
}

// ---- recovery -----------------------------------------------------------

// processRecoveryEvent applies one event against recovery state.
func (c *Carry) processRecoveryEvent(ev Event) {
	c.work++
	switch {
	case isMIDIAttack(ev):
		c.stats.DroppedAttacks++
	case isMIDIRelease(ev):
		rec := c.claimOldestDown(c.identityKey(ev))
		if rec < 0 {
			c.stats.OrphanReleases++
			return
		}
		r := &c.records[rec]
		r.state = recDue
		r.release = ev
		r.release.FrameOffset = 0
		c.downN--
		c.dueN++
		c.appendDue(rec)
	case ev.Kind == EventParam:
		if !c.paramUpsert(ev.ID, ev.Value, true) {
			c.stats.DroppedEvents++
		}
	case isWhitelistedController(ev):
		c.ctrlSet(ev, true)
	case ev.Kind == EventMIDI:
		// Order-dependent controller (or other MIDI): discarding it in
		// recovery escalates to panic + release-all.
		c.stats.DroppedEvents++
		c.triggerPanic()
	default:
		c.stats.DroppedEvents++
	}
}

func (c *Carry) enterRecovery() {
	c.enterRecoveryMode(false)
}

// enterRecoveryMode enters recovery and walks the FIFO once. A manual
// entry (ReleaseAll) counts its own single panic at the call site, so
// the walk suppresses triggerPanic's counters: panicUsed is set before
// the walk and ReleaseAll performs the mark-due/pedal-release itself.
func (c *Carry) enterRecoveryMode(manual bool) {
	if c.mode == carryRecovery {
		return
	}
	c.mode = carryRecovery
	c.stats.Recoveries++
	c.panicUsed = false
	if manual {
		c.panicUsed = true
	}
	for c.fifoCount > 0 {
		c.work++
		ev, _ := c.popFIFO()
		c.processRecoveryEvent(ev)
	}
}

// ReleaseAll is the panic path: enter recovery if needed, then every down
// record becomes releaseDue (with its real stored release where one was
// claimed, else the synthesised release from its attack). Attacks are
// suppressed until the due queue drains.
func (c *Carry) ReleaseAll() {
	if c.mode == carryOrdered {
		c.enterRecoveryMode(true)
	}
	c.stats.Panics++
	c.panicUsed = true
	c.markAllDownDue()
	c.queuePedalReleases()
}

// DropQueuedAttacks discards attacks still in the ordered FIFO (never
// submitted), keeping releases, parameters and controllers in order.
// Used at the Slot reset consumption point; CIC-27g sequences it at the
// ordered reset barrier.
func (c *Carry) DropQueuedAttacks() int {
	n := c.fifoCount
	c.work += uint64(n)
	dropped := 0
	for i := 0; i < n; i++ {
		ev, epoch := c.popFIFO()
		if isMIDIAttack(ev) {
			c.stats.DroppedAttacks++
			dropped++
			continue
		}
		tail := (c.fifoHead + c.fifoCount) % len(c.fifo)
		c.fifo[tail] = ev
		c.fifoEpoch[tail] = epoch
		c.fifoCount++
	}
	return dropped
}

// ForgetAllRecords releases every record without publishing (down and due
// alike) and returns to ordered mode. Dirty parameter/controller values
// are retained for restoration. This is the CIC-27g reset-barrier seam:
// call it only at a point where the worker generation is known to have
// discarded the corresponding voices.
func (c *Carry) ForgetAllRecords() {
	c.work += uint64(len(c.records))
	for i := range c.records {
		if c.records[i].state != recFree {
			c.freeRecord(int32(i))
		}
	}
	c.downN = 0
	c.dueN = 0
	c.dueHead = -1
	c.dueTail = -1
	for i := range c.noteBuckets {
		c.noteBuckets[i] = -1
	}
	c.freeNodes = c.freeNodes[:0]
	for i := range c.identityNodes {
		c.identityNodes[i].headRec = -1
		c.identityNodes[i].tailRec = -1
		c.identityNodes[i].next = -1
		c.freeNodes = append(c.freeNodes, int32(len(c.identityNodes)-1-i))
	}
	// The worker generation discarded the voices, pedal latches too.
	c.pedalLatched = [16]uint8{}
	c.pedalQHead = 0
	c.pedalQCount = 0
	if c.dirtyCount == 0 {
		c.mode = carryOrdered
	}
}

// ---- callback entry points ----------------------------------------------

// BeginBlock starts a new callback block: overdue queued events rebase to
// offset 0 at drain time.
func (c *Carry) BeginBlock() {
	c.blockSeq++
	if c.blockSeq == 0 { // wrap: epoch comparisons stay valid for live entries
		c.blockSeq = 1
	}
}

// Ingest takes one block's incoming events (arrival order, any offsets) in
// musical order: stable counting buckets by clamped sample offset, then
// arrival order within each bucket. Events enter the FIFO, or recovery
// state directly once recovering / overflowing. Inputs larger than the
// bucket scratch are handled by a per-offset scan over the whole block
// (ingestTwo), so musical order is kept across any chunk boundary; the
// scan is O(frames*n) work, counted in Work, and only oversized blocks
// pay it.
func (c *Carry) Ingest(events []Event, frames int) {
	c.ingestTwo(events, nil, frames)
}

// ingestTwo is Ingest over the concatenation of a and b without copying
// either (Slot's staged + caller events). Total length decides the
// strategy: bucket chains over logical indexes when they fit the
// scratch, otherwise per-offset scans of a then b per bucket.
func (c *Carry) ingestTwo(a, b []Event, frames int) {
	if frames <= 0 {
		frames = 1
	}
	if frames > len(c.offHeads) {
		frames = len(c.offHeads)
	}
	total := len(a) + len(b)
	if total > len(c.offLinks) {
		for bucket := 0; bucket < frames; bucket++ {
			for _, slice := range [2][]Event{a, b} {
				for i := range slice {
					c.work++
					off := slice[i].FrameOffset
					if uint64(off) >= uint64(frames) {
						off = uint32(frames - 1)
					}
					if int(off) == bucket {
						c.ingestOne(slice[i])
					}
				}
			}
		}
		return
	}
	for i := 0; i < total; i++ {
		c.work++
		ev := c.eventAt(a, b, i)
		bucket := ev.FrameOffset
		if uint64(bucket) >= uint64(frames) {
			bucket = uint32(frames - 1)
		}
		c.offLinks[i] = -1
		if c.offHeads[bucket] < 0 {
			c.offHeads[bucket] = int32(i)
			c.offTails[bucket] = int32(i)
		} else {
			c.offLinks[c.offTails[bucket]] = int32(i)
			c.offTails[bucket] = int32(i)
		}
	}
	for bucket := 0; bucket < frames; bucket++ {
		for i := c.offHeads[bucket]; i >= 0; i = c.offLinks[i] {
			c.ingestOne(c.eventAt(a, b, int(i)))
		}
		c.offHeads[bucket] = -1
		c.offTails[bucket] = -1
	}
}

func (c *Carry) eventAt(a, b []Event, i int) Event {
	if i < len(a) {
		return a[i]
	}
	return b[i-len(a)]
}

func (c *Carry) ingestOne(ev Event) {
	if c.cfg.CLAPNotes && ev.ID > 0x7FFFFFFF && (isMIDIAttack(ev) || isMIDIRelease(ev)) {
		// worker.c casts ID to int32: >= 2^31 would be a negative
		// CLAP note ID (0xFFFFFFFF the -1 wildcard). Decline here.
		c.stats.InvalidIDs++
		return
	}
	if c.mode == carryOrdered {
		if c.fifoCount >= len(c.fifo) {
			c.enterRecovery()
		} else {
			c.pushFIFO(ev)
			return
		}
	}
	c.processRecoveryEvent(ev)
}

// DrainInto fills sink (the reserved submission slot) with the next events
// to publish and returns how many were filled. It consumes exactly the
// events it fills; with a zero-length sink it consumes nothing. Ledger
// transitions (record acquire/retire, parameter/controller cells) happen
// here, in precisely worker order.
func (c *Carry) DrainInto(sink []Event) int {
	n := 0
	for n < len(sink) {
		c.work++
		if c.mode == carryOrdered {
			if c.fifoCount == 0 {
				break
			}
			ev, epoch := c.peekFIFO()
			if isMIDIAttack(ev) {
				if c.acquireRecord(ev) < 0 {
					// Decline before publication and recover: the
					// attack is still queued, so the recovery walk
					// discards it (never published) and retains the
					// rest of the queue's meaning.
					c.stats.DeclinedAttacks++
					c.enterRecovery()
					if n > 0 {
						// Recovery output is all offset 0; emitting it
						// after this block's ordered events (real
						// offsets) in one request would let the
						// worker's offset sort deliver a release
						// before its attack. End the request here;
						// recovery drains from the next one.
						return n
					}
					continue
				}
			} else {
				c.trackCommitted(ev)
			}
			c.popFIFO()
			if epoch != c.blockSeq {
				ev.FrameOffset = 0
			}
			sink[n] = ev
			n++
			continue
		}
		// Recovery drain: due releases first, then dirty values.
		if c.dueHead >= 0 {
			rec := c.dueHead
			c.dueHead = c.records[rec].nextDue
			if c.dueHead < 0 {
				c.dueTail = -1
			}
			c.dueN--
			ev := c.records[rec].release
			ev.FrameOffset = 0
			c.freeRecord(rec)
			sink[n] = ev
			n++
		} else if c.pedalQCount > 0 {
			ev := c.pedalQ[c.pedalQHead]
			c.pedalQHead = (c.pedalQHead + 1) % len(c.pedalQ)
			c.pedalQCount--
			sink[n] = ev
			n++
		} else if c.dirtyCount > 0 {
			idx := c.popDirty()
			ev := c.dirtyEvent(idx)
			c.trackPedal(ev)
			sink[n] = ev
			n++
		} else {
			c.mode = carryOrdered
			break
		}
		if c.dueHead < 0 && c.pedalQCount == 0 && c.dirtyCount == 0 {
			c.mode = carryOrdered
		}
	}
	return n
}

// trackCommitted advances parameter/controller cells for an ordered-mode
// event being published. Releases retire their record here; attacks are
// handled by acquireRecord at the call site.
func (c *Carry) trackCommitted(ev Event) {
	c.trackPedal(ev)
	switch {
	case isMIDIRelease(ev):
		if rec := c.claimOldestDown(c.identityKey(ev)); rec >= 0 {
			c.downN--
			c.freeRecord(rec)
		}
		// Orphan releases forward as-is in ordered mode (existing
		// behaviour) and consume no record.
	case ev.Kind == EventParam:
		c.paramUpsert(ev.ID, ev.Value, false)
	case isWhitelistedController(ev):
		c.ctrlSet(ev, false)
	}
}

// ProcessBlock is BeginBlock + Ingest + DrainInto for a single-slice block.
func (c *Carry) ProcessBlock(events []Event, frames int, sink []Event) int {
	c.BeginBlock()
	c.Ingest(events, frames)
	return c.DrainInto(sink)
}
