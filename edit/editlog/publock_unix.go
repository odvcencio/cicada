//go:build !windows && !js && !wasip1

package editlog

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func lockFile(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}

func unlockFile(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_UN)
}

// isLockBusy reports whether err means another process holds the lock, as
// opposed to locking being unavailable: only EWOULDBLOCK is retried.
func isLockBusy(err error) bool {
	return errors.Is(err, unix.EWOULDBLOCK)
}

// fallbackPublicationLockHome is the per-uid folder for a uid with no
// usable passwd entry: /tmp/cicada-locks-<uid> (CIC-24a4 Finding 7).
func fallbackPublicationLockHome(uid int) string {
	return filepath.Join("/tmp", fmt.Sprintf("cicada-locks-%d", uid))
}

// passwdHomeForUID reads the passwd database at passwdFilePath for
// uid's home. readable is false when the file cannot be opened at all
// (no passwd database on this system), in which case callers use the
// per-uid fallback (platformPublicationLockHomeDir).
func passwdHomeForUID(uid int) (home string, found bool, readable bool) {
	f, err := os.Open(passwdFilePath)
	if err != nil {
		return "", false, false
	}
	defer f.Close()
	want := strconv.Itoa(uid)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), ":")
		if len(fields) >= 6 && fields[2] == want {
			return fields[5], true, true
		}
	}
	return "", false, true
}

// usablePasswdHome reports whether a passwd home can hold the
// publication lock folder (CIC-24b3 Findings 4 and 6): it is an
// absolute folder that exists, or whose nearest existing ancestor
// is a writable folder so it can be created. Conventional
// non-homes ("", "/", "/nonexistent", "/var/empty", "/dev/null")
// never qualify, whatever the filesystem says -- a uid such as
// nobody (65534, /nonexistent) must reach the per-uid fallback,
// not fail every write, and root must not be able to create
// /nonexistent into a passwd home.
func usablePasswdHome(home string) bool {
	cleaned := filepath.Clean(strings.TrimSpace(home))
	if !filepath.IsAbs(cleaned) {
		return false
	}
	switch cleaned {
	case "/", "/nonexistent", "/var/empty", "/dev/null":
		return false
	}
	if info, err := os.Stat(cleaned); err == nil {
		return info.IsDir()
	} else if !errors.Is(err, os.ErrNotExist) {
		return false
	}
	ancestor := cleaned
	for {
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return false
		}
		info, err := os.Stat(parent)
		if err == nil {
			return info.IsDir() && unix.Access(parent, unix.W_OK) == nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false
		}
		ancestor = parent
	}
}

// platformPublicationLockHomeDir is the one lock-folder rule for a
// uid (CIC-24b3 Findings 4 and 6): read the passwd file
// (passwdHomeForUID); if it has an entry for the numeric uid whose
// home folder exists or can be created (usablePasswdHome), use it.
// In every other case -- no entry, an unreadable passwd file, a
// home that cannot be created -- use the per-uid fallback folder.
// Never user.LookupId or user.Current, and never $HOME or $USER:
// in some builds and NSS configurations those change the answer
// with the launcher's environment, splitting the lock between
// processes of the same uid on the same machine.
func platformPublicationLockHomeDir() (string, error) {
	uid := os.Getuid()
	if home, found, readable := passwdHomeForUID(uid); readable && found && usablePasswdHome(home) {
		return filepath.Clean(strings.TrimSpace(home)), nil
	}
	return fallbackPublicationLockHome(uid), nil
}

// makePublicationLockDir creates the lock folder. For the per-uid
// fallback folder in world-writable /tmp it creates every component
// 0700 and refuses -- naming the path -- any component that is not a
// real (non-symlink) folder owned by this uid with mode exactly 0700
// (CIC-24b2 Finding 10): another local user must not be able to
// pre-create the folder to split the lock. Other homes keep the
// historical MkdirAll behaviour.
func makePublicationLockDir(dir, home string) error {
	if home == "" || home != fallbackPublicationLockHome(os.Getuid()) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("publication lock %s: %w", dir, err)
		}
		return nil
	}
	rel, err := filepath.Rel(home, dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("publication lock folder %s: lock folder %s is not under the per-uid folder %s", dir, dir, home)
	}
	components := []string{home}
	if rel != "." {
		cur := home
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			cur = filepath.Join(cur, part)
			components = append(components, cur)
		}
	}
	uid := uint32(os.Getuid())
	for _, component := range components {
		info, statErr := os.Lstat(component)
		if errors.Is(statErr, os.ErrNotExist) {
			if mkErr := os.Mkdir(component, 0o700); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
				return fmt.Errorf("publication lock folder %s: %w", component, mkErr)
			}
			info, statErr = os.Lstat(component)
		}
		if statErr != nil {
			return fmt.Errorf("publication lock folder %s: %w", component, statErr)
		}
		ownerOK := false
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			ownerOK = st.Uid == uid
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !ownerOK || info.Mode().Perm() != 0o700 {
			return fmt.Errorf("publication lock folder %s: not a real folder owned by uid %d with mode 0700 (mode %o); refusing", component, uid, info.Mode().Perm())
		}
	}
	return nil
}

// lockOpenExtraFlags makes the lock file open refuse a symlink
// planted at its predictable path (CIC-24b2 Finding 10).
func lockOpenExtraFlags() int {
	return unix.O_NOFOLLOW
}

func platformPublicationLockSuffix() []string {
	return []string{".cache", "cicada", "locks"}
}
