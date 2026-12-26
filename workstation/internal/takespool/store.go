// Package takespool is a private on-disk spool for in-progress recorded
// audio. It is the disk journal a browser/native capture writer appends to
// while recording: PCM is synced first, then a checksummed timing record
// commits it, so a crash always leaves a verified prefix that Recover can
// retain. A spool entry is retained across restarts for its project and
// owner and is removed only by an explicit Discard; nothing here expires
// unimported audio on its own. Paths are never taken from clients: entry IDs
// are generated here and every operation is confined to the store directory
// through an os.Root.
package takespool

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/takejournal"
)

// The two strict recording limits from Design §2, matching the existing
// browser-take import in cmd/cicada/studio_take_audio.go: at most 64 MiB of
// float32 PCM and at most sampleasset.MaxFrames (rules.MaxFrames) raw
// frames, silent gaps and lead included. Reaching a limit exactly is
// allowed; one frame or byte over is refused before anything is written.
const (
	MaxPCMBytes  = 64 << 20
	MaxRawFrames = 8 << 20

	// Spool-wide bounds (CW-R2): an owner may hold at most
	// MaxLiveEntriesPerOwner unsealed entries and MaxEntriesPerOwner
	// entries in total, the whole spool holds at most MaxSpoolPCMBytes
	// of committed PCM, and an entry stops at MaxBlocksPerEntry blocks.
	// Blocks may be as short as MinBlockFrames (1): real processors send
	// a short remainder when a lead is split into quanta and a short
	// final block at the end of a take, so there is no larger minimum.
	//
	// MaxBlocksPerEntry sizes for the longest allowed take recorded in
	// 128-frame quanta (MaxRawFrames/128 = 65536 blocks, the same bound
	// the 64 MiB PCM cap gives stereo) plus a 1024-block allowance for
	// the short blocks at lead splits, period changes and the end of
	// the take. The block cap keeps the timing log bounded; the publish
	// body is measured exactly at publish time.
	MaxLiveEntriesPerOwner = 4
	MaxEntriesPerOwner     = 16
	MaxSpoolPCMBytes       = int64(2) << 30
	// MaxOwnerPCMBytes bounds one owner's committed PCM well below the
	// shared spool cap, so one owner (32 full takes used to equal the
	// whole 2 GiB spool) cannot cut off another owner's take part-way.
	MaxOwnerPCMBytes  = int64(1) << 30
	MinBlockFrames    = 1
	MaxBlocksPerEntry = 66560
)

// Test-adjustable mirrors of the caps above; production code never changes
// them, tests in this package lower them to exercise the refusals.
var (
	maxSpoolPCMBytes  = MaxSpoolPCMBytes
	maxBlocksPerEntry = MaxBlocksPerEntry
	maxOwnerPCMBytes  = MaxOwnerPCMBytes
	maxEntryPCMBytes  = int64(MaxPCMBytes)
)

// SpoolWriterIdleBound is how long a capture writer slot may sit idle
// (no open, recover or append) before a spool-full refusal prunes it
// and releases its reservation, for every owner. It lives here so the
// handler's pruning and the spool-wide refusal text share one bound.
// Production code never changes it; tests lower it.
var SpoolWriterIdleBound = 10 * time.Minute

const (
	manifestName = "manifest.json"
	sealName     = "seal.json"
	pcmName      = "pcm.bin"
	timingName   = "timing.log"
)

const (
	maxManifestBytes = 1 << 20
	maxRecordBytes   = 1 << 20
	maxFieldBytes    = 512
	maxBlockFrames   = 2048
)

var (
	ErrNotFound          = errors.New("take spool entry not found")
	ErrForbidden         = errors.New("take spool entry belongs to another project or owner")
	ErrInvalid           = errors.New("invalid take spool request")
	ErrSealed            = errors.New("take spool entry is sealed")
	ErrNotSealed         = errors.New("take spool entry is not sealed")
	ErrDuplicateSequence = errors.New("sequence already committed with different content")
	ErrSequenceGap       = errors.New("sequence gap in take spool entry")
	ErrCorrupt           = errors.New("take spool entry data is corrupt")
	ErrLimitExceeded     = errors.New("take spool limit exceeded")
	ErrSpoolFull         = errors.New("take spool is full")
)

// LimitError names the strict limit an append or seal would cross. It
// matches ErrLimitExceeded with errors.Is.
type LimitError struct {
	Limit      string // "pcm" or "frames"
	LimitValue uint64
	Attempted  uint64
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("take spool %s limit exceeded: limit %d, attempted %d", e.Limit, e.LimitValue, e.Attempted)
}

func (e *LimitError) Is(target error) bool { return target == ErrLimitExceeded }

// Caller identifies the project and local owner an operation acts for. The
// manifest binds both, and every operation must match them.
type Caller struct {
	Project string
	Owner   string
}

// Spec is the binding recorded in a new entry's manifest. Project and Owner
// are identity strings, never filesystem paths. Revision and
// SourceRevision are the score revision pair the recording was made
// against; Track and Scene are its target.
type Spec struct {
	Project        string
	Owner          string
	Purpose        string
	Revision       string
	SourceRevision string
	Generation     string
	Track          string
	Scene          string
	Rate           int
	Channels       int
	Layout         capture.ChannelLayout
	// PublishBodyLimit, when > 0, is the maximum exact core import
	// body (see publishBodyLen) a recorded take may grow to; zero
	// means no publish budget (analysis entries, which never publish).
	// The workstation passes its core limit in here so this package
	// does not import workstation constants.
	PublishBodyLimit int64
}

// Manifest is the immutable binding of a spool entry to its project, owner,
// purpose, revision pair, target, rate and layout.
type Manifest struct {
	Version        int                   `json:"version"`
	ID             string                `json:"id"`
	Project        string                `json:"project"`
	Owner          string                `json:"owner"`
	Purpose        string                `json:"purpose"`
	Revision       string                `json:"revision"`
	SourceRevision string                `json:"sourceRevision,omitempty"`
	Generation     string                `json:"generation,omitempty"`
	Track          string                `json:"track"`
	Scene          string                `json:"scene,omitempty"`
	Rate           int                   `json:"rate"`
	Channels       int                   `json:"channels"`
	Layout         capture.ChannelLayout `json:"layout"`
	CreatedAt      time.Time             `json:"createdAt"`
	// PublishBodyLimit is the Spec budget persisted with the entry, so
	// the running budget survives a restart; omitted when zero.
	PublishBodyLimit int64 `json:"publishBodyLimit,omitempty"`
}

// Metadata is a manifest plus the committed-prefix state derived from its
// timing records. RawFrames includes silent gaps; PCMBytes excludes them.
type Metadata struct {
	Manifest
	State          string `json:"state"` // "open" or "sealed"
	Sealed         bool   `json:"sealed"`
	Blocks         int    `json:"blocks"`
	NextSequence   uint64 `json:"nextSequence"`
	RawFrames      uint64 `json:"rawFrames"`
	PCMBytes       int64  `json:"pcmBytes"`
	FinalGapFrames uint64 `json:"finalGapFrames,omitempty"`
	Incomplete     bool   `json:"incomplete"`
}

// Headroom reports what remains before the stricter of the limits stops
// the recording, at the entry's actual rate and channel count.
// RemainingSeconds is the minimum over the frame, PCM, block-count and
// spool-wide PCM allowances, so it never promises time the block cap or
// a full spool cannot deliver; RemainingBlocks and
// RemainingSpoolPCMBytes name those two allowances directly.
type Headroom struct {
	RemainingRawFrames     uint64 `json:"remainingRawFrames"`
	RemainingPCMBytes      int64  `json:"remainingPcmBytes"`
	RemainingBlocks        uint64 `json:"remainingBlocks"`
	RemainingSpoolPCMBytes int64  `json:"remainingSpoolPcmBytes"`
	// RemainingPublishBodyBytes is what remains of the entry's
	// publish-body budget (Manifest.PublishBodyLimit minus the exact
	// publish body of the committed prefix); -1 means the entry has
	// no publish budget.
	RemainingPublishBodyBytes int64   `json:"remainingPublishBodyBytes"`
	RemainingSeconds          float64 `json:"remainingSeconds"`
}

// publishBase64Len is the exact length of the base64 encoding of n bytes.
func publishBase64Len(n int64) int64 {
	if n <= 0 {
		return 0
	}
	return ((n + 2) / 3) * 4
}

// publishHeadLen is the length of the core import body's head (everything
// before the blocks JSON and the base64 PCM) with the raw-frame count at
// its widest (MaxRawFrames) and incomplete=false, so a budget computed
// from it is an upper bound on the body publish actually measures: the
// sealed raw frame count never exceeds MaxRawFrames and "false" is the
// longest boolean spelling. The template must match the workstation
// publish head field for field.
func publishHeadLen(m Manifest) int64 {
	captureID, _ := json.Marshal(m.ID)
	revision, _ := json.Marshal(m.Revision)
	sourceRevision, _ := json.Marshal(m.SourceRevision)
	track, _ := json.Marshal(m.Track)
	scene, _ := json.Marshal(m.Scene)
	head := fmt.Sprintf(`{"action":"import","revision":%s,"source_revision":%s,"track":%s,"scene":%s,"capture":{"captureId":%s,"id":%s,"sampleRate":%d,"channels":%d,"rawFrames":%d,"incomplete":%t,"blocks":%s,"pcm":"`,
		revision, sourceRevision, track, scene, captureID, captureID, m.Rate, m.Channels, MaxRawFrames, false, "")
	return int64(len(head))
}

// publishBodyLen is an upper bound on the exact core import body for a
// prefix of blocks with the given summed per-block JSON lengths and PCM
// bytes: head (without blocks) + blocks JSON (brackets and commas) +
// base64 PCM + the closing quote and braces.
func publishBodyLen(m Manifest, pcmBytes, blocksJSONSum int64, blocks int) int64 {
	blocksJSONLen := int64(2)
	if blocks > 0 {
		blocksJSONLen = blocksJSONSum + int64(blocks-1) + 2
	}
	return publishHeadLen(m) + blocksJSONLen + publishBase64Len(pcmBytes) + 3
}

// blockJSONLen marshals one publish Block exactly as the publish body
// does, returning its length.
func blockJSONLen(b Block) int64 {
	return int64(len(mustJSON(b)))
}

// SealOptions finishes a spool entry. FinalGapFrames is a trailing silent
// interval (for example a lost tail announced by the capture source); it
// counts against the frame limit exactly like a gap before a block.
// Incomplete marks a prefix sealed early, e.g. on a period change.
type SealOptions struct {
	FinalGapFrames uint64
	Incomplete     bool
}

// Block mirrors one committed timing record with its raw cursor and PCM
// byte location, matching studioBrowserBlock in
// cmd/cicada/studio_take_audio.go. Offset counts PCM bytes only and so
// excludes silent gaps; RawFrame includes them.
type Block struct {
	Timing   capture.Block `json:"timing"`
	RawFrame uint64        `json:"rawFrame"`
	Offset   int           `json:"offset"`
	Length   int           `json:"length"`
}

// Take mirrors studioBrowserTake field for field: the metadata a committed
// or sealed prefix hands to analysis and to the existing take import.
type Take struct {
	Rate       int     `json:"sampleRate"`
	Channels   int     `json:"channels"`
	PCM        []byte  `json:"pcm"`
	Blocks     []Block `json:"blocks"`
	RawFrames  uint64  `json:"rawFrames"`
	Incomplete bool    `json:"incomplete"`
}

// Store is a private spool directory. The zero value is not usable; call
// Open. A Store is safe for concurrent use.
type Store struct {
	dir  string
	root *os.Root

	mu      sync.Mutex
	entries map[string]*loadedState

	// summaries holds one small record per entry on disk (manifest plus
	// committed counts, no PCM and no timing records), and totalPCM is
	// the running committed-PCM total over every entry. Both are built
	// once at Open from manifest, seal and timing-log data without
	// hashing PCM, and updated by Create, Append, Seal, Discard and
	// Recover, so cap checks and List never rescan or rehash the spool.
	// Sealed entries live only here; entries holds unsealed entries only.
	summaries map[string]*entrySummary
	totalPCM  int64

	// reserved holds the IDs enjoying a full-take reservation in this
	// process: entries created since Open, and entries a handler
	// marked in use (Reserve) while it holds a writer slot for them.
	// Sealing or discarding releases the reservation, and entries that only exist on disk after a
	// restart (or whose writer ended) reserve nothing beyond their
	// committed bytes, so abandoned disk entries cannot lock every
	// owner out of recording.
	reserved map[string]bool

	// syncFile syncs a spool file; nil means (*os.File).Sync. Tests in this
	// package replace it to simulate disk-full without a real full disk.
	syncFile func(*os.File) error

	// writeAtFile writes at an offset; nil means (*os.File).WriteAt. Tests
	// replace it to simulate a partial write.
	writeAtFile func(*os.File, []byte, int64) (int, error)

	// syncDirHook syncs a spool directory by name; nil means a real sync.
	// Create fails when syncing the store directory itself fails.
	syncDirHook func(name string) error
}

// Open creates (if needed) the private spool directory at dir with mode
// 0700 and returns a Store over it. Entries survive restarts.
func Open(dir string) (*Store, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, root: root, entries: map[string]*loadedState{}, summaries: map[string]*entrySummary{}, reserved: map[string]bool{}}
	if err := s.scanSummaries(); err != nil {
		root.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the spool directory without discarding any recording.
// Call it after stopping all workers that use the store.
func (s *Store) Close() error {
	return s.root.Close()
}

// entrySummary is the small per-entry record the running spool totals and
// the sealed-entry metadata are served from, without loading or hashing
// the entry's PCM. rawFrames is the raw cursor for an open entry and the
// sealed raw frame count for a sealed one.
type entrySummary struct {
	manifest         Manifest
	blocks           int
	rawFrames        uint64
	pcmBytes         int64
	finalGapFrames   uint64
	incomplete       bool
	sealed           bool
	seal             *sealRecord
	lastBlockFrames  int
	blocksJSONLen    int64
	lastBlockJSONLen int64
}

func (sum *entrySummary) metadata() Metadata {
	md := Metadata{Manifest: sum.manifest, State: "open", Blocks: sum.blocks,
		NextSequence: uint64(sum.blocks), RawFrames: sum.rawFrames,
		PCMBytes: sum.pcmBytes, Incomplete: true}
	if sum.sealed && sum.seal != nil {
		md.State = "sealed"
		md.Sealed = true
		md.FinalGapFrames = sum.seal.FinalGapFrames
		md.RawFrames = sum.seal.RawFrames
		md.Incomplete = sum.seal.Incomplete
	}
	return md
}

func summaryFromLoaded(l *loadedState) *entrySummary {
	sum := &entrySummary{manifest: l.manifest, blocks: len(l.records), rawFrames: l.cursor,
		pcmBytes: l.pcmBytes, incomplete: true, blocksJSONLen: l.blocksJSONLen, lastBlockJSONLen: l.lastBlockJSONLen}
	if len(l.records) > 0 {
		sum.lastBlockFrames = l.records[len(l.records)-1].Timing.Frames
	}
	if l.sealValid && l.seal != nil {
		sum.sealed = true
		sum.seal = l.seal
		sum.blocks = l.seal.Blocks
		sum.rawFrames = l.seal.RawFrames
		sum.pcmBytes = l.seal.PCMBytes
		sum.finalGapFrames = l.seal.FinalGapFrames
		sum.incomplete = l.seal.Incomplete
	}
	return sum
}

// setSummaryLocked records sum, adjusting the running PCM total by the
// difference from any previous summary for the entry.
func (s *Store) setSummaryLocked(sum *entrySummary) {
	id := sum.manifest.ID
	if old := s.summaries[id]; old != nil {
		s.totalPCM += sum.pcmBytes - old.pcmBytes
	} else {
		s.totalPCM += sum.pcmBytes
	}
	s.summaries[id] = sum
}

func (s *Store) deleteSummaryLocked(id string) {
	if old := s.summaries[id]; old != nil {
		s.totalPCM -= old.pcmBytes
		delete(s.summaries, id)
	}
	delete(s.reserved, id)
}

func (s *Store) reserveLocked(id string) {
	if s.reserved == nil {
		s.reserved = map[string]bool{}
	}
	s.reserved[id] = true
}

// scanSummaries builds the summaries and the running total once at Open.
// It reads each entry's manifest, timing log (framed records and CRCs,
// never PCM, so no PCM hashing) and seal record. Entries that cannot be
// read are skipped, as before: they cannot be counted or listed.
func (s *Store) scanSummaries() error {
	des, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, de := range des {
		if !de.IsDir() || !validID(de.Name()) {
			continue
		}
		sum, err := s.loadSummaryLocked(de.Name())
		if err != nil {
			continue
		}
		s.setSummaryLocked(sum)
	}
	return nil
}

// loadSummaryLocked derives one entry's summary from its manifest, the
// framed timing records (CRC and shape/offset consistency, but no PCM
// hash) and a seal record matching those counts. It is the cheap Open-time
// counterpart of loadLocked.
func (s *Store) loadSummaryLocked(id string) (*entrySummary, error) {
	m, err := s.readManifestLocked(id)
	if err != nil {
		return nil, err
	}
	sum := &entrySummary{manifest: m, incomplete: true}
	logFile, err := s.root.Open(id + "/" + timingName)
	if err != nil {
		return nil, fmt.Errorf("%w: timing spool: %v", ErrCorrupt, err)
	}
	defer logFile.Close()
	r := bufio.NewReader(logFile)
	var cursor uint64
	torn := false
loop:
	for {
		var word [4]byte
		if _, err := io.ReadFull(r, word[:]); err != nil {
			if !errors.Is(err, io.EOF) {
				torn = true
			}
			break
		}
		n := binary.LittleEndian.Uint32(word[:])
		if n == 0 || n > maxRecordBytes {
			torn = true
			break
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(r, payload); err != nil {
			torn = true
			break
		}
		var crcWord [4]byte
		if _, err := io.ReadFull(r, crcWord[:]); err != nil {
			torn = true
			break
		}
		if crc32.ChecksumIEEE(payload) != binary.LittleEndian.Uint32(crcWord[:]) {
			torn = true
			break
		}
		var rec timingRecord
		if err := json.Unmarshal(payload, &rec); err != nil {
			torn = true
			break
		}
		if rec.Version != 1 || rec.Seq != uint64(sum.blocks) || shapeValid(rec.Timing, m) != nil {
			torn = true
			break
		}
		wantLen := rec.Timing.Frames * m.Channels * 4
		if rec.Length != wantLen || rec.Offset != sum.pcmBytes {
			torn = true
			break
		}
		gap := rec.Timing.GapFrames
		if gap > MaxRawFrames || cursor > MaxRawFrames-gap {
			torn = true
			break
		}
		raw := cursor + gap
		if uint64(rec.Timing.Frames) > MaxRawFrames-raw || rec.RawFrame != raw {
			torn = true
			break
		}
		if sum.pcmBytes+int64(wantLen) > MaxPCMBytes {
			torn = true
			break
		}
		cursor = raw + uint64(rec.Timing.Frames)
		sum.pcmBytes += int64(wantLen)
		sum.blocks++
		sum.lastBlockFrames = rec.Timing.Frames
		sum.lastBlockJSONLen = blockJSONLen(Block{Timing: rec.Timing, RawFrame: rec.RawFrame, Offset: int(rec.Offset), Length: rec.Length})
		sum.blocksJSONLen += sum.lastBlockJSONLen
		continue loop
	}
	sum.rawFrames = cursor
	if seal, err := s.readSealLocked(id); err == nil && !torn && sealMatchesCounts(m, sum.blocks, cursor, sum.pcmBytes, seal) {
		sum.sealed = true
		sum.seal = seal
		sum.rawFrames = seal.RawFrames
		sum.finalGapFrames = seal.FinalGapFrames
		sum.incomplete = seal.Incomplete
	}
	return sum, nil
}

// sealMatchesCounts is sealMatchesLocked without the digest: the counts a
// seal must match the prefix it seals, checkable without hashing.
func sealMatchesCounts(m Manifest, blocks int, cursor uint64, pcmBytes int64, seal *sealRecord) bool {
	if seal.Version != 1 || seal.ID != m.ID {
		return false
	}
	if seal.Blocks != blocks || seal.PCMBytes != pcmBytes {
		return false
	}
	if seal.FinalGapFrames > MaxRawFrames || cursor > MaxRawFrames-seal.FinalGapFrames {
		return false
	}
	if seal.RawFrames != cursor+seal.FinalGapFrames {
		return false
	}
	if seal.FinalGapFrames > 0 && !seal.Incomplete {
		return false
	}
	return true
}

func (s *Store) sync(f *os.File) error {
	if s.syncFile != nil {
		return s.syncFile(f)
	}
	return f.Sync()
}

func (s *Store) syncDirLocked(name string) {
	_ = s.syncDirLockedErr(name) // best effort: file syncs carry the commit contract
}

func (s *Store) syncDirLockedErr(name string) error {
	if s.syncDirHook != nil {
		return s.syncDirHook(name)
	}
	f, err := s.root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	// Use the same directory durability policy as native recording.
	// File and timing log syncs above remain mandatory on every platform.
	return takejournal.SyncRecordingDirectory(f)
}

func (s *Store) writeAt(f *os.File, b []byte, off int64) (int, error) {
	if s.writeAtFile != nil {
		return s.writeAtFile(f, b, off)
	}
	return f.WriteAt(b, off)
}

// spoolTotalsLocked returns the running committed-PCM total and one
// owner's live entry IDs and total entry count, from the summaries built
// at Open and updated by every mutation. It does no I/O.
func (s *Store) spoolTotalsLocked(owner string) (totalPCM int64, ownerPCM int64, liveIDs []string, ownerEntries int) {
	for id, sum := range s.summaries {
		if sum.manifest.Owner != owner {
			continue
		}
		ownerEntries++
		ownerPCM += sum.pcmBytes
		if !sum.sealed {
			liveIDs = append(liveIDs, id)
		}
	}
	sort.Strings(liveIDs)
	return s.totalPCM, ownerPCM, liveIDs, ownerEntries
}

// ownerPCMLocked returns one owner's committed PCM over all its entries.
func (s *Store) ownerPCMLocked(owner string) int64 {
	var total int64
	for _, sum := range s.summaries {
		if sum.manifest.Owner == owner {
			total += sum.pcmBytes
		}
	}
	return total
}

// reservedLiveLocked sums the unused allowance (maxEntryPCMBytes minus
// committed PCM) of every entry in use in this process (reserved)
// except excludeID, spool-wide and for one owner. Create counts that
// sum as already spoken for, so two takes opened at once cannot both
// be promised the same spool bytes and one be cut off part-way;
// sealing or discarding an entry releases its reservation, and an
// entry that only exists on disk reserves nothing beyond its committed
// bytes.
func (s *Store) reservedLiveLocked(owner, excludeID string) (spoolReserved, ownerReserved int64) {
	for id, sum := range s.summaries {
		if sum.sealed || id == excludeID || !s.reserved[id] {
			continue
		}
		unused := maxEntryPCMBytes - sum.pcmBytes
		if unused < 0 {
			unused = 0
		}
		spoolReserved += unused
		if sum.manifest.Owner == owner {
			ownerReserved += unused
		}
	}
	return spoolReserved, ownerReserved
}

// reservedIDsLocked lists, sorted, the entries holding a reservation
// the checkFullTakeLocked refusals name: spool-wide when owner is "",
// otherwise only that owner's entries.
func (s *Store) reservedIDsLocked(owner string) []string {
	var ids []string
	for id, sum := range s.summaries {
		if sum.sealed || !s.reserved[id] {
			continue
		}
		if owner != "" && sum.manifest.Owner != owner {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func joinIDs(ids []string) string {
	if len(ids) == 0 {
		return "none"
	}
	return strings.Join(ids, ", ")
}

// checkFullTakeLocked refuses (ErrSpoolFull, naming the entries that
// hold the reservation) when a full take for excludeID (selfPCM bytes
// already committed and counted in the running totals, 0 for a new
// entry) could not fit under the per-owner or spool-wide PCM caps.
// It is the one fit check Create and Reserve share, so no path can
// promise bytes another in-use take already holds.
func (s *Store) checkFullTakeLocked(owner, purpose, excludeID string, selfPCM int64) error {
	spoolReserved, ownerReserved := s.reservedLiveLocked(owner, excludeID)
	unused := maxEntryPCMBytes - selfPCM
	if unused < 0 {
		unused = 0
	}
	if ownerPCM := s.ownerPCMLocked(owner); ownerPCM+ownerReserved+unused > maxOwnerPCMBytes {
		return fmt.Errorf("%w: owner %q already holds %d PCM bytes counting reserved allowances of entries in use (%s) (per-owner limit %d, a full take needs %d more); %s before opening another",
			ErrSpoolFull, owner, ownerPCM+ownerReserved, joinIDs(s.reservedIDsLocked(owner)), maxOwnerPCMBytes, maxEntryPCMBytes, discardHint(purpose))
	}
	if s.totalPCM+spoolReserved+unused > maxSpoolPCMBytes {
		return fmt.Errorf("%w: spool already holds %d PCM bytes counting reserved allowances of entries in use (%s) (limit %d, a full take needs %d more); %s before opening another",
			ErrSpoolFull, s.totalPCM+spoolReserved, joinIDs(s.reservedIDsLocked("")), maxSpoolPCMBytes, maxEntryPCMBytes, spoolWideHint(purpose))
	}
	return nil
}

// idleBoundText renders SpoolWriterIdleBound for refusal messages.
func idleBoundText() string {
	if b := SpoolWriterIdleBound; b%time.Minute == 0 {
		return fmt.Sprintf("%d minutes", b/time.Minute)
	}
	return SpoolWriterIdleBound.String()
}

// spoolWideHint names the remedy for a spool-wide refusal: the caller
// cannot publish or discard other owners' entries, so besides its own
// entries it names the idle expiry that frees their reservations.
func spoolWideHint(purpose string) string {
	return fmt.Sprintf("%s of your own entries, or wait for reservations held by idle takes of other owners to expire after %s", discardHint(purpose), idleBoundText())
}

// discardHint names the remedy for a spool-full refusal: publication
// entries can be published or discarded, analysis entries (which never
// publish) only discarded.
func discardHint(purpose string) string {
	if purpose == "voice-take" || purpose == "publish" {
		return "publish or discard one"
	}
	return "discard one"
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func layoutFor(channels int) capture.ChannelLayout {
	if channels == 2 {
		return capture.LayoutStereo
	}
	return capture.LayoutMono
}

func checkField(name, v string, required bool) error {
	if required && v == "" {
		return fmt.Errorf("%w: %s is required", ErrInvalid, name)
	}
	if len(v) > maxFieldBytes {
		return fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalid, name, maxFieldBytes)
	}
	return nil
}

func (m Manifest) checkCaller(c Caller) error {
	if c.Project == "" || c.Owner == "" {
		return fmt.Errorf("%w: caller project and owner are required", ErrInvalid)
	}
	if c.Project != m.Project || c.Owner != m.Owner {
		return fmt.Errorf("%w: entry is bound to project %q owner %q", ErrForbidden, m.Project, m.Owner)
	}
	return nil
}

func (m Manifest) valid() error {
	if !validID(m.ID) || m.Version != 1 {
		return fmt.Errorf("%w: manifest identity", ErrCorrupt)
	}
	if m.Project == "" || m.Owner == "" || m.Purpose == "" || m.Track == "" {
		return fmt.Errorf("%w: manifest binding is incomplete", ErrCorrupt)
	}
	if m.Generation != "" && !ValidGeneration(m.Generation) {
		return fmt.Errorf("%w: manifest generation", ErrCorrupt)
	}
	if m.Rate < 8000 || m.Rate > 192000 || m.Channels < 1 || m.Channels > 2 ||
		m.Layout != layoutFor(m.Channels) {
		return fmt.Errorf("%w: manifest rate or layout", ErrCorrupt)
	}
	return nil
}

// ValidGeneration reports whether generation is an unsigned decimal
// string in canonical form ("0", "1", ...): the form the capture's
// generation precondition travels in. Empty is not valid here; callers
// normalize a missing generation to "0" at capture time.
func ValidGeneration(generation string) bool {
	if generation == "" {
		return false
	}
	if len(generation) > 1 && generation[0] == '0' {
		return false
	}
	for i := 0; i < len(generation); i++ {
		if generation[i] < '0' || generation[i] > '9' {
			return false
		}
	}
	return true
}

// Create reserves a new spool entry: a random ID bound by manifest to the
// spec's project, owner, purpose, revision pair, target, rate and layout.
// A sparse file of MaxPCMBytes is created up front (no disk blocks are
// reserved; recovery truncates it to the committed prefix), and the empty
// PCM, timing log, manifest and the store directory itself are each synced
// before Create returns, so acknowledged appends cannot lose the entry
// name to a power loss. Create refuses by name (ErrSpoolFull) when the
// owner already holds MaxLiveEntriesPerOwner live entries, when a full
// take could not fit under the per-owner or spool-wide PCM caps, so a
// take is refused before it starts instead of cut off part-way.
func (s *Store) Create(spec Spec) (Manifest, error) {
	for _, f := range []struct{ name, v string }{
		{"project", spec.Project}, {"owner", spec.Owner}, {"purpose", spec.Purpose},
		{"track", spec.Track}, {"scene", spec.Scene},
		{"revision", spec.Revision}, {"sourceRevision", spec.SourceRevision}, {"generation", spec.Generation},
	} {
		if err := checkField(f.name, f.v, f.name == "project" || f.name == "owner" || f.name == "purpose" || f.name == "track"); err != nil {
			return Manifest{}, err
		}
	}
	if spec.Rate < 8000 || spec.Rate > 192000 {
		return Manifest{}, fmt.Errorf("%w: rate %d outside 8000..192000", ErrInvalid, spec.Rate)
	}
	if spec.Channels < 1 || spec.Channels > 2 {
		return Manifest{}, fmt.Errorf("%w: channels %d outside 1..2", ErrInvalid, spec.Channels)
	}
	if spec.PublishBodyLimit < 0 {
		return Manifest{}, fmt.Errorf("%w: publish body limit %d is negative", ErrInvalid, spec.PublishBodyLimit)
	}
	layout := layoutFor(spec.Channels)
	if spec.Layout != capture.LayoutUnknown && spec.Layout != layout {
		return Manifest{}, fmt.Errorf("%w: layout %d does not match %d channels", ErrInvalid, spec.Layout, spec.Channels)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, _, live, owned := s.spoolTotalsLocked(spec.Owner); len(live) >= MaxLiveEntriesPerOwner {
		return Manifest{}, fmt.Errorf("%w: owner %q already has %d live spool entries (%s); %s before opening another",
			ErrSpoolFull, spec.Owner, len(live), strings.Join(live, ", "), discardHint(spec.Purpose))
	} else if owned >= MaxEntriesPerOwner {
		return Manifest{}, fmt.Errorf("%w: owner %q already has %d spool entries (limit %d); %s before opening another",
			ErrSpoolFull, spec.Owner, owned, MaxEntriesPerOwner, discardHint(spec.Purpose))
	}
	if err := s.checkFullTakeLocked(spec.Owner, spec.Purpose, "", 0); err != nil {
		return Manifest{}, err
	}

	id, err := newID()
	if err != nil {
		return Manifest{}, err
	}
	m := Manifest{
		Version: 1, ID: id, Project: spec.Project, Owner: spec.Owner,
		Purpose: spec.Purpose, Revision: spec.Revision, SourceRevision: spec.SourceRevision, Generation: spec.Generation,
		Track: spec.Track, Scene: spec.Scene, Rate: spec.Rate, Channels: spec.Channels,
		Layout: layout, CreatedAt: time.Now().UTC(), PublishBodyLimit: spec.PublishBodyLimit,
	}
	created := false
	cleanup := func(err error) (Manifest, error) {
		if created {
			_ = s.root.RemoveAll(id)
			s.syncDirLocked(".")
		}
		return Manifest{}, err
	}
	if err := s.root.Mkdir(id, 0700); err != nil {
		return cleanup(fmt.Errorf("create spool entry: %w", err))
	}
	created = true

	pcm, err := s.root.OpenFile(id+"/"+pcmName, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return cleanup(fmt.Errorf("create PCM spool: %w", err))
	}
	err = pcm.Truncate(MaxPCMBytes)
	if err == nil {
		err = s.sync(pcm)
	}
	pcm.Close()
	if err != nil {
		return cleanup(fmt.Errorf("reserve PCM spool: %w", err))
	}

	timing, err := s.root.OpenFile(id+"/"+timingName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return cleanup(fmt.Errorf("create timing spool: %w", err))
	}
	err = s.sync(timing)
	timing.Close()
	if err != nil {
		return cleanup(fmt.Errorf("sync timing spool: %w", err))
	}

	if err := s.writeSmallLocked(id+"/"+manifestName, mustJSON(m)); err != nil {
		return cleanup(fmt.Errorf("write manifest: %w", err))
	}
	s.syncDirLocked(id)
	if err := s.syncDirLockedErr("."); err != nil {
		return cleanup(fmt.Errorf("sync store directory: %w", err))
	}
	s.entries[id] = &loadedState{manifest: m}
	s.setSummaryLocked(&entrySummary{manifest: m, incomplete: true})
	// Created in this process: hold a full-take reservation until the
	// entry is sealed or discarded (or the process restarts, after
	// which the disk-only entry reserves nothing).
	s.reserveLocked(id)
	return m, nil
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// writeSmallLocked writes data to a spool file atomically: temp file, sync,
// rename over the target, sync the directory.
func (s *Store) writeSmallLocked(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := s.root.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := s.sync(f); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := s.root.Rename(tmp, path); err != nil {
		return err
	}
	dir := "."
	if i := strings.LastIndex(path, "/"); i >= 0 {
		dir = path[:i]
	}
	s.syncDirLocked(dir)
	return nil
}

type timingRecord struct {
	Version  int           `json:"version"`
	Seq      uint64        `json:"seq"`
	Timing   capture.Block `json:"timing"`
	RawFrame uint64        `json:"rawFrame"`
	Offset   int64         `json:"offset"`
	Length   int           `json:"length"`
	PCMHash  string        `json:"pcmHash"`
}

type sealRecord struct {
	Version        int    `json:"version"`
	ID             string `json:"id"`
	FinalGapFrames uint64 `json:"finalGapFrames"`
	RawFrames      uint64 `json:"rawFrames"`
	PCMBytes       int64  `json:"pcmBytes"`
	Blocks         int    `json:"blocks"`
	Incomplete     bool   `json:"incomplete"`
	Digest         string `json:"digest"`
}

func encodeRecord(rec timingRecord) []byte {
	payload := mustJSON(rec)
	out := make([]byte, 0, len(payload)+8)
	var word [4]byte
	binary.LittleEndian.PutUint32(word[:], uint32(len(payload)))
	out = append(out, word[:]...)
	out = append(out, payload...)
	binary.LittleEndian.PutUint32(word[:], crc32.ChecksumIEEE(payload))
	out = append(out, word[:]...)
	return out
}

func pcmHash(pcm []byte) string {
	sum := sha256.Sum256(pcm)
	return hex.EncodeToString(sum[:])
}

func finitePCM(pcm []byte) bool {
	for i := 0; i+4 <= len(pcm); i += 4 {
		v := math.Float32frombits(binary.LittleEndian.Uint32(pcm[i:]))
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return false
		}
	}
	return true
}

func shapeValid(b capture.Block, m Manifest) error {
	if b.Frames < 1 || b.Frames > maxBlockFrames {
		return fmt.Errorf("%w: block frames %d outside 1..%d", ErrInvalid, b.Frames, maxBlockFrames)
	}
	if b.Period != 0 && (b.Period < b.Frames || b.Period > maxBlockFrames) {
		return fmt.Errorf("%w: block period %d does not bound frames %d", ErrInvalid, b.Period, b.Frames)
	}
	if b.SampleRate != m.Rate {
		return fmt.Errorf("%w: block rate %d does not match manifest rate %d", ErrInvalid, b.SampleRate, m.Rate)
	}
	if b.Layout != m.Layout {
		return fmt.Errorf("%w: block layout %d does not match manifest layout %d", ErrInvalid, b.Layout, m.Layout)
	}
	return nil
}

type loadedState struct {
	manifest   Manifest
	records    []timingRecord
	cursor     uint64 // raw frames at the end of the last record (gaps included)
	pcmBytes   int64
	timingEnd  int64
	timingSize int64
	pcmSize    int64
	torn       bool
	seal       *sealRecord
	sealValid  bool
	pcm        []byte // only populated for readers, never retained in the cache
	// blocksJSONLen sums len(json.Marshal(Block)) over records, the
	// running publish-body budget's per-block term.
	blocksJSONLen    int64
	lastBlockJSONLen int64
}

func (l *loadedState) metadata() Metadata {
	md := Metadata{Manifest: l.manifest, Blocks: len(l.records), NextSequence: uint64(len(l.records)),
		RawFrames: l.cursor, PCMBytes: l.pcmBytes, Incomplete: true}
	if l.sealValid && l.seal != nil {
		md.State = "sealed"
		md.Sealed = true
		md.FinalGapFrames = l.seal.FinalGapFrames
		md.RawFrames = l.seal.RawFrames
		md.Incomplete = l.seal.Incomplete
	} else {
		md.State = "open"
	}
	return md
}

func (l *loadedState) take() Take {
	blocks := make([]Block, len(l.records))
	for i, rec := range l.records {
		blocks[i] = Block{Timing: rec.Timing, RawFrame: rec.RawFrame, Offset: int(rec.Offset), Length: rec.Length}
	}
	return Take{
		Rate: l.manifest.Rate, Channels: l.manifest.Channels,
		PCM: bytes.Clone(l.pcm), Blocks: blocks,
		RawFrames: l.metadata().RawFrames, Incomplete: l.metadata().Incomplete,
	}
}

func (s *Store) readManifestLocked(id string) (Manifest, error) {
	f, err := s.root.Open(id + "/" + manifestName)
	if errors.Is(err, os.ErrNotExist) {
		return Manifest{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if err != nil {
		return Manifest{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxManifestBytes+1))
	if err != nil {
		return Manifest{}, err
	}
	if len(data) > maxManifestBytes {
		return Manifest{}, fmt.Errorf("%w: manifest too large", ErrCorrupt)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("%w: manifest: %v", ErrCorrupt, err)
	}
	if m.ID != id {
		return Manifest{}, fmt.Errorf("%w: manifest ID does not match its entry", ErrCorrupt)
	}
	if err := m.valid(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// loadLocked re-reads an entry from disk and verifies exactly the committed
// prefix: framed timing records in sequence order, each checksummed, its
// raw cursor (gaps included) and PCM offset (gaps excluded) consistent with
// the records before it, and its PCM bytes hash-matching. Reading stops at
// the first torn or inconsistent record; everything from there on is not
// committed. With collect, the verified PCM bytes are returned in memory.
func (s *Store) loadLocked(id string, collect bool) (*loadedState, error) {
	m, err := s.readManifestLocked(id)
	if err != nil {
		return nil, err
	}
	l := &loadedState{manifest: m}

	log, err := s.root.Open(id + "/" + timingName)
	if err != nil {
		return nil, fmt.Errorf("%w: timing spool: %v", ErrCorrupt, err)
	}
	defer log.Close()
	if info, err := log.Stat(); err == nil {
		l.timingSize = info.Size()
	}
	pcmFile, err := s.root.Open(id + "/" + pcmName)
	if err != nil {
		return nil, fmt.Errorf("%w: PCM spool: %v", ErrCorrupt, err)
	}
	defer pcmFile.Close()
	if info, err := pcmFile.Stat(); err == nil {
		l.pcmSize = info.Size()
	}
	if collect {
		l.pcm = make([]byte, 0, 1<<20)
	}

	r := bufio.NewReader(log)
	var off int64
	for {
		var word [4]byte
		_, err := io.ReadFull(r, word[:])
		if errors.Is(err, io.EOF) {
			break // clean end at a record boundary
		}
		if err != nil {
			l.torn = true
			break
		}
		n := binary.LittleEndian.Uint32(word[:])
		if n == 0 || n > maxRecordBytes {
			l.torn = true
			break
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(r, payload); err != nil {
			l.torn = true
			break
		}
		var crcWord [4]byte
		if _, err := io.ReadFull(r, crcWord[:]); err != nil {
			l.torn = true
			break
		}
		if crc32.ChecksumIEEE(payload) != binary.LittleEndian.Uint32(crcWord[:]) {
			l.torn = true
			break
		}
		var rec timingRecord
		if err := json.Unmarshal(payload, &rec); err != nil {
			l.torn = true
			break
		}
		if !l.verifyRecord(rec, pcmFile, collect) {
			l.torn = true
			break
		}
		l.records = append(l.records, rec)
		l.cursor = rec.RawFrame + uint64(rec.Timing.Frames)
		l.pcmBytes += int64(rec.Length)
		l.lastBlockJSONLen = blockJSONLen(Block{Timing: rec.Timing, RawFrame: rec.RawFrame, Offset: int(rec.Offset), Length: rec.Length})
		l.blocksJSONLen += l.lastBlockJSONLen
		off += int64(4 + n + 4)
		l.timingEnd = off
	}
	if l.torn && collect {
		l.pcm = l.pcm[:l.pcmBytes] // only the verified prefix
	}

	// A seal is honored only when it matches the verified prefix exactly.
	if seal, err := s.readSealLocked(id); err == nil {
		l.seal = seal
		l.sealValid = !l.torn && s.sealMatchesLocked(l, seal)
	}
	// A missing or unreadable seal simply leaves the entry open; Recover
	// removes an invalid seal file. The committed prefix stays readable.
	return l, nil
}

func (l *loadedState) verifyRecord(rec timingRecord, pcmFile *os.File, collect bool) bool {
	m := l.manifest
	if rec.Version != 1 || rec.Seq != uint64(len(l.records)) {
		return false
	}
	if err := shapeValid(rec.Timing, m); err != nil {
		return false
	}
	wantLen := rec.Timing.Frames * m.Channels * 4
	if rec.Length != wantLen || rec.Offset != l.pcmBytes {
		return false
	}
	gap := rec.Timing.GapFrames
	if gap > MaxRawFrames || l.cursor > MaxRawFrames-gap {
		return false
	}
	raw := l.cursor + gap
	if uint64(rec.Timing.Frames) > MaxRawFrames-raw {
		return false
	}
	if rec.RawFrame != raw {
		return false
	}
	if l.pcmBytes+int64(wantLen) > MaxPCMBytes {
		return false
	}
	chunk := make([]byte, wantLen)
	if _, err := pcmFile.ReadAt(chunk, rec.Offset); err != nil {
		return false
	}
	if pcmHash(chunk) != rec.PCMHash {
		return false
	}
	if collect {
		l.pcm = append(l.pcm, chunk...)
	}
	return true
}

func (s *Store) readSealLocked(id string) (*sealRecord, error) {
	f, err := s.root.Open(id + "/" + sealName)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxManifestBytes {
		return nil, fmt.Errorf("%w: seal too large", ErrCorrupt)
	}
	var seal sealRecord
	if err := json.Unmarshal(data, &seal); err != nil {
		return nil, fmt.Errorf("%w: seal: %v", ErrCorrupt, err)
	}
	return &seal, nil
}

// digestLocked hashes the committed timing bytes followed by the committed
// PCM bytes. It binds a seal to the exact prefix it seals.
func (s *Store) digestLocked(id string, timingEnd, pcmBytes int64) (string, error) {
	h := sha256.New()
	log, err := s.root.Open(id + "/" + timingName)
	if err != nil {
		return "", err
	}
	defer log.Close()
	if _, err := io.CopyN(h, log, timingEnd); err != nil {
		return "", err
	}
	pcmFile, err := s.root.Open(id + "/" + pcmName)
	if err != nil {
		return "", err
	}
	defer pcmFile.Close()
	if _, err := io.CopyN(h, pcmFile, pcmBytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *Store) sealMatchesLocked(l *loadedState, seal *sealRecord) bool {
	if seal.Version != 1 || seal.ID != l.manifest.ID {
		return false
	}
	if seal.Blocks != len(l.records) || seal.PCMBytes != l.pcmBytes {
		return false
	}
	if seal.RawFrames != l.cursor+seal.FinalGapFrames {
		return false
	}
	if seal.FinalGapFrames > MaxRawFrames || l.cursor > MaxRawFrames-seal.FinalGapFrames {
		return false
	}
	// Incomplete is recorded explicitly at seal time. A seal claiming
	// complete while also recording a final gap is inconsistent.
	if seal.FinalGapFrames > 0 && !seal.Incomplete {
		return false
	}
	digest, err := s.digestLocked(l.manifest.ID, l.timingEnd, l.pcmBytes)
	return err == nil && digest == seal.Digest
}

// sessionLocked returns the cached entry state, loading it from disk on
// first use, after verifying the caller against its manifest. The load
// also refreshes the entry summary (and therefore the running total);
// a sealed entry is summarized but never kept in the loaded cache.
func (s *Store) sessionLocked(c Caller, id string) (*loadedState, error) {
	if !validID(id) {
		return nil, fmt.Errorf("%w: malformed spool ID %q", ErrInvalid, id)
	}
	l := s.entries[id]
	if l == nil {
		var err error
		l, err = s.loadLocked(id, false)
		if err != nil {
			return nil, err
		}
		s.setSummaryLocked(summaryFromLoaded(l))
		if l.sealValid {
			delete(s.entries, id)
		} else {
			s.entries[id] = l
		}
	}
	if err := l.manifest.checkCaller(c); err != nil {
		return nil, err
	}
	return l, nil
}

// Append commits one capture block at seq, the next expected sequence. A
// retry of an already-committed sequence with identical timing and PCM is
// accepted idempotently; the same sequence with different content, or a
// skipped sequence, is refused by name.
//
// Both strict limits are checked before anything is written, counting the
// block's silent gap in raw frames and its PCM bytes separately. Only then
// is the PCM written and synced, followed by its checksummed timing
// record, whose sync is the commit point. A failure at either sync rolls
// both files back to the previous committed prefix.
func (s *Store) Append(c Caller, id string, seq uint64, timing capture.Block, pcm []byte) (Metadata, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validID(id) {
		return Metadata{}, fmt.Errorf("%w: malformed spool ID %q", ErrInvalid, id)
	}
	// A sealed entry is answered from its summary, as Seal, Metadata
	// and Headroom already do: no reload or rehash under s.mu.
	if sum := s.summaries[id]; sum != nil && sum.sealed {
		if err := sum.manifest.checkCaller(c); err != nil {
			return Metadata{}, err
		}
		return Metadata{}, fmt.Errorf("%w: entry %s", ErrSealed, id)
	}
	l, err := s.sessionLocked(c, id)
	if err != nil {
		return Metadata{}, err
	}
	m := l.manifest
	if err := shapeValid(timing, m); err != nil {
		return Metadata{}, err
	}
	wantLen := timing.Frames * m.Channels * 4
	if len(pcm) != wantLen {
		return Metadata{}, fmt.Errorf("%w: PCM length %d does not match %d frames x %d channels x 4 bytes", ErrInvalid, len(pcm), timing.Frames, m.Channels)
	}
	if !finitePCM(pcm) {
		return Metadata{}, fmt.Errorf("%w: PCM contains non-finite samples", ErrInvalid)
	}
	hash := pcmHash(pcm)

	if seq < uint64(len(l.records)) {
		rec := l.records[seq]
		if rec.Timing == timing && rec.PCMHash == hash && rec.Length == len(pcm) {
			return l.metadata(), nil // idempotent identical retry
		}
		return Metadata{}, fmt.Errorf("%w: sequence %d already committed with different timing or PCM", ErrDuplicateSequence, seq)
	}
	if seq > uint64(len(l.records)) {
		return Metadata{}, fmt.Errorf("%w: got sequence %d, expected %d", ErrSequenceGap, seq, len(l.records))
	}
	if l.torn {
		return Metadata{}, fmt.Errorf("%w: entry %s has a torn tail; recover it first", ErrCorrupt, id)
	}
	if l.sealValid {
		return Metadata{}, fmt.Errorf("%w: entry %s", ErrSealed, id)
	}

	// Limit checks precede every write, final-gap style gaps included.
	if len(l.records) >= maxBlocksPerEntry {
		return Metadata{}, &LimitError{Limit: "blocks", LimitValue: uint64(maxBlocksPerEntry), Attempted: uint64(len(l.records)) + 1}
	}
	if total := s.totalPCM; total+int64(len(pcm)) > maxSpoolPCMBytes {
		return Metadata{}, &LimitError{Limit: "spool-pcm", LimitValue: uint64(maxSpoolPCMBytes), Attempted: uint64(total) + uint64(len(pcm))}
	}
	if ownerPCM := s.ownerPCMLocked(m.Owner); ownerPCM+int64(len(pcm)) > maxOwnerPCMBytes {
		return Metadata{}, &LimitError{Limit: "owner-pcm", LimitValue: uint64(maxOwnerPCMBytes), Attempted: uint64(ownerPCM) + uint64(len(pcm))}
	}
	if uint64(len(pcm)) > uint64(MaxPCMBytes)-uint64(l.pcmBytes) {
		return Metadata{}, &LimitError{Limit: "pcm", LimitValue: MaxPCMBytes, Attempted: saturatingAdd(uint64(l.pcmBytes), uint64(len(pcm)))}
	}
	frameAttempt := saturatingAdd(saturatingAdd(l.cursor, timing.GapFrames), uint64(timing.Frames))
	if frameAttempt > MaxRawFrames {
		return Metadata{}, &LimitError{Limit: "frames", LimitValue: MaxRawFrames, Attempted: frameAttempt}
	}

	rawFrame := l.cursor + timing.GapFrames
	rec := timingRecord{
		Version: 1, Seq: seq, Timing: timing, RawFrame: rawFrame,
		Offset: l.pcmBytes, Length: len(pcm), PCMHash: hash,
	}
	candBlockJSON := blockJSONLen(Block{Timing: timing, RawFrame: rawFrame, Offset: int(l.pcmBytes), Length: len(pcm)})
	if m.PublishBodyLimit > 0 {
		candBody := publishBodyLen(m, l.pcmBytes+int64(len(pcm)), l.blocksJSONLen+candBlockJSON, len(l.records)+1)
		if candBody > m.PublishBodyLimit {
			return Metadata{}, &LimitError{Limit: "publish-body", LimitValue: uint64(m.PublishBodyLimit), Attempted: uint64(candBody)}
		}
	}

	pcmFile, err := s.root.OpenFile(id+"/"+pcmName, os.O_RDWR, 0600)
	if err != nil {
		return Metadata{}, fmt.Errorf("open PCM spool: %w", err)
	}
	if _, err := s.writeAt(pcmFile, pcm, l.pcmBytes); err != nil {
		pcmFile.Close()
		return Metadata{}, fmt.Errorf("write PCM spool: %w", err)
	}
	if err := s.sync(pcmFile); err != nil {
		_ = pcmFile.Truncate(l.pcmBytes)
		pcmFile.Close()
		return Metadata{}, fmt.Errorf("sync PCM spool: %w", err)
	}
	pcmFile.Close()

	encoded := encodeRecord(rec)
	logFile, err := s.root.OpenFile(id+"/"+timingName, os.O_RDWR, 0600)
	if err != nil {
		return Metadata{}, fmt.Errorf("open timing spool: %w", err)
	}
	if _, err := s.writeAt(logFile, encoded, l.timingEnd); err != nil {
		// A partial WriteAt may have left bytes past the committed
		// prefix on disk. Truncate them back; if the rollback also
		// fails, mark the entry torn so Seal and Append refuse until
		// Recover, instead of sealing over a torn tail.
		if terr := logFile.Truncate(l.timingEnd); terr != nil {
			l.torn = true
		}
		logFile.Close()
		return Metadata{}, fmt.Errorf("write timing spool: %w", err)
	}
	if err := s.sync(logFile); err != nil {
		if terr := logFile.Truncate(l.timingEnd); terr != nil {
			l.torn = true
		}
		logFile.Close()
		if pcmFile, rerr := s.root.OpenFile(id+"/"+pcmName, os.O_RDWR, 0600); rerr == nil {
			_ = pcmFile.Truncate(l.pcmBytes)
			pcmFile.Close()
		}
		return Metadata{}, fmt.Errorf("sync timing spool: %w", err)
	}
	logFile.Close()

	l.records = append(l.records, rec)
	l.cursor = rawFrame + uint64(timing.Frames)
	l.pcmBytes += int64(len(pcm))
	l.lastBlockJSONLen = candBlockJSON
	l.blocksJSONLen += candBlockJSON
	l.timingEnd += int64(len(encoded))
	l.timingSize = l.timingEnd
	l.pcmSize = MaxPCMBytes
	s.setSummaryLocked(summaryFromLoaded(l))
	return l.metadata(), nil
}

func saturatingAdd(a, b uint64) uint64 {
	if a > math.MaxUint64-b {
		return math.MaxUint64
	}
	return a + b
}

// Seal finishes an entry durably: the final gap is limit-checked, then a
// seal binding the exact committed prefix (block count, PCM bytes, raw
// frames and a digest of timing+PCM) is synced and renamed into place.
// Sealing an already-sealed entry with identical options is idempotent; a
// different seal is refused.
func (s *Store) Seal(c Caller, id string, opts SealOptions) (Metadata, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validID(id) {
		return Metadata{}, fmt.Errorf("%w: malformed spool ID %q", ErrInvalid, id)
	}
	// A sealed entry is served from its summary: an identical re-seal is
	// idempotent and any other seal is refused, without reloading it.
	if sum := s.summaries[id]; sum != nil && sum.sealed && sum.seal != nil {
		if err := sum.manifest.checkCaller(c); err != nil {
			return Metadata{}, err
		}
		effective := opts.Incomplete || opts.FinalGapFrames > 0
		if opts.FinalGapFrames == sum.seal.FinalGapFrames && effective == sum.seal.Incomplete {
			delete(s.reserved, id)
			return sum.metadata(), nil
		}
		return Metadata{}, fmt.Errorf("%w: entry %s already sealed with a final gap of %d frames", ErrSealed, id, sum.seal.FinalGapFrames)
	}
	l, err := s.sessionLocked(c, id)
	if err != nil {
		return Metadata{}, err
	}
	if l.torn {
		return Metadata{}, fmt.Errorf("%w: entry %s has a torn tail; recover it first", ErrCorrupt, id)
	}
	if l.sealValid && l.seal != nil {
		effective := opts.Incomplete || opts.FinalGapFrames > 0
		if opts.FinalGapFrames == l.seal.FinalGapFrames && effective == l.seal.Incomplete {
			return l.metadata(), nil
		}
		return Metadata{}, fmt.Errorf("%w: entry %s already sealed with a final gap of %d frames", ErrSealed, id, l.seal.FinalGapFrames)
	}
	attempted := saturatingAdd(l.cursor, opts.FinalGapFrames)
	if attempted > MaxRawFrames {
		return Metadata{}, &LimitError{Limit: "frames", LimitValue: MaxRawFrames, Attempted: attempted}
	}
	digest, err := s.digestLocked(id, l.timingEnd, l.pcmBytes)
	if err != nil {
		return Metadata{}, fmt.Errorf("digest spool prefix: %w", err)
	}
	seal := sealRecord{
		Version: 1, ID: id, FinalGapFrames: opts.FinalGapFrames,
		RawFrames:  attempted,
		PCMBytes:   l.pcmBytes,
		Blocks:     len(l.records),
		Incomplete: opts.Incomplete || opts.FinalGapFrames > 0,
		Digest:     digest,
	}
	if err := s.writeSmallLocked(id+"/"+sealName, mustJSON(seal)); err != nil {
		return Metadata{}, fmt.Errorf("write seal: %w", err)
	}
	l.seal = &seal
	l.sealValid = true
	md := l.metadata()
	// Evict the cached state and keep only the summary: a sealed entry
	// is immutable, and Metadata/Headroom/List serve it from the summary
	// without reloading, so the cache cannot grow with sealed takes.
	// OpenSealed still re-reads and re-verifies it from disk on demand.
	delete(s.entries, id)
	delete(s.reserved, id)
	s.setSummaryLocked(summaryFromLoaded(l))
	return md, nil
}

// Release drops an entry's full-take reservation, if it holds one.
// The capture handler calls it when it prunes a writer slot idle past
// SpoolWriterIdleBound; the entry itself stays on disk, and its owner
// returning through recover re-runs Reserve's fit check. Releasing an
// entry that holds no reservation is a no-op.
func (s *Store) Release(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.reserved, id)
}

// Reserve marks an existing unsealed entry as in use in this process
// (a handler holds a writer slot for it), checking the same full-take
// fit Create checks and refusing by name (ErrSpoolFull) when it does
// not fit. It is idempotent: an entry already reserved (created in
// this process) stays reserved.
func (s *Store) Reserve(c Caller, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validID(id) {
		return fmt.Errorf("%w: malformed spool ID %q", ErrInvalid, id)
	}
	if sum := s.summaries[id]; sum != nil && sum.sealed {
		if err := sum.manifest.checkCaller(c); err != nil {
			return err
		}
		return fmt.Errorf("%w: entry %s", ErrSealed, id)
	}
	l, err := s.sessionLocked(c, id)
	if err != nil {
		return err
	}
	if l.sealValid {
		return fmt.Errorf("%w: entry %s", ErrSealed, id)
	}
	if s.reserved[id] {
		return nil
	}
	selfPCM := l.pcmBytes
	if sum := s.summaries[id]; sum != nil {
		selfPCM = sum.pcmBytes
	}
	if err := s.checkFullTakeLocked(l.manifest.Owner, l.manifest.Purpose, id, selfPCM); err != nil {
		return err
	}
	s.reserveLocked(id)
	return nil
}

// Recover re-reads an entry after an interruption, truncates any torn
// timing tail and any PCM past the verified prefix, and drops a seal that
// does not match what survived. The retained prefix stays private to its
// project and owner and is marked incomplete unless a valid seal survives;
// it is never imported or expired implicitly.
func (s *Store) Recover(c Caller, id string) (Metadata, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validID(id) {
		return Metadata{}, fmt.Errorf("%w: malformed spool ID %q", ErrInvalid, id)
	}
	l, err := s.loadLocked(id, false)
	if err != nil {
		return Metadata{}, err
	}
	if err := l.manifest.checkCaller(c); err != nil {
		return Metadata{}, err
	}
	// Recover only repairs: an entry whose seal does not verify turns
	// back to open in the repair below, with no fit check and no
	// reservation, so listing it (the review list) always shows it.
	// Only a handler holding a writer slot reserves, through Reserve,
	// which runs the full-take fit check before a token is issued.
	if err := s.repairLocked(l); err != nil {
		return Metadata{}, err
	}
	s.setSummaryLocked(summaryFromLoaded(l))
	if l.sealValid {
		delete(s.entries, id)
		delete(s.reserved, id)
	} else {
		s.entries[id] = l
	}
	return l.metadata(), nil
}

func (s *Store) repairLocked(l *loadedState) error {
	id := l.manifest.ID
	if l.timingSize != l.timingEnd {
		f, err := s.root.OpenFile(id+"/"+timingName, os.O_RDWR, 0600)
		if err != nil {
			return fmt.Errorf("open timing spool for repair: %w", err)
		}
		err = f.Truncate(l.timingEnd)
		if err == nil {
			err = s.sync(f)
		}
		f.Close()
		if err != nil {
			return fmt.Errorf("truncate torn timing spool: %w", err)
		}
		l.timingSize = l.timingEnd
	}
	if l.pcmSize != l.pcmBytes {
		f, err := s.root.OpenFile(id+"/"+pcmName, os.O_RDWR, 0600)
		if err != nil {
			return fmt.Errorf("open PCM spool for repair: %w", err)
		}
		err = f.Truncate(l.pcmBytes)
		if err == nil {
			err = s.sync(f)
		}
		f.Close()
		if err != nil {
			return fmt.Errorf("truncate uncommitted PCM: %w", err)
		}
		l.pcmSize = l.pcmBytes
	}
	l.torn = false
	// The torn tail is gone, so a seal that matched the surviving prefix
	// (but was computed invalid while the tail was still torn) becomes
	// valid again; recheck before deciding to remove it.
	if l.seal != nil {
		l.sealValid = s.sealMatchesLocked(l, l.seal)
	}
	if _, err := s.root.Stat(id + "/" + sealName); err == nil && !l.sealValid {
		if err := s.root.Remove(id + "/" + sealName); err != nil {
			return fmt.Errorf("remove invalid seal: %w", err)
		}
		s.syncDirLocked(id)
		l.seal = nil
	}
	return nil
}

// Discard explicitly deletes a spool entry after checking it against the
// caller. It is the only removal path: unimported audio is never expired
// silently.
func (s *Store) Discard(c Caller, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validID(id) {
		return fmt.Errorf("%w: malformed spool ID %q", ErrInvalid, id)
	}
	m, err := s.readManifestLocked(id)
	if err != nil {
		return err
	}
	if err := m.checkCaller(c); err != nil {
		return err
	}
	if s.summaries[id] == nil {
		if sum, serr := s.loadSummaryLocked(id); serr == nil {
			s.setSummaryLocked(sum)
		}
	}
	delete(s.entries, id)
	if err := s.root.RemoveAll(id); err != nil {
		return fmt.Errorf("discard spool entry: %w", err)
	}
	s.deleteSummaryLocked(id)
	s.syncDirLocked(".")
	return nil
}

// List returns the committed-prefix metadata of every entry bound to the
// caller's owner, ordered by creation time then ID. Listing is by owner:
// the project is the workspace this spool serves, so the caller's project
// is not required to match each manifest beyond carrying the owner. It is
// served from the summaries built at Open and kept current by every
// mutation, so listing never re-reads or rehashes entry PCM; entries
// whose manifests cannot be read are absent from the summaries.
func (s *Store) List(c Caller) ([]Metadata, error) {
	if c.Owner == "" {
		return nil, fmt.Errorf("%w: caller owner is required", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Metadata
	for _, sum := range s.summaries {
		if sum.manifest.Owner != c.Owner {
			continue
		}
		out = append(out, sum.metadata())
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// Metadata returns the committed-prefix metadata for an entry. A sealed
// entry is answered from its summary without reloading it.
func (s *Store) Metadata(c Caller, id string) (Metadata, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.metadataLocked(c, id)
}

func (s *Store) metadataLocked(c Caller, id string) (Metadata, error) {
	if !validID(id) {
		return Metadata{}, fmt.Errorf("%w: malformed spool ID %q", ErrInvalid, id)
	}
	if sum := s.summaries[id]; sum != nil && sum.sealed {
		if err := sum.manifest.checkCaller(c); err != nil {
			return Metadata{}, err
		}
		return sum.metadata(), nil
	}
	l, err := s.sessionLocked(c, id)
	if err != nil {
		return Metadata{}, err
	}
	return l.metadata(), nil
}

// Headroom returns the remaining allowance under every limit that can stop
// the recording: the per-entry frame and PCM limits, the per-entry block
// cap (at the running average frames per block once blocks exist, and
// assuming 128-frame quanta before the first block), and the
// spool-wide committed-PCM cap. RemainingSpoolPCMBytes (and the
// spool/owner terms of RemainingSeconds) exclude every other in-use
// entry's unused allowance, which Create has reserved for that entry;
// an entry's own unused allowance stays available to it. Before the
// first block, RemainingSeconds estimates the publish term from a
// worst-case block (maximum-width integer fields), so the publish term
// of the promise at open is a lower bound on the time a wide block
// shape can record under the publish budget; the block term at open
// still assumes 128-frame quanta. A sealed entry has zero headroom by
// definition and is answered from its summary without reloading it.
func (s *Store) Headroom(c Caller, id string) (Headroom, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validID(id) {
		return Headroom{}, fmt.Errorf("%w: malformed spool ID %q", ErrInvalid, id)
	}
	if sum := s.summaries[id]; sum != nil && sum.sealed {
		if err := sum.manifest.checkCaller(c); err != nil {
			return Headroom{}, err
		}
		return Headroom{}, nil
	}
	md, err := s.metadataLocked(c, id)
	if err != nil {
		return Headroom{}, err
	}
	if md.Sealed {
		return Headroom{}, nil
	}
	lastBlock := 128
	if sum := s.summaries[id]; sum != nil && sum.lastBlockFrames > 0 {
		lastBlock = sum.lastBlockFrames
	}
	// Frames per block for the block-count and publish terms: the
	// running average over committed blocks (audio frames per block,
	// gaps excluded, which can only make the block term conservative),
	// not the most recent block's size, so alternating short and long
	// blocks do not swing the estimate. Before the first block it
	// assumes 128-frame quanta.
	frameBytes := uint64(md.Channels * 4)
	framesPerBlock := uint64(lastBlock)
	if md.Blocks > 0 && frameBytes > 0 {
		if avg := uint64(md.PCMBytes) / frameBytes / uint64(md.Blocks); avg > 0 {
			framesPerBlock = avg
		}
	}
	remainingBlocks := uint64(0)
	if uint64(md.Blocks) < uint64(maxBlocksPerEntry) {
		remainingBlocks = uint64(maxBlocksPerEntry) - uint64(md.Blocks)
	}
	spoolReserved, ownerReserved := s.reservedLiveLocked(md.Owner, id)
	spoolRemaining := maxSpoolPCMBytes - s.totalPCM - spoolReserved
	if spoolRemaining < 0 {
		spoolRemaining = 0
	}
	ownerRemaining := maxOwnerPCMBytes - s.ownerPCMLocked(md.Owner) - ownerReserved
	if ownerRemaining < 0 {
		ownerRemaining = 0
	}
	h := Headroom{
		RemainingRawFrames:        MaxRawFrames - md.RawFrames,
		RemainingPCMBytes:         MaxPCMBytes - md.PCMBytes,
		RemainingBlocks:           remainingBlocks,
		RemainingSpoolPCMBytes:    spoolRemaining,
		RemainingPublishBodyBytes: -1,
	}
	publishFrames := uint64(math.MaxUint64)
	if md.PublishBodyLimit > 0 {
		var blocksJSON, lastJSON int64
		if sum := s.summaries[id]; sum != nil {
			blocksJSON = sum.blocksJSONLen
			lastJSON = sum.lastBlockJSONLen
		}
		remaining := md.PublishBodyLimit - publishBodyLen(md.Manifest, md.PCMBytes, blocksJSON, md.Blocks)
		if remaining < 0 {
			remaining = 0
		}
		h.RemainingPublishBodyBytes = remaining
		blockPCM := int64(lastBlock) * int64(md.Channels*4)
		if lastJSON == 0 {
			// No block yet: estimate from a worst-case block. Every
			// integer field takes its widest JSON form (minimum int64
			// is wider than maximum by the sign; false booleans are
			// wider than true), so the publish term of the open-time
			// promise stays a lower bound for any block shape that
			// can be recorded (the block term still assumes
			// 128-frame quanta, see Headroom).
			lastJSON = blockJSONLen(Block{
				Timing: capture.Block{
					EngineEpoch: math.MaxUint64, DeviceEpoch: math.MaxUint64,
					EngineFrame: math.MinInt64, DeviceFrame: math.MaxUint64,
					InputPosition:  capture.DevicePosition{Position: math.MaxUint64, Frequency: math.MaxUint64},
					OutputPosition: capture.DevicePosition{Position: math.MaxUint64, Frequency: math.MaxUint64},
					InputTime:      capture.Timestamp{Nano: math.MinInt64, Domain: capture.ClockDomain(math.MaxUint8), Reference: capture.TimestampReference(math.MaxUint8)},
					OutputTime:     capture.Timestamp{Nano: math.MinInt64, Domain: capture.ClockDomain(math.MaxUint8), Reference: capture.TimestampReference(math.MaxUint8)},
					SampleRate:     md.Rate, Period: lastBlock, Frames: lastBlock,
					InputLatencyNano: math.MinInt64, OutputLatencyNano: math.MinInt64,
					Calibration:    capture.Calibration{DeviceEpoch: math.MaxUint64, RemainingFrames: math.MinInt64},
					Layout:         layoutFor(md.Channels),
					Flags:          capture.Discontinuity(math.MaxUint8),
					DeviceDropouts: math.MaxUint32,
					GapFrames:      math.MaxUint64,
				},
				RawFrame: math.MaxUint64, Offset: int(MaxPCMBytes), Length: int(blockPCM),
			})
		}
		perBlock := lastJSON + 1 + (publishBase64Len(md.PCMBytes+blockPCM) - publishBase64Len(md.PCMBytes))
		if perBlock > 0 {
			publishFrames = uint64(remaining/perBlock) * framesPerBlock
		} else {
			publishFrames = 0
		}
	}
	frames := min(h.RemainingRawFrames,
		uint64(h.RemainingPCMBytes)/frameBytes,
		remainingBlocks*framesPerBlock,
		uint64(spoolRemaining)/frameBytes,
		uint64(ownerRemaining)/frameBytes,
		publishFrames)
	if md.Rate > 0 {
		h.RemainingSeconds = float64(frames) / float64(md.Rate)
	}
	return h, nil
}

// CommittedReader is an immutable snapshot of the verified committed
// prefix: exactly the blocks whose PCM was synced before their timing
// record. A torn or uncommitted tail is never exposed.
type CommittedReader struct {
	manifest Manifest
	meta     Metadata
	take     Take
}

// OpenCommitted verifies an entry's committed prefix on disk and returns
// it as an immutable reader.
func (s *Store) OpenCommitted(c Caller, id string) (*CommittedReader, error) {
	l, err := s.loadFresh(c, id)
	if err != nil {
		return nil, err
	}
	return &CommittedReader{manifest: l.manifest, meta: l.metadata(), take: l.take()}, nil
}

func (s *Store) loadFresh(c Caller, id string) (*loadedState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validID(id) {
		return nil, fmt.Errorf("%w: malformed spool ID %q", ErrInvalid, id)
	}
	l, err := s.loadLocked(id, true)
	if err != nil {
		return nil, err
	}
	if err := l.manifest.checkCaller(c); err != nil {
		return nil, err
	}
	s.setSummaryLocked(summaryFromLoaded(l))
	if l.sealValid {
		delete(s.entries, id)
	} else {
		cached := *l
		cached.pcm = nil
		s.entries[id] = &cached
	}
	return l, nil
}

// Manifest returns the entry binding this prefix was recorded under.
func (r *CommittedReader) Manifest() Manifest { return r.manifest }

// Metadata returns the committed metadata for this prefix.
func (r *CommittedReader) Metadata() Metadata { return r.meta }

// Take returns a copy of the committed take, shaped exactly like the
// browser take the existing import consumes.
func (r *CommittedReader) Take() Take {
	t := r.take
	t.PCM = bytes.Clone(r.take.PCM)
	t.Blocks = append([]Block(nil), r.take.Blocks...)
	return t
}

// PCM returns a copy of the committed PCM bytes.
func (r *CommittedReader) PCM() []byte { return bytes.Clone(r.take.PCM) }

// Blocks returns a copy of the committed block index.
func (r *CommittedReader) Blocks() []Block { return append([]Block(nil), r.take.Blocks...) }

// ReadAt reads committed PCM by byte offset for analysis callers.
func (r *CommittedReader) ReadAt(p []byte, off int64) (int, error) {
	return readAtBytes(r.take.PCM, p, off)
}

// SealedReader is an immutable snapshot of a sealed entry, for analysis
// and publication. All bytes are copied at open time, so later spool
// changes (including Discard) cannot affect it.
type SealedReader struct {
	manifest Manifest
	meta     Metadata
	take     Take
}

// OpenSealed verifies the seal against the on-disk prefix and returns the
// sealed take as an immutable reader. An entry whose seal is missing,
// invalid or does not match its prefix is refused by name; call Recover
// to retain its verified prefix instead.
func (s *Store) OpenSealed(c Caller, id string) (*SealedReader, error) {
	l, err := s.loadFresh(c, id)
	if err != nil {
		return nil, err
	}
	if l.torn {
		return nil, fmt.Errorf("%w: entry %s", ErrCorrupt, id)
	}
	if !l.sealValid {
		return nil, fmt.Errorf("%w: entry %s", ErrNotSealed, id)
	}
	return &SealedReader{manifest: l.manifest, meta: l.metadata(), take: l.take()}, nil
}

// Manifest returns the entry binding the sealed take was recorded under.
func (r *SealedReader) Manifest() Manifest { return r.manifest }

// Metadata returns the sealed entry's metadata.
func (r *SealedReader) Metadata() Metadata { return r.meta }

// Take returns a copy of the sealed take, shaped exactly like the browser
// take the existing import consumes.
func (r *SealedReader) Take() Take {
	t := r.take
	t.PCM = bytes.Clone(r.take.PCM)
	t.Blocks = append([]Block(nil), r.take.Blocks...)
	return t
}

// PCM returns a copy of the sealed PCM bytes.
func (r *SealedReader) PCM() []byte { return bytes.Clone(r.take.PCM) }

// Blocks returns a copy of the sealed block index.
func (r *SealedReader) Blocks() []Block { return append([]Block(nil), r.take.Blocks...) }

// ReadAt reads sealed PCM by byte offset.
func (r *SealedReader) ReadAt(p []byte, off int64) (int, error) {
	return readAtBytes(r.take.PCM, p, off)
}

func readAtBytes(data, p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("%w: negative offset %d", ErrInvalid, off)
	}
	if off >= int64(len(data)) {
		return 0, io.EOF
	}
	n := copy(p, data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}
