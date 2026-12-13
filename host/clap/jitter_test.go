//go:build !tinygo

package clap

import (
	"sync"
	"testing"
	"time"
)

func TestSlotJitterStatsZeroAndPercentiles(t *testing.T) {
	var nilSlot *Slot
	if got := nilSlot.JitterStats(); got != (SlotJitterStats{}) {
		t.Fatalf("nil JitterStats = %+v, want zero", got)
	}

	var s Slot
	if allocs := testing.AllocsPerRun(100, func() {
		s.recordRenderDuration(250 * time.Microsecond)
	}); allocs != 0 {
		t.Fatalf("recordRenderDuration allocated %v times", allocs)
	}

	s = Slot{}
	for i := 0; i < 50; i++ {
		s.recordRenderDuration(20 * time.Microsecond)
	}
	for i := 0; i < 45; i++ {
		s.recordRenderDuration(90 * time.Microsecond)
	}
	for i := 0; i < 5; i++ {
		s.recordRenderDuration(300 * time.Microsecond)
	}
	got := s.JitterStats()
	if got.Blocks != 100 {
		t.Fatalf("Blocks = %d, want 100", got.Blocks)
	}
	if got.P50US != 32 || got.P95US != 128 || got.P99US != 512 {
		t.Fatalf("percentiles = (%v, %v, %v), want (32, 128, 512)", got.P50US, got.P95US, got.P99US)
	}
	if got.MaxUS != 300 {
		t.Fatalf("MaxUS = %v, want 300", got.MaxUS)
	}
}

func TestSlotJitterStatsConcurrentRace(t *testing.T) {
	var s Slot
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				s.recordRenderDuration(time.Duration(id*20+i%50) * time.Microsecond)
				if i%25 == 0 {
					_ = s.JitterStats()
				}
			}
		}(g)
	}
	wg.Wait()
	got := s.JitterStats()
	if got.Blocks != 800 {
		t.Fatalf("Blocks = %d, want 800", got.Blocks)
	}
	if !(got.P50US <= got.P95US && got.P95US <= got.P99US && got.MaxUS >= 0) {
		t.Fatalf("invalid jitter stats: %+v", got)
	}
}
