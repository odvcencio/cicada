package instrumentpack

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"

	"m31labs.dev/cicada/kernel/voice/sample"
)

// ResidentTier selects how much of a pack stays resident in decoded PCM.
// TierFull keeps every take. TierLive sheds secondary round-robin takes
// beyond the second position of each cycle. TierCompact keeps only the
// primary take of each round-robin cycle plus every protected zone.
// Protected zones are never shed by either reduced tier: release zones,
// choke-sustain zones, silent choke commands, and accented (high velocity
// centre) attacks such as snare accents and melody/bass attacks that carry
// a primary position.
type ResidentTier int

const (
	TierFull ResidentTier = iota
	TierLive
	TierCompact
)

func (t ResidentTier) String() string {
	switch t {
	case TierFull:
		return "full"
	case TierLive:
		return "live"
	case TierCompact:
		return "compact"
	}
	return fmt.Sprintf("tier(%d)", int(t))
}

// Valid reports whether t is a known resident tier.
func (t ResidentTier) Valid() bool { return t == TierFull || t == TierLive || t == TierCompact }

// TierStats reports what SelectTierZones did. PCMBytesBefore and
// PCMBytesAfter count decoded float32 PCM once per distinct region buffer,
// matching Prepared.ResidentPCMBytes. BeforeBytes and AfterBytes are the
// same figures under shorter names.
type TierStats struct {
	Tier           ResidentTier
	ZonesBefore    int
	ZonesAfter     int
	ShedZones      int
	ProtectedZones int
	PCMBytesBefore int64
	PCMBytesAfter  int64
	BeforeBytes    int64
	AfterBytes     int64
	BytesBefore    int64
	BytesAfter     int64
}

func zonePCMBytes(zones []sample.Zone) int64 {
	var total int64
	counted := map[*float32]bool{}
	for _, z := range zones {
		for _, pcm := range [][]float32{z.Region.Left, z.Region.Right} {
			if len(pcm) > 0 && !counted[&pcm[0]] {
				counted[&pcm[0]] = true
				total += int64(len(pcm)) * 4
			}
		}
	}
	return total
}

// protectedZone reports whether a zone must survive every tier reduction.
func protectedZone(z sample.Zone) bool {
	switch {
	case z.Release:
		return true
	case z.ChokeSustain:
		return true
	case z.ChokeGroup != 0 && z.Gain == 0:
		// A silent choke command: dropping it would lose the choke.
		return true
	case z.Layer >= 96:
		// Accented attack (snare accent, hard melody/bass hit).
		return true
	case z.VelocityLow >= 96:
		return true
	}
	return false
}

type rrKey struct {
	release                                bool
	group, layer                           uint8
	keyLow, keyHigh, velLow, velHigh       uint8
	chokeGroup                             uint8
	oneShot, chokeSustain                  bool
	count                                  uint8
}

// SelectTierZones returns the zones resident under tier, renumbering each
// round-robin cycle so the kept positions form a complete cycle (the
// sample instrument refuses incomplete cycles). The input slice and its
// zones are not modified. An invalid tier returns all zones unchanged and
// stats with the tier recorded; callers that must refuse unknown tiers can
// check tier.Valid() first.
func SelectTierZones(zones []sample.Zone, tier ResidentTier) ([]sample.Zone, TierStats) {
	stats := TierStats{Tier: tier, ZonesBefore: len(zones), PCMBytesBefore: zonePCMBytes(zones)}
	for _, z := range zones {
		if protectedZone(z) {
			stats.ProtectedZones++
		}
	}
	if tier == TierFull || !tier.Valid() || len(zones) == 0 {
		out := append([]sample.Zone(nil), zones...)
		stats.ZonesAfter = len(out)
		stats.PCMBytesAfter = stats.PCMBytesBefore
		stats.BeforeBytes, stats.AfterBytes = stats.PCMBytesBefore, stats.PCMBytesAfter
		stats.BytesBefore, stats.BytesAfter = stats.PCMBytesBefore, stats.PCMBytesAfter
		return out, stats
	}
	// First pass: decide which zones survive by round-robin position.
	keep := make([]bool, len(zones))
	for i, z := range zones {
		if protectedZone(z) || z.Count <= 1 || z.Position == 0 {
			keep[i] = true
			continue
		}
		switch tier {
		case TierLive:
			keep[i] = z.Position < 2
		case TierCompact:
			keep[i] = false
		}
	}
	// Renumber kept cycles: group kept zones by their cycle identity and
	// assign fresh positions in original-position order.
	type cycle struct {
		indices []int
	}
	cycles := map[rrKey]*cycle{}
	var order []rrKey
	for i, z := range zones {
		if !keep[i] || z.Count <= 1 {
			continue
		}
		k := rrKey{release: z.Release, group: z.Group, layer: z.Layer,
			keyLow: z.KeyLow, keyHigh: z.KeyHigh, velLow: z.VelocityLow, velHigh: z.VelocityHigh,
			chokeGroup: z.ChokeGroup, oneShot: z.OneShot, chokeSustain: z.ChokeSustain, count: z.Count}
		c, ok := cycles[k]
		if !ok {
			c = &cycle{}
			cycles[k] = c
			order = append(order, k)
		}
		c.indices = append(c.indices, i)
	}
	for _, k := range order {
		idxs := cycles[k].indices
		sort.SliceStable(idxs, func(a, b int) bool { return zones[idxs[a]].Position < zones[idxs[b]].Position })
		for pos, i := range idxs {
			// Renumbering happens on the copies below via this map.
			_ = pos
			_ = i
		}
	}
	newPos := make(map[int][2]int, len(zones)) // index -> {position,count}
	for _, k := range order {
		idxs := cycles[k].indices
		sort.SliceStable(idxs, func(a, b int) bool { return zones[idxs[a]].Position < zones[idxs[b]].Position })
		for pos, i := range idxs {
			newPos[i] = [2]int{pos, len(idxs)}
		}
	}
	out := make([]sample.Zone, 0, len(zones))
	for i, z := range zones {
		if !keep[i] {
			continue
		}
		if p, ok := newPos[i]; ok {
			z.Position = uint8(p[0])
			z.Count = uint8(p[1])
		}
		out = append(out, z)
	}
	stats.ZonesAfter = len(out)
	stats.ShedZones = stats.ZonesBefore - stats.ZonesAfter
	stats.PCMBytesAfter = zonePCMBytes(out)
	stats.BeforeBytes, stats.AfterBytes = stats.PCMBytesBefore, stats.PCMBytesAfter
	stats.BytesBefore, stats.BytesAfter = stats.PCMBytesBefore, stats.PCMBytesAfter
	return out, stats
}

// BankState is the readiness state of a bank (or tier set) being loaded for
// play. Play/render is refused until the state reaches BankReady.
type BankState int

const (
	BankUnready BankState = iota
	BankLoading
	BankReady
	BankError
)

func (s BankState) String() string {
	switch s {
	case BankUnready:
		return "unready"
	case BankLoading:
		return "loading"
	case BankReady:
		return "ready"
	case BankError:
		return "error"
	}
	return fmt.Sprintf("state(%d)", int(s))
}

// BankPrefetcher verifies required bank samples (by SHA-256 when an
// expected hash is supplied) before play. It is a small state machine:
//
//	BankUnready --Begin--> BankLoading --all verified--> BankReady
//	                                     \--any failure--> BankError
//
// BankError is terminal until Begin is called again, which starts a fresh
// loading pass. RequireReady (Guard) refuses play in every state other
// than BankReady. A BankPrefetcher is safe for concurrent use.
type BankPrefetcher struct {
	mu       sync.Mutex
	state    BankState
	required map[string]string
	loaded   map[string]string
	err      error
}

// NewBankPrefetcher creates a prefetcher requiring the given sample IDs.
// required maps a sample ID to its expected lowercase hex SHA-256, or ""
// to accept any hash (the loaded hash is still recorded). A nil or empty
// map creates a prefetcher with nothing required; it becomes ready when a
// loading pass begins and completes with no missing samples.
func NewBankPrefetcher(required map[string]string) *BankPrefetcher {
	req := make(map[string]string, len(required))
	for id, h := range required {
		req[id] = strings.ToLower(h)
	}
	return &BankPrefetcher{state: BankUnready, required: req, loaded: map[string]string{}}
}

// NewBankPrefetcherIDs creates a prefetcher requiring ids with no hash
// expectations.
func NewBankPrefetcherIDs(ids ...string) *BankPrefetcher {
	req := make(map[string]string, len(ids))
	for _, id := range ids {
		req[id] = ""
	}
	return NewBankPrefetcher(req)
}

// State returns the current readiness state.
func (p *BankPrefetcher) State() BankState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

// Err returns the failure that put the prefetcher into BankError, if any.
func (p *BankPrefetcher) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// Ready reports whether all required samples are verified loaded.
func (p *BankPrefetcher) Ready() bool { return p.State() == BankReady }

// Playable is an alias for Ready.
func (p *BankPrefetcher) Playable() bool { return p.Ready() }

// Progress returns how many required samples are verified and how many are
// required in total.
func (p *BankPrefetcher) Progress() (done, total int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.loaded), len(p.required)
}

// Begin starts (or restarts) a loading pass. It clears previously loaded
// samples. Beginning with no required samples moves straight to ready.
func (p *BankPrefetcher) Begin() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.loaded = map[string]string{}
	p.err = nil
	if len(p.required) == 0 {
		p.state = BankReady
		return nil
	}
	p.state = BankLoading
	return nil
}

// Start is an alias for Begin.
func (p *BankPrefetcher) Start() error { return p.Begin() }

// failLocked records err and moves to BankError. Caller holds p.mu.
func (p *BankPrefetcher) failLocked(err error) error {
	p.state = BankError
	p.err = err
	return err
}

// Complete records sample id as loaded with the given lowercase hex
// SHA-256 of its bytes. It verifies the hash against the expectation (when
// one was supplied), moves to BankReady when every required sample is
// verified, and moves to BankError on any mismatch or unknown ID.
// Re-completing an ID with the same hash is idempotent.
func (p *BankPrefetcher) Complete(id, sha256Hex string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == BankError {
		return p.err
	}
	if p.state == BankUnready {
		return p.failLocked(fmt.Errorf("bank sample %q completed before loading began", id))
	}
	if p.state == BankReady {
		return p.failLocked(fmt.Errorf("bank sample %q completed after the bank was ready", id))
	}
	want, ok := p.required[id]
	if !ok {
		return p.failLocked(fmt.Errorf("bank sample %q is not required by this bank", id))
	}
	got := strings.ToLower(sha256Hex)
	if want != "" && got != want {
		return p.failLocked(fmt.Errorf("bank sample %q hash mismatch: loaded %s, bank index says %s", id, got, want))
	}
	if prev, dup := p.loaded[id]; dup {
		if prev != got {
			return p.failLocked(fmt.Errorf("bank sample %q loaded twice with different hashes", id))
		}
		return nil
	}
	p.loaded[id] = got
	if len(p.loaded) == len(p.required) {
		p.state = BankReady
	}
	return nil
}

// MarkLoaded is an alias for Complete.
func (p *BankPrefetcher) MarkLoaded(id, sha256Hex string) error { return p.Complete(id, sha256Hex) }

// LoadBytes hashes data and completes id with that hash, verifying it
// against the bank index expectation. Loading bytes of the wrong length
// or content therefore fails hash verification cleanly.
func (p *BankPrefetcher) LoadBytes(id string, data []byte) error {
	sum := sha256.Sum256(data)
	return p.Complete(id, hex.EncodeToString(sum[:]))
}

// Fail moves the prefetcher to BankError with err.
func (p *BankPrefetcher) Fail(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		err = fmt.Errorf("bank loading failed")
	}
	p.state = BankError
	p.err = err
}

// Prefetch runs one loading pass: it begins, then for each required ID in
// sorted order calls fetch, hashes the returned bytes, and verifies them.
// The first failure moves the prefetcher to BankError and is returned.
func (p *BankPrefetcher) Prefetch(fetch func(id string) ([]byte, error)) error {
	if err := p.Begin(); err != nil {
		return err
	}
	p.mu.Lock()
	ids := make([]string, 0, len(p.required))
	for id := range p.required {
		ids = append(ids, id)
	}
	p.mu.Unlock()
	sort.Strings(ids)
	for _, id := range ids {
		data, err := fetch(id)
		if err != nil {
			p.Fail(fmt.Errorf("bank sample %q: %w", id, err))
			return p.Err()
		}
		if err := p.LoadBytes(id, data); err != nil {
			return err
		}
	}
	return p.RequireReady()
}

// RequireReady refuses play/render unless the bank is ready. The error
// names the state and, while loading, how many samples are still missing.
func (p *BankPrefetcher) RequireReady() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch p.state {
	case BankReady:
		return nil
	case BankError:
		if p.err != nil {
			return fmt.Errorf("bank is not ready (error): %w", p.err)
		}
		return fmt.Errorf("bank is not ready (error)")
	case BankLoading:
		return fmt.Errorf("bank is not ready (loading): %d of %d samples verified", len(p.loaded), len(p.required))
	default:
		return fmt.Errorf("bank is not ready (unready): %d of %d samples verified", len(p.loaded), len(p.required))
	}
}

// Guard is an alias for RequireReady, for call sites that gate rendering.
func (p *BankPrefetcher) Guard() error { return p.RequireReady() }

// CheckReady is an alias for RequireReady.
func (p *BankPrefetcher) CheckReady() error { return p.RequireReady() }
