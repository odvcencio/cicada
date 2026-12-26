package takespool

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/capture"
)

var alice = Caller{Project: "demo-song", Owner: "alice"}

func testSpec(channels int) Spec {
	layout := capture.LayoutMono
	if channels == 2 {
		layout = capture.LayoutStereo
	}
	return Spec{
		Project:        alice.Project,
		Owner:          alice.Owner,
		Purpose:        "voice-take",
		Revision:       "rev-12",
		SourceRevision: "src-9",
		Track:          "vocal",
		Scene:          "verse",
		Rate:           48000,
		Channels:       channels,
		Layout:         layout,
	}
}

func pcmBytes(frames, channels int, fill float32) []byte {
	b := make([]byte, frames*channels*4)
	for i := 0; i < frames*channels; i++ {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(fill))
	}
	return b
}

func timing(frames, channels int, gap uint64, engine int64) capture.Block {
	layout := capture.LayoutMono
	if channels == 2 {
		layout = capture.LayoutStereo
	}
	return capture.Block{
		EngineEpoch: 3, DeviceEpoch: 2, EngineFrame: engine,
		DeviceFrame: uint64(engine), SampleRate: 48000,
		Period: frames, Frames: frames, Layout: layout, GapFrames: gap,
	}
}

func openStore(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func TestCloseReleasesDirectoryAndKeepsRecovery(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := create(t, store, 1)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.root.Stat("."); err == nil {
		t.Fatal("directory handle still open")
	}
	reopened := openStore(t, dir)
	if reopened.summaries[m.ID] == nil {
		t.Fatal("closing lost an open take")
	}
}

func create(t *testing.T, s *Store, channels int) Manifest {
	t.Helper()
	m, err := s.Create(testSpec(channels))
	if err != nil {
		t.Fatal(err)
	}
	if m.ID == "" || m.Project != alice.Project || m.Owner != alice.Owner ||
		m.Revision != "rev-12" || m.SourceRevision != "src-9" ||
		m.Track != "vocal" || m.Scene != "verse" || m.Rate != 48000 || m.Channels != channels {
		t.Fatalf("manifest does not bind the spec: %+v", m)
	}
	return m
}

func TestPrefixAppendSealAndMetadata(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	m := create(t, s, 2)
	if _, err := os.Stat(filepath.Join(dir, m.ID, "manifest.json")); err != nil {
		t.Fatal(err)
	}

	md, err := s.Append(alice, m.ID, 0, timing(4, 2, 0, 100), pcmBytes(4, 2, 0.25))
	if err != nil {
		t.Fatal(err)
	}
	if md.Blocks != 1 || md.RawFrames != 4 || md.PCMBytes != 32 || md.NextSequence != 1 {
		t.Fatalf("after first append: %+v", md)
	}
	// A silent gap advances the raw cursor but not the PCM byte offset.
	md, err = s.Append(alice, m.ID, 1, timing(2, 2, 10, 200), pcmBytes(2, 2, -0.5))
	if err != nil {
		t.Fatal(err)
	}
	if md.RawFrames != 16 || md.PCMBytes != 48 {
		t.Fatalf("gap must count raw frames but not PCM bytes: %+v", md)
	}

	head, err := s.Headroom(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if head.RemainingRawFrames != MaxRawFrames-16 || head.RemainingPCMBytes != MaxPCMBytes-48 {
		t.Fatalf("headroom: %+v", head)
	}

	committed, err := s.OpenCommitted(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	take := committed.Take()
	if take.Rate != 48000 || take.Channels != 2 || take.RawFrames != 16 || !take.Incomplete {
		t.Fatalf("committed take header: rate=%d ch=%d raw=%d incomplete=%v", take.Rate, take.Channels, take.RawFrames, take.Incomplete)
	}
	if len(take.Blocks) != 2 || take.Blocks[1].RawFrame != 14 || take.Blocks[1].Offset != 32 || take.Blocks[1].Length != 16 {
		t.Fatalf("committed blocks: %+v", take.Blocks)
	}
	if !bytes.Equal(take.PCM, append(pcmBytes(4, 2, 0.25), pcmBytes(2, 2, -0.5)...)) {
		t.Fatalf("committed PCM mismatch")
	}

	// Seal with a trailing silent gap: raw frames grow, PCM does not.
	md, err = s.Seal(alice, m.ID, SealOptions{FinalGapFrames: 5, Incomplete: true})
	if err != nil {
		t.Fatal(err)
	}
	if !md.Sealed || md.RawFrames != 21 || md.PCMBytes != 48 || !md.Incomplete {
		t.Fatalf("sealed metadata: %+v", md)
	}
	if _, err := s.Append(alice, m.ID, 2, timing(1, 2, 0, 300), pcmBytes(1, 2, 0)); !errors.Is(err, ErrSealed) {
		t.Fatalf("append after seal: %v", err)
	}

	sealed, err := s.OpenSealed(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	st := sealed.Take()
	if st.RawFrames != 21 || len(st.Blocks) != 2 || !bytes.Equal(st.PCM, take.PCM) {
		t.Fatalf("sealed take: raw=%d blocks=%d", st.RawFrames, len(st.Blocks))
	}
	buf := make([]byte, 8)
	if n, err := sealed.ReadAt(buf, 32); err != nil || n != 8 || !bytes.Equal(buf, pcmBytes(1, 2, -0.5)) {
		t.Fatalf("sealed ReadAt: n=%d err=%v", n, err)
	}
	// Returned copies are immutable snapshots: mutating one cannot reach the reader.
	st.PCM[0] = 0xff
	if sealed.Take().PCM[0] == 0xff {
		t.Fatal("sealed reader exposed its backing PCM")
	}
	// The snapshot survives discard of the spool entry.
	if err := s.Discard(alice, m.ID); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sealed.Take().PCM, take.PCM) {
		t.Fatal("sealed reader changed after discard")
	}
	if _, err := s.OpenCommitted(alice, m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("discarded spool must be gone: %v", err)
	}
}

func TestPrefixCrashBetweenSyncsRetainsVerifiedPrefix(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	m := create(t, s, 1)
	if _, err := s.Append(alice, m.ID, 0, timing(4, 1, 0, 0), pcmBytes(4, 1, 0.5)); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash after a second block's PCM hit disk but before its
	// timing record was synced: orphan PCM past the committed prefix.
	pcmPath := filepath.Join(dir, m.ID, "pcm.bin")
	f, err := os.OpenFile(pcmPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(pcmBytes(3, 1, 0.75), 16); err != nil {
		t.Fatal(err)
	}
	f.Close()

	s2 := openStore(t, dir) // restart
	md, err := s2.Recover(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if md.Blocks != 1 || md.PCMBytes != 16 || md.RawFrames != 4 || !md.Incomplete {
		t.Fatalf("recovered prefix: %+v", md)
	}
	if info, err := os.Stat(pcmPath); err != nil || info.Size() != 16 {
		t.Fatalf("recovery must truncate orphan PCM: size=%v err=%v", info.Size(), err)
	}
	r, err := s2.OpenCommitted(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Take().PCM) != 16 || !bytes.Equal(r.Take().PCM, pcmBytes(4, 1, 0.5)) {
		t.Fatalf("recovered PCM: %x", r.Take().PCM)
	}
}

func TestPrefixDiskFullStopsBeforeCommit(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	m := create(t, s, 1)
	if _, err := s.Append(alice, m.ID, 0, timing(2, 1, 0, 0), pcmBytes(2, 1, 0.5)); err != nil {
		t.Fatal(err)
	}
	full := errors.New("no space left on device")
	s.syncFile = func(f *os.File) error {
		if strings.Contains(f.Name(), "pcm.bin") {
			return full
		}
		return f.Sync()
	}
	_, err := s.Append(alice, m.ID, 1, timing(2, 1, 0, 10), pcmBytes(2, 1, 0.25))
	if !errors.Is(err, full) {
		t.Fatalf("disk-full append: %v", err)
	}
	s.syncFile = nil
	r, err := s.OpenCommitted(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Take().Blocks) != 1 || len(r.Take().PCM) != 8 {
		t.Fatalf("uncommitted block leaked: blocks=%d pcm=%d", len(r.Take().Blocks), len(r.Take().PCM))
	}
	// The same sequence can be retried once space is available.
	if _, err := s.Append(alice, m.ID, 1, timing(2, 1, 0, 10), pcmBytes(2, 1, 0.25)); err != nil {
		t.Fatal(err)
	}
	if r, err = s.OpenCommitted(alice, m.ID); err != nil || len(r.Take().Blocks) != 2 {
		t.Fatalf("retry after disk-full: blocks=%v err=%v", len(r.Take().Blocks), err)
	}
}

func TestPrefixTornTimingRecord(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	m := create(t, s, 1)
	for seq := 0; seq < 2; seq++ {
		if _, err := s.Append(alice, m.ID, uint64(seq), timing(2, 1, 0, int64(seq*10)), pcmBytes(2, 1, 0.5)); err != nil {
			t.Fatal(err)
		}
	}
	logPath := filepath.Join(dir, m.ID, "timing.log")
	good, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	// Torn tail: a length prefix promising more payload than was synced.
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	var lenBuf [4]byte
	binary.LittleEndian.PutUint32(lenBuf[:], 4096)
	f.Write(lenBuf[:])
	f.Write([]byte("partial"))
	f.Close()

	s2 := openStore(t, dir)
	r, err := s2.OpenCommitted(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Take().Blocks) != 2 {
		t.Fatalf("torn record must not be committed: blocks=%d", len(r.Take().Blocks))
	}
	md, err := s2.Recover(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if md.Blocks != 2 {
		t.Fatalf("recovered blocks=%d", md.Blocks)
	}
	if after, err := os.ReadFile(logPath); err != nil || !bytes.Equal(after, good) {
		t.Fatalf("recovery must truncate torn tail: err=%v equal=%v", err, bytes.Equal(after, good))
	}
	if _, err := s2.Append(alice, m.ID, 2, timing(1, 1, 0, 99), pcmBytes(1, 1, 0.1)); err != nil {
		t.Fatal(err)
	}
}

func TestPrefixCrossOwnerAndProjectAccess(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	m := create(t, s, 1)
	others := []Caller{
		{Project: alice.Project, Owner: "bob"},
		{Project: "other-song", Owner: alice.Owner},
	}
	for _, other := range others {
		if _, err := s.Append(other, m.ID, 0, timing(1, 1, 0, 0), pcmBytes(1, 1, 0)); !errors.Is(err, ErrForbidden) {
			t.Fatalf("%+v append: %v", other, err)
		}
		if _, err := s.OpenCommitted(other, m.ID); !errors.Is(err, ErrForbidden) {
			t.Fatalf("%+v open: %v", other, err)
		}
		if _, err := s.Seal(other, m.ID, SealOptions{}); !errors.Is(err, ErrForbidden) {
			t.Fatalf("%+v seal: %v", other, err)
		}
		if _, err := s.Recover(other, m.ID); !errors.Is(err, ErrForbidden) {
			t.Fatalf("%+v recover: %v", other, err)
		}
		if err := s.Discard(other, m.ID); !errors.Is(err, ErrForbidden) {
			t.Fatalf("%+v discard: %v", other, err)
		}
	}
	// Client-supplied paths are never followed as spool locations.
	for _, bad := range []string{"../escape", "..", "a/b", strings.Repeat("z", 64)} {
		if _, err := s.OpenCommitted(alice, bad); err == nil {
			t.Fatalf("path-like ID %q accepted", bad)
		}
	}
	if _, err := s.Append(alice, m.ID, 0, timing(1, 1, 0, 0), pcmBytes(1, 1, 0)); err != nil {
		t.Fatal(err)
	}
}

func TestPrefixDuplicateSequence(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	m := create(t, s, 1)
	if _, err := s.Append(alice, m.ID, 0, timing(2, 1, 0, 7), pcmBytes(2, 1, 0.5)); err != nil {
		t.Fatal(err)
	}
	// Identical retry is idempotent.
	md, err := s.Append(alice, m.ID, 0, timing(2, 1, 0, 7), pcmBytes(2, 1, 0.5))
	if err != nil {
		t.Fatal(err)
	}
	if md.Blocks != 1 || md.PCMBytes != 8 {
		t.Fatalf("identical retry duplicated: %+v", md)
	}
	// Same sequence, different audio: refused by name.
	if _, err := s.Append(alice, m.ID, 0, timing(2, 1, 0, 7), pcmBytes(2, 1, 0.75)); !errors.Is(err, ErrDuplicateSequence) {
		t.Fatalf("conflicting duplicate: %v", err)
	}
	// Skipping a sequence is refused; the next expected sequence is named.
	if _, err := s.Append(alice, m.ID, 2, timing(1, 1, 0, 9), pcmBytes(1, 1, 0)); !errors.Is(err, ErrSequenceGap) {
		t.Fatalf("sequence gap: %v", err)
	}
	if _, err := s.Append(alice, m.ID, 1, timing(1, 1, 0, 9), pcmBytes(1, 1, 0)); err != nil {
		t.Fatal(err)
	}
}

func limitError(t *testing.T, err error) *LimitError {
	t.Helper()
	var le *LimitError
	if !errors.As(err, &le) {
		t.Fatalf("want LimitError, got %v", err)
	}
	return le
}

func TestPrefixFrameLimitBoundaries(t *testing.T) {
	cases := []struct {
		name string
		gap  uint64
		want uint64 // committed raw frames when accepted
		ok   bool
	}{
		{"one frame under", MaxRawFrames - 2, MaxRawFrames - 1, true},
		{"exactly at", MaxRawFrames - 1, MaxRawFrames, true},
		{"one frame over via gap", MaxRawFrames, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := openStore(t, t.TempDir())
			m := create(t, s, 1)
			md, err := s.Append(alice, m.ID, 0, timing(1, 1, tc.gap, 0), pcmBytes(1, 1, 0))
			if !tc.ok {
				le := limitError(t, err)
				if le.Limit != "frames" {
					t.Fatalf("limit=%q want frames (err=%v)", le.Limit, err)
				}
				md2, merr := s.Metadata(alice, m.ID)
				if merr != nil || md2.Blocks != 0 || md2.RawFrames != 0 {
					t.Fatalf("rejected append changed state: %+v err=%v", md2, merr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if md.RawFrames != tc.want {
				t.Fatalf("raw=%d want %d", md.RawFrames, tc.want)
			}
		})
	}

	// Exactly at the frame limit, the next single frame is over.
	t.Run("append past exactly-at", func(t *testing.T) {
		s := openStore(t, t.TempDir())
		m := create(t, s, 1)
		if _, err := s.Append(alice, m.ID, 0, timing(1, 1, MaxRawFrames-1, 0), pcmBytes(1, 1, 0)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Append(alice, m.ID, 1, timing(1, 1, 0, 5), pcmBytes(1, 1, 0)); limitError(t, err).Limit != "frames" {
			t.Fatalf("want frames limit, got %v", err)
		}
	})

	// The final gap at seal time is limit-checked too.
	t.Run("seal final gap at limit", func(t *testing.T) {
		s := openStore(t, t.TempDir())
		m := create(t, s, 1)
		if _, err := s.Append(alice, m.ID, 0, timing(1, 1, 0, 0), pcmBytes(1, 1, 0)); err != nil {
			t.Fatal(err)
		}
		md, err := s.Seal(alice, m.ID, SealOptions{FinalGapFrames: MaxRawFrames - 1, Incomplete: true})
		if err != nil {
			t.Fatal(err)
		}
		if md.RawFrames != MaxRawFrames {
			t.Fatalf("sealed raw=%d want %d", md.RawFrames, MaxRawFrames)
		}
	})
	t.Run("seal final gap over limit", func(t *testing.T) {
		s := openStore(t, t.TempDir())
		m := create(t, s, 1)
		if _, err := s.Append(alice, m.ID, 0, timing(1, 1, 0, 0), pcmBytes(1, 1, 0)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Seal(alice, m.ID, SealOptions{FinalGapFrames: MaxRawFrames, Incomplete: true}); limitError(t, err).Limit != "frames" {
			t.Fatalf("want frames limit, got %v", err)
		}
		md, err := s.Metadata(alice, m.ID)
		if err != nil || md.Sealed || md.RawFrames != 1 {
			t.Fatalf("rejected seal must leave spool open: %+v err=%v", md, err)
		}
	})
}

// seedStereoFrames writes a committed prefix of totalFrames stereo frames of
// silence directly in spool format (sparse PCM), so the 64 MiB boundary can be
// exercised without streaming 64 MiB through Append.
func seedStereoFrames(t *testing.T, dir, id string, totalFrames uint64) {
	t.Helper()
	pcmPath := filepath.Join(dir, id, "pcm.bin")
	f, err := os.OpenFile(pcmPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(int64(totalFrames) * 8); err != nil {
		t.Fatal(err)
	}
	f.Close()

	var log bytes.Buffer
	var offset int64
	var cursor uint64
	for seq := uint64(0); cursor < totalFrames; seq++ {
		frames := uint64(2048)
		if rem := totalFrames - cursor; rem < frames {
			frames = rem
		}
		zeros := make([]byte, frames*8)
		sum := sha256.Sum256(zeros)
		rec := timingRecord{
			Version: 1, Seq: seq,
			Timing:   timing(int(frames), 2, 0, int64(cursor)),
			RawFrame: cursor, Offset: offset, Length: int(frames) * 8,
			PCMHash: hex.EncodeToString(sum[:]),
		}
		log.Write(encodeRecord(rec))
		offset += int64(len(zeros))
		cursor += frames
	}
	if err := os.WriteFile(filepath.Join(dir, id, "timing.log"), log.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPrefixPCMLimitBoundaries(t *testing.T) {
	// Stereo: MaxRawFrames*8 == 64 MiB, so one frame under both limits, the
	// append landing exactly on both, and the next frame over both are the
	// same boundary; each side is checked against its own named limit where
	// the crossing is unambiguous (a gap crosses frames only).
	cases := []struct {
		name      string
		seed      uint64 // stereo frames already committed
		appendGap uint64
		ok        bool
		wantLimit string
	}{
		{"one frame under", MaxRawFrames - 2, 0, true, ""},
		{"exactly at both limits", MaxRawFrames - 1, 0, true, ""},
	}
	for _, tc := range cases[:2] {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openStore(t, dir)
			m := create(t, s, 2)
			seedStereoFrames(t, dir, m.ID, tc.seed)
			s2 := openStore(t, dir)
			seq := uint64(tc.seed/2048 + 1)
			md, err := s2.Append(alice, m.ID, seq, timing(1, 2, tc.appendGap, int64(tc.seed)), pcmBytes(1, 2, 0))
			if err != nil {
				t.Fatal(err)
			}
			wantFrames := tc.seed + 1
			if md.RawFrames != wantFrames || md.PCMBytes != int64(wantFrames)*8 {
				t.Fatalf("raw=%d pcm=%d want %d/%d", md.RawFrames, md.PCMBytes, wantFrames, int64(wantFrames)*8)
			}
			if tc.name == "exactly at both limits" && md.PCMBytes != MaxPCMBytes {
				t.Fatalf("pcm=%d want exactly %d", md.PCMBytes, MaxPCMBytes)
			}
		})
	}

	t.Run("one frame over the 64 MiB PCM limit", func(t *testing.T) {
		dir := t.TempDir()
		s := openStore(t, dir)
		m := create(t, s, 2)
		seedStereoFrames(t, dir, m.ID, MaxRawFrames-1) // one stereo frame (8 bytes) under 64 MiB
		s2 := openStore(t, dir)
		seq := uint64((MaxRawFrames-1)/2048 + 1)
		if _, err := s2.Append(alice, m.ID, seq, timing(1, 2, 0, 0), pcmBytes(1, 2, 0)); err != nil {
			t.Fatal(err)
		}
		// PCM is now exactly 64 MiB; one more byte would cross it (and the
		// frame limit coincides for stereo), so a limit error must name a
		// limit and commit nothing.
		_, err := s2.Append(alice, m.ID, seq+1, timing(1, 2, 0, 0), pcmBytes(1, 2, 0))
		le := limitError(t, err)
		if le.Limit != "pcm" && le.Limit != "frames" {
			t.Fatalf("limit=%q", le.Limit)
		}
		md, err := s2.Metadata(alice, m.ID)
		if err != nil || md.PCMBytes != MaxPCMBytes || md.RawFrames != MaxRawFrames {
			t.Fatalf("over-limit append changed state: %+v err=%v", md, err)
		}
	})

	t.Run("gap-only crossing names the frame limit", func(t *testing.T) {
		dir := t.TempDir()
		s := openStore(t, dir)
		m := create(t, s, 2)
		seedStereoFrames(t, dir, m.ID, MaxRawFrames-1)
		s2 := openStore(t, dir)
		seq := uint64((MaxRawFrames-1)/2048 + 1)
		// A 1-frame block after a 1-frame gap: PCM would fit (exactly at the
		// byte limit is not crossed by the gap), raw frames cross.
		_, err := s2.Append(alice, m.ID, seq, timing(1, 2, 1, 0), pcmBytes(1, 2, 0))
		if le := limitError(t, err); le.Limit != "frames" {
			t.Fatalf("limit=%q want frames (err=%v)", le.Limit, err)
		}
	})
}

func TestPrefixInvalidAppendShapes(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	m := create(t, s, 1)
	if _, err := s.Append(alice, m.ID, 0, timing(2, 1, 0, 0), pcmBytes(1, 1, 0)); err == nil {
		t.Fatal("PCM length must match frames*channels*4")
	}
	bad := timing(1, 1, 0, 0)
	bad.SampleRate = 44100
	if _, err := s.Append(alice, m.ID, 0, bad, pcmBytes(1, 1, 0)); err == nil {
		t.Fatal("rate mismatch must be refused")
	}
	nan := pcmBytes(1, 1, 0)
	binary.LittleEndian.PutUint32(nan, math.Float32bits(float32(math.NaN())))
	if _, err := s.Append(alice, m.ID, 0, timing(1, 1, 0, 0), nan); err == nil {
		t.Fatal("non-finite PCM must be refused")
	}
	md, err := s.Metadata(alice, m.ID)
	if err != nil || md.Blocks != 0 {
		t.Fatalf("invalid appends changed state: %+v err=%v", md, err)
	}
}

func TestPrefixSealIdempotenceAndRecoveryReview(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	m := create(t, s, 1)
	if _, err := s.Append(alice, m.ID, 0, timing(2, 1, 3, 0), pcmBytes(2, 1, 0.5)); err != nil {
		t.Fatal(err)
	}
	opts := SealOptions{FinalGapFrames: 4, Incomplete: true}
	if _, err := s.Seal(alice, m.ID, opts); err != nil {
		t.Fatal(err)
	}
	// Identical seal retry is idempotent; a different seal is refused.
	if _, err := s.Seal(alice, m.ID, opts); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Seal(alice, m.ID, SealOptions{FinalGapFrames: 9, Incomplete: true}); err == nil {
		t.Fatal("conflicting re-seal must be refused")
	}
	// A fresh store still verifies the seal.
	s2 := openStore(t, dir)
	sealed, err := s2.OpenSealed(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sealed.Take().RawFrames != 9 { // 3 gap + 2 frames + 4 final gap
		t.Fatalf("sealed raw=%d", sealed.Take().RawFrames)
	}
	// Explicit discard is the only removal path: nothing expired on its own.
	if _, err := os.Stat(filepath.Join(dir, m.ID, "pcm.bin")); err != nil {
		t.Fatal(err)
	}
}

func TestPrefixCorruptSealRecovery(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	m := create(t, s, 1)
	if _, err := s.Append(alice, m.ID, 0, timing(2, 1, 0, 0), pcmBytes(2, 1, 0.5)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Seal(alice, m.ID, SealOptions{}); err != nil {
		t.Fatal(err)
	}
	sealPath := filepath.Join(dir, m.ID, "seal.json")
	if err := os.WriteFile(sealPath, []byte("{torn"), 0600); err != nil {
		t.Fatal(err)
	}
	s2 := openStore(t, dir)
	if _, err := s2.OpenSealed(alice, m.ID); !errors.Is(err, ErrNotSealed) {
		t.Fatalf("corrupt seal must not open as sealed: %v", err)
	}
	md, err := s2.Recover(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if md.Sealed || md.Blocks != 1 || !md.Incomplete {
		t.Fatalf("recovered after corrupt seal: %+v", md)
	}
	if _, err := os.Stat(sealPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid seal must be removed by recovery: %v", err)
	}
	if _, err := s2.Seal(alice, m.ID, SealOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.OpenSealed(alice, m.ID); err != nil {
		t.Fatal(err)
	}
}

// TestCreateLiveAndTotalCaps proves Create refuses past the live-entry cap
// for an owner and past the total spool PCM cap, by name.
func TestCreateLiveAndTotalCaps(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	for i := 0; i < MaxLiveEntriesPerOwner; i++ {
		create(t, s, 1)
	}
	if _, err := s.Create(testSpec(1)); !errors.Is(err, ErrSpoolFull) {
		t.Fatalf("create past live cap: %v, want spool-full", err)
	}
	// Another owner is unaffected by alice's live entries.
	bobSpec := testSpec(1)
	bobSpec.Owner = "bob"
	if _, err := s.Create(bobSpec); err != nil {
		t.Fatalf("create for bob under his own cap: %v", err)
	}

	dir2 := t.TempDir()
	s2 := openStore(t, dir2)
	old := maxSpoolPCMBytes
	oldEntry := maxEntryPCMBytes
	maxSpoolPCMBytes = 1024
	maxEntryPCMBytes = 1024
	defer func() { maxSpoolPCMBytes = old; maxEntryPCMBytes = oldEntry }()
	m := create(t, s2, 1)
	for seq := uint64(0); seq < 2; seq++ {
		if _, err := s2.Append(alice, m.ID, seq, timing(128, 1, 0, int64(seq*128)), pcmBytes(128, 1, 0.5)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s2.Append(alice, m.ID, 2, timing(128, 1, 0, 256), pcmBytes(128, 1, 0.5)); err == nil {
		t.Fatal("append past total spool cap accepted")
	} else if le := limitError(t, err); le.Limit != "spool-pcm" {
		t.Fatalf("total cap limit = %q, want spool-pcm (err=%v)", le.Limit, err)
	}
	if _, err := s2.Create(testSpec(1)); !errors.Is(err, ErrSpoolFull) {
		t.Fatalf("create past total cap: %v, want spool-full", err)
	}
}

// TestAppendBlockCap proves an entry stops at the block cap by name.
func TestAppendBlockCap(t *testing.T) {
	s := openStore(t, t.TempDir())
	old := maxBlocksPerEntry
	maxBlocksPerEntry = 3
	defer func() { maxBlocksPerEntry = old }()
	m := create(t, s, 1)
	for seq := uint64(0); seq < 3; seq++ {
		if _, err := s.Append(alice, m.ID, seq, timing(128, 1, 0, int64(seq*128)), pcmBytes(128, 1, 0.5)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Append(alice, m.ID, 3, timing(128, 1, 0, 384), pcmBytes(128, 1, 0.5)); err == nil {
		t.Fatal("append past block cap accepted")
	} else if le := limitError(t, err); le.Limit != "blocks" {
		t.Fatalf("block cap limit = %q, want blocks (err=%v)", le.Limit, err)
	}
}

// TestListByOwner proves List returns only the caller's entries with state.
func TestListByOwner(t *testing.T) {
	s := openStore(t, t.TempDir())
	a := create(t, s, 1)
	bSpec := testSpec(2)
	bSpec.Owner = "bob"
	bob := Caller{Project: alice.Project, Owner: "bob"}
	b, err := s.Create(bSpec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(alice, a.ID, 0, timing(128, 1, 0, 0), pcmBytes(128, 1, 0.5)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Seal(alice, a.ID, SealOptions{}); err != nil {
		t.Fatal(err)
	}
	list, err := s.List(alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != a.ID || !list[0].Sealed || list[0].State != "sealed" {
		t.Fatalf("alice list = %+v, want her one sealed entry", list)
	}
	list, err = s.List(bob)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != b.ID {
		t.Fatalf("bob list = %+v, want his one entry", list)
	}
}

// TestSealEvictsCache proves the in-memory entry cache drops a sealed entry
// and the headroom/metadata/list paths after a seal do not reload it.
func TestSealEvictsCache(t *testing.T) {
	s := openStore(t, t.TempDir())
	m := create(t, s, 1)
	if _, err := s.Append(alice, m.ID, 0, timing(128, 1, 0, 0), pcmBytes(128, 1, 0.5)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Seal(alice, m.ID, SealOptions{}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	_, cached := s.entries[m.ID]
	s.mu.Unlock()
	if cached {
		t.Fatal("sealed entry still in cache after Seal")
	}
	// The seal handler's next calls (Headroom, then Metadata/List) must not
	// reload and recache the sealed entry: headroom is zero by definition
	// and the summary serves the rest.
	if head, err := s.Headroom(alice, m.ID); err != nil || head.RemainingRawFrames != 0 || head.RemainingPCMBytes != 0 {
		t.Fatalf("sealed headroom = %+v, %v; want zero", head, err)
	}
	if _, err := s.Metadata(alice, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.List(alice); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	_, cached = s.entries[m.ID]
	s.mu.Unlock()
	if cached {
		t.Fatal("sealed entry recached by Headroom/Metadata/List after Seal")
	}
}

// TestPartialTimingWrite proves a failed timing WriteAt truncates the log
// back to the committed prefix (or marks the entry torn when the truncate
// also fails), so Seal never seals over a torn tail left in memory-clean
// state, and Recover keeps a seal that matches the repaired data.
func TestPartialTimingWrite(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	m := create(t, s, 1)
	if _, err := s.Append(alice, m.ID, 0, timing(128, 1, 0, 0), pcmBytes(128, 1, 0.5)); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("write failed partway")
	s.writeAtFile = func(f *os.File, b []byte, off int64) (int, error) {
		if strings.Contains(f.Name(), "timing.log") {
			n, _ := f.WriteAt(b[:len(b)/2], off)
			return n, boom
		}
		return f.WriteAt(b, off)
	}
	if _, err := s.Append(alice, m.ID, 1, timing(128, 1, 0, 128), pcmBytes(128, 1, 0.25)); !errors.Is(err, boom) {
		t.Fatalf("partial timing append: %v", err)
	}
	s.writeAtFile = nil
	// The partial record was truncated back: a legal seal succeeds and a
	// fresh store sees exactly the first block.
	if _, err := s.Seal(alice, m.ID, SealOptions{}); err != nil {
		t.Fatalf("seal after truncated partial write: %v", err)
	}
	s2 := openStore(t, dir)
	r, err := s2.OpenCommitted(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Take().Blocks) != 1 {
		t.Fatalf("blocks after partial write = %d, want 1", len(r.Take().Blocks))
	}
}

// TestTornTailAfterSealRecoverKeepsSeal proves a crash that leaves a torn
// tail after a seal was written keeps that seal: OpenSealed refuses while
// torn, Recover truncates the tail, and the seal matches again.
func TestTornTailAfterSealRecoverKeepsSeal(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	m := create(t, s, 1)
	if _, err := s.Append(alice, m.ID, 0, timing(128, 1, 0, 0), pcmBytes(128, 1, 0.5)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Seal(alice, m.ID, SealOptions{}); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash leaving a torn tail after the seal was written.
	logPath := filepath.Join(dir, m.ID, "timing.log")
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte{0xFF, 0xFF, 0xFF, 0xFF, 'x'})
	f.Close()

	s2 := openStore(t, dir)
	if _, err := s2.OpenSealed(alice, m.ID); err == nil {
		t.Fatal("torn sealed entry opened as sealed")
	}
	md, err := s2.Recover(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !md.Sealed || md.Blocks != 1 {
		t.Fatalf("recover after torn tail = %+v, want sealed with 1 block (seal kept)", md)
	}
	if _, err := s2.OpenSealed(alice, m.ID); err != nil {
		t.Fatalf("seal not kept after recover: %v", err)
	}
}

// TestCreateSyncsStoreDir proves a failed parent-directory sync fails
// Create and removes the half-created entry.
func TestCreateSyncsStoreDir(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	boom := errors.New("sync store dir failed")
	s.syncDirHook = func(name string) error {
		if name == "." {
			return boom
		}
		return nil
	}
	if _, err := s.Create(testSpec(1)); !errors.Is(err, boom) {
		t.Fatalf("create with failing dir sync: %v, want %v", err, boom)
	}
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(des) != 0 {
		t.Fatalf("failed create left entries behind: %v", des)
	}
}

// TestPartialTimingWriteTornSealRefusedUntilRecover proves that when a
// partial timing write cannot be rolled back (the truncate fails because
// the hook closed the file), the in-memory entry is torn: Seal and Append
// refuse with ErrCorrupt until Recover truncates the tail, after which
// Seal succeeds over the verified prefix.
func TestPartialTimingWriteTornSealRefusedUntilRecover(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	m := create(t, s, 1)
	if _, err := s.Append(alice, m.ID, 0, timing(128, 1, 0, 0), pcmBytes(128, 1, 0.5)); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, m.ID, "timing.log")
	before, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("write failed partway")
	s.writeAtFile = func(f *os.File, b []byte, off int64) (int, error) {
		if strings.Contains(f.Name(), "timing.log") {
			n, _ := f.WriteAt(b[:len(b)/2], off)
			// Closing the file makes Append's rollback Truncate fail,
			// which must mark the entry torn instead of sealing over it.
			_ = f.Close()
			return n, boom
		}
		return f.WriteAt(b, off)
	}
	if _, err := s.Append(alice, m.ID, 1, timing(128, 1, 0, 128), pcmBytes(128, 1, 0.25)); !errors.Is(err, boom) {
		t.Fatalf("partial timing append: %v", err)
	}
	s.writeAtFile = nil
	after, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() <= before.Size() {
		t.Fatalf("torn tail bytes vanished: timing.log %d -> %d bytes", before.Size(), after.Size())
	}
	if _, err := s.Seal(alice, m.ID, SealOptions{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("seal over torn tail: %v, want ErrCorrupt", err)
	}
	if _, err := s.Append(alice, m.ID, 1, timing(128, 1, 0, 128), pcmBytes(128, 1, 0.25)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("append to torn entry: %v, want ErrCorrupt", err)
	}
	md, err := s.Recover(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if md.Blocks != 1 || md.Sealed {
		t.Fatalf("recover after torn partial write = %+v, want open prefix of 1 block", md)
	}
	if _, err := s.Seal(alice, m.ID, SealOptions{}); err != nil {
		t.Fatalf("seal after recover: %v", err)
	}
	sealed, err := s.OpenSealed(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sealed.Take().Blocks) != 1 {
		t.Fatalf("sealed blocks = %d, want 1", len(sealed.Take().Blocks))
	}
}

// TestHeadroomAccountsBlocksAndSpoolCaps proves RemainingSeconds stops at
// the block cap and at the spool-wide PCM cap, not only at the per-entry
// frame/PCM limits, so the client is not promised time it cannot record.
func TestHeadroomAccountsBlocksAndSpoolCaps(t *testing.T) {
	s := openStore(t, t.TempDir())
	oldBlocks := maxBlocksPerEntry
	maxBlocksPerEntry = 3
	defer func() { maxBlocksPerEntry = oldBlocks }()
	m := create(t, s, 1)
	for seq := uint64(0); seq < 3; seq++ {
		if _, err := s.Append(alice, m.ID, seq, timing(128, 1, 0, int64(seq*128)), pcmBytes(128, 1, 0.5)); err != nil {
			t.Fatal(err)
		}
	}
	head, err := s.Headroom(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if head.RemainingSeconds != 0 {
		t.Fatalf("headroom at block cap: %+v, want RemainingSeconds 0", head)
	}
	if head.RemainingRawFrames == 0 {
		t.Fatalf("headroom at block cap zeroed frame allowance: %+v", head)
	}

	s2 := openStore(t, t.TempDir())
	oldSpool := maxSpoolPCMBytes
	oldEntry := maxEntryPCMBytes
	maxSpoolPCMBytes = 1024
	maxEntryPCMBytes = 1024
	defer func() { maxSpoolPCMBytes = oldSpool; maxEntryPCMBytes = oldEntry }()
	m2 := create(t, s2, 1)
	for seq := uint64(0); seq < 2; seq++ {
		if _, err := s2.Append(alice, m2.ID, seq, timing(128, 1, 0, int64(seq*128)), pcmBytes(128, 1, 0.5)); err != nil {
			t.Fatal(err)
		}
	}
	head, err = s2.Headroom(alice, m2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if head.RemainingSeconds != 0 {
		t.Fatalf("headroom at spool PCM cap: %+v, want RemainingSeconds 0", head)
	}
}

// TestCreateCapsTotalEntriesPerOwner proves sealing empty entries cannot
// grow the spool without bound: past the total per-owner entry cap Create
// refuses by name even though no live entries remain.
func TestCreateCapsTotalEntriesPerOwner(t *testing.T) {
	s := openStore(t, t.TempDir())
	refused := false
	for i := 0; i < 64 && !refused; i++ {
		m, err := s.Create(testSpec(1))
		if errors.Is(err, ErrSpoolFull) {
			refused = true
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Seal(alice, m.ID, SealOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if !refused {
		t.Fatal("create+seal-empty loop never hit the total entry cap")
	}
}

// TestTimingSyncFailureTornSealRefusedUntilRecover is the sync-failure
// sibling of TestPartialTimingWriteTornSealRefusedUntilRecover: when the
// timing sync fails and the rollback Truncate also fails (the hook
// closed the file), the entry is torn, so Seal and Append refuse with
// ErrCorrupt until Recover, after which Seal succeeds over the prefix.
func TestTimingSyncFailureTornSealRefusedUntilRecover(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	m := create(t, s, 1)
	if _, err := s.Append(alice, m.ID, 0, timing(128, 1, 0, 0), pcmBytes(128, 1, 0.5)); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("timing sync failed")
	s.syncFile = func(f *os.File) error {
		if strings.Contains(f.Name(), "timing.log") {
			_ = f.Close()
			return boom
		}
		return f.Sync()
	}
	if _, err := s.Append(alice, m.ID, 1, timing(128, 1, 0, 128), pcmBytes(128, 1, 0.25)); !errors.Is(err, boom) {
		t.Fatalf("append with failing timing sync: %v, want %v", err, boom)
	}
	s.syncFile = nil
	if _, err := s.Seal(alice, m.ID, SealOptions{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("seal over torn tail after failed timing sync: %v, want ErrCorrupt", err)
	}
	if _, err := s.Append(alice, m.ID, 1, timing(128, 1, 0, 128), pcmBytes(128, 1, 0.25)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("append to torn entry after failed timing sync: %v, want ErrCorrupt", err)
	}
	md, err := s.Recover(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if md.Blocks != 1 || md.Sealed {
		t.Fatalf("recover after torn timing sync = %+v, want open prefix of 1 block", md)
	}
	if _, err := s.Seal(alice, m.ID, SealOptions{}); err != nil {
		t.Fatalf("seal after recover: %v", err)
	}
	sealed, err := s.OpenSealed(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sealed.Take().Blocks) != 1 {
		t.Fatalf("sealed blocks = %d, want 1", len(sealed.Take().Blocks))
	}
}

// TestAppendSealedAnswersFromSummaryWithoutLoading proves Append on a
// sealed entry answers ErrSealed from the summary: corrupting the PCM
// on disk after sealing must not change the answer (a load would hash
// the entry and answer sequence-gap or corrupt instead).
func TestAppendSealedAnswersFromSummaryWithoutLoading(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	m := create(t, s, 1)
	if _, err := s.Append(alice, m.ID, 0, timing(128, 1, 0, 0), pcmBytes(128, 1, 0.5)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Seal(alice, m.ID, SealOptions{}); err != nil {
		t.Fatal(err)
	}
	pcmPath := filepath.Join(dir, m.ID, "pcm.bin")
	data, err := os.ReadFile(pcmPath)
	if err != nil {
		t.Fatal(err)
	}
	data[0] ^= 0xff
	if err := os.WriteFile(pcmPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(alice, m.ID, 1, timing(128, 1, 0, 128), pcmBytes(128, 1, 0.25)); !errors.Is(err, ErrSealed) {
		t.Fatalf("append on sealed entry: %v, want ErrSealed from the summary", err)
	}
}

// TestCreateRefusesWhenFullTakeCannotFit proves Create refuses an open
// whose full take could not fit in the spool-wide PCM cap, instead of
// letting it be cut off part-way with limit-spool-pcm. The refusal
// names publishing only for publication purposes; analysis entries
// (which never publish) are told to discard.
func TestCreateRefusesWhenFullTakeCannotFit(t *testing.T) {
	s := openStore(t, t.TempDir())
	old := maxSpoolPCMBytes
	maxSpoolPCMBytes = MaxPCMBytes + 256
	defer func() { maxSpoolPCMBytes = old }()
	bobSpec := testSpec(1)
	bobSpec.Owner = "bob"
	bob := Caller{Project: alice.Project, Owner: "bob"}
	bm, err := s.Create(bobSpec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(bob, bm.ID, 0, timing(128, 1, 0, 0), pcmBytes(128, 1, 0.5)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(testSpec(1)); !errors.Is(err, ErrSpoolFull) {
		t.Fatalf("create whose full take cannot fit spool cap: %v, want ErrSpoolFull", err)
	} else if !strings.Contains(err.Error(), "publish or discard") {
		t.Fatalf("publication refusal should name publish or discard: %v", err)
	}
	analysis := testSpec(1)
	analysis.Purpose = "transcription"
	if _, err := s.Create(analysis); !errors.Is(err, ErrSpoolFull) {
		t.Fatalf("create analysis entry whose full take cannot fit: %v, want ErrSpoolFull", err)
	} else if !strings.Contains(err.Error(), "discard") || strings.Contains(err.Error(), "publish") {
		t.Fatalf("analysis refusal should name discard only, not publish: %v", err)
	}
}

// webjsTiming is the block shape host/web/capture.js produces: 13-digit
// Date.now() epochs, a nonzero output latency, stereo at 48 kHz.
func webjsTiming(frames int, raw uint64) capture.Block {
	return capture.Block{
		EngineEpoch: 1, DeviceEpoch: 1765500000000, EngineFrame: int64(raw), DeviceFrame: raw,
		InputPosition: capture.DevicePosition{Frequency: 48000}, OutputPosition: capture.DevicePosition{Frequency: 48000},
		SampleRate: 48000, Period: 128, Frames: frames, OutputLatencyNano: 21333333,
		Calibration: capture.Calibration{DeviceEpoch: 1765500000000}, Layout: capture.LayoutStereo,
	}
}

// publishBodyForTest recomputes the exact core import body for a take of
// n webjs blocks, independently of the store's running budget.
func publishBodyForTest(m Manifest, n int) int64 {
	var blocks []Block
	off := 0
	for i := 0; i < n; i++ {
		blocks = append(blocks, Block{Timing: webjsTiming(128, uint64(i*128)), RawFrame: uint64(i * 128), Offset: off, Length: 1024})
		off += 1024
	}
	blocksJSON, err := json.Marshal(blocks)
	if err != nil {
		panic(err)
	}
	captureID, _ := json.Marshal(m.ID)
	revision, _ := json.Marshal(m.Revision)
	sourceRevision, _ := json.Marshal(m.SourceRevision)
	track, _ := json.Marshal(m.Track)
	scene, _ := json.Marshal(m.Scene)
	head := fmt.Sprintf(`{"action":"import","revision":%s,"source_revision":%s,"track":%s,"scene":%s,"capture":{"captureId":%s,"id":%s,"sampleRate":%d,"channels":%d,"rawFrames":%d,"incomplete":%t,"blocks":%s,"pcm":"`,
		revision, sourceRevision, track, scene, captureID, captureID, m.Rate, m.Channels, n*128, false, blocksJSON)
	return int64(len(head)) + int64(((off+2)/3)*4) + 3
}

// TestPublishBodyBudgetStopsRecording proves a publication take stops
// at the running publish-body budget with limit-publish-body, well
// before the PCM/frame caps, that the budget is rebuilt at Open from
// the timing records, and that Headroom stops promising time there.
func TestPublishBodyBudgetStopsRecording(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	const n = 200
	template := Manifest{ID: "0123456789abcdef0123456789abcdef", Revision: "rev-12", SourceRevision: "src-9", Track: "vocal", Scene: "verse", Rate: 48000, Channels: 2}
	limit := publishBodyForTest(template, n) - 1
	spec := testSpec(2)
	spec.PublishBodyLimit = limit
	m, err := s.Create(spec)
	if err != nil {
		t.Fatal(err)
	}
	head, err := s.Headroom(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if head.RemainingPublishBodyBytes <= 0 || head.RemainingPublishBodyBytes >= limit {
		t.Fatalf("headroom publish remainder at open = %d, want in (0,%d)", head.RemainingPublishBodyBytes, limit)
	}
	pcm := pcmBytes(128, 2, 0.25)
	var stopErr error
	committed := 0
	for seq := uint64(0); ; seq++ {
		if _, err := s.Append(alice, m.ID, seq, webjsTiming(128, seq*128), pcm); err != nil {
			stopErr = err
			break
		}
		committed++
		if committed > n {
			t.Fatalf("appended %d blocks, publish budget never fired", committed)
		}
	}
	le := limitError(t, stopErr)
	if le.Limit != "publish-body" {
		t.Fatalf("stopping limit = %q, want publish-body (err=%v)", le.Limit, stopErr)
	}
	if le.LimitValue != uint64(limit) || le.Attempted <= uint64(limit) {
		t.Fatalf("limit error = %+v, want limit %d attempted over it", le, limit)
	}
	if committed >= n {
		t.Fatalf("committed %d blocks, want fewer than the %d the limit was sized past", committed, n)
	}
	md, err := s.Metadata(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if md.PCMBytes >= MaxPCMBytes || md.RawFrames >= MaxRawFrames {
		t.Fatalf("publish budget fired only at a PCM/frame cap: %+v", md)
	}
	head, err = s.Headroom(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if head.RemainingSeconds != 0 {
		t.Fatalf("headroom after publish budget stop = %+v, want RemainingSeconds 0", head)
	}
	// The budget is rebuilt at Open from the decoded timing records.
	s2 := openStore(t, dir)
	if _, err := s2.Append(alice, m.ID, uint64(committed), webjsTiming(128, uint64(committed*128)), pcm); err == nil {
		t.Fatal("append after reopen accepted past the publish budget")
	} else if le2 := limitError(t, err); le2.Limit != "publish-body" {
		t.Fatalf("append after reopen limit = %q, want publish-body (err=%v)", le2.Limit, err)
	}
	if _, err := s2.Seal(alice, m.ID, SealOptions{}); err != nil {
		t.Fatal(err)
	}
	sealed, err := s2.OpenSealed(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sealed.Take().Blocks) != committed {
		t.Fatalf("sealed blocks = %d, want committed %d", len(sealed.Take().Blocks), committed)
	}
	if got := publishBodyForTest(m, committed); got > limit {
		t.Fatalf("sealed publish body = %d, want <= budget %d", got, limit)
	}
}

// TestPublishBodyBudgetUnlimitedForAnalysis proves an entry without a
// publish budget (limit 0, as the browser passes for analysis purposes)
// is not stopped by the publish-body budget.
func TestPublishBodyBudgetUnlimitedForAnalysis(t *testing.T) {
	s := openStore(t, t.TempDir())
	spec := testSpec(2)
	spec.Purpose = "transcription"
	spec.PublishBodyLimit = 0
	m, err := s.Create(spec)
	if err != nil {
		t.Fatal(err)
	}
	pcm := pcmBytes(128, 2, 0.25)
	for seq := uint64(0); seq < 250; seq++ {
		if _, err := s.Append(alice, m.ID, seq, webjsTiming(128, seq*128), pcm); err != nil {
			t.Fatalf("analysis append %d refused: %v", seq, err)
		}
	}
	head, err := s.Headroom(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if head.RemainingPublishBodyBytes != -1 {
		t.Fatalf("unlimited headroom publish remainder = %d, want -1 (no budget)", head.RemainingPublishBodyBytes)
	}
}

// TestCreateAndAppendOwnerPCMCap proves one owner is bounded well
// below the shared spool cap: Create refuses when a full take could
// not fit under the per-owner cap, and Append refuses past it by name.
func TestCreateAndAppendOwnerPCMCap(t *testing.T) {
	s := openStore(t, t.TempDir())
	oldOwner := maxOwnerPCMBytes
	oldEntry := maxEntryPCMBytes
	maxOwnerPCMBytes = 1024
	maxEntryPCMBytes = 512
	defer func() { maxOwnerPCMBytes = oldOwner; maxEntryPCMBytes = oldEntry }()
	m := create(t, s, 1)
	for seq := uint64(0); seq < 2; seq++ {
		if _, err := s.Append(alice, m.ID, seq, timing(128, 1, 0, int64(seq*128)), pcmBytes(128, 1, 0.5)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Append(alice, m.ID, 2, timing(128, 1, 0, 256), pcmBytes(128, 1, 0.5)); err == nil {
		t.Fatal("append past per-owner PCM cap accepted")
	} else if le := limitError(t, err); le.Limit != "owner-pcm" {
		t.Fatalf("per-owner cap limit = %q, want owner-pcm (err=%v)", le.Limit, err)
	}
	if _, err := s.Create(testSpec(1)); !errors.Is(err, ErrSpoolFull) {
		t.Fatalf("create past per-owner PCM fit: %v, want ErrSpoolFull", err)
	}
}

// nativeTiming is the fully-populated stereo block shape the native
// capture path produces (valid positions/timestamps/latencies and a
// calibration), whose per-block JSON is far wider than a zero block.
func nativeTiming(frames int, raw uint64) capture.Block {
	return capture.Block{
		EngineEpoch: 1, DeviceEpoch: 1, EngineFrame: 86_400_000 + int64(raw), DeviceFrame: 172_800_000 + raw,
		InputPosition:  capture.DevicePosition{Position: 172_800_000 + raw, Frequency: 48000, Valid: true},
		OutputPosition: capture.DevicePosition{Position: 172_800_000 + raw, Frequency: 48000, Valid: true},
		InputTime:      capture.Timestamp{Nano: 1_765_000_000_000_000_000, Valid: true, Domain: 1, Reference: 1},
		OutputTime:     capture.Timestamp{Nano: 1_765_000_000_000_000_000, Valid: true, Domain: 1, Reference: 1},
		SampleRate:     48000, Period: 128, Frames: frames,
		InputLatencyNano: 10_666_666, OutputLatencyNano: 42_666_666,
		InputLatencyValid: true, OutputLatencyValid: true,
		Calibration: capture.Calibration{DeviceEpoch: 1, RemainingFrames: 4800, Valid: true},
		Layout:      capture.LayoutStereo,
	}
}

// TestHeadroomAtOpenDoesNotOverpromisePublishBudget proves the open-time
// RemainingSeconds (no blocks yet) never promises more recording than
// the publish budget actually allows for a wide native block shape: at
// open the estimate must use a worst-case per-block JSON, not a zero
// block's. It must still promise a substantial part of the take.
func TestHeadroomAtOpenDoesNotOverpromisePublishBudget(t *testing.T) {
	s := openStore(t, t.TempDir())
	const n = 200
	template := Manifest{ID: "0123456789abcdef0123456789abcdef", Revision: "rev-12", SourceRevision: "src-9", Track: "vocal", Scene: "verse", Rate: 48000, Channels: 2}
	limit := publishBodyForTest(template, n) - 1
	spec := testSpec(2)
	spec.PublishBodyLimit = limit
	m, err := s.Create(spec)
	if err != nil {
		t.Fatal(err)
	}
	head, err := s.Headroom(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if head.RemainingSeconds <= 0 {
		t.Fatalf("headroom at open = %+v, want a positive promise", head)
	}
	openPromise := head.RemainingSeconds
	pcm := pcmBytes(128, 2, 0.25)
	committed := 0
	for seq := uint64(0); ; seq++ {
		if _, err := s.Append(alice, m.ID, seq, nativeTiming(128, seq*128), pcm); err != nil {
			le := limitError(t, err)
			if le.Limit != "publish-body" {
				t.Fatalf("stopping limit = %q, want publish-body (err=%v)", le.Limit, err)
			}
			break
		}
		committed++
		if committed > n {
			t.Fatalf("appended %d blocks, publish budget never fired", committed)
		}
	}
	actualSeconds := float64(committed*128) / 48000
	t.Logf("open promise %.4fs, native shape actually records %d blocks (%.4fs)", openPromise, committed, actualSeconds)
	if openPromise > actualSeconds {
		t.Fatalf("headroom at open promised %.4fs but only %.4fs (%d blocks) is recordable under the publish budget", openPromise, actualSeconds, committed)
	}
	if openPromise < actualSeconds*0.5 {
		t.Fatalf("headroom at open promised %.4fs, implausibly below the %.4fs actually recordable", openPromise, actualSeconds)
	}
}

// TestCreateReservesLiveAllowanceSpoolWide proves Finding 5 spool-wide:
// with room for one more full take, a second owner opening at once is
// refused (the first live entry's unused allowance is reserved), and
// the first entry's headroom still promises its own full allowance.
func TestCreateReservesLiveAllowanceSpoolWide(t *testing.T) {
	saveS, saveE := maxSpoolPCMBytes, maxEntryPCMBytes
	maxSpoolPCMBytes, maxEntryPCMBytes = 1024*12, 1024*8
	defer func() { maxSpoolPCMBytes, maxEntryPCMBytes = saveS, saveE }()
	s := openStore(t, t.TempDir())
	c := Caller{"demo-song", "c"}
	spc := testSpec(2)
	spc.Owner = "c"
	mc, err := s.Create(spc)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if _, err := s.Append(c, mc.ID, uint64(i), webjsTiming(128, uint64(i*128)), pcmBytes(128, 2, 0.1)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Seal(c, mc.ID, SealOptions{}); err != nil {
		t.Fatal(err)
	}
	// 4 KiB sealed committed; room for exactly one more 8 KiB take.
	ca := Caller{"demo-song", "a"}
	spa := testSpec(2)
	spa.Owner = "a"
	ma, err := s.Create(spa)
	if err != nil {
		t.Fatal(err)
	}
	head, err := s.Headroom(ca, ma.ID)
	if err != nil {
		t.Fatal(err)
	}
	if head.RemainingSpoolPCMBytes != 8192 {
		t.Fatalf("headroom spool bytes at open = %d, want its own reserved 8192", head.RemainingSpoolPCMBytes)
	}
	if head.RemainingSeconds <= 0 {
		t.Fatalf("headroom at open = %+v, want positive seconds for its reserved allowance", head)
	}
	spb := testSpec(2)
	spb.Owner = "b"
	if _, err := s.Create(spb); !errors.Is(err, ErrSpoolFull) {
		t.Fatalf("second concurrent create: %v, want ErrSpoolFull (first take's allowance is reserved)", err)
	}
	// The admitted take really can record its full allowance.
	for i := 0; i < 8; i++ {
		if _, err := s.Append(ca, ma.ID, uint64(i), webjsTiming(128, uint64(i*128)), pcmBytes(128, 2, 0.1)); err != nil {
			t.Fatalf("admitted take append %d: %v, want its full 8 KiB recorded", i, err)
		}
	}
}

// TestCreateReservesLiveAllowancePerOwner proves Finding 5 per-owner:
// one owner's live entry reserves its unused allowance against the
// per-owner cap, so a second concurrent entry for the same owner is
// refused until the first is sealed; sealing releases the reservation.
func TestCreateReservesLiveAllowancePerOwner(t *testing.T) {
	saveO, saveE := maxOwnerPCMBytes, maxEntryPCMBytes
	maxOwnerPCMBytes, maxEntryPCMBytes = 1024*12, 1024*8
	defer func() { maxOwnerPCMBytes, maxEntryPCMBytes = saveO, saveE }()
	s := openStore(t, t.TempDir())
	m1 := create(t, s, 2)
	if _, err := s.Create(testSpec(2)); !errors.Is(err, ErrSpoolFull) {
		t.Fatalf("second live entry for same owner: %v, want ErrSpoolFull (first entry's allowance reserved per-owner)", err)
	}
	if _, err := s.Seal(alice, m1.ID, SealOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(testSpec(2)); err != nil {
		t.Fatalf("create after sealing first entry: %v, want admitted (reservation released)", err)
	}
}

// TestCreateDefaultCapsAdmitNormalSession proves the reservation does
// not refuse a normal session under the default caps: two takes open
// at once are admitted, and one owner can hold MaxLiveEntriesPerOwner
// (4) takes open at once — the live-entry cap, not the PCM reservation
// (4 x 64 MiB = 256 MiB of the 1 GiB per-owner cap), is the limit.
func TestCreateDefaultCapsAdmitNormalSession(t *testing.T) {
	s := openStore(t, t.TempDir())
	first := create(t, s, 2)
	bobSpec := testSpec(2)
	bobSpec.Owner = "bob"
	second, err := s.Create(bobSpec)
	if err != nil {
		t.Fatalf("second owner's concurrent take under default caps: %v, want admitted", err)
	}
	_ = first
	_ = second
	// Count how many takes one owner can hold open under default caps.
	s2 := openStore(t, t.TempDir())
	open := 0
	for {
		if _, err := s2.Create(testSpec(2)); err != nil {
			if !errors.Is(err, ErrSpoolFull) {
				t.Fatal(err)
			}
			break
		}
		open++
		if open > MaxLiveEntriesPerOwner+2 {
			t.Fatalf("owner held %d open takes, past the live cap %d", open, MaxLiveEntriesPerOwner)
		}
	}
	t.Logf("one owner can hold %d takes open under default caps", open)
	if open != MaxLiveEntriesPerOwner {
		t.Fatalf("open takes per owner = %d, want %d (the live-entry cap)", open, MaxLiveEntriesPerOwner)
	}
}

// TestDiskOnlyEntriesDoNotReserve proves Finding 2's restart half: entries
// that only exist on disk after a restart hold no full-take reservation, so
// a fresh owner can still open; entries in use in this process do reserve,
// and the refusal names them.
func TestDiskOnlyEntriesDoNotReserve(t *testing.T) {
	saveS, saveE := maxSpoolPCMBytes, maxEntryPCMBytes
	maxSpoolPCMBytes, maxEntryPCMBytes = 12*1024, 8*1024
	defer func() { maxSpoolPCMBytes, maxEntryPCMBytes = saveS, saveE }()
	dir := t.TempDir()
	s := openStore(t, dir)
	spa := testSpec(2)
	spa.Owner = "a"
	ma, err := s.Create(spa)
	if err != nil {
		t.Fatal(err)
	}
	spb := testSpec(2)
	spb.Owner = "b"
	if _, err := s.Create(spb); !errors.Is(err, ErrSpoolFull) {
		t.Fatalf("second in-use create: %v, want ErrSpoolFull", err)
	} else if !strings.Contains(err.Error(), ma.ID) {
		t.Fatalf("spool-full refusal does not name reservation holder %s: %v", ma.ID, err)
	}
	// After a restart ma is disk-only and reserves nothing beyond its
	// committed bytes (zero), so b fits.
	s2 := openStore(t, dir)
	mb, err := s2.Create(spb)
	if err != nil {
		t.Fatalf("create after restart with disk-only entry: %v, want admitted", err)
	}
	// b now holds the reservation in this process; c is refused by name.
	spc := testSpec(2)
	spc.Owner = "c"
	if _, err := s2.Create(spc); !errors.Is(err, ErrSpoolFull) {
		t.Fatalf("third in-use create: %v, want ErrSpoolFull", err)
	} else if !strings.Contains(err.Error(), mb.ID) {
		t.Fatalf("spool-full refusal does not name reservation holder %s: %v", mb.ID, err)
	}
	// a is disk-only: headroom is the cap minus b's 8 KiB reservation
	// only (a itself reserves nothing).
	if head, err := s2.Headroom(Caller{alice.Project, "a"}, ma.ID); err != nil {
		t.Fatal(err)
	} else if head.RemainingSpoolPCMBytes != 4*1024 {
		t.Fatalf("disk-only entry headroom spool = %d, want 4096 (cap minus b's reservation only)", head.RemainingSpoolPCMBytes)
	}
}

// TestReserveForDiskOnlyEntry proves a disk-only entry reserves nothing
// until it is marked in use, and marking checks the same full-take fit.
func TestReserveForDiskOnlyEntry(t *testing.T) {
	saveS, saveE := maxSpoolPCMBytes, maxEntryPCMBytes
	maxSpoolPCMBytes, maxEntryPCMBytes = 12*1024, 8*1024
	defer func() { maxSpoolPCMBytes, maxEntryPCMBytes = saveS, saveE }()
	dir := t.TempDir()
	s := openStore(t, dir)
	spa := testSpec(2)
	spa.Owner = "a"
	ma, err := s.Create(spa)
	if err != nil {
		t.Fatal(err)
	}
	s2 := openStore(t, dir)
	spb := testSpec(2)
	spb.Owner = "b"
	mb, err := s2.Create(spb)
	if err != nil {
		t.Fatal(err)
	}
	ca := Caller{alice.Project, "a"}
	if err := s2.Reserve(ca, ma.ID); !errors.Is(err, ErrSpoolFull) {
		t.Fatalf("reserve disk-only entry past fit: %v, want ErrSpoolFull", err)
	} else if !strings.Contains(err.Error(), mb.ID) {
		t.Fatalf("reserve refusal does not name holder %s: %v", mb.ID, err)
	}
	if err := s2.Discard(Caller{alice.Project, "b"}, mb.ID); err != nil {
		t.Fatal(err)
	}
	if err := s2.Reserve(ca, ma.ID); err != nil {
		t.Fatalf("reserve after holder discarded: %v, want admitted", err)
	}
	if err := s2.Reserve(ca, ma.ID); err != nil {
		t.Fatalf("reserve idempotent: %v", err)
	}
}

// TestReleaseDropsReservation proves Release drops a full-take
// reservation under the store lock: an entry another take could not
// fit alongside becomes fittable again, and Release is idempotent.
func TestReleaseDropsReservation(t *testing.T) {
	saveS, saveE := maxSpoolPCMBytes, maxEntryPCMBytes
	maxSpoolPCMBytes, maxEntryPCMBytes = 12*1024, 8*1024
	defer func() { maxSpoolPCMBytes, maxEntryPCMBytes = saveS, saveE }()
	s := openStore(t, t.TempDir())
	spa := testSpec(2)
	spa.Owner = "a"
	ma, err := s.Create(spa)
	if err != nil {
		t.Fatal(err)
	}
	if !s.reserved[ma.ID] {
		t.Fatal("create did not reserve its entry")
	}
	spb := testSpec(2)
	spb.Owner = "b"
	if _, err := s.Create(spb); !errors.Is(err, ErrSpoolFull) {
		t.Fatalf("second create alongside reservation: %v, want ErrSpoolFull", err)
	}
	s.Release(ma.ID)
	if s.reserved[ma.ID] {
		t.Fatal("Release left the reservation in place")
	}
	s.Release(ma.ID)
	s.Release("00000000000000000000000000000000")
	mb, err := s.Create(spb)
	if err != nil {
		t.Fatalf("create after Release: %v, want admitted", err)
	}
	if !s.reserved[mb.ID] {
		t.Fatal("create after Release did not reserve its own entry")
	}
}

// TestRecoverUnsealNeverReserves proves Finding 2's fix: Recover only
// repairs. When a sealed entry's damaged seal no longer verifies it
// turns back to open with no reservation and no fit check, so the
// review list always shows it. Only Reserve (the handler recover's
// path, before it issues a token) checks the full-take fit.
func TestRecoverUnsealNeverReserves(t *testing.T) {
	saveS, saveE := maxSpoolPCMBytes, maxEntryPCMBytes
	maxSpoolPCMBytes, maxEntryPCMBytes = 12*1024, 8*1024
	defer func() { maxSpoolPCMBytes, maxEntryPCMBytes = saveS, saveE }()
	dir := t.TempDir()
	s := openStore(t, dir)
	cc := Caller{alice.Project, "c"}
	spc := testSpec(2)
	spc.Owner = "c"
	mc, err := s.Create(spc)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if _, err := s.Append(cc, mc.ID, uint64(i), webjsTiming(128, uint64(i*128)), pcmBytes(128, 2, 0.1)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Seal(cc, mc.ID, SealOptions{}); err != nil {
		t.Fatal(err)
	}
	ca := Caller{alice.Project, "a"}
	spa := testSpec(2)
	spa.Owner = "a"
	ma, err := s.Create(spa)
	if err != nil {
		t.Fatal(err)
	}
	// Damage c's seal digest only.
	p := filepath.Join(dir, mc.ID, sealName)
	b, _ := os.ReadFile(p)
	var rec sealRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	rec.Digest = "00" + rec.Digest[2:]
	b, _ = json.Marshal(rec)
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	md, err := s.Recover(cc, mc.ID)
	if err != nil {
		t.Fatalf("recover unsealing past spool fit: %v, want admitted (Recover never reserves)", err)
	}
	if md.Sealed {
		t.Fatalf("entry after unseal recover: sealed=true (%+v), want open", md)
	}
	if s.reserved[mc.ID] {
		t.Fatal("recover reserved a full take with no writer slot")
	}
	if err := s.Reserve(cc, mc.ID); !errors.Is(err, ErrSpoolFull) {
		t.Fatalf("reserve unsealed entry past spool fit: %v, want ErrSpoolFull", err)
	} else if !strings.Contains(err.Error(), ma.ID) {
		t.Fatalf("reserve refusal does not name holder %s: %v", ma.ID, err)
	} else if !strings.Contains(err.Error(), "idle") || !strings.Contains(err.Error(), "expire after 10 minutes") {
		t.Fatalf("spool-wide refusal does not say idle takes expire: %v", err)
	}
	if s.reserved[mc.ID] {
		t.Fatal("refused reserve left a reservation behind")
	}
	if err := s.Discard(ca, ma.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Reserve(cc, mc.ID); err != nil {
		t.Fatalf("reserve after holder discarded: %v, want admitted", err)
	}
	if !s.reserved[mc.ID] {
		t.Fatal("reserve after holder discarded did not reserve")
	}
	if _, err := s.Append(cc, mc.ID, 4, webjsTiming(128, 512), pcmBytes(128, 2, 0.1)); err != nil {
		t.Fatalf("append after unseal recover: %v", err)
	}
}

// TestHeadroomUsesRunningAverageBlockFrames proves Finding 3's block term:
// after mixed-size blocks the estimate uses rawFrames/blocks average
// frames per block, not the most recent block's size.
func TestHeadroomUsesRunningAverageBlockFrames(t *testing.T) {
	s := openStore(t, t.TempDir())
	old := maxBlocksPerEntry
	maxBlocksPerEntry = 10
	defer func() { maxBlocksPerEntry = old }()
	m := create(t, s, 1)
	frames := []int{100, 28, 100, 28}
	var raw uint64
	for seq, fr := range frames {
		if _, err := s.Append(alice, m.ID, uint64(seq), timing(fr, 1, 0, int64(raw)), pcmBytes(fr, 1, 0.1)); err != nil {
			t.Fatal(err)
		}
		raw += uint64(fr)
	}
	head, err := s.Headroom(alice, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if head.RemainingBlocks != 6 {
		t.Fatalf("remaining blocks = %d, want 6", head.RemainingBlocks)
	}
	// Average is 64 frames/block: 6 * 64 = 384 frames = 0.008 s at 48 kHz.
	// The most recent block is 28 frames, which would promise only 168.
	want := float64(6*64) / 48000
	if math.Abs(head.RemainingSeconds-want) > 1e-9 {
		t.Fatalf("remaining seconds = %v, want %v (running average 64 frames/block)", head.RemainingSeconds, want)
	}
}
