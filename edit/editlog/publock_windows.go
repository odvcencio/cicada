//go:build windows

package editlog

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func lockFile(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}

func unlockFile(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{})
}

// isLockBusy reports whether err means another process holds the lock, as
// opposed to locking being unavailable: only ERROR_LOCK_VIOLATION and
// ERROR_IO_PENDING are retried.
func isLockBusy(err error) bool {
	return errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING)
}

// platformPublicationLockHomeDir is the per-user LocalAppData folder
// (CIC-24a3 Finding 5), which does not depend on any other variable a
// launcher may or may not set. It prefers the known-folder API to the
// LOCALAPPDATA variable, and errors when neither yields a folder, so
// AcquirePublicationLock refuses with a named lock-folder error rather
// than falling back to a working-directory-relative folder
// (CIC-24a4 Finding 6).
func platformPublicationLockHomeDir() (string, error) {
	if dir, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, windows.KF_FLAG_DEFAULT); err == nil && dir != "" {
		return dir, nil
	}
	if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
		return dir, nil
	}
	return "", errors.New("LocalAppData folder cannot be determined")
}

func makePublicationLockDir(dir, home string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("publication lock %s: %w", dir, err)
	}
	return nil
}

func lockOpenExtraFlags() int { return 0 }

func platformPublicationLockSuffix() []string {
	return []string{"cicada", "locks"}
}
