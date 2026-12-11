//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package runlog

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Item 7: WriteCrash returns within its bound when the file system is stuck.
// A named pipe with no reader blocks the open, as a stuck mount would.
func TestWriteCrashHasATimeBound(t *testing.T) {
	root := project(t)
	s := projectStore(root)
	dir := filepath.Join(s.Dir, crashFolder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, root)
	e.opts.CrashWait = 100 * time.Millisecond
	r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
	fifo := filepath.Join(dir, r.ID()+".txt")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { // free the blocked open
		if f, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
			f.Close()
		}
	})
	done := make(chan string, 1)
	start := time.Now()
	go func() { done <- r.WriteCrash("boom") }()
	select {
	case got := <-done:
		d := time.Since(start)
		if got != "" || d < 100*time.Millisecond || d > 100*time.Millisecond+500*time.Millisecond {
			t.Fatalf("returned %q after %v, want \"\" after about 100 ms", got, d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("WriteCrash did not return")
	}
	if r.crashFile != "" {
		t.Fatal("a crash file that was not written must not be named in the line")
	}
}
