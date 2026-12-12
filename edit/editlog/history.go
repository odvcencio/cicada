package editlog

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

var (
	// ErrNothingToUndo reports that no prior write exists to undo for the score.
	ErrNothingToUndo = errors.New("nothing to undo for this score")
	// ErrNothingToRedo reports that no undone write exists to redo for the score.
	ErrNothingToRedo = errors.New("nothing to redo for this score")
)

// HistoryMismatchError reports that the score on disk no longer matches the
// revision expected by the undo/redo cursor.
type HistoryMismatchError struct {
	// File is the project-relative, slash-separated path of the auxiliary
	// file that changed; it is empty when the entry score itself changed.
	File     string
	Expected string
	Actual   string
}

func (e *HistoryMismatchError) Error() string {
	expected, actual := e.Expected, e.Actual
	if expected == "" {
		expected = "(file absent)"
	}
	if actual == "" {
		actual = "(file absent)"
	}
	if e.File != "" {
		return fmt.Sprintf("%s changed outside apply history; expected revision %s, file is at %s", e.File, expected, actual)
	}
	return fmt.Sprintf("score changed outside apply history; expected revision %s, file is at %s", expected, actual)
}

// SnapshotMismatchError reports that a snapshot file's contents no longer
// hash to the revision its filename names: the snapshot was corrupted or
// replaced outside apply history, so restoring it would write bytes that
// are not the recorded revision.
type SnapshotMismatchError struct {
	// File is the project-relative, slash-separated path whose snapshot is
	// corrupt; it is the entry score's base name for the entry snapshot.
	File string
	// Snapshot is the path of the corrupt snapshot file.
	Snapshot string
	Expected string
	Actual   string
}

func (e *SnapshotMismatchError) Error() string {
	if e.File != "" {
		return fmt.Sprintf("snapshot for %s is corrupt: %s hashes to %s, expected %s", e.File, e.Snapshot, e.Actual, e.Expected)
	}
	return fmt.Sprintf("snapshot %s is corrupt: it hashes to %s, expected %s", e.Snapshot, e.Actual, e.Expected)
}

// HistoryFile is one auxiliary source file of a history entry. Path is
// relative to the entry score's folder and slash-separated. Before and After
// are revisions (snapshot names); an empty one means the file did not exist.
type HistoryFile struct {
	Path   string `json:"path"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// ChangedFile is an auxiliary file one write changed. Path may be absolute or
// relative to the entry score's folder. A nil Before or After means the file
// did not exist on that side.
type ChangedFile struct {
	Path          string
	Before, After []byte
}

// RestoreFile is an auxiliary file an undo or redo restores. Expected is the
// revision the file must have on disk (empty: absent); Data is the content to
// write, and nil means the file is removed.
type RestoreFile struct {
	Path     string // project-relative, slash-separated
	Abs      string // absolute path
	Expected string
	Current  []byte // content on disk now; nil when absent
	Data     []byte
}

// JournalComplete marks a history entry that records every file its write
// changed.
const JournalComplete = 2

// HistoryEntry records one reversible score write.
type HistoryEntry struct {
	Before string `json:"before"`
	After  string `json:"after"`
	// Files lists the auxiliary files the write changed. Entries written by
	// older versions have none and restore the entry score alone.
	Files []HistoryFile `json:"files,omitempty"`
	// Journal is JournalComplete when the entry records every file the write
	// changed, so undo and redo restore an exact earlier state. Entries
	// written by older versions have 0: they recorded the entry score only,
	// and a write that changed other files restores partly.
	Journal int    `json:"journal,omitempty"`
	Label   string `json:"label,omitempty"`
	Author  string `json:"author,omitempty"`
	Session string `json:"session,omitempty"`
	// Op is the publication operation ID that wrote this entry (see
	// transaction.go). Entries written before pending transactions have
	// none; it makes recording the entry idempotent during recovery.
	Op string    `json:"op,omitempty"`
	At time.Time `json:"at"`
}

// History tracks the reversible write stack and current cursor (0..len(Entries))
// for one score file.
type History struct {
	Cursor  int            `json:"cursor"`
	Entries []HistoryEntry `json:"entries"`
}

func snapshotDir(scorePath string) string {
	return filepath.Join(filepath.Dir(scorePath), ".cicada", "snapshots")
}

// HistoryPath returns the undo/redo history file path for scorePath.
func HistoryPath(scorePath string) string {
	name := url.PathEscape(filepath.Base(scorePath))
	return filepath.Join(filepath.Dir(scorePath), ".cicada", "history", name+".json")
}

func revisionHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func writeSnapshot(scorePath string, data []byte) (string, error) {
	return writeSnapshotFor(scorePath, filepath.Base(scorePath), data)
}

// writeSnapshotFor is writeSnapshot for affected, the project-relative path
// the snapshot belongs to. An existing snapshot is reused only after its
// contents are recalculated and still hash to its name. A corrupt one is
// rewritten from data, which hashes to the name by construction, so a damaged
// snapshot is repaired rather than blocking every later edit.
func writeSnapshotFor(scorePath, affected string, data []byte) (string, error) {
	rev := revisionHex(data)
	target := filepath.Join(snapshotDir(scorePath), rev)
	if _, err := os.Stat(target); err == nil {
		_, err := readVerifiedSnapshot(scorePath, affected, rev)
		var corrupt *SnapshotMismatchError
		if err == nil {
			return rev, nil
		}
		if !errors.As(err, &corrupt) {
			return "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := writeAtomic(target, data, 0o600); err != nil {
		return "", err
	}
	return rev, nil
}

// validSnapshotName reports whether name is a snapshot file name: exactly 64
// lowercase hex characters, the form revisionHex writes.
func validSnapshotName(name string) bool {
	if len(name) != 64 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func readSnapshot(scorePath, rev string) ([]byte, error) {
	return readVerifiedSnapshot(scorePath, filepath.Base(scorePath), rev)
}

// readVerifiedSnapshot reads the snapshot named rev and recalculates its
// SHA-256: the contents must still hash to the name, or the read is refused
// as a SnapshotMismatchError naming affected, the snapshot file, and the
// expected and observed digests.
func readVerifiedSnapshot(scorePath, affected, rev string) ([]byte, error) {
	if !validSnapshotName(rev) {
		return nil, fmt.Errorf("history names snapshot %q, which is not a 64-character lowercase hex name; refusing to read it", rev)
	}
	path := filepath.Join(snapshotDir(scorePath), rev)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if actual := revisionHex(data); actual != rev {
		return nil, &SnapshotMismatchError{File: affected, Snapshot: path, Expected: rev, Actual: actual}
	}
	return data, nil
}

func loadHistory(scorePath string) (History, error) {
	var h History
	data, err := os.ReadFile(HistoryPath(scorePath))
	if errors.Is(err, os.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		return h, err
	}
	if err := json.Unmarshal(data, &h); err != nil {
		return History{}, fmt.Errorf("decode edit history %s: %w", HistoryPath(scorePath), err)
	}
	if h.Cursor < 0 {
		h.Cursor = 0
	}
	if h.Cursor > len(h.Entries) {
		h.Cursor = len(h.Entries)
	}
	return h, nil
}

func saveHistory(scorePath string, h History) error {
	data, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(HistoryPath(scorePath), append(data, '\n'), 0o600)
}

// RecordApply stores before/after snapshots and advances the score's undo stack.
func RecordApply(scorePath string, before, after []byte, label, author, session string, at time.Time) error {
	return RecordApplyFiles(scorePath, before, after, nil, label, author, session, at)
}

func relativeTo(scorePath, path string) (string, error) {
	if !filepath.IsAbs(path) {
		return filepath.ToSlash(filepath.Clean(path)), nil
	}
	dir, err := filepath.Abs(filepath.Dir(scorePath))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(rel), nil
}

func absoluteOf(scorePath, rel string) (string, error) {
	dir, err := filepath.Abs(filepath.Dir(scorePath))
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, filepath.FromSlash(rel)), nil
}

// projectRoot returns the folder that holds cicada.mod, looking from the
// score's folder upward, or the score's folder when there is none.
func projectRoot(scorePath string) (string, error) {
	dir, err := filepath.Abs(filepath.Dir(scorePath))
	if err != nil {
		return "", err
	}
	// Resolve symlinks first, then walk up (CIC-24a3 Finding 3): a score
	// reached through a symlink to a project subfolder must find the real
	// cicada.mod, so the lock and history checks agree for both paths.
	if resolved, rerr := resolveExisting(dir); rerr == nil {
		dir = resolved
	}
	for d := dir; ; {
		if _, err := os.Stat(filepath.Join(d, "cicada.mod")); err == nil {
			return d, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return dir, nil
		}
		d = parent
	}
}

// resolveExisting resolves symlinks in the longest existing prefix of path and
// appends the rest unchanged.
func resolveExisting(path string) (string, error) {
	rest := ""
	for p := path; ; {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(r, rest), nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(p)
		if parent == p {
			return path, nil
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
	}
}

// checkHistoryPath refuses a history file path that leaves the project root.
func checkHistoryPath(scorePath, rel, abs string) error {
	root, err := projectRoot(scorePath)
	if err != nil {
		return err
	}
	realRoot, err := resolveExisting(root)
	if err != nil {
		return err
	}
	realAbs, err := resolveExisting(abs)
	if err != nil {
		return err
	}
	inside, err := filepath.Rel(realRoot, realAbs)
	if err != nil || !filepath.IsLocal(inside) {
		return fmt.Errorf("history names file %q, which is outside the project folder %s; refusing to restore it", rel, root)
	}
	return nil
}

func snapshotRevision(scorePath, affected string, data []byte) (string, error) {
	if data == nil {
		return "", nil
	}
	return writeSnapshotFor(scorePath, affected, data)
}

// RecordApplyFiles is RecordApply for a write that also changed auxiliary
// source files: it snapshots each of them in the same entry.
func RecordApplyFiles(scorePath string, before, after []byte, files []ChangedFile, label, author, session string, at time.Time) error {
	beforeRev, err := writeSnapshot(scorePath, before)
	if err != nil {
		return err
	}
	afterRev, err := writeSnapshot(scorePath, after)
	if err != nil {
		return err
	}
	var recorded []HistoryFile
	for _, file := range files {
		rel, err := relativeTo(scorePath, file.Path)
		if err != nil {
			return err
		}
		b, err := snapshotRevision(scorePath, rel, file.Before)
		if err != nil {
			return err
		}
		a, err := snapshotRevision(scorePath, rel, file.After)
		if err != nil {
			return err
		}
		recorded = append(recorded, HistoryFile{Path: rel, Before: b, After: a})
	}
	h, err := loadHistory(scorePath)
	if err != nil {
		return err
	}
	h.Entries = append(h.Entries[:h.Cursor], HistoryEntry{
		Before:  beforeRev,
		After:   afterRev,
		Files:   recorded,
		Journal: JournalComplete,
		Label:   label,
		Author:  author,
		Session: session,
		At:      at,
	})
	h.Cursor = len(h.Entries)
	return saveHistory(scorePath, h)
}

// restoreFiles checks every auxiliary file of entry against the revision it
// must have (wantAfter: the entry's after side) and loads the other side's
// bytes. Both sides' snapshots are re-hashed before it returns, so a caller
// restores nothing from a corrupt snapshot. It reads only; nothing is written.
func restoreFiles(scorePath string, entry HistoryEntry, wantAfter bool) ([]RestoreFile, error) {
	var out []RestoreFile
	for _, file := range entry.Files {
		expected, target := file.Before, file.After
		if wantAfter {
			expected, target = file.After, file.Before
		}
		for _, name := range []string{file.Before, file.After} {
			if name != "" && !validSnapshotName(name) {
				return nil, fmt.Errorf("history file %q names snapshot %q, which is not a 64-character lowercase hex name; refusing to restore it", file.Path, name)
			}
		}
		abs, err := absoluteOf(scorePath, file.Path)
		if err != nil {
			return nil, err
		}
		if err := checkHistoryPath(scorePath, file.Path, abs); err != nil {
			return nil, err
		}
		current, err := os.ReadFile(abs)
		if errors.Is(err, os.ErrNotExist) {
			current, err = nil, nil
		}
		if err != nil {
			return nil, err
		}
		actual := ""
		if current != nil {
			actual = revisionHex(current)
		}
		if actual != expected {
			return nil, &HistoryMismatchError{File: file.Path, Expected: expected, Actual: actual}
		}
		if expected != "" {
			if _, err := readVerifiedSnapshot(scorePath, file.Path, expected); err != nil {
				return nil, err
			}
		}
		var data []byte
		if target != "" {
			if data, err = readVerifiedSnapshot(scorePath, file.Path, target); err != nil {
				return nil, err
			}
		}
		out = append(out, RestoreFile{Path: file.Path, Abs: abs, Expected: expected, Current: current, Data: data})
	}
	return out, nil
}

func checkEntryNames(entry HistoryEntry) error {
	for _, name := range []string{entry.Before, entry.After} {
		if !validSnapshotName(name) {
			return fmt.Errorf("history names snapshot %q, which is not a 64-character lowercase hex name; refusing to restore it", name)
		}
	}
	return nil
}

// PeekUndo validates that the score has an undoable entry matching currentDisk
// and returns the entry and exact bytes to restore. It also verifies the
// entry's auxiliary files; use PeekUndoFiles to get them.
func PeekUndo(scorePath string, currentDisk []byte) (HistoryEntry, []byte, error) {
	entry, target, _, err := PeekUndoFiles(scorePath, currentDisk)
	return entry, target, err
}

// PeekUndoFiles is PeekUndo that also returns the auxiliary files to restore.
// Every file, the score and each auxiliary one, is verified against the
// revision the entry expects before it returns, so a caller writes nothing
// on a mismatch.
func PeekUndoFiles(scorePath string, currentDisk []byte) (HistoryEntry, []byte, []RestoreFile, error) {
	h, err := loadHistory(scorePath)
	if err != nil {
		return HistoryEntry{}, nil, nil, err
	}
	if h.Cursor <= 0 {
		return HistoryEntry{}, nil, nil, ErrNothingToUndo
	}
	entry := h.Entries[h.Cursor-1]
	if err := checkEntryNames(entry); err != nil {
		return HistoryEntry{}, nil, nil, err
	}
	actual := revisionHex(currentDisk)
	if actual != entry.After {
		return HistoryEntry{}, nil, nil, &HistoryMismatchError{Expected: entry.After, Actual: actual}
	}
	files, err := restoreFiles(scorePath, entry, true)
	if err != nil {
		return HistoryEntry{}, nil, nil, err
	}
	if _, err := readVerifiedSnapshot(scorePath, filepath.Base(scorePath), entry.After); err != nil {
		return HistoryEntry{}, nil, nil, err
	}
	target, err := readSnapshot(scorePath, entry.Before)
	if err != nil {
		return HistoryEntry{}, nil, nil, err
	}
	return entry, target, files, nil
}

// CommitUndo moves the history cursor back by one entry after a successful write.
func CommitUndo(scorePath string) error {
	h, err := loadHistory(scorePath)
	if err != nil {
		return err
	}
	if h.Cursor <= 0 {
		return ErrNothingToUndo
	}
	h.Cursor--
	return saveHistory(scorePath, h)
}

// PeekRedo validates that the score has a redoable entry matching currentDisk
// and returns the entry and exact bytes to restore. It also verifies the
// entry's auxiliary files; use PeekRedoFiles to get them.
func PeekRedo(scorePath string, currentDisk []byte) (HistoryEntry, []byte, error) {
	entry, target, _, err := PeekRedoFiles(scorePath, currentDisk)
	return entry, target, err
}

// PeekRedoFiles is PeekRedo that also returns the auxiliary files to restore,
// verified as PeekUndoFiles does.
func PeekRedoFiles(scorePath string, currentDisk []byte) (HistoryEntry, []byte, []RestoreFile, error) {
	h, err := loadHistory(scorePath)
	if err != nil {
		return HistoryEntry{}, nil, nil, err
	}
	if h.Cursor >= len(h.Entries) {
		return HistoryEntry{}, nil, nil, ErrNothingToRedo
	}
	entry := h.Entries[h.Cursor]
	if err := checkEntryNames(entry); err != nil {
		return HistoryEntry{}, nil, nil, err
	}
	actual := revisionHex(currentDisk)
	if actual != entry.Before {
		return HistoryEntry{}, nil, nil, &HistoryMismatchError{Expected: entry.Before, Actual: actual}
	}
	files, err := restoreFiles(scorePath, entry, false)
	if err != nil {
		return HistoryEntry{}, nil, nil, err
	}
	if _, err := readVerifiedSnapshot(scorePath, filepath.Base(scorePath), entry.Before); err != nil {
		return HistoryEntry{}, nil, nil, err
	}
	target, err := readSnapshot(scorePath, entry.After)
	if err != nil {
		return HistoryEntry{}, nil, nil, err
	}
	return entry, target, files, nil
}

// CommitRedo moves the history cursor forward by one entry after a successful write.
func CommitRedo(scorePath string) error {
	h, err := loadHistory(scorePath)
	if err != nil {
		return err
	}
	if h.Cursor >= len(h.Entries) {
		return ErrNothingToRedo
	}
	h.Cursor++
	return saveHistory(scorePath, h)
}
