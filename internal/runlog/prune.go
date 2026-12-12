package runlog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"time"
)

// StoreFiles are the JSON Lines files of a store. Later buckets add the
// last two; Prune and StoreInfo already cover them.
var StoreFiles = []string{RunsFile, "live.jsonl", "fidelity.jsonl"}

// PruneResult counts what Prune did.
type PruneResult struct {
	Kept    int `json:"kept"`
	Removed int `json:"removed"`
}

// MaxKeepDays is the longest retention Prune accepts: the most whole days a
// time.Duration can hold (about 292 years). A longer one would overflow into a
// cutoff in the future and remove every line.
const MaxKeepDays = int(math.MaxInt64 / int64(24*time.Hour))

// Prune rewrites every file of the store without the lines older than
// keepDays days. A line with no readable "at" is kept, unless it is not JSON
// (a torn line), which is removed. A line appended while Prune runs may be
// lost. It takes rotate.lock, and returns an error when another process
// holds it.
func Prune(o Options, s Store, keepDays int) (PruneResult, error) {
	o = o.fill()
	var res PruneResult
	if keepDays < 0 {
		return res, &Error{Code: CodeUsage, Message: "keep days must not be negative"}
	}
	if keepDays > MaxKeepDays {
		return res, &Error{Code: CodeUsage, Message: fmt.Sprintf("keep days must be at most %d", MaxKeepDays)}
	}
	if err := s.checkFolders(); err != nil {
		return res, &Error{Code: CodeStoreUnreadable, Message: "a store folder is a symbolic link", Err: err}
	}
	if _, err := os.Stat(s.Dir); errors.Is(err, fs.ErrNotExist) {
		return res, nil
	}
	lock := s.File(rotateLock)
	held, err := s.takeLock(o, lock)
	if errors.Is(err, errLinkedFolder) {
		return res, &Error{Code: CodeStoreUnreadable, Message: "a store folder is a symbolic link", Err: err}
	}
	if errors.Is(err, errLockHeld) {
		return res, &Error{Code: CodeStoreUnreadable, Message: "the store is busy: rotate.lock is held"}
	}
	if err != nil {
		return res, &Error{Code: CodeStoreUnreadable, Message: "cannot write to the store", Err: err}
	}
	defer releaseLock(lock, held)
	cutoff := o.Now().Add(-time.Duration(keepDays) * 24 * time.Hour)
	for _, name := range StoreFiles {
		for _, path := range s.Segments(name) {
			kept, removed, err := pruneFile(path, cutoff)
			if err != nil {
				return res, &Error{Code: CodeStoreUnreadable, Message: "cannot prune " + path, Err: err}
			}
			res.Kept += kept
			res.Removed += removed
		}
	}
	return res, nil
}

func pruneFile(path string, cutoff time.Time) (kept, removed int, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	var out bytes.Buffer
	for _, raw := range bytes.Split(data, []byte("\n")) {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var probe struct {
			At string `json:"at"`
		}
		if json.Unmarshal(raw, &probe) != nil {
			removed++
			continue
		}
		if at, parseErr := time.Parse(time.RFC3339Nano, probe.At); parseErr == nil && at.Before(cutoff) {
			removed++
			continue
		}
		kept++
		out.Write(raw)
		out.WriteByte('\n')
	}
	if removed == 0 {
		return kept, 0, nil
	}
	if out.Len() == 0 {
		return 0, removed, os.Remove(path)
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|noFollow, 0o600)
	if err != nil {
		return 0, 0, err
	}
	_, err = f.Write(out.Bytes())
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, 0, err
	}
	return kept, removed, os.Rename(tmp, path)
}
