package editlog

import (
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// CIC-24a: the publication lock is per project (not per entry score), is
// derived identically for every cooperating process, and a second holder
// is refused with ErrPublicationBusy once its bounded wait expires.
func TestCIC24aPublicationLockExcludesSecondHolder(t *testing.T) {
	dir := t.TempDir()
	lockDir := filepath.Join(dir, "locks")
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", lockDir)
	score := filepath.Join(dir, "main.cicada")
	other := filepath.Join(dir, "other.cicada")

	first, err := AcquirePublicationLock(score)
	if err != nil {
		t.Fatal(err)
	}
	// Same project, different entry score: same lock.
	second, err := AcquirePublicationLockWithWait(other, 150*time.Millisecond)
	if err == nil {
		_ = second.Close()
		t.Fatal("second holder acquired the project lock while the first held it")
	}
	if !errors.Is(err, ErrPublicationBusy) {
		t.Fatalf("busy refusal = %v, want ErrPublicationBusy", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	third, err := AcquirePublicationLock(other)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	if err := third.Close(); err != nil {
		t.Fatal(err)
	}
	// The lock file is not unlinked on release (a waiter may hold an fd).
	if _, err := os.Stat(filepath.Join(lockDir, PublicationLockName(dir))); err != nil {
		t.Fatalf("lock file missing after release: %v", err)
	}
}

// A symlinked project path canonicalizes to the same lock.
func TestCIC24aPublicationLockCanonicalizesProjectRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	real := filepath.Join(dir, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(dir, "locks"))
	first, err := AcquirePublicationLock(filepath.Join(real, "main.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if _, err := AcquirePublicationLockWithWait(filepath.Join(link, "main.cicada"), 150*time.Millisecond); !errors.Is(err, ErrPublicationBusy) {
		t.Fatalf("symlinked root acquire = %v, want ErrPublicationBusy", err)
	}
}

// Helper process for the kill test: acquires the lock, signals readiness,
// then sleeps until killed. Guarded by env so a normal test run is a no-op.
func TestCIC24aLockHelperProcess(t *testing.T) {
	score := os.Getenv("CIC24A_HOLD_LOCK_FOR")
	if score == "" {
		return
	}
	lock, err := AcquirePublicationLock(score)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if ready := os.Getenv("CIC24A_LOCK_READY"); ready != "" {
		if err := os.WriteFile(ready, []byte("ready"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(time.Minute)
}

// A child killed while holding the lock releases it (the OS drops flock /
// LockFileEx locks on process death), so the next writer can proceed and
// reconcile the orphaned pending record.
func TestCIC24aKilledHolderReleasesLockForNextWriter(t *testing.T) {
	dir := t.TempDir()
	lockDir := filepath.Join(dir, "locks")
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", lockDir)
	score := filepath.Join(dir, "main.cicada")
	ready := filepath.Join(dir, "ready")
	t.Setenv("CIC24A_HOLD_LOCK_FOR", score)
	t.Setenv("CIC24A_LOCK_READY", ready)

	cmd := exec.Command(os.Args[0], "-test.run=^TestCIC24aLockHelperProcess$", "-test.v")
	cmd.Env = os.Environ()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("helper child never signalled readiness")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := AcquirePublicationLockWithWait(score, 150*time.Millisecond); !errors.Is(err, ErrPublicationBusy) {
		t.Fatalf("acquire while child holds lock = %v, want ErrPublicationBusy", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("killed helper exited cleanly")
	}
	lock, err := AcquirePublicationLockWithWait(score, 2*time.Second)
	if err != nil {
		t.Fatalf("acquire after child death: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
}

// CIC-24a2 Finding 3: the lock covers the whole project (the cicada.mod
// folder), not only the entry score's folder: two entry scores in
// different subfolders of one project take the same lock.
func TestCIC24a2PublicationLockCoversWholeProject(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(dir, "locks"))
	if err := os.WriteFile(filepath.Join(dir, "cicada.mod"), []byte("project p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	first, err := AcquirePublicationLock(filepath.Join(dir, "a", "x.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if _, err := AcquirePublicationLockWithWait(filepath.Join(dir, "b", "y.cicada"), 150*time.Millisecond); !errors.Is(err, ErrPublicationBusy) {
		t.Fatalf("acquire for sibling entry score = %v, want ErrPublicationBusy", err)
	}
}

// CIC-24a2 Finding 4: the lock folder does not depend on XDG variables:
// changing XDG_RUNTIME_DIR / XDG_CACHE_HOME between processes of the same
// user must not derive a different lock file.
func TestCIC24a2PublicationLockIgnoresXDGEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", "")
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(dir, "run1"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache1"))
	score := filepath.Join(dir, "main.cicada")
	first, err := AcquirePublicationLock(score)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(dir, "run2"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache2"))
	if _, err := AcquirePublicationLockWithWait(score, 150*time.Millisecond); !errors.Is(err, ErrPublicationBusy) {
		t.Fatalf("acquire under different XDG environment = %v, want ErrPublicationBusy", err)
	}
}

// CIC-24a2 Finding 6: a lock folder that cannot be created is reported as
// the publication lock, not as a bare mkdir error or a busy lock.
func TestCIC24a2PublicationLockErrorNamesLockPath(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	lockDir := filepath.Join(blocker, "locks")
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", lockDir)
	_, err := AcquirePublicationLockWithWait(filepath.Join(dir, "main.cicada"), 150*time.Millisecond)
	if err == nil {
		t.Fatal("acquire with uncreatable lock folder succeeded")
	}
	if errors.Is(err, ErrPublicationBusy) {
		t.Fatalf("uncreatable lock folder reported as busy: %v", err)
	}
	if !strings.Contains(err.Error(), "publication lock") || !strings.Contains(err.Error(), lockDir) {
		t.Fatalf("error does not name the publication lock folder %s: %v", lockDir, err)
	}
}

// CIC-24a3 Finding 3: a score reached through a symlinked subfolder
// resolves first, then walks up to cicada.mod, so it takes the same lock.
func TestCIC24a3PublicationLockSymlinkedSubfolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory symlinks need privileges on Windows")
	}
	root := t.TempDir()
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(root, "locks"))
	proj := filepath.Join(root, "proj")
	if err := os.MkdirAll(filepath.Join(proj, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "cicada.mod"), []byte("project p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "sub", "x.cicada"), []byte("tempo 120\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "sublink")
	if err := os.Symlink(filepath.Join(proj, "sub"), link); err != nil {
		t.Fatal(err)
	}
	realRoot, err := projectRoot(filepath.Join(link, "x.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	wantRoot, err := filepath.EvalSymlinks(proj)
	if err != nil {
		t.Fatal(err)
	}
	if realRoot != wantRoot {
		t.Fatalf("projectRoot through symlinked subfolder = %s, want %s", realRoot, wantRoot)
	}
	a, err := AcquirePublicationLock(filepath.Join(proj, "sub", "x.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := AcquirePublicationLockWithWait(filepath.Join(link, "x.cicada"), 150*time.Millisecond)
	if err == nil {
		_ = b.Close()
		t.Fatal("symlinked subfolder acquired a different lock")
	}
	if !errors.Is(err, ErrPublicationBusy) {
		t.Fatalf("symlinked subfolder acquire = %v, want ErrPublicationBusy", err)
	}
}

// CIC-24a3 Finding 5: the default lock folder does not depend on the
// session or environment: passwd home/.cache on Unix, %LOCALAPPDATA% on
// Windows, never $HOME/$TMPDIR//run/user (test override unaffected).
func TestCIC24a3DefaultPublicationLockDirIgnoresEnvironment(t *testing.T) {
	t.Setenv("HOME", filepath.Join(t.TempDir(), "fake-home"))
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "fake-tmp"))
	t.Setenv("LOCALAPPDATA", filepath.Join(t.TempDir(), "fake-local"))
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", "")
	got, err := defaultPublicationLockDir()
	if err != nil {
		t.Fatalf("default lock dir: %v", err)
	}
	switch runtime.GOOS {
	case "windows":
		want := filepath.Join(os.Getenv("LOCALAPPDATA"), "cicada", "locks")
		if got != want {
			t.Fatalf("windows default lock dir = %s, want %s", got, want)
		}
	case "js", "wasip1":
		// No OS lock on WebAssembly; nothing to pin.
	default:
		u, err := user.Current()
		if err != nil || u.HomeDir == "" {
			t.Skipf("no passwd home: %v", err)
		}
		want := filepath.Join(u.HomeDir, ".cache", "cicada", "locks")
		if got != want {
			t.Fatalf("default lock dir = %s, want passwd-home folder %s", got, want)
		}
		if strings.Contains(got, "/run/user/") {
			t.Fatalf("default lock dir depends on session runtime folder: %s", got)
		}
	}
}

// CIC-24a4 Finding 6: when the passwd home cannot be read, publishing
// refuses with a named lock-folder error instead of falling back to a
// working-directory-relative .cache folder.
func TestCIC24a4PublicationLockRefusesWithoutUserFolder(t *testing.T) {
	restore := publicationLockHomeDir
	defer func() { publicationLockHomeDir = restore }()
	publicationLockHomeDir = func() (string, error) { return "", errors.New("no passwd entry") }
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", "")
	if dir, err := defaultPublicationLockDir(); err == nil || dir != "" || !strings.Contains(err.Error(), "publication lock folder") {
		t.Fatalf("default lock dir without user folder = %q, err %v; want named refusal", dir, err)
	}
	dir := t.TempDir()
	if _, err := AcquirePublicationLock(filepath.Join(dir, "main.cicada")); err == nil || !strings.Contains(err.Error(), "publication lock folder") {
		t.Fatalf("acquire without user folder err = %v, want named lock-folder refusal", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".cache")); !os.IsNotExist(err) {
		t.Fatalf("relative .cache fallback was created: %v", err)
	}
}
