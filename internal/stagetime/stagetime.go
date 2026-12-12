// Package stagetime times the stages of a command. Code calls Start at the
// top of a stage and runs the function it returns when the stage ends. With
// no recorder installed, Start does one atomic load and allocates nothing, so
// the calls can stay in the code of every command.
//
// The package imports only the standard library, so any package may use it.
// The package internal/runlog installs itself as the recorder of a run.
//
// A span belongs to the recorder that was installed when Start was called. If
// that recorder has been removed or replaced by the time the span ends, the
// span is dropped. This keeps a slow goroutine of an earlier run from
// writing into the next one. It cannot tell a span that a leftover goroutine
// of an earlier run starts after the next recorder is installed: that span
// lands in the current run. An MCP server, which installs one recorder per
// call, therefore records spans for the call in progress only, and a span
// from a goroutine still running after its call ended may appear in the next
// call's run.
package stagetime

import (
	"sync/atomic"
	"time"
)

// Attrs are the integer attributes a stage may carry. A zero value is left
// out of the stored span.
type Attrs struct {
	Frames int64
	Tracks int64
	Notes  int64
}

// Recorder receives each finished span. Span may be called from several
// goroutines at once. start and end come from time.Now and so carry the
// monotonic clock.
type Recorder interface {
	Span(name string, start, end time.Time, attrs Attrs)
}

type box struct{ r Recorder }

var current atomic.Pointer[box]

func noop()           {}
func noopAttrs(Attrs) {}

// Start begins a span and returns the function that ends it.
func Start(name string) func() {
	b := current.Load()
	if b == nil {
		return noop
	}
	start := time.Now()
	return func() {
		if current.Load() == b {
			b.r.Span(name, start, time.Now(), Attrs{})
		}
	}
}

// StartAttrs begins a span whose attributes are known only at its end.
func StartAttrs(name string) func(Attrs) {
	b := current.Load()
	if b == nil {
		return noopAttrs
	}
	start := time.Now()
	return func(a Attrs) {
		if current.Load() == b {
			b.r.Span(name, start, time.Now(), a)
		}
	}
}

// Install makes r the recorder and returns the function that removes it. The
// removal does nothing when another recorder has replaced r since.
func Install(r Recorder) (remove func()) {
	mine := &box{r: r}
	current.Store(mine)
	return func() { current.CompareAndSwap(mine, nil) }
}

// Enabled reports whether a recorder is installed.
func Enabled() bool { return current.Load() != nil }
