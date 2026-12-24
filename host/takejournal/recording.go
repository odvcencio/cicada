package takejournal

import "os"

// LockRecording prevents a second Studio process from reading, deleting or
// recovering a recording still owned by a writer. The OS releases the lock
// on process exit. Close the file after calling the returned function.
func LockRecording(f *os.File) (func(), error) {
	if err := lockJournal(f); err != nil {
		return nil, err
	}
	return func() { _ = unlockJournal(f) }, nil
}

// SyncRecordingDirectory persists a new recording name on hosts that support it.
func SyncRecordingDirectory(dir *os.File) error { return syncDirectory(dir) }
