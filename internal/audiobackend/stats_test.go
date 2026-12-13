package audiobackend

import (
	"testing"
	"time"
)

func TestSummarizeLog2Histogram(t *testing.T) {
	var empty [32]uint64
	if got := summarizeLog2Histogram(empty, 0); got != (TimingSummary{}) {
		t.Fatalf("empty histogram = %+v, want zero", got)
	}

	var buckets [32]uint64
	buckets[5] = 50 // [16, 32) us -> upper bound 32 us
	buckets[7] = 45 // [64, 128) us -> upper bound 128 us
	buckets[9] = 5  // [256, 512) us -> upper bound 512 us
	got := summarizeLog2Histogram(buckets, 410*time.Microsecond)
	if got.Samples != 100 {
		t.Fatalf("Samples = %d, want 100", got.Samples)
	}
	if got.P50US != 32 || got.P95US != 128 || got.P99US != 512 {
		t.Fatalf("percentiles = (%v, %v, %v), want (32, 128, 512)", got.P50US, got.P95US, got.P99US)
	}
	if got.MaxUS != 410 {
		t.Fatalf("MaxUS = %v, want 410", got.MaxUS)
	}
	if !(got.P50US <= got.P95US && got.P95US <= got.P99US) {
		t.Fatalf("percentiles not monotonic: %+v", got)
	}
}
