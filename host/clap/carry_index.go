//go:build !tinygo

package clap

// Fixed-capacity indexes for the shared carry (see carry.go). Every array
// here is allocated by NewCarry; lookups never allocate and their work is
// bounded by the fixed bucket counts below, never by callback history.
//
// Note-identity index: a fixed bucket table chaining into a pool of at most
// VoiceCapacity nodes (one per distinct identity with a down record).
// Parameter index: the same shape with at most ParamCapacity cells. Both
// use head-insertion chains through preallocated pools, so worst-case work
// per lookup is bounded by the pool size and average work is O(1) at the
// load factors chosen in NewCarry.

func pow2AtLeast(n int) int {
	p := 32
	for p < n {
		p <<= 1
	}
	return p
}

func hash64(x uint64) uint64 { return hash64Seed(x, 0) }

// hash64Seed mixes x with a fixed seed. Seed 0 is the historical
// hash; the alternate seed exists solely so NewCarry catalog
// admission can retry once when a catalog's longest chain is too
// long (see ErrCarryParamCatalogChainTooLong). Integer-only, hence
// identical on every architecture.
func hash64Seed(x, seed uint64) uint64 {
	x ^= seed
	x ^= x >> 29
	x *= 0x9e3779b97f4a7c15
	x ^= x >> 32
	return x
}

func (c *Carry) hash(x uint64) uint64 { return hash64Seed(x, c.hashSeed) }

// note identity: effective wire ID (CLAP-notes mapping applied, see
// identityKey), key and channel packed into one comparable word.
func packIdentity(id uint32, key, channel byte) uint64 {
	return uint64(id)<<12 | uint64(key)<<4 | uint64(channel)
}

type identityNode struct {
	key     uint64
	headRec int32
	tailRec int32
	next    int32 // next node in bucket chain, -1 = end
}

func (c *Carry) identityNodeFor(key uint64, create bool) int32 {
	if len(c.noteBuckets) == 0 {
		return -1
	}
	mask := uint64(len(c.noteBuckets) - 1)
	b := c.hash(key) & mask
	for n := c.noteBuckets[b]; n >= 0; n = c.identityNodes[n].next {
		c.work++
		if c.identityNodes[n].key == key {
			return n
		}
	}
	if !create || len(c.freeNodes) == 0 {
		return -1
	}
	// Pop a node from the constructor-filled free stack.
	last := len(c.freeNodes) - 1
	n := c.freeNodes[last]
	c.freeNodes = c.freeNodes[:last]
	node := &c.identityNodes[n]
	node.key = key
	node.headRec = -1
	node.tailRec = -1
	node.next = c.noteBuckets[b]
	c.noteBuckets[b] = n
	return n
}

func (c *Carry) releaseIdentityNodeIfEmpty(n int32) {
	if n < 0 || c.identityNodes[n].headRec >= 0 {
		return
	}
	key := c.identityNodes[n].key
	mask := uint64(len(c.noteBuckets) - 1)
	b := c.hash(key) & mask
	prev := int32(-1)
	for cur := c.noteBuckets[b]; cur >= 0; {
		c.work++
		next := c.identityNodes[cur].next
		if cur == n {
			if prev < 0 {
				c.noteBuckets[b] = next
			} else {
				c.identityNodes[prev].next = next
			}
			c.identityNodes[cur].next = -1
			c.freeNodes = append(c.freeNodes, cur)
			return
		}
		prev = cur
		cur = next
	}
}

// ---- parameter catalog -------------------------------------------------

type paramCell struct {
	id    uint32
	value float64
	next  int32 // bucket chain
}

func (c *Carry) paramLookup(id uint32) int32 {
	idx, _ := c.paramLookupCount(id)
	return idx
}

// paramLookupCount returns the cell index (or -1) and the number of
// chain nodes visited, so an insert can bound the bucket chain it
// would extend without a second walk.
func (c *Carry) paramLookupCount(id uint32) (int32, int) {
	if len(c.paramBuckets) == 0 {
		return -1, 0
	}
	mask := uint64(len(c.paramBuckets) - 1)
	b := c.hash(uint64(id)) & mask
	n := 0
	for i := c.paramBuckets[b]; i >= 0; i = c.paramCells[i].next {
		c.work++
		n++
		if c.paramCells[i].id == id {
			return i, n
		}
	}
	return -1, n
}

// paramUpsert inserts or updates a parameter cell. With dirty=true the
// dense index is enqueued on the dirty queue iff its bit was clear.
func (c *Carry) paramUpsert(id uint32, value float64, dirty bool) bool {
	return c.paramUpsertMode(id, value, dirty, true)
}

// paramUpsertMode is paramUpsert with the runtime chain bound optional:
// catalog registration (RegisterParam from NewCarry) passes false so
// the whole catalog is admitted first and NewCarry's longest-chain
// check / alternate-seed retry decides refusal, exactly as before.
func (c *Carry) paramUpsertMode(id uint32, value float64, dirty bool, boundChain bool) bool {
	idx, chain := c.paramLookupCount(id)
	if idx >= 0 {
		c.paramCells[idx].value = value
		if dirty {
			c.enqueueDirty(uint32(idx))
		}
		return true
	}
	// Runtime inserts (the Slot path has no catalog) must not grow a
	// bucket chain without bound: refuse at the catalog limit and
	// count the refusal. Catalog admission in NewCarry applies the
	// same limit to the whole catalog before any callback runs.
	if c.paramCount >= len(c.paramCells) || (boundChain && chain >= maxCarryParamChain) {
		c.stats.RefusedParams++
		return false
	}
	idx = int32(c.paramCount)
	c.paramCount++
	mask := uint64(len(c.paramBuckets) - 1)
	b := c.hash(uint64(id)) & mask
	c.paramCells[idx] = paramCell{id: id, value: value, next: c.paramBuckets[b]}
	c.paramBuckets[b] = idx
	if dirty {
		c.enqueueDirty(uint32(idx))
	}
	return true
}

// longestParamChain counts chain steps in the longest parameter
// bucket chain. Construction-time only (catalog admission).
func (c *Carry) longestParamChain() int {
	worst := 0
	for b := range c.paramBuckets {
		n := 0
		for i := c.paramBuckets[b]; i >= 0; i = c.paramCells[i].next {
			n++
		}
		if n > worst {
			worst = n
		}
	}
	return worst
}

// resetParamIndex empties the parameter catalog (construction-time
// only, before the alternate-seed retry in NewCarry).
func (c *Carry) resetParamIndex() {
	c.paramCount = 0
	c.stats.RefusedParams = 0
	for i := range c.paramBuckets {
		c.paramBuckets[i] = -1
	}
	for i := range c.dirtyBits {
		c.dirtyBits[i] = false
	}
	c.dirtyHead = 0
	c.dirtyCount = 0
}

// ---- controllers --------------------------------------------------------
//
// Direct-addressed cells: 16 channels x (128 CC + 128 poly pressure +
// pitch bend + channel pressure) = 4128. See isWhitelistedController.

const carryControllerCells = 16 * (128 + 128 + 2)

type ctrlCell struct {
	b1, b2 byte
}

func isStatefulCC(cc byte) bool {
	switch cc {
	case 0, 6, 32, 38, 64, 66, 98, 99, 100, 101:
		return true
	}
	return cc >= 120 // channel-mode commands
}

// isWhitelistedController reports independent absolute controls that may be
// collapsed to their latest value in recovery: poly pressure, pitch bend,
// channel pressure, and CCs other than the stateful set above. Everything
// else (bank select, sustain/sostenuto, RPN/NRPN, data entry, program
// change, channel modes, ...) is order-dependent and must not be collapsed.
func isWhitelistedController(ev Event) bool {
	if ev.Kind != EventMIDI {
		return false
	}
	switch ev.MIDI[0] & 0xf0 {
	case 0xA0, 0xD0, 0xE0:
		return true
	case 0xB0:
		return !isStatefulCC(ev.MIDI[1])
	}
	return false
}

func ctrlIndex(ev Event) int {
	ch := int(ev.MIDI[0] & 0x0f)
	base := ch * 258
	switch ev.MIDI[0] & 0xf0 {
	case 0xB0:
		return base + int(ev.MIDI[1]&0x7f)
	case 0xA0:
		return base + 128 + int(ev.MIDI[1]&0x7f)
	case 0xE0:
		return base + 256
	default: // 0xD0
		return base + 257
	}
}

func (c *Carry) ctrlSet(ev Event, dirty bool) {
	idx := ctrlIndex(ev)
	c.ctrlCells[idx] = ctrlCell{b1: ev.MIDI[1], b2: ev.MIDI[2]}
	if dirty {
		c.enqueueDirty(uint32(len(c.paramCells)) + uint32(idx))
	}
}

func (c *Carry) ctrlEvent(idx int) Event {
	ch := byte(idx / 258)
	r := idx % 258
	cell := c.ctrlCells[idx]
	var status, d1 byte
	switch {
	case r < 128:
		status, d1 = 0xB0|ch, byte(r)
	case r < 256:
		status, d1 = 0xA0|ch, byte(r-128)
	case r == 256:
		status, d1 = 0xE0|ch, cell.b1
	default:
		status, d1 = 0xD0|ch, cell.b1
	}
	ev := Event{Kind: EventMIDI, MIDI: [3]byte{status, d1, cell.b2}}
	if r == 256 || r == 257 {
		// b1 already placed in d1; ctrlSet stored MIDI[1] in b1.
		ev.MIDI[1] = cell.b1
	}
	return ev
}
