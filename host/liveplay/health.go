package liveplay

import (
	"math"
	"sync/atomic"
)

// LoadEdges are the upper edges of the load histogram, as a fraction of the
// block's play time (1.0 is the whole budget). A block above the last edge
// counts in the bucket after it, so the histogram has len(LoadEdges)+1 buckets.
var LoadEdges = [LoadBuckets - 1]float64{0.05, 0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8, 0.9, 1.0, 1.25, 1.5, 2, 4}

// LoadBuckets is the size of the load histogram.
const LoadBuckets = 16

// loadScale turns a load into the whole number that the running sum adds. One
// unit is a millionth of a block budget, so a day of blocks cannot overflow.
const loadScale = 1e6

// healthCounters are the render thread's health counters. Every field is an
// atomic: the render thread takes no lock and allocates nothing. A block costs
// at most 8 atomic operations here and in noteRenderTime (see noteBlock).
type healthCounters struct {
	blocks    atomic.Uint64
	overloads atomic.Uint64
	lates     atomic.Uint64
	loadHist  [LoadBuckets]atomic.Uint64
	loadSum   atomic.Uint64 // sum of load * loadScale
	loadMax   atomic.Uint64 // float64 bits of the largest load; non-negative floats order like their bits

	// The last late command. lateSeq is odd while the render thread writes it.
	lateSeq       atomic.Uint64
	lateTrackOp   atomic.Uint64 // track in the low 8 bits, operation above
	lateTick      atomic.Int64  // the tick the command was due
	lateBlockTick atomic.Int64  // the tick of the block that found it late
}

// LateCommand is the last command the engine found late: it was due at Tick
// and the block that noticed it started at BlockTick.
type LateCommand struct {
	Track     uint8
	Op        uint16
	Tick      int64
	BlockTick int64
}

// TicksLate is how many ticks the command was late at the start of the block
// that found it, at least 1.
func (l LateCommand) TicksLate() int64 {
	if late := l.BlockTick - l.Tick; late > 0 {
		return late
	}
	return 1
}

// Health is a reading of the render thread's counters. Blocks, Overloads,
// LateCommands and LoadCounts are cumulative since the player was made.
type Health struct {
	Blocks       uint64
	Overloads    uint64 // blocks that took longer to render than they play
	LateCommands uint64
	LoadCounts   [LoadBuckets]uint64 // blocks per bucket of LoadEdges
	LoadSum      float64             // sum of the load of every block
	LoadMax      float64             // the largest load of any block
	LastLate     LateCommand         // valid when LateCommands > 0
}

// noteBlock adds one block of the given load: the time the whole block took
// over the time it plays. The render thread calls it once per block, so a block costs these
// operations: blocks (1), bucket (1), sum (1) and the largest-load read (1).
// When the load is over budget it adds the overload count (1) and, if it is a
// new largest, a read and a swap (2). With the load average's own store (1)
// that is 5 in the usual case and 8 at most.
func (h *healthCounters) noteBlock(load float64) {
	h.blocks.Add(1)
	i := 0
	for i < len(LoadEdges) && load > LoadEdges[i] {
		i++
	}
	h.loadHist[i].Add(1)
	if load > 0 {
		h.loadSum.Add(uint64(float64(load*loadScale) + 0.5)) // rounded: no fused multiply-add
	}
	if load > 1 {
		h.overloads.Add(1)
	}
	bits := math.Float64bits(load)
	if load > 0 && bits > h.loadMax.Load() {
		for {
			old := h.loadMax.Load()
			if bits <= old || h.loadMax.CompareAndSwap(old, bits) {
				break
			}
		}
	}
}

// noteLate keeps the last late command and counts it. The render thread calls
// it once per late message, which is rare.
func (h *healthCounters) noteLate(track uint8, op uint16, tick, blockTick int64) {
	h.lateSeq.Add(1)
	h.lateTrackOp.Store(uint64(track) | uint64(op)<<8)
	h.lateTick.Store(tick)
	h.lateBlockTick.Store(blockTick)
	h.lateSeq.Add(1)
	h.lates.Add(1)
}

// Health reads the counters. It only loads atomics, allocates nothing, and may
// be called from any goroutine.
func (p *Player) Health() Health {
	h := &p.health
	out := Health{
		Blocks:       h.blocks.Load(),
		Overloads:    h.overloads.Load(),
		LateCommands: h.lates.Load(),
		LoadSum:      float64(h.loadSum.Load()) / loadScale,
		LoadMax:      math.Float64frombits(h.loadMax.Load()),
	}
	for i := range h.loadHist {
		out.LoadCounts[i] = h.loadHist[i].Load()
	}
	if out.LateCommands > 0 {
		for try := 0; try < 4; try++ {
			seq := h.lateSeq.Load()
			if seq&1 != 0 {
				continue
			}
			packed := h.lateTrackOp.Load()
			out.LastLate = LateCommand{Track: uint8(packed), Op: uint16(packed >> 8), Tick: h.lateTick.Load(), BlockTick: h.lateBlockTick.Load()}
			if h.lateSeq.Load() == seq {
				break
			}
		}
	}
	return out
}

// Tracks is the number of tracks of the playing engine.
func (p *Player) Tracks() int { return int(p.trackCount.Load()) }

// TrackID names the track at an engine index, or "" when there is none.
func (p *Player) TrackID(index uint8) string {
	names := p.trackNames.Load()
	if names == nil || index >= names.count {
		return ""
	}
	return names.ids[index]
}

// StreamSwaps is the number of the score offer that is playing: 0 for the score
// the player started with, and a larger number after each engine swap. The
// sample stream's counters belong to one engine and restart at a swap, so a
// host compares this number, not the engine, to find the restart. It reads the
// snapshot the render thread already publishes, so a swap costs no extra
// operation.
func (p *Player) StreamSwaps() uint64 {
	if names := p.trackNames.Load(); names != nil {
		return names.publication
	}
	return 0
}
