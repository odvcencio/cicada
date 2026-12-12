package runlog

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Limits of the crash files (design section 3).
const (
	MaxCrashBytes = 64 << 10
	KeepCrashes   = 20
	crashFolder   = "crashes"
)

const crashCut = "\n[cut: the file is limited to 64 KiB]\n"

// WriteCrash saves the text of a panic (the message and the stack) to
// crashes/<run id>.txt in the run's store and returns the file's absolute
// path, or "" when nothing was written: telemetry is off, the store cannot
// be written, or the run is nil. The text is cut to 64 KiB, and only the 20
// newest crash files are kept. The panic handler calls this once, then
// SetPanic, which records the file name relative to the store.
func (r *Run) WriteCrash(text string) string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	scorePath := ""
	if r.line.Score != nil {
		scorePath = r.line.Score.Path
	}
	id := r.line.ID
	r.mu.Unlock()
	o := r.o
	if r.envOff || EnvOff(o) {
		return ""
	}
	store, err := ResolveStore(o, scorePath)
	if err != nil {
		return ""
	}
	if on, _ := store.Status(o); !on {
		return ""
	}
	// The panic path must go on even when the file system is stuck, so the
	// write gets a time bound, as Finish does.
	type result struct {
		path string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			if v := recover(); v != nil {
				done <- result{err: fmt.Errorf("panic: %v", v)}
			}
		}()
		path, err := store.writeCrash(id, text)
		done <- result{path, err}
	}()
	timer := time.NewTimer(o.CrashWait)
	defer timer.Stop()
	var path string
	select {
	case res := <-done:
		if res.err != nil {
			debugf(o, res.err)
			return ""
		}
		path = res.path
	case <-timer.C:
		debugf(o, fmt.Errorf("crash file still being written after %v", o.CrashWait))
		return ""
	}
	r.mu.Lock()
	r.crashFile = crashFolder + "/" + id + ".txt"
	r.mu.Unlock()
	return path
}

func (s Store) writeCrash(id, text string) (string, error) {
	// Refuse a store whose folders are links: trimming would delete files in
	// the link's target.
	if err := s.checkFolders(crashFolder); err != nil {
		return "", err
	}
	if err := prepare(s); err != nil {
		return "", err
	}
	dir := s.File(crashFolder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if len(text) > MaxCrashBytes {
		text = cutUTF8(text, MaxCrashBytes-len(crashCut)) + crashCut
	}
	path := filepath.Join(dir, id+".txt")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|noFollow, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(text)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	trimCrashes(dir)
	return path, nil
}

// trimCrashes removes all but the newest KeepCrashes files, by modification
// time and then by name.
func trimCrashes(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type file struct {
		name string
		mod  int64
	}
	var files []file
	for _, e := range entries {
		if e.IsDir() || !isCrashName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, file{e.Name(), info.ModTime().UnixNano()})
	}
	if len(files) <= KeepCrashes {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].mod != files[j].mod {
			return files[i].mod > files[j].mod
		}
		return files[i].name > files[j].name
	})
	for _, f := range files[KeepCrashes:] {
		os.Remove(filepath.Join(dir, f.name))
	}
}

// isCrashName is a run id of 16 hex characters plus ".txt". Trimming removes
// nothing else.
func isCrashName(name string) bool {
	id, ok := strings.CutSuffix(name, ".txt")
	if !ok || len(id) != 16 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
