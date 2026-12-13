//go:build !tinygo

package liveplay

import (
	"fmt"
	"slices"
	"sync/atomic"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/kernel/engine"
)

// clapPipelineNoteCap bounds the attacks a CLAPPipeline admits to the
// worker: each admitted attack owns one release record in the shared
// carry, reserved at commit. An attack beyond the cap is declined before
// publication (never forwarded untracked) and counted.
const clapPipelineNoteCap = 128

// clapPipelineOrderedMin is the smallest ordered-FIFO capacity of the
// shared carry. The FIFO capacity is independent of the pipeline
// submission width (MaxEvents): a stall queues blocks here, and a single
// block may legitimately carry more events than one submission takes.
const clapPipelineOrderedMin = 3968

// CLAPPipeline connects one live CLAP slot device to the bounded
// asynchronous pipeline in host/clap. Process is the callback-side
// operation (single goroutine, the player reader): it enqueues the
// current block off-callback and returns the due block's wet output (or
// aligned fallback) plus the due block's dry input in the caller's
// delayed-dry buffers.
//
// Event carry across worker stalls is the shared carry in host/clap
// (see carry.go's package documentation): a managed
// reserve/fill/publish submission, an ordered FIFO for unsubmitted
// events, and a release record reserved for every admitted attack, so
// overflow costs musical detail but never the means to stop an admitted
// note. There is no per-pipeline pending-collapse logic and no separate
// active-note tracker here.
//
// Mixing contracts (choose exactly one; both give the wet audio at the
// due position, but they place the plugin track differently in time):
//
//   - Undelayed mix: the player's mix is not delayed, and it already
//     holds the current block's dry audio, so subtract the current
//     block's dry from the wet reply (mix += wet - currentDry). The
//     plugin's track then plays PipelineLatencyFrames late relative to
//     the other tracks.
//   - Delayed mix: delay the whole mix by PipelineLatencyFrames, so it
//     holds the due block's dry audio, and subtract that due dry
//     (mix += wet - dueDry, using the dry returned by Process). Every
//     track is delayed by the same amount and stays sample-aligned.
//
// A missing reply falls back at the due position with the same latency
// as a delivered one, so no block is ever heard twice. Choosing and
// wiring a contract into the player mixer is a separate step; this type
// only guarantees the due-position wet/dry pairing.
//
// All worker RPC happens on the pipeline goroutine through the device's
// synchronous Render.
type CLAPPipeline struct {
	device     clapSlotDevice
	pipe       *clap.Pipeline
	carry      *clap.Carry
	mode       CLAPMode
	maxEvents  int
	framePos   int64
	generation uint64

	// dropped counts attacks the carry declined before publication
	// because every release record was in use. carryDropped counts
	// events the carry dropped (never-submitted attacks in recovery,
	// surplus values, orphan releases in recovery, invalid IDs).
	// Both are mirrored from carry snapshots taken on the Process
	// goroutine so control readers never touch carry state.
	dropped      atomic.Uint64
	carryDropped atomic.Uint64
	// carryStats mirrors every carry counter as an atomic so
	// CarryStats is safe from any goroutine (finding 6). Stores run
	// only on the Process goroutine in snapshotCarryStats.
	carryStats clapCarryStatsAtomics
	// resetErrors/lastResetError record failed device resets run on the
	// worker goroutine, where Reset has already returned.
	resetErrors    atomic.Uint64
	lastResetError atomic.Pointer[string]

	// Control requests posted from any goroutine and applied by
	// Process (which owns generation and the carry) at the start of
	// the next block. generationAtomic mirrors generation for callers
	// that only post a request. workerResetRequested is consumed by
	// the pipeline render func on the worker goroutine, so the device
	// reset runs off the callback, in FIFO order with rendered blocks.
	generationAtomic     atomic.Uint64
	advanceRequested     atomic.Bool
	resetRequested       atomic.Bool
	releaseAllRequested  atomic.Bool
	workerResetRequested atomic.Bool

	// lastCarryStats is the delta baseline for the atomic mirrors,
	// written only by snapshotCarryStats on the Process goroutine.
	// Control readers must use CarryStats (the atomics), never this.
	lastCarryStats clap.CarryStats

	// Worker-goroutine-owned retry state (finding 8): releases from a
	// block the device rejected while staying StateReady are kept
	// here and prepended to the next rendered block. Only the
	// pipeline render func touches these.
	retryReleases []clap.Event
	retryEvents   []clap.Event
	retryFailures int
}

// clapCarryStatsAtomics is the atomic mirror of clap.CarryStats.
type clapCarryStatsAtomics struct {
	// seq is the seqlock sequence: odd while snapshotCarryStats
	// publishes, even when the fields form one consistent snapshot.
	// CarryStats retries while seq is odd or changes under it.
	seq             atomic.Uint64
	droppedAttacks  atomic.Uint64
	droppedEvents   atomic.Uint64
	declinedAttacks atomic.Uint64
	orphanReleases  atomic.Uint64
	panics          atomic.Uint64
	escalations     atomic.Uint64
	pedalReleases   atomic.Uint64
	invalidIDs      atomic.Uint64
	recoveries      atomic.Uint64
	refusedParams   atomic.Uint64
}

// NewCLAPPipeline builds a pipeline over dev. cfg.Render is ignored (the
// pipeline renders through dev); cfg.Mode is derived from mode.
func NewCLAPPipeline(dev clapSlotDevice, mode CLAPMode, cfg clap.PipelineConfig) (*CLAPPipeline, error) {
	if dev == nil {
		return nil, fmt.Errorf("clap pipeline device is required")
	}
	if cfg.MaxEvents == 0 {
		cfg.MaxEvents = 4096
	}
	// The carry's identity rule follows the worker's: a device that
	// reports SlotInfo (a real *clap.Slot) selects CLAP-note identity;
	// anything else uses raw-MIDI identity, matching what the wire
	// conversion does for such a device.
	clapNotes := false
	if infoDev, ok := dev.(interface{ Info() clap.SlotInfo }); ok {
		clapNotes = infoDev.Info().CLAPNotes
	}
	ordered := cfg.MaxEvents
	if ordered < clapPipelineOrderedMin {
		ordered = clapPipelineOrderedMin
	}
	maxIncoming := ordered
	if maxIncoming < 8192 {
		maxIncoming = 8192
	}
	maxFrames := cfg.MaxFrames
	if maxFrames <= 0 {
		maxFrames = 4096
	}
	lp := &CLAPPipeline{
		device: dev, mode: mode, maxEvents: cfg.MaxEvents,
		generation: 1,
		carry: clap.NewCarry(clap.CarryConfig{
			OrderedCapacity: ordered,
			VoiceCapacity:   clapPipelineNoteCap,
			MaxIncoming:     maxIncoming,
			MaxFrames:       maxFrames,
			CLAPNotes:       clapNotes,
		}),
	}
	lp.generationAtomic.Store(1)
	lp.retryReleases = make([]clap.Event, 0, 128)
	lp.retryEvents = make([]clap.Event, 0, cfg.MaxEvents)
	// recordResetError runs only here, on the worker goroutine.
	recordResetError := func(err error) {
		lp.resetErrors.Add(1)
		msg := err.Error()
		lp.lastResetError.Store(&msg)
	}
	cfg.Render = func(events []clap.Event, inL, inR, outL, outR []float32) error {
		if lp.workerResetRequested.Swap(false) {
			// A device reset closes sounding voices itself; releases
			// held for retry are obsolete.
			lp.retryReleases = lp.retryReleases[:0]
			lp.retryFailures = 0
			if err := dev.Reset(); err != nil {
				recordResetError(err)
			}
		}
		combined := events
		if len(lp.retryReleases) > 0 {
			buf := lp.retryEvents[:0]
			buf = append(buf, lp.retryReleases...)
			buf = append(buf, events...)
			lp.retryEvents = buf
			combined = buf
			lp.retryReleases = lp.retryReleases[:0]
		}
		err := dev.Render(combined, inL, inR, outL, outR)
		if err == nil {
			lp.retryFailures = 0
			return nil
		}
		if dev.State() != clap.StateReady {
			// The plugin died; its crash/restart path owns recovery.
			return err
		}
		// Finding 8: the device rejected this block but stayed alive.
		// The carry already retired these releases' records, so no
		// later ReleaseAll can close them: keep the block's MIDI
		// releases here (worker-owned) and prepend them to the next
		// block. If the device keeps failing, reset it (which closes
		// voices) and drop the held releases.
		lp.retryReleases = lp.retryReleases[:0]
		for _, ev := range combined {
			if isPipelineMIDIRelease(ev) || isPipelinePedalUp(ev) {
				// Findings 3/4: retried events are already late.
				// Offset 0 (with the earliest sequence) puts a
				// release ahead of a new attack of the same
				// identity in the next block under the worker's
				// (offset, seq) sort; pedal-ups are kept for the
				// same device-error reason as note releases.
				ev.FrameOffset = 0
				lp.retryReleases = append(lp.retryReleases, ev)
			}
		}
		lp.retryFailures++
		if lp.retryFailures >= 3 {
			lp.retryFailures = 0
			lp.retryReleases = lp.retryReleases[:0]
			if rerr := dev.Reset(); rerr != nil {
				recordResetError(rerr)
			}
		}
		return err
	}
	if mode == CLAPModeEffect {
		cfg.Mode = clap.PipelineEffect
	} else {
		cfg.Mode = clap.PipelineInstrument
	}
	pipe, err := clap.NewPipeline(cfg)
	if err != nil {
		return nil, err
	}
	lp.pipe = pipe
	return lp, nil
}

// Start launches the pipeline worker goroutine. It must be called once
// before Process.
func (lp *CLAPPipeline) Start() error { return lp.pipe.Start() }

// Close stops the pipeline worker goroutine. It does not close the
// device; the owner closes the device after the pipeline is stopped.
func (lp *CLAPPipeline) Close() { lp.pipe.Close() }

// Pipe returns the underlying pipeline (stats, latency, idle waits).
func (lp *CLAPPipeline) Pipe() *clap.Pipeline { return lp.pipe }

// CarryStats returns the shared carry's counters as of the latest
// Process (or ReleaseAllNotes) on the Process goroutine. It is safe
// to call from any goroutine: the counters are atomic mirrors.
func (lp *CLAPPipeline) CarryStats() clap.CarryStats {
	s := &lp.carryStats
	// Seqlock read (finding 5): retry while a publish is in flight
	// (odd seq) or raced the field reads, so one call never mixes
	// two blocks. No allocation; the writer is the Process goroutine
	// and publishes in a short section.
	for {
		seq := s.seq.Load()
		if seq&1 != 0 {
			continue
		}
		st := clap.CarryStats{
			DroppedAttacks:  s.droppedAttacks.Load(),
			DroppedEvents:   s.droppedEvents.Load(),
			DeclinedAttacks: s.declinedAttacks.Load(),
			OrphanReleases:  s.orphanReleases.Load(),
			Panics:          s.panics.Load(),
			Escalations:     s.escalations.Load(),
			PedalReleases:   s.pedalReleases.Load(),
			InvalidIDs:      s.invalidIDs.Load(),
			Recoveries:      s.recoveries.Load(),
			RefusedParams:   s.refusedParams.Load(),
		}
		if s.seq.Load() == seq {
			return st
		}
	}
}

// Stats returns the underlying pipeline counters.
func (lp *CLAPPipeline) Stats() clap.PipelineStats { return lp.pipe.Stats() }

// LatencyFrames is the fixed pipeline latency in frames for a uniform
// callback block size (excluding any plugin-internal latency, which a
// real slot reports separately).
func (lp *CLAPPipeline) LatencyFrames(blockFrames int) int {
	return lp.pipe.LatencyFrames(blockFrames)
}

// Process submits one block and returns the due block's result. inL/inR
// are the submission's dry input (for effects: the plugin input; for
// instruments: the tapped dry signal, which the plugin itself does not
// receive). dryL/dryR, when non-nil, receive the dry input belonging to
// the returned wet audio. The return value reports whether wet plugin
// audio (true) or fallback audio (false) was written to outL/outR.
//
// Managed submission: reserve a pipeline slot first (due audio is
// collected and admission taken before any carry state advances), then
// ingest this block's events into the shared carry in musical order and
// drain exactly what the reserved slot publishes. When no slot is free
// the events stay in the carry for a later block and nothing is
// consumed. Process allocates nothing and never blocks.
func (lp *CLAPPipeline) Process(events []clap.Event, inL, inR, outL, outR, dryL, dryR []float32) bool {
	lp.applyControlRequests()
	deliveredBefore := lp.pipe.Stats().Delivered
	block := clap.PipelineBlock{
		InL: inL, InR: inR, OutL: outL, OutR: outR,
		DueDryL: dryL, DueDryR: dryR,
		FramePos: lp.framePos, Generation: lp.generation,
	}
	res, reserved := lp.pipe.ReserveBlock(block)
	lp.framePos += int64(len(outL))
	lp.carry.BeginBlock()
	sink := lp.pipe.ReservationEvents(res)
	// Finding 1: a control request (release-all / advance / reset)
	// puts the carry into recovery. Drain that recovery into the
	// reserved slot FIRST (its output is all offset 0, so due
	// releases still precede the block's attacks under the worker's
	// (offset, sequence) sort), then ingest this block with the
	// carry back in ordered mode, then drain what remains. Ingesting
	// while still recovering would drop every attack in the block.
	n := 0
	if reserved && lp.carry.InRecovery() {
		n = lp.carry.DrainInto(sink)
	}
	lp.carry.Ingest(events, len(outL))
	if reserved {
		n += lp.carry.DrainInto(sink[n:])
	}
	if reserved && !lp.pipe.PublishReservation(res, block, sink[:n]) {
		// Publication cannot fail on admission (taken at reserve);
		// abort rather than leak the slot if the ring ever refuses.
		lp.pipe.AbortReservation(res)
	}
	lp.snapshotCarryStats()
	return lp.pipe.Stats().Delivered > deliveredBefore
}

// snapshotCarryStats mirrors this block's carry drops into the atomic
// counters control readers use. It runs only on the Process goroutine.
func (lp *CLAPPipeline) snapshotCarryStats() {
	st := lp.carry.Stats()
	last := lp.lastCarryStats
	// Finding 7: RefusedParams is not a drop. In ordered mode a
	// refused param is still forwarded (and counted here by the
	// carry), and in recovery the same refusal is already inside
	// DroppedEvents. Counting it would double-count / invent drops.
	dropped := (st.DroppedAttacks - last.DroppedAttacks) +
		(st.DroppedEvents - last.DroppedEvents) +
		(st.DeclinedAttacks - last.DeclinedAttacks) +
		(st.OrphanReleases - last.OrphanReleases) +
		(st.InvalidIDs - last.InvalidIDs)
	// Finding 5 (seqlock): publish every mirror in one section —
	// odd seq, the dropped/carryDropped increments, the field
	// stores, even seq — so CarryStats returns one consistent
	// snapshot and never mixes two blocks.
	lp.carryStats.seq.Add(1)
	lp.carryDropped.Add(dropped)
	lp.dropped.Add(st.DeclinedAttacks - last.DeclinedAttacks)
	// Finding 6: publish through the atomic mirror, never the plain
	// struct, so control readers cannot race this writer.
	lp.carryStats.droppedAttacks.Store(st.DroppedAttacks)
	lp.carryStats.droppedEvents.Store(st.DroppedEvents)
	lp.carryStats.declinedAttacks.Store(st.DeclinedAttacks)
	lp.carryStats.orphanReleases.Store(st.OrphanReleases)
	lp.carryStats.panics.Store(st.Panics)
	lp.carryStats.escalations.Store(st.Escalations)
	lp.carryStats.pedalReleases.Store(st.PedalReleases)
	lp.carryStats.invalidIDs.Store(st.InvalidIDs)
	lp.carryStats.recoveries.Store(st.Recoveries)
	lp.carryStats.refusedParams.Store(st.RefusedParams)
	lp.carryStats.seq.Add(1)
	lp.lastCarryStats = st
}

func isPipelineMIDIAttack(ev clap.Event) bool {
	return ev.Kind == clap.EventMIDI && ev.MIDI[0]&0xf0 == 0x90 && ev.MIDI[2] > 0
}

func isPipelineMIDIRelease(ev clap.Event) bool {
	return ev.Kind == clap.EventMIDI &&
		(ev.MIDI[0]&0xf0 == 0x80 || (ev.MIDI[0]&0xf0 == 0x90 && ev.MIDI[2] == 0))
}

// clapPipelinePedalCCs mirrors carryPedalCCs in host/clap: the four
// pedal CCs whose latched state the carry tracks.
var clapPipelinePedalCCs = [4]byte{64, 66, 67, 69}

// isPipelinePedalUp reports a pedal-up controller event: a pedal CC
// below 64. The carry clears its pedal latch when it publishes the
// block, so a pedal-up in a device-rejected block must be retried
// like a note release or the plugin's pedal stays down.
func isPipelinePedalUp(ev clap.Event) bool {
	if ev.Kind != clap.EventMIDI || ev.MIDI[0]&0xf0 != 0xB0 || ev.MIDI[2] >= 64 {
		return false
	}
	for _, cc := range clapPipelinePedalCCs {
		if ev.MIDI[1] == cc {
			return true
		}
	}
	return false
}

// dropQueuedAndReleaseAll discards attacks still queued in the carry
// (never submitted, so they never sounded) and marks every admitted
// attack release-due. It runs only on the Process goroutine.
func (lp *CLAPPipeline) dropQueuedAndReleaseAll() {
	lp.carry.DropQueuedAttacks()
	lp.carry.ReleaseAll()
	lp.snapshotCarryStats()
}

// applyControlRequests applies Reset/AdvanceGeneration/ReleaseAll
// requests posted from control goroutines. It runs only on the Process
// goroutine, which owns generation and the carry. The device reset runs
// on the pipeline worker before the next block it renders.
func (lp *CLAPPipeline) applyControlRequests() {
	if lp.releaseAllRequested.Swap(false) {
		lp.dropQueuedAndReleaseAll()
	}
	if lp.advanceRequested.Swap(false) {
		lp.generation++
		lp.generationAtomic.Store(lp.generation)
		lp.dropQueuedAndReleaseAll()
	}
	if lp.resetRequested.Swap(false) {
		lp.generation++
		lp.generationAtomic.Store(lp.generation)
		lp.dropQueuedAndReleaseAll()
		lp.workerResetRequested.Store(true)
	}
}

// ReleaseAllNotes marks every attack this pipeline has admitted and not
// yet seen released release-due, ahead of the events drained by the next
// Process call; attacks still queued unsent are discarded (they never
// sounded). It is the panic/release-all path: every admitted note-on
// gets a note-off even when no per-note release ever arrives. A device
// reset (Reset) is the alternative way to close admitted notes.
//
// Only the Process goroutine may call ReleaseAllNotes: it advances the
// carry Process owns, with no synchronization. Callers on any other
// goroutine must use RequestReleaseAll instead.
func (lp *CLAPPipeline) ReleaseAllNotes() {
	lp.dropQueuedAndReleaseAll()
}

// RequestReleaseAll posts a release-all for the next Process call.
// Safe to call from any goroutine (including a panic handler off the
// callback); it only sets an atomic flag that Process applies, exactly
// as Reset posts its request. Concurrent calls coalesce.
func (lp *CLAPPipeline) RequestReleaseAll() {
	lp.releaseAllRequested.Store(true)
}

// AdvanceGeneration posts a generation bump for the next Process call:
// replies rendered under the old generation are discarded as stale, and
// admitted notes are queued for release as in ReleaseAllNotes. Safe to
// call from any goroutine; concurrent calls coalesce into one bump. It
// returns the generation the next Process call will apply (at least).
func (lp *CLAPPipeline) AdvanceGeneration() uint64 {
	lp.advanceRequested.Store(true)
	return lp.generationAtomic.Load() + 1
}

// Reset posts a reset request for the next Process call and returns
// immediately. Process then advances the generation (discarding
// in-flight replies), drops attacks still waiting in the carry, queues
// note-offs for every admitted attack so a release follows any attack
// already queued for the worker, and the device reset itself runs on
// the pipeline worker goroutine (off the callback) before the next
// block it renders. The result arrives asynchronously: a failed device
// reset is reported by ResetErrors/LastResetError, not by this call.
// Safe to call from any goroutine. Admitted attacks are kept until
// their releases are queued; they are never silently forgotten while an
// attack may still land.
func (lp *CLAPPipeline) Reset() error {
	lp.resetRequested.Store(true)
	return nil
}

// ResetErrors reports device resets that failed on the worker
// goroutine (see Reset).
func (lp *CLAPPipeline) ResetErrors() uint64 { return lp.resetErrors.Load() }

// LastResetError returns the most recent device reset failure, or "".
func (lp *CLAPPipeline) LastResetError() string {
	if msg := lp.lastResetError.Load(); msg != nil {
		return *msg
	}
	return ""
}

// DroppedCarriedEvents reports events dropped by the shared carry
// (never-submitted attacks dropped in recovery first, then surplus
// values and orphan releases). Counts are mirrored from the carry on
// the Process goroutine.
func (lp *CLAPPipeline) DroppedCarriedEvents() uint64 { return lp.carryDropped.Load() }

// DroppedNotes reports attacks declined before publication because
// every release record was in use (admitted attacks are never
// forwarded untracked).
func (lp *CLAPPipeline) DroppedNotes() uint64 { return lp.dropped.Load() }

// clapTapReleaseEvent builds the wire release for one key of a tapped
// chord: a single key uses the base ID, chord keys use (base<<2)|i.
func clapTapReleaseEvent(id int64, keys []uint8, i int, key uint8) clap.Event {
	baseID := uint32(id & 0x0fffffff)
	if baseID == 0 && len(keys) > 0 {
		baseID = uint32(keys[0]) + 1
	}
	eid := baseID
	if len(keys) > 1 {
		eid = (baseID << 2) | uint32(i)
		if eid == 0 {
			eid = uint32(key) + 1
		}
	}
	return clap.Event{Kind: clap.EventMIDI, ID: eid, MIDI: [3]byte{0x80, key, 0}}
}

// sortedPanicTapIDs returns owned's NoteIDs in ascending order using
// the render state's preallocated scratch (finding 4). The result
// aliases p.clap.panicTapIDs; callers must consume it before the next
// call. Zero allocations once the scratch has grown to fit.
func (p *Player) sortedPanicTapIDs(owned map[int64][]uint8) []int64 {
	ids := p.clap.panicTapIDs[:0]
	for id := range owned {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	p.clap.panicTapIDs = ids
	return ids
}

// flushPanicTapReleases queues a release for every tapped attack still
// owned for trackIdx, deleting ownership only after its chord's
// releases have all been accepted into the entry queue (finding 2:
// all-or-nothing per NoteID, so a later resume can never re-queue an
// accepted key). It returns false when the queue filled first; the
// remaining ownership stays recorded and the caller retries on a
// later block (see releaseAllCLAPNotesForPanic). Iteration is in
// ascending NoteID order over preallocated scratch (finding 4).
func (p *Player) flushPanicTapReleases(entry *clapSlotEntry, trackIdx uint8) bool {
	entry.noteMu.Lock()
	defer entry.noteMu.Unlock()
	return p.flushPanicTapReleasesLocked(entry, trackIdx)
}

// flushPanicTapReleasesLocked is flushPanicTapReleases for callers
// already holding entry.noteMu.
func (p *Player) flushPanicTapReleasesLocked(entry *clapSlotEntry, trackIdx uint8) bool {
	if int(trackIdx) >= engine.MaxTracks {
		return true
	}
	owned := p.clap.activeNotes[trackIdx]
	if len(owned) == 0 {
		return true
	}
	if entry.done.Load() {
		// A retired entry never takes a tapped release (finding 1):
		// its queue was already moved to the new entry, so queueing
		// here would strand the release after ownership is deleted.
		// Returning false keeps ownership for the new entry.
		return false
	}
	for _, id := range p.sortedPanicTapIDs(owned) {
		keys := owned[id]
		if len(keys) == 0 {
			delete(owned, id)
			continue
		}
		// All-or-nothing: make room for the whole chord (evicting
		// pending attacks as tryAppendReleaseLocked would) before
		// queueing any key of it.
		if !entry.canAppendReleasesLocked(len(keys)) {
			return false
		}
		for i, key := range keys {
			entry.liveNotes = append(entry.liveNotes, clapTapReleaseEvent(id, keys, i, key))
		}
		delete(owned, id)
	}
	return true
}

// buildPanicTapReleases expands the tapped chords owned for trackIdx
// into release events in ascending NoteID order, in the render
// state's preallocated buffer, for drainNotesTapped to queue under
// entry.noteMu (finding 3). Ownership is NOT deleted here: the
// caller deletes each chord's ownership only after drainNotesTapped
// reports its releases consumed. Empty chords own nothing and are
// forgotten here.
func (p *Player) buildPanicTapReleases(trackIdx uint8) []clapTappedRelease {
	rel := p.clap.tappedReleases[:0]
	if int(trackIdx) >= engine.MaxTracks {
		p.clap.tappedReleases = rel
		return rel
	}
	owned := p.clap.activeNotes[trackIdx]
	for _, id := range p.sortedPanicTapIDs(owned) {
		keys := owned[id]
		if len(keys) == 0 {
			delete(owned, id)
			continue
		}
		for i, key := range keys {
			rel = append(rel, clapTappedRelease{
				ev: clapTapReleaseEvent(id, keys, i, key), id: id, final: i == len(keys)-1,
			})
		}
	}
	p.clap.tappedReleases = rel
	return rel
}

// releaseAllCLAPNotesForPanic closes every note the CLAP bridge may be
// sounding: tapped sequencer attacks still owned by the player get
// note-offs routed into the entry queues, and delivered bridge attacks
// get releases (pending attacks are dropped). The player calls this
// from its note-epoch release-all (panic) path so clearing held live
// inputs also clears plugin voices.
//
// Ownership is deleted only after the entry queue accepts the release
// (see tryAppendReleaseLocked): when the queue is full the remaining
// tapped and delivered notes stay owned, entry.panicPending is set, and
// the work resumes on later blocks inside drainNotes itself — which
// already holds noteMu, so the render goroutine takes the lock once
// per block for both queues (finding 3). Every admitted note still
// gets exactly one release; nothing here grows a slice or drops
// ownership to make room.
func (p *Player) releaseAllCLAPNotesForPanic() {
	bridge := p.clap.bridge.Load()
	if bridge == nil {
		return
	}
	if names := p.trackNames.Load(); names != nil {
		if snap := bridge.snap.Load(); snap != nil {
			for _, entry := range snap.entries {
				if entry.mode != CLAPModeInstrument {
					continue
				}
				idx, ok := names.trackIndex(entry.track)
				if !ok || int(idx) >= engine.MaxTracks {
					continue
				}
				if !p.flushPanicTapReleases(entry, uint8(idx)) {
					entry.panicPending.Store(true)
					p.clap.panicTapPending[idx] = true
				}
			}
		}
	}
	if snap := bridge.snap.Load(); snap != nil {
		for _, entry := range snap.entries {
			if entry.mode != CLAPModeInstrument {
				continue
			}
			entry.noteMu.Lock()
			entry.mergePendingLocked()
			kept := entry.liveNotes[:0]
			for _, ev := range entry.liveNotes {
				if isPipelineMIDIAttack(ev) {
					entry.droppedAttacks.Add(1)
					continue
				}
				kept = append(kept, ev)
			}
			entry.liveNotes = kept
			// Finding 4: sorted (id, note) order over preallocated
			// scratch, so which notes fit in a full queue is
			// deterministic. The slice aliases entry scratch; no
			// ownership is deleted from under the iteration except
			// by key.
			for _, packed := range entry.sortedActiveKeysLocked() {
				k := unpackClapNoteKey(packed)
				a, ok := entry.active[k]
				if !ok {
					continue // evicted while queueing an earlier release
				}
				if !a.delivered {
					// Its pending attack was dropped above (or
					// already evicted): nothing is sounding.
					entry.forgetActiveLocked(k)
					continue
				}
				a.releasePending = true
				if entry.tryAppendReleaseLocked(clap.Event{
					Kind: clap.EventMIDI, ID: k.id, MIDI: [3]byte{0x80, k.note, 0},
				}) {
					delete(entry.active, k)
				} else {
					entry.panicPending.Store(true)
				}
			}
			entry.noteMu.Unlock()
		}
	}
}
