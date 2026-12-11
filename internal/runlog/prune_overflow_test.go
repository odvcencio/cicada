package runlog

import (
	"bytes"
	"errors"
	"math"
	"os"
	"testing"
)

// A retention longer than a time.Duration can hold must be refused before the
// store is touched: computed with an overflowing duration, the cutoff lands in
// the future and every line would be removed.
func TestPruneRefusesRetentionPastDurationRange(t *testing.T) {
	root := project(t)
	s := projectStore(root)
	e := newEnv(t, root) // now = 2026-12-08 14:00
	writeFixture(t, s, RunsFile,
		fixtureLine("aaaaaaaaaaaaaaa1", "2026-10-01T10:00:00.000Z", nil),
		fixtureLine("aaaaaaaaaaaaaaa2", "2026-12-07T10:00:00.000Z", nil),
	)
	before, err := os.ReadFile(s.File(RunsFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, days := range []int{MaxKeepDays + 1, math.MaxInt} {
		_, err := Prune(e.opts, s, days)
		var lerr *Error
		if !errors.As(err, &lerr) || lerr.Code != CodeUsage {
			t.Fatalf("keep %d days: err %v, want a usage error", days, err)
		}
		after, _ := os.ReadFile(s.File(RunsFile))
		if !bytes.Equal(before, after) {
			t.Fatalf("keep %d days changed the store", days)
		}
	}
	res, err := Prune(e.opts, s, MaxKeepDays)
	if err != nil || res.Kept != 2 || res.Removed != 0 {
		t.Fatalf("keep %d days: %+v %v, want both lines kept", MaxKeepDays, res, err)
	}
	res, err = Prune(e.opts, s, 0)
	if err != nil || res.Kept != 0 || res.Removed != 2 {
		t.Fatalf("keep 0 days: %+v %v, want both lines removed", res, err)
	}
}
