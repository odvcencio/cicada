package stagetime

import (
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

type collector struct {
	mu    sync.Mutex
	spans []string
	attrs []Attrs
	durs  []time.Duration
}

func (c *collector) Span(name string, start, end time.Time, a Attrs) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.spans = append(c.spans, name)
	c.attrs = append(c.attrs, a)
	c.durs = append(c.durs, end.Sub(start))
}

// With no recorder, neither Start nor its end function allocates.
func TestDisabledAllocatesNothing(t *testing.T) {
	if Enabled() {
		t.Fatal("a recorder is installed")
	}
	allocs := testing.AllocsPerRun(1000, func() {
		end := Start("inspect")
		end()
		endA := StartAttrs("render.synthesize")
		endA(Attrs{Frames: 5})
	})
	if allocs != 0 {
		t.Fatalf("%v allocations, want 0", allocs)
	}
}

func TestSpansReachTheRecorder(t *testing.T) {
	c := &collector{}
	remove := Install(c)
	end := Start("inspect")
	time.Sleep(2 * time.Millisecond)
	end()
	StartAttrs("render.synthesize")(Attrs{Frames: 10, Tracks: 2})
	remove()
	Start("after")() // removed: not recorded
	if len(c.spans) != 2 || c.spans[0] != "inspect" || c.spans[1] != "render.synthesize" {
		t.Fatalf("spans %v", c.spans)
	}
	if c.durs[0] < 2*time.Millisecond || c.attrs[1].Frames != 10 || c.attrs[1].Tracks != 2 {
		t.Fatalf("durations %v attrs %v", c.durs, c.attrs)
	}
	if Enabled() {
		t.Fatal("still enabled after removal")
	}
}

// Render lanes call Start from several goroutines.
func TestSpansFromManyGoroutines(t *testing.T) {
	c := &collector{}
	defer Install(c)()
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 250; i++ {
				Start("render.stems")()
			}
		}()
	}
	wg.Wait()
	if len(c.spans) != 1000 {
		t.Fatalf("%d spans, want 1000", len(c.spans))
	}
}

// A removal that comes late must not remove a newer recorder.
func TestStaleRemovalKeepsTheNewRecorder(t *testing.T) {
	a, b := &collector{}, &collector{}
	removeA := Install(a)
	removeB := Install(b)
	removeA()
	Start("x")()
	removeB()
	if len(b.spans) != 1 || len(a.spans) != 0 {
		t.Fatalf("a %v b %v", a.spans, b.spans)
	}
}

// The package depends on the standard library only.
func TestImportsOnlyTheStandardLibrary(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", ".").Output()
	if err != nil {
		t.Skipf("go list: %v", err)
	}
	if got := strings.Fields(string(out)); len(got) != 1 || got[0] != "m31labs.dev/cicada/internal/stagetime" {
		t.Fatalf("non-standard packages in the dependencies: %v", got)
	}
}

// A span that starts under one recorder and ends after another took its
// place is dropped: it belongs to the earlier run.
func TestSpanFromAnEarlierRecorderIsDropped(t *testing.T) {
	a, b := &collector{}, &collector{}
	removeA := Install(a)
	end := Start("render.measure")
	endAttrs := StartAttrs("render.stems")
	removeA()
	removeB := Install(b)
	defer removeB()
	end()
	endAttrs(Attrs{Frames: 1})
	if len(a.spans) != 0 || len(b.spans) != 0 {
		t.Fatalf("a %v b %v", a.spans, b.spans)
	}
	// And with no recorder at the end.
	removeB()
	removeC := Install(a)
	endLate := Start("x")
	removeC()
	endLate()
	if len(a.spans) != 0 {
		t.Fatalf("a %v", a.spans)
	}
}
