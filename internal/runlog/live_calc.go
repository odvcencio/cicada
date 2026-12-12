package runlog

import (
	"math"
	"sort"
	"sync"
	"time"
)

// GlitchInterval is the shortest time between two events of one source.
const GlitchInterval = time.Second

// Held is a count of events a limiter kept back.
type Held struct {
	Source string
	Count  int
}

// GlitchLimiter lets at most one event per source through each second. The
// events it holds back are added to the count of the next one of that
// source. It is safe for concurrent use and takes its clock from the caller.
type GlitchLimiter struct {
	now   func() time.Time
	mu    sync.Mutex
	state map[string]*limiterState
}

type limiterState struct {
	last    time.Time
	started bool
	held    int
}

// NewGlitchLimiter returns a limiter that reads time from now.
func NewGlitchLimiter(now func() time.Time) *GlitchLimiter {
	return &GlitchLimiter{now: now, state: map[string]*limiterState{}}
}

// Offer reports n events of source. When an event may be written it returns
// the count to write (n plus the events held back before) and true. Otherwise
// it keeps n and returns false. A count of 0 or less is ignored. An event
// exactly one second after the last written one of its source is allowed.
func (l *GlitchLimiter) Offer(source string, n int) (count int, write bool) {
	if n <= 0 {
		return 0, false
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.state[source]
	if s == nil {
		s = &limiterState{}
		l.state[source] = s
	}
	if s.started && now.Sub(s.last) < GlitchInterval {
		s.held += n
		return 0, false
	}
	count = s.held + n
	s.held, s.last, s.started = 0, now, true
	return count, true
}

// Flush returns what is still held, by source name, and clears it. Call it
// when the session ends.
func (l *GlitchLimiter) Flush() []Held {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Held
	for source, s := range l.state {
		if s.held > 0 {
			out = append(out, Held{source, s.held})
			s.held = 0
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Source < out[j].Source })
	return out
}

// Window is the change between two readings of cumulative counters. A
// counter that went down (or wrapped) means the device or the engine
// restarted and counted again from 0, so the window holds the current
// value: the events since the restart. It is never a negative number.
func Window(prev, cur Counters) Counters {
	d := func(a, b uint64) uint64 {
		if b < a {
			return b
		}
		return b - a
	}
	return Counters{
		Blocks:               d(prev.Blocks, cur.Blocks),
		Overloads:            d(prev.Overloads, cur.Overloads),
		LateCommands:         d(prev.LateCommands, cur.LateCommands),
		Callbacks:            d(prev.Callbacks, cur.Callbacks),
		Dropouts:             d(prev.Dropouts, cur.Dropouts),
		DeviceLate:           d(prev.DeviceLate, cur.DeviceLate),
		Underruns:            d(prev.Underruns, cur.Underruns),
		StreamMissingFrames:  d(prev.StreamMissingFrames, cur.StreamMissingFrames),
		DroppedNotifications: d(prev.DroppedNotifications, cur.DroppedNotifications),
	}
}

// LoadSummary gives mean, p99 and max of the load from a fixed histogram.
// edges are the upper edges of the buckets, ascending; counts[i] is the
// number of blocks whose load was at most edges[i] (and above the edge
// before), and counts[len(edges)], when present, holds the blocks above the
// last edge. sum is the sum of all load values and max the largest one: the
// histogram cannot give either. The mean is sum over the count. p99 is the
// upper edge of the bucket that holds the 99th percentile, or max when that
// is the bucket above the last edge, and never above max. An empty histogram
// gives zeros. A non-finite sum or max is null, not 0.
func LoadSummary(edges []float64, counts []uint64, sum, max float64) LoadStats {
	var total uint64
	for _, c := range counts {
		total += c
	}
	if total == 0 {
		return LoadStats{}
	}
	bad := func(f float64) bool { return math.IsNaN(f) || math.IsInf(f, 0) }
	out := LoadStats{Mean: Num(sum / float64(total)), Max: Num(max)}
	if bad(sum) {
		out.Mean = Num(math.NaN())
	}
	if bad(max) {
		out.Max = Num(math.NaN())
	}
	rank := uint64(math.Ceil(0.99 * float64(total)))
	if rank < 1 {
		rank = 1
	}
	var cum uint64
	for i, c := range counts {
		cum += c
		if cum >= rank {
			if i < len(edges) {
				out.P99 = Num(edges[i])
			} else {
				out.P99 = out.Max
			}
			break
		}
	}
	if !bad(max) && float64(out.P99) > max {
		out.P99 = Num(max)
	}
	return out
}
