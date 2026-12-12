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
	"strings"
	"sync"
	"time"

	"m31labs.dev/cicada/host/capture"
)

// The two strict recording limits from Design §2, matching the existing
// browser-take import in cmd/cicada/studio_take_audio.go: at most 64 MiB of
// float32 PCM and at most sampleasset.MaxFrames (rules.MaxFrames) raw
// frames, silent gaps and lead included. Reaching a limit exactly is
// allowed; one frame or byte over is refused before anything is written.
const (
	MaxPCMBytes  = 64 << 20
	MaxRawFrames = 8 << 20
)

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
	Track          string
	Scene          string
	Rate           int
	Channels       int
	Layout         capture.ChannelLayout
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
	Track          string                `json:"track"`
	Scene          string                `json:"scene,omitempty"`
	Rate           int                   `json:"rate"`
	Channels       int                   `json:"channels"`
	Layout         capture.ChannelLayout `json:"layout"`
	CreatedAt      time.Time             `json:"createdAt"`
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

// Headroom reports what remains before the stricter of the two limits stops
// the recording, at the entry's actual rate and channel count.
type Headroom struct {
	RemainingRawFrames uint64  `json:"remainingRawFrames"`
	RemainingPCMBytes  int64   `json:"remainingPcmBytes"`
	RemainingSeconds   float64 `json:"remainingSeconds"`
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

	// syncFile syncs a spool file; nil means (*os.File).Sync. Tests in this
	// package replace it to simulate disk-full without a real full disk.
	syncFile func(*os.File) error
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
	return &Store{dir: dir, root: root, entries: map[string]*loadedState{}}, nil
}

func (s *Store) sync(f *os.File) error {
	if s.syncFile != nil {
		return s.syncFile(f)
	}
	return f.Sync()
}

func (s *Store) syncDirLocked(name string) {
	f, err := s.root.Open(name)
	if err != nil {
		return
	}
	defer f.Close()
	_ = f.Sync() // best effort: file syncs carry the commit contract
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
	if m.Rate < 8000 || m.Rate > 192000 || m.Channels < 1 || m.Channels > 2 ||
		m.Layout != layoutFor(m.Channels) {
		return fmt.Errorf("%w: manifest rate or layout", ErrCorrupt)
	}
	return nil
}

// Create reserves a new spool entry: a random ID bound by manifest to the
// spec's project, owner, purpose, revision pair, target, rate and layout.
// Space for the full PCM allowance is reserved up front (a sparse file of
// MaxPCMBytes that recovery truncates to the committed prefix), and the
// empty PCM, timing log and manifest are each synced before Create returns.
func (s *Store) Create(spec Spec) (Manifest, error) {
	for _, f := range []struct{ name, v string }{
		{"project", spec.Project}, {"owner", spec.Owner}, {"purpose", spec.Purpose},
		{"track", spec.Track}, {"scene", spec.Scene},
		{"revision", spec.Revision}, {"sourceRevision", spec.SourceRevision},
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
	layout := layoutFor(spec.Channels)
	if spec.Layout != capture.LayoutUnknown && spec.Layout != layout {
		return Manifest{}, fmt.Errorf("%w: layout %d does not match %d channels", ErrInvalid, spec.Layout, spec.Channels)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	id, err := newID()
	if err != nil {
		return Manifest{}, err
	}
	m := Manifest{
		Version: 1, ID: id, Project: spec.Project, Owner: spec.Owner,
		Purpose: spec.Purpose, Revision: spec.Revision, SourceRevision: spec.SourceRevision,
		Track: spec.Track, Scene: spec.Scene, Rate: spec.Rate, Channels: spec.Channels,
		Layout: layout, CreatedAt: time.Now().UTC(),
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
	s.entries[id] = &loadedState{manifest: m}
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
// first use, after verifying the caller against its manifest.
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
		s.entries[id] = l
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

	pcmFile, err := s.root.OpenFile(id+"/"+pcmName, os.O_RDWR, 0600)
	if err != nil {
		return Metadata{}, fmt.Errorf("open PCM spool: %w", err)
	}
	if _, err := pcmFile.WriteAt(pcm, l.pcmBytes); err != nil {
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
	if _, err := logFile.WriteAt(encoded, l.timingEnd); err != nil {
		logFile.Close()
		return Metadata{}, fmt.Errorf("write timing spool: %w", err)
	}
	if err := s.sync(logFile); err != nil {
		_ = logFile.Truncate(l.timingEnd)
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
	l.timingEnd += int64(len(encoded))
	l.timingSize = l.timingEnd
	l.pcmSize = MaxPCMBytes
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
	return l.metadata(), nil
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
	if err := s.repairLocked(l); err != nil {
		return Metadata{}, err
	}
	s.entries[id] = l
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
	delete(s.entries, id)
	if err := s.root.RemoveAll(id); err != nil {
		return fmt.Errorf("discard spool entry: %w", err)
	}
	s.syncDirLocked(".")
	return nil
}

// Metadata returns the committed-prefix metadata for an entry.
func (s *Store) Metadata(c Caller, id string) (Metadata, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, err := s.sessionLocked(c, id)
	if err != nil {
		return Metadata{}, err
	}
	return l.metadata(), nil
}

// Headroom returns the remaining allowance under the two strict limits.
func (s *Store) Headroom(c Caller, id string) (Headroom, error) {
	md, err := s.Metadata(c, id)
	if err != nil {
		return Headroom{}, err
	}
	h := Headroom{
		RemainingRawFrames: MaxRawFrames - md.RawFrames,
		RemainingPCMBytes:  MaxPCMBytes - md.PCMBytes,
	}
	if md.Sealed {
		h.RemainingRawFrames, h.RemainingPCMBytes = 0, 0
	}
	framesByPCM := uint64(h.RemainingPCMBytes) / uint64(md.Channels*4)
	frames := min(h.RemainingRawFrames, framesByPCM)
	h.RemainingSeconds = float64(frames) / float64(md.Rate)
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
	cached := *l
	cached.pcm = nil
	s.entries[id] = &cached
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
