//go:build !tinygo

package liveplay

import "testing"

func TestCLAPDetachGeneration(t *testing.T) {
	bridge := NewCLAPBridge()
	oldGeneration := uint64(1)
	old := &clapSlotEntry{
		track:      "keys",
		generation: oldGeneration,
		device:     &cic27FakeDevice{},
	}
	bridge.mu.Lock()
	bridge.nextGen = oldGeneration
	bridge.slots[old.track] = old
	bridge.rebuildSnapshotLocked()
	bridge.mu.Unlock()

	if !bridge.DetachIfGeneration("keys", oldGeneration) {
		t.Fatal("detach with the current generation failed")
	}

	replacementGeneration := oldGeneration + 1
	replacement := &clapSlotEntry{
		track:      "keys",
		generation: replacementGeneration,
		device:     &cic27FakeDevice{},
	}
	bridge.mu.Lock()
	bridge.nextGen = replacementGeneration
	bridge.slots[replacement.track] = replacement
	bridge.rebuildSnapshotLocked()
	bridge.mu.Unlock()

	if bridge.DetachIfGeneration("keys", oldGeneration) {
		t.Fatal("stale generation detached the replacement")
	}
	bridge.mu.Lock()
	defer bridge.mu.Unlock()
	if got := bridge.slots["keys"]; got != replacement {
		t.Fatalf("replacement entry = %p, want %p after stale detach", got, replacement)
	}
}
