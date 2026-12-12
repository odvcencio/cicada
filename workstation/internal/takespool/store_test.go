package takespool

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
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
	return s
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
