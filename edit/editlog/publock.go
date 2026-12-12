package editlog

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// ErrPublicationBusy reports that another cooperating process holds the
// project's publication lock and the bounded wait expired.
var ErrPublicationBusy = errors.New("publication_busy")

// publicationLockWait is how long AcquirePublicationLock waits for a busy
// lock before refusing. Tests may shorten it (or set
// CICADA_PUBLICATION_LOCK_WAIT_MS).
var publicationLockWait = 5 * time.Second

func defaultPublicationLockWait() time.Duration {
	if v := os.Getenv("CICADA_PUBLICATION_LOCK_WAIT_MS"); v != "" {
		if ms, err := strconv.Atoi(v); err == nil && ms >= 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return publicationLockWait
}

// PublicationLock is the exclusive per-project publication lock: one
// publication at a time per project, held from reconcile through the
// exchange, auxiliary writes, history/log finalization and the pending
// record clear. Holding it is what proves a pending record is orphaned
// (the OS releases the lock when its owner dies), so reconcile only ever
// runs under it.
//
// This assumes cooperating writers under one OS user on one machine: the
// lock file lives in a private per-user folder derived from facts that do
// not depend on the environment (CIC-24a2 Finding 4: never the XDG_*
// variables, which differ between a terminal, an MCP server launched by a
// desktop app and a cron job), so every CLI, MCP and Studio process of
// that user derives the same path. CICADA_PUBLICATION_LOCK_DIR overrides
// the folder for tests only. It is advisory: a writer that never takes
// it is not stopped.
type PublicationLock struct {
	file   *os.File
	root   string
	path   string
	closed bool
}

// canonicalProjectRoot returns the absolute project root -- the folder
// holding cicada.mod, or the entry score's folder when there is none --
// with symlinks resolved, so every process derives the same lock name
// for the same project (CIC-24a2 Finding 3: two entry scores in different
// subfolders of one project publish through one lock, because they can
// write the same auxiliary files).
func canonicalProjectRoot(scorePath string) string {
	// projectRoot resolves symlinks before walking up (CIC-24a3
	// Finding 3), so this is the real folder holding cicada.mod.
	root, err := projectRoot(scorePath)
	if err != nil {
		root = filepath.Dir(scorePath)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return root
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

// PublicationLockName is the lock file name for a project root: the
// SHA-256 of the canonical root.
func PublicationLockName(root string) string {
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	sum := sha256.Sum256([]byte(abs))
	return hex.EncodeToString(sum[:]) + ".lock"
}

// publicationLockHomeDir is the per-platform user folder the default
// lock folder hangs off (see publock_unix.go / publock_windows.go /
// publock_other.go). Tests stub it to prove that an unreadable user
// folder refuses publication instead of falling back to a
// working-directory-relative folder (CIC-24a4 Finding 6).
var publicationLockHomeDir = platformPublicationLockHomeDir

// passwdFilePath is the passwd database the unix lock-home lookup
// reads (publock_unix.go). It is a variable only so tests can point
// it at a missing or stubbed file to exercise the per-uid fallback
// rule (CIC-24b3 Findings 4 and 6). The lock-home rule never calls
// user.LookupId or user.Current and never reads $HOME/$USER, so
// every process of one uid derives the same folder in both cgo and
// pure-Go builds.
var passwdFilePath = "/etc/passwd"

// defaultPublicationLockDir is <user folder>/<platform suffix>. It
// refuses (a named "publication lock folder" error) when the user
// folder cannot be determined or is not absolute: a relative fallback
// would let two processes in different working directories lock
// different files and both believe they hold the one lock.
func defaultPublicationLockDir() (string, error) {
	dir, _, err := defaultPublicationLockDirAndHome()
	return dir, err
}

func defaultPublicationLockDirAndHome() (string, string, error) {
	home, err := publicationLockHomeDir()
	if err != nil || home == "" {
		if err == nil {
			err = errors.New("empty user folder")
		}
		return "", "", fmt.Errorf("publication lock folder: cannot determine the user folder for the lock folder: %w", err)
	}
	if !filepath.IsAbs(home) {
		return "", "", fmt.Errorf("publication lock folder: user folder %q is not an absolute path", home)
	}
	return filepath.Join(append([]string{home}, platformPublicationLockSuffix()...)...), home, nil
}

func publicationLockDir() (string, string, error) {
	// Test-only override: production processes never set this variable,
	// and the default folder ignores the environment entirely so that
	// processes of one user with different environments (a terminal
	// with XDG_RUNTIME_DIR, an MCP server or cron job without one)
	// still derive the same lock file (CIC-24a2 Finding 4). The
	// override covers tests only, so it carries no validated home.
	if v := os.Getenv("CICADA_PUBLICATION_LOCK_DIR"); v != "" {
		return v, "", nil
	}
	return defaultPublicationLockDirAndHome()
}

// AcquirePublicationLock takes the project's publication lock, waiting up
// to the default bounded wait for a busy lock.
func AcquirePublicationLock(scorePath string) (*PublicationLock, error) {
	return AcquirePublicationLockWithWait(scorePath, defaultPublicationLockWait())
}

// AcquirePublicationLockWithWait is AcquirePublicationLock with an explicit
// wait. A lock that stays busy refuses with ErrPublicationBusy naming the
// project; callers must never reconcile without holding the lock.
func AcquirePublicationLockWithWait(scorePath string, wait time.Duration) (*PublicationLock, error) {
	root := canonicalProjectRoot(scorePath)
	dir, home, err := publicationLockDir()
	if err != nil {
		return nil, err
	}
	if err := makePublicationLockDir(dir, home); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, PublicationLockName(root))
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|lockOpenExtraFlags(), 0o600)
	if err != nil {
		return nil, fmt.Errorf("publication lock %s: %w", path, err)
	}
	deadline := time.Now().Add(wait)
	for {
		err := lockFile(file)
		if err == nil {
			return &PublicationLock{file: file, root: root, path: path}, nil
		}
		// Only a busy lock is retried until the deadline; any other
		// failure (a filesystem without locking, a bad lock folder)
		// is reported at once as the lock problem it is, not as a
		// busy publication (CIC-24a2 Finding 6).
		if !isLockBusy(err) {
			_ = file.Close()
			return nil, fmt.Errorf("publication lock %s: %w", path, err)
		}
		if !time.Now().Before(deadline) {
			_ = file.Close()
			return nil, fmt.Errorf("%w: another publication is in progress for project %s (score %s); try again shortly", ErrPublicationBusy, root, scorePath)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// Close releases the lock. The lock file itself is never unlinked: a
// waiter may already hold a descriptor to it, and unlinking would let a
// third process lock a fresh inode underneath both.
func (l *PublicationLock) Close() error {
	if l == nil || l.closed {
		return nil
	}
	l.closed = true
	unlockErr := unlockFile(l.file)
	closeErr := l.file.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
