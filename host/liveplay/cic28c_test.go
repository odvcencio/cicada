package liveplay

import (
	"testing"
	"time"
)

// While a fixture is installed, Offer paths that release an unused engine
// (a rejected score, and a pending score replaced by a newer Offer) run on
// the caller's goroutine and must return their result at once instead of
// blocking on the retirement park.
func TestOfferPathsReturnUnderAllocFixture(t *testing.T) {
	f := newCallbackAllocFixture(t, slotScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"}))
	offerWithin := func(score Score) error {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- f.player.Offer(score) }()
		select {
		case err := <-done:
			return err
		case <-time.After(2 * time.Second):
			t.Fatal("Offer did not return within 2s under the allocation fixture")
			return nil
		}
	}
	bad := slotScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"})
	bad.SampleRate = 44_100
	if err := offerWithin(bad); err == nil {
		t.Fatal("Offer of a 44100 Hz score to a 48000 Hz player was accepted")
	}
	if err := offerWithin(slotScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"})); err != nil {
		t.Fatalf("first Offer: %v", err)
	}
	if err := offerWithin(slotScoreFor(t, []string{"eq", "eq"}, []string{"tone", "sweep"})); err != nil {
		t.Fatalf("replacing Offer: %v", err)
	}
}
