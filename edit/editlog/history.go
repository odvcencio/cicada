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
	Expected string
	Actual   string
}

func (e *HistoryMismatchError) Error() string {
	return fmt.Sprintf("score changed outside apply history; expected revision %s, file is at %s", e.Expected, e.Actual)
}

// HistoryEntry records one reversible score write.
type HistoryEntry struct {
	Before  string    `json:"before"`
	After   string    `json:"after"`
	Label   string    `json:"label,omitempty"`
	Author  string    `json:"author,omitempty"`
	Session string    `json:"session,omitempty"`
	At      time.Time `json:"at"`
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
	rev := revisionHex(data)
	target := filepath.Join(snapshotDir(scorePath), rev)
	if _, err := os.Stat(target); err == nil {
		return rev, nil
	}
	if err := writeAtomic(target, data, 0o600); err != nil {
		return "", err
	}
	return rev, nil
}

func readSnapshot(scorePath, rev string) ([]byte, error) {
	return os.ReadFile(filepath.Join(snapshotDir(scorePath), rev))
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
	beforeRev, err := writeSnapshot(scorePath, before)
	if err != nil {
		return err
	}
	afterRev, err := writeSnapshot(scorePath, after)
	if err != nil {
		return err
	}
	h, err := loadHistory(scorePath)
	if err != nil {
		return err
	}
	h.Entries = append(h.Entries[:h.Cursor], HistoryEntry{
		Before:  beforeRev,
		After:   afterRev,
		Label:   label,
		Author:  author,
		Session: session,
		At:      at,
	})
	h.Cursor = len(h.Entries)
	return saveHistory(scorePath, h)
}

// PeekUndo validates that the score has an undoable entry matching currentDisk
// and returns the entry and exact bytes to restore.
func PeekUndo(scorePath string, currentDisk []byte) (HistoryEntry, []byte, error) {
	h, err := loadHistory(scorePath)
	if err != nil {
		return HistoryEntry{}, nil, err
	}
	if h.Cursor <= 0 {
		return HistoryEntry{}, nil, ErrNothingToUndo
	}
	entry := h.Entries[h.Cursor-1]
	actual := revisionHex(currentDisk)
	if actual != entry.After {
		return HistoryEntry{}, nil, &HistoryMismatchError{Expected: entry.After, Actual: actual}
	}
	target, err := readSnapshot(scorePath, entry.Before)
	if err != nil {
		return HistoryEntry{}, nil, err
	}
	return entry, target, nil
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
// and returns the entry and exact bytes to restore.
func PeekRedo(scorePath string, currentDisk []byte) (HistoryEntry, []byte, error) {
	h, err := loadHistory(scorePath)
	if err != nil {
		return HistoryEntry{}, nil, err
	}
	if h.Cursor >= len(h.Entries) {
		return HistoryEntry{}, nil, ErrNothingToRedo
	}
	entry := h.Entries[h.Cursor]
	actual := revisionHex(currentDisk)
	if actual != entry.Before {
		return HistoryEntry{}, nil, &HistoryMismatchError{Expected: entry.Before, Actual: actual}
	}
	target, err := readSnapshot(scorePath, entry.After)
	if err != nil {
		return HistoryEntry{}, nil, err
	}
	return entry, target, nil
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
