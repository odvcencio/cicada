package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	edits "m31labs.dev/cicada/edit"
)

// Forty `apply --write` calls must leave at most studioRecoveryKeep recovery
// pairs in the (temporary) state folder, and the newest displaced score must
// stay restorable by revision.
func TestApplyWriteBoundsRecoveryFolder(t *testing.T) {
	state := isolateState(t)
	path, intents, before := applyFixture(t)
	old := time.Now().Add(-2 * time.Hour)
	var previous []byte
	for i := 0; i < 40; i++ {
		current, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		writeApplyEnvelope(t, intents, edits.Envelope{Version: 1, Revision: edits.Revision(current), Intents: []edits.Intent{&edits.SetPatternSettings{Entity: "pattern:pulse", Swing100: 5000 + 10*i, Gate: 55}}})
		if _, err := captureApply(t, path, intents, "--write"); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		previous = current
		// Age every recovery file so only the keep limit applies.
		_ = filepath.Walk(filepath.Join(state, "revisions"), func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() {
				_ = os.Chtimes(p, old, old)
			}
			return nil
		})
	}
	if len(before) == 0 {
		t.Fatal("empty fixture")
	}
	var files, receipts int
	_ = filepath.Walk(filepath.Join(state, "revisions"), func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			if strings.HasSuffix(p, ".revision") {
				receipts++
			} else {
				files++
			}
		}
		return nil
	})
	if files > studioRecoveryKeep || receipts != files || files == 0 {
		t.Fatalf("recovery folder holds %d files and %d receipts", files, receipts)
	}
	// The score displaced by the last write is still found by revision.
	data, found, err := studioRecoverySource(path, studioRevision(previous))
	if err != nil || !found || string(data) != string(previous) {
		t.Fatalf("latest displaced score not restorable: found=%v err=%v", found, err)
	}
}
