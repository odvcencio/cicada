package runlog

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Names of the files in a store.
const (
	RunsFile     = "runs.jsonl"
	rotateLock   = "rotate.lock"
	offMarker    = "off"
	gitignore    = ".gitignore"
	storeFolder  = "telemetry"
	manifestName = "cicada.mod"

	// RotateBytes is the size over which a file is rotated.
	RotateBytes = 4 << 20
	// LockStale is the age after which rotate.lock is removed.
	LockStale = 10 * time.Second
)

// Store is a folder of telemetry files.
type Store struct {
	// Dir is the folder that holds runs.jsonl.
	Dir string
	// Root is the project folder (the one with cicada.mod) for a project
	// store, and empty for the user store.
	Root string
	// User is true for the user store.
	User bool
}

// File is the path of a file in the store.
func (s Store) File(name string) string { return filepath.Join(s.Dir, name) }

// Segments are the paths of a file's two segments, older first:
// "runs.jsonl" gives runs.1.jsonl then runs.jsonl.
func (s Store) Segments(name string) []string {
	return []string{s.File(rotatedName(name)), s.File(name)}
}

func rotatedName(name string) string {
	return strings.TrimSuffix(name, ".jsonl") + ".1.jsonl"
}

// UserStore is the store in the user state folder.
func UserStore(o Options) (Store, error) {
	o = o.fill()
	dir, err := o.StateDir()
	if err != nil {
		return Store{}, err
	}
	return Store{Dir: filepath.Join(dir, storeFolder), User: true}, nil
}

// ResolveStore picks the store for a command. When a cicada.mod is at or
// above the score's folder (or the working folder when scorePath is empty),
// the store is <that folder>/.cicada/telemetry. Anything else, including a
// loose score, uses the user store. Nothing is created.
func ResolveStore(o Options, scorePath string) (Store, error) {
	o = o.fill()
	cwd, err := o.Getwd()
	if err != nil {
		cwd = ""
	}
	start := cwd
	if scorePath != "" {
		if !filepath.IsAbs(scorePath) {
			scorePath = filepath.Join(cwd, scorePath)
		}
		start = filepath.Dir(scorePath)
	}
	if start != "" && filepath.IsAbs(start) {
		if root := findManifestRoot(start); root != "" {
			return Store{Dir: filepath.Join(root, ".cicada", storeFolder), Root: root}, nil
		}
	}
	return UserStore(o)
}

// findManifestRoot returns the closest folder at or above dir that holds a
// cicada.mod, or "".
func findManifestRoot(dir string) string {
	dir = filepath.Clean(dir)
	for {
		if info, err := os.Stat(filepath.Join(dir, manifestName)); err == nil && !info.IsDir() {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// Off reasons reported by Status.
const (
	ReasonEnv        = "env"         // CICADA_TELEMETRY is off, 0 or false
	ReasonMarker     = "marker"      // an off file in this store
	ReasonUserMarker = "user_marker" // an off file in the user store
)

// EnvOff reports whether CICADA_TELEMETRY switches every store off.
func EnvOff(o Options) bool {
	switch strings.ToLower(strings.TrimSpace(o.fill().Getenv("CICADA_TELEMETRY"))) {
	case "off", "0", "false":
		return true
	}
	return false
}

func debugOn(o Options) bool {
	return strings.EqualFold(strings.TrimSpace(o.Getenv("CICADA_TELEMETRY")), "debug")
}

// Status says whether writing to the store is on, and when it is off, why.
// It only looks at the environment and at marker files.
func (s Store) Status(o Options) (on bool, reason string) {
	o = o.fill()
	if EnvOff(o) {
		return false, ReasonEnv
	}
	if fileExists(s.File(offMarker)) {
		return false, ReasonMarker
	}
	if !s.User {
		if u, err := UserStore(o); err == nil && fileExists(u.File(offMarker)) {
			return false, ReasonUserMarker
		}
	}
	return true, ""
}

// fileExists is true for anything at path, a symbolic link included: a link
// named "off" turns telemetry off rather than being followed.
func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// SetOff writes the off marker in the store, or removes it. It is the work
// of "cicada log off" and "cicada log on".
func SetOff(s Store, off bool) error {
	if err := s.checkFolders(); err != nil {
		return err
	}
	marker := s.File(offMarker)
	if !off {
		err := os.Remove(marker)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := prepare(s); err != nil {
		return err
	}
	// O_NOFOLLOW makes the open fail on a link before O_TRUNC can empty the
	// link's target.
	f, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|noFollow, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString("telemetry is off in this store; run \"cicada log on\" to turn it on\n")
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// errLinkedFolder says one of the store's own folders is a symbolic link. A
// cloned project can carry such a link, so nothing is written or removed
// through it.
var errLinkedFolder = errors.New("a store folder is a symbolic link")

// checkFolders refuses a store whose own folders are links: .cicada and
// telemetry for a project store, telemetry for the user store, plus any extra
// folder names under the store folder (such as crashes). A missing folder is
// fine. Folders above the project root are not checked.
func (s Store) checkFolders(extra ...string) error {
	paths := []string{s.Dir}
	if !s.User && s.Root != "" {
		paths = []string{filepath.Join(s.Root, ".cicada"), s.Dir}
	}
	for _, name := range extra {
		paths = append(paths, filepath.Join(s.Dir, name))
	}
	for _, p := range paths {
		if info, err := os.Lstat(p); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return errLinkedFolder
		}
	}
	return nil
}

// prepare creates the store folder and its .gitignore. An empty .gitignore,
// left by a process that stopped between create and write, is filled in.
func prepare(s Store) error {
	if err := s.checkFolders(); err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	path := s.File(gitignore)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, 0o600)
	if err != nil {
		if info, statErr := os.Lstat(path); statErr == nil && info.Mode().IsRegular() && info.Size() == 0 {
			if f, err = os.OpenFile(path, os.O_WRONLY|noFollow, 0o600); err == nil {
				_, _ = f.WriteString("*\n")
				return f.Close()
			}
		}
		return nil // already there, or not writable: the append reports it
	}
	_, _ = f.WriteString("*\n")
	return f.Close()
}

// Append writes one line to the named file of the store: one write call on a
// file opened with O_APPEND, after a rotation check. line has no newline.
func (s Store) Append(o Options, name string, line []byte) error {
	o = o.fill()
	if err := prepare(s); err != nil {
		return err
	}
	path := s.File(name)
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Size() > RotateBytes {
		s.rotate(o, name)
	}
	f, err := o.Open(path, os.O_APPEND|os.O_CREATE|os.O_RDWR|noFollow, 0o600)
	if err != nil {
		return err
	}
	// A crash can leave a torn last line. Start a new line so it cannot
	// swallow this one. Build the bytes first so the line is one write.
	buf := make([]byte, 0, len(line)+2)
	if info, statErr := f.Stat(); statErr == nil && info.Size() > 0 {
		last := make([]byte, 1)
		if _, readErr := f.ReadAt(last, info.Size()-1); readErr == nil && last[0] != '\n' {
			buf = append(buf, '\n')
		}
	}
	buf = append(buf, line...)
	buf = append(buf, '\n')
	_, err = f.Write(buf)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// errLockHeld says another process holds rotate.lock.
var errLockHeld = errors.New("rotate.lock is held")

// rotate renames name to its .1 segment under rotate.lock. A process that
// does not get the lock returns and appends without rotating; a lock older
// than LockStale is removed.
func (s Store) rotate(o Options, name string) {
	lock := s.File(rotateLock)
	token, err := s.takeLock(o, lock)
	if err != nil {
		return
	}
	defer releaseLock(lock, token)
	// Another process may have rotated while we waited.
	path := s.File(name)
	if info, err := os.Lstat(path); err != nil || info.Size() <= RotateBytes {
		return
	}
	// A stale-lock cleanup by another process may have replaced our lock.
	// Rename only while the lock on disk still holds our token.
	if !holdsLock(lock, token) {
		return
	}
	_ = os.Rename(path, s.File(rotatedName(name)))
}

// newToken is 16 random hex characters, written into a lock file so its
// holder can tell its own lock from a replacement. (Comparing inode numbers
// does not work: ext4 reuses the number of a removed file.)
func newToken() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		n := uint64(time.Now().UnixNano())
		for i := range raw {
			raw[i] = byte(n >> (8 * i))
		}
	}
	return hex.EncodeToString(raw[:])
}

// takeLock creates rotate.lock holding a fresh token and returns the token.
// It returns errLockHeld when a fresh lock exists, and the open error for
// anything else (a read-only folder, for example). A lock older than
// LockStale is removed, but only if it still holds the content we saw.
func (s Store) takeLock(o Options, lock string) (string, error) {
	if err := s.checkFolders(); err != nil {
		return "", err
	}
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(lock, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, 0o600)
		if err == nil {
			token := newToken()
			_, werr := f.WriteString(token)
			if cerr := f.Close(); werr == nil {
				werr = cerr
			}
			if werr != nil {
				os.Remove(lock)
				return "", werr
			}
			return token, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		seen, statErr := os.Lstat(lock)
		if statErr != nil || o.Now().Sub(seen.ModTime()) <= LockStale {
			return "", errLockHeld
		}
		// Stale. Remove it only if its content is still what we saw; a
		// process that got there first has made a fresh one.
		body, readErr := os.ReadFile(lock)
		if readErr != nil || !sameContent(lock, body) || os.Remove(lock) != nil {
			return "", errLockHeld
		}
	}
	return "", errLockHeld
}

// sameContent re-reads the lock and compares it with body.
func sameContent(lock string, body []byte) bool {
	again, err := os.ReadFile(lock)
	return err == nil && bytes.Equal(again, body)
}

// holdsLock reports whether the lock file on disk holds token.
func holdsLock(lock, token string) bool {
	body, err := os.ReadFile(lock)
	return err == nil && token != "" && string(body) == token
}

// releaseLock removes the lock when it still holds our token.
func releaseLock(lock, token string) {
	if holdsLock(lock, token) {
		os.Remove(lock)
	}
}
