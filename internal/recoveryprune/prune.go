// Package recoveryprune bounds the recovery folder that Studio writes when it
// replaces a score. Each write leaves the displaced score and a ".revision"
// receipt. Prune removes old pairs and never removes one that may still hold an
// unresolved external write.
package recoveryprune

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const receiptSuffix = ".revision"

// MaxRemovalsPerCall bounds the work of one Prune call. A folder that grew
// before pruning existed (hundreds of thousands of files on one host) drains
// over several writes instead of stalling the write that first prunes it.
const MaxRemovalsPerCall = 256

// Prune removes recovery files from dir. It considers regular files whose name
// starts with prefix and does not end in ".revision". A file and its receipt
// are removed only when all of these hold:
//
//  1. The receipt exists and equals verify(file bytes). A file that fails this
//     check is an unresolved external write: it stays and does not count
//     toward keep.
//  2. The file is not among the newest keep verified files (by the
//     modification time of its receipt, which is when it was displaced).
//  3. The receipt is older than minAge at now.
//
// Files are read newest first, and a file younger than minAge beyond the kept
// set is never read. One call removes at most MaxRemovalsPerCall pairs and
// reads at most keep plus twice that many files. It returns the number of
// pairs removed. It keeps going after a failed removal and returns the joined
// errors.
func Prune(dir, prefix string, keep int, minAge time.Duration, now time.Time, verify func(data []byte) string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	type candidate struct {
		path string
		mod  time.Time
	}
	var candidates []candidate
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || strings.HasSuffix(name, receiptSuffix) {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		// The receipt is created when the score is displaced; the file keeps
		// the time its content was written. A file without a receipt is
		// never removed, so its own time only orders it.
		mod := info.ModTime()
		if receipt, err := os.Lstat(path + receiptSuffix); err == nil {
			mod = receipt.ModTime()
		}
		candidates = append(candidates, candidate{path, mod})
	}
	// A receipt whose file is gone, left by an interrupted prune, is removed.
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, receiptSuffix) {
			continue
		}
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(strings.TrimSuffix(path, receiptSuffix)); !os.IsNotExist(err) {
			continue
		}
		if info, err := os.Lstat(path); err == nil && now.Sub(info.ModTime()) > minAge {
			_ = os.Remove(path)
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if !candidates[i].mod.Equal(candidates[j].mod) {
			return candidates[i].mod.After(candidates[j].mod)
		}
		return candidates[i].path > candidates[j].path
	})
	if keep < 0 {
		keep = 0
	}
	verified := func(path string) bool {
		receipt, err := os.ReadFile(path + receiptSuffix)
		if err != nil {
			return false
		}
		data, err := os.ReadFile(path)
		return err == nil && string(receipt) == verify(data)
	}
	var errs []error
	removed, kept, reads := 0, 0, 0
	readBudget := 2 * MaxRemovalsPerCall
	for _, c := range candidates {
		if kept < keep {
			if verified(c.path) {
				kept++
			}
			continue
		}
		if now.Sub(c.mod) <= minAge {
			continue
		}
		if removed >= MaxRemovalsPerCall || reads >= readBudget {
			break
		}
		reads++
		if !verified(c.path) {
			continue
		}
		// Remove the file first. An interrupted prune then leaves an orphan
		// receipt, which the next call removes, and never a receipt-less file
		// that could hold data.
		if err := os.Remove(c.path); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
			continue
		}
		if err := os.Remove(c.path + receiptSuffix); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}
