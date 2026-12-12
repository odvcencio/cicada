package liveplay

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// cic28bFakeTB records Fatalf instead of aborting, so a test of
// requireNoForeignPlayerWorkers can assert that the helper reports a leak
// and then clean the leaked player up itself.
type cic28bFakeTB struct {
	testing.TB
	msg   string
	calls int
}

func (f *cic28bFakeTB) Helper() {}

func (f *cic28bFakeTB) Fatalf(format string, args ...any) {
	f.calls++
	f.msg = fmt.Sprintf(format, args...)
}

// cic28bKnownPlayers is the set of players created through a test New site
// (registerTestPlayer, used at every site) plus any bare
// engineRetirement pools a test tracks explicitly. A worker goroutine that
// cannot be attributed to a known player is a leak: its player was created
// without the cleanup registration every other test player gets, so nothing
// will ever close it and it keeps allocating for the rest of the process.
//
// Registration (rather than only the own arguments) is what lets
// quiescePlayerForAllocMeasurement check inside its callers' loops: the
// deferred-patch burst test quiesces 21 players one at a time, and the
// players it has not reached yet still have running workers at that moment,
// attributable to known players even though they are not the argument.
// Callers that measure several players at once pass all of them as own.
var cic28bKnown = struct {
	sync.Mutex
	players     map[*Player]struct{}
	retirements map[*engineRetirement]struct{}
}{players: map[*Player]struct{}{}, retirements: map[*engineRetirement]struct{}{}}

// registerTestPlayer records p as a known test player and closes it when
// the test that created it ends. It is the one-line form of
// t.Cleanup(p.Close) used at every New site in this package; Close is
// idempotent, so explicit Close calls in tests stay as they are.
func registerTestPlayer(t testing.TB, p *Player) {
	t.Helper()
	if p == nil {
		return
	}
	cic28bKnown.Lock()
	cic28bKnown.players[p] = struct{}{}
	cic28bKnown.Unlock()
	t.Cleanup(func() {
		p.Close()
		cic28bKnown.Lock()
		delete(cic28bKnown.players, p)
		cic28bKnown.Unlock()
	})
}

// trackTestRetirement records a bare engineRetirement pool (one a test
// drives without a Player) as a known retirement worker, so the helper
// does not mistake the pool under measurement for a leaked player.
func trackTestRetirement(r *engineRetirement) {
	cic28bKnown.Lock()
	cic28bKnown.retirements[r] = struct{}{}
	cic28bKnown.Unlock()
}

func untrackTestRetirement(r *engineRetirement) {
	cic28bKnown.Lock()
	delete(cic28bKnown.retirements, r)
	cic28bKnown.Unlock()
}

func cic28bChanClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// cic28bExpectedWorkers counts the worker goroutines the known players
// (registered players plus own, deduplicated) and tracked bare pools
// should currently have running: a loudness meter whose closed channel is
// shut has exited (close joins it), and a retirement worker whose done
// channel is shut has exited (shutdown waits for it). A parked retirement
// worker (fixture/pool) is still running and counts.
func cic28bExpectedWorkers(own []*Player) (loudness, retirement int) {
	cic28bKnown.Lock()
	known := make(map[*Player]struct{}, len(cic28bKnown.players)+len(own))
	for p := range cic28bKnown.players {
		known[p] = struct{}{}
	}
	pools := make([]*engineRetirement, 0, len(cic28bKnown.retirements))
	for r := range cic28bKnown.retirements {
		pools = append(pools, r)
	}
	cic28bKnown.Unlock()
	for _, p := range own {
		if p != nil {
			known[p] = struct{}{}
		}
	}
	for p := range known {
		if p.loudness != nil && !cic28bChanClosed(p.loudness.closed) {
			loudness++
		}
		if p.retirement != nil && !cic28bChanClosed(p.retirement.done) {
			retirement++
		}
	}
	for _, r := range pools {
		if r != nil && !cic28bChanClosed(r.done) {
			retirement++
		}
	}
	return loudness, retirement
}

// cic28bWorkerBlocks returns the stack text of every goroutine running a
// player loudness meter or engine-retirement worker.
func cic28bWorkerBlocks() (loudness, retirement []string) {
	buf := make([]byte, 1<<20)
	var stack []byte
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			stack = buf[:n]
			break
		}
		buf = make([]byte, len(buf)*2)
	}
	for _, block := range strings.Split(string(stack), "\n\n") {
		switch {
		case strings.Contains(block, "(*liveLoudness).measure("):
			loudness = append(loudness, block)
		case strings.Contains(block, "(*engineRetirement).run("):
			retirement = append(retirement, block)
		}
	}
	return loudness, retirement
}

func cic28bCreatedBy(block string) string {
	if i := strings.Index(block, "created by "); i >= 0 {
		return strings.TrimRight(block[i:], "\n")
	}
	return strings.TrimRight(block, "\n")
}

// requireNoForeignPlayerWorkers fails the test if a loudness meter or
// engine-retirement worker is running that belongs to no known player (see
// cic28bKnown) and to none of own. Such a worker is a player a test created
// and never closed: runtime.MemStats.Mallocs counts it in every later
// allocation measurement in the process, so the leak must be named here
// instead of surfacing as a flaky allocation count elsewhere. Workers of
// players that are already closed may take a moment to exit, so the check
// polls for up to 2 seconds before reporting.
func requireNoForeignPlayerWorkers(t testing.TB, own ...*Player) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		loudBlocks, retireBlocks := cic28bWorkerBlocks()
		wantLoud, wantRetire := cic28bExpectedWorkers(own)
		excessLoud := len(loudBlocks) - wantLoud
		if excessLoud < 0 {
			excessLoud = 0
		}
		excessRetire := len(retireBlocks) - wantRetire
		if excessRetire < 0 {
			excessRetire = 0
		}
		if excessLoud == 0 && excessRetire == 0 {
			return
		}
		if !time.Now().Before(deadline) {
			var report strings.Builder
			for _, block := range loudBlocks[:excessLoud] {
				fmt.Fprintf(&report, "\nloudness meter ((*liveLoudness).measure):\n%s", cic28bCreatedBy(block))
			}
			for _, block := range retireBlocks[:excessRetire] {
				fmt.Fprintf(&report, "\nengine-retirement worker ((*engineRetirement).run):\n%s", cic28bCreatedBy(block))
			}
			t.Fatalf("%d foreign player worker goroutine(s) running during an allocation measurement (%d loudness meter, %d engine-retirement): a test created a player and never closed it (register it with registerTestPlayer / t.Cleanup(p.Close) at its New site):%s",
				excessLoud+excessRetire, excessLoud, excessRetire, report.String())
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A player that is created and never closed leaves its loudness meter and
// retirement worker running for the rest of the test process; their
// allocations then land in unrelated AllocsPerRun / Mallocs measurements.
// The helper must name that leak (through Fatalf) rather than letting it
// surface as a flaky allocation count, and must stay silent once every
// running worker belongs to a player passed as its own.
func TestCIC28RequireNoForeignPlayerWorkersReportsLeakedPlayer(t *testing.T) {
	leaked, err := New(meterScore(t, "cic28b-leaked", -6), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	defer leaked.Close()
	own, err := New(meterScore(t, "cic28b-own", -6), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close()

	// Both players passed as own: no foreign worker, no report.
	silent := &cic28bFakeTB{}
	requireNoForeignPlayerWorkers(silent, leaked, own)
	if silent.calls != 0 {
		t.Fatalf("helper reported a leak when every worker was owned: %s", silent.msg)
	}

	// Only the second player passed as own: the first player's workers are
	// foreign and must be reported by name.
	fake := &cic28bFakeTB{}
	requireNoForeignPlayerWorkers(fake, own)
	if fake.calls != 1 {
		t.Fatalf("helper calls=%d msg=%q, want exactly one Fatalf reporting the leak", fake.calls, fake.msg)
	}
	if !strings.Contains(fake.msg, "created by") {
		t.Fatalf("leak report does not name the creating stack: %q", fake.msg)
	}
	if !strings.Contains(fake.msg, "measure") && !strings.Contains(fake.msg, "run") {
		t.Fatalf("leak report does not name a player worker: %q", fake.msg)
	}

	// Once the leaked player is closed its workers exit (Player.Close joins
	// them), so the helper must go silent again for the remaining player.
	leaked.Close()
	afterClose := &cic28bFakeTB{}
	requireNoForeignPlayerWorkers(afterClose, own)
	if afterClose.calls != 0 {
		t.Fatalf("helper still reported a leak after the player was closed: %s", afterClose.msg)
	}
}
