//go:build js || wasip1

package editlog

import (
	"fmt"
	"os"
)

// On WebAssembly there is no OS file lock to take (the browser host has a
// single in-process writer for a project), so the publication lock is a
// no-op there. Native CLI, MCP and Studio processes use flock/LockFileEx.

func lockFile(f *os.File) error   { return nil }
func unlockFile(f *os.File) error { return nil }

func isLockBusy(err error) bool { return false }

func platformPublicationLockHomeDir() (string, error) {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home, nil
	}
	// os.TempDir is absolute, so this fallback still names one folder
	// for every process on the machine.
	return os.TempDir(), nil
}

func makePublicationLockDir(dir, home string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("publication lock %s: %w", dir, err)
	}
	return nil
}

func lockOpenExtraFlags() int { return 0 }

func platformPublicationLockSuffix() []string {
	return []string{".cache", "cicada", "locks"}
}
