package liveplay

import (
	"io"
	"testing"
	"time"

	"m31labs.dev/cicada/kernel/engine"
)

// The landing-allocation harness must detect an allocation made inside the
// measured callback window. Without this positive control a zero total could
// mean the measurement is blind rather than the callback allocation-free.
func TestLandingAllocHarnessDetectsInjectedAllocation(t *testing.T) {
	makeFixture := func(t *testing.T) *callbackAllocFixture {
		f := newCallbackAllocFixture(t, slotScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"}))
		if err := f.player.Offer(slotScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"})); err != nil {
			t.Fatal(err)
		}
		f.advanceToNextBar(t)
		return f
	}
	const fixtures = 5
	for _, saturated := range []bool{false, true} {
		base := landingAllocTotal(t, fixtures, makeFixture, saturated, false)
		injected := landingAllocTotal(t, fixtures, makeFixture, saturated, true)
		if injected < base+fixtures {
			t.Fatalf("saturated=%v: injected escaping allocations not detected: base total=%d, injected total=%d, want at least %d more", saturated, base, injected, fixtures)
		}
	}
}

// Isolation must not become the only landing coverage: with the meter and
// retirement workers running, the edit still lands, the old engine is retired
// and drained, and loudness snapshots keep publishing.
func TestLandingWithAllWorkersRunningStillSwapsAndRetires(t *testing.T) {
	p, err := New(slotScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"}), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	old := p.current.Engine
	before := p.trackNames.Load()
	renderPreview(t, p, 4096)
	id, _ := engine.InsertSlotParam(1, 0)
	if _, err := p.SetInsertPreview(0, id, 300, "sweep"); err != nil {
		t.Fatal(err)
	}
	if err := p.Offer(slotScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"})); err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(io.Discard, p, 100_000*8); err != nil {
		t.Fatal(err)
	}
	if p.trackNames.Load() == before {
		t.Fatal("edit never landed with all workers running")
	}
	// The meter must keep consuming after the landing. Sequence > 0 cannot
	// show this (it was already positive before the Offer and never
	// decreases), so wait until the worker's read index reaches the ring's
	// write index recorded just after the crossing Read: the worker has then
	// consumed audio pushed after the landing.
	written := p.loudness.ring.write.Load()
	meterDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(meterDeadline) {
		if p.loudness.ring.read.Load() >= written {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if read := p.loudness.ring.read.Load(); read < written {
		t.Fatalf("loudness worker did not consume audio pushed after the landing: ring read=%d write=%d loudness=%+v", read, written, p.Loudness())
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p.retirement.find(old) == nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("workers did not drain after landing: retired engine still owned=%v loudness=%+v", p.retirement.find(old) != nil, p.Loudness())
}
