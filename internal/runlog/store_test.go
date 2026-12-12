package runlog

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// fillRuns writes a runs.jsonl just over the rotation size, made of whole
// valid lines, and returns the number of lines.
func fillRuns(t *testing.T, s Store) int {
	t.Helper()
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	line := fixtureLine("0000000000000000", "2026-12-07T10:00:00.000Z", func(l *Line) {
		l.Args = []string{strings.Repeat("x", 200)}
	})
	l := &line
	raw, _ := l.encode()
	raw = append(raw, '\n')
	n := RotateBytes/len(raw) + 2
	var buf bytes.Buffer
	for i := 0; i < n; i++ {
		buf.Write(raw)
	}
	if err := os.WriteFile(s.File(RunsFile), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if buf.Len() <= RotateBytes {
		t.Fatal("fixture too small")
	}
	return n
}

func finishOne(t *testing.T, e *testEnv) {
	t.Helper()
	BeginWith(e.opts, []string{"cicada", "check"}, "cli").Finish(0)
}

// A file over 4 MiB is renamed once; the reader reads both segments, the
// older first.
func TestRotation(t *testing.T) {
	root := project(t)
	s := projectStore(root)
	n := fillRuns(t, s)
	e := newEnv(t, root)
	finishOne(t, e)
	if info, err := os.Stat(s.File("runs.1.jsonl")); err != nil || info.Size() <= RotateBytes {
		t.Fatalf("runs.1.jsonl missing or small: %v", err)
	}
	if got := len(readLines(t, s.File(RunsFile))); got != 1 {
		t.Fatalf("new runs.jsonl has %d lines, want 1", got)
	}
	if _, err := os.Stat(s.File(rotateLock)); err == nil {
		t.Fatal("rotate.lock left behind")
	}
	// A second append does not rotate again.
	finishOne(t, e)
	if got := len(readLines(t, s.File(RunsFile))); got != 2 {
		t.Fatalf("runs.jsonl has %d lines, want 2", got)
	}
	log := mustRead(t, s)
	if len(log.Entries) != n+2 || log.Skipped != 0 {
		t.Fatalf("entries %d skipped %d; want %d and 0", len(log.Entries), log.Skipped, n+2)
	}
	// Both segments are read: the old lines come first (they are older).
	if log.Entries[0].Line.ID != "0000000000000000" || log.Entries[len(log.Entries)-1].Line.ID == "0000000000000000" {
		t.Fatal("segments not in order")
	}
}

func TestStaleLockIsRemoved(t *testing.T) {
	root := project(t)
	s := projectStore(root)
	fillRuns(t, s)
	lock := s.File(rotateLock)
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, root)
	// The test clock sits in 2026; make the lock look 1 minute old to it.
	old := e.opts.Now().Add(-time.Minute)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	finishOne(t, e)
	if _, err := os.Stat(s.File("runs.1.jsonl")); err != nil {
		t.Fatalf("stale lock blocked the rotation: %v", err)
	}
	if _, err := os.Stat(lock); err == nil {
		t.Fatal("stale lock still there")
	}
}

func TestHeldLockAppendsWithoutRotating(t *testing.T) {
	root := project(t)
	s := projectStore(root)
	n := fillRuns(t, s)
	lock := s.File(rotateLock)
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, root)
	now := e.opts.Now()
	if err := os.Chtimes(lock, now, now); err != nil { // fresh to the test clock
		t.Fatal(err)
	}
	finishOne(t, e)
	if _, err := os.Stat(s.File("runs.1.jsonl")); err == nil {
		t.Fatal("rotated although the lock was held")
	}
	if got := len(readLines(t, s.File(RunsFile))); got != n+1 {
		t.Fatalf("lines = %d, want %d (the append still happens)", got, n+1)
	}
	if _, err := os.Stat(lock); err != nil {
		t.Fatal("a lock that is not ours was removed")
	}
}

// Finish must come back inside the wait bound, print nothing without debug,
// and not panic, whatever the writer does.
func TestFinishNeverFailsTheCommand(t *testing.T) {
	enospc := &os.PathError{Op: "write", Path: "runs.jsonl", Err: syscall.ENOSPC}
	t.Run("full disk", func(t *testing.T) {
		e := newEnv(t, project(t))
		e.opts.Wait = 50 * time.Millisecond
		var writes atomic.Int32
		e.opts.Open = func(string, int, os.FileMode) (File, error) { return countingFail{enospc, &writes}, nil }
		r := BeginWith(e.opts, []string{"cicada", "check"}, "cli")
		if d := finishWithin(t, r, time.Second); d > 300*time.Millisecond {
			t.Fatalf("Finish took %v", d)
		}
		if writes.Load() != 1 {
			t.Fatalf("the stub was written to %d times, want 1: the failure path did not run", writes.Load())
		}
		if e.err.Len() != 0 {
			t.Fatalf("printed without debug: %q", e.err.String())
		}
	})
	t.Run("full disk with debug", func(t *testing.T) {
		e := newEnv(t, project(t))
		e.env["CICADA_TELEMETRY"] = "debug"
		var writes atomic.Int32
		e.opts.Open = func(string, int, os.FileMode) (File, error) { return countingFail{enospc, &writes}, nil }
		finishOne(t, e)
		out := e.err.String()
		if writes.Load() != 1 || strings.Count(out, "\n") != 1 || !strings.Contains(out, "no space left on device") {
			t.Fatalf("writes %d, debug output = %q, want one line naming the error", writes.Load(), out)
		}
	})
	t.Run("writer that blocks", func(t *testing.T) {
		e := newEnv(t, project(t))
		e.opts.Wait = 50 * time.Millisecond
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		e.opts.Open = func(string, int, os.FileMode) (File, error) { return blockingFile{release}, nil }
		r := BeginWith(e.opts, []string{"cicada", "check"}, "cli")
		d := finishWithin(t, r, 2*time.Second) // fails fast if the bound is gone
		if d < 50*time.Millisecond || d > 50*time.Millisecond+250*time.Millisecond {
			t.Fatalf("Finish took %v, want about 50 ms", d)
		}
	})
	t.Run("unwritable folder", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores folder permissions")
		}
		root := project(t)
		dir := projectStore(root).Dir
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0o700) })
		e := newEnv(t, root)
		e.opts.Wait = 50 * time.Millisecond
		r := BeginWith(e.opts, []string{"cicada", "check"}, "cli")
		if d := finishWithin(t, r, time.Second); d > 300*time.Millisecond {
			t.Fatalf("Finish took %v", d)
		}
		if e.err.Len() != 0 {
			t.Fatalf("printed without debug: %q", e.err.String())
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatalf("something was written: %v", entries)
		}
	})
	t.Run("no state folder", func(t *testing.T) {
		loose := t.TempDir() // no cicada.mod
		e := newEnv(t, loose)
		e.opts.StateDir = func() (string, error) { return "", errors.New("no home") }
		r := BeginWith(e.opts, []string{"cicada", "check"}, "cli")
		finishWithin(t, r, time.Second)
		if entries, _ := os.ReadDir(loose); len(entries) != 0 {
			t.Fatalf("a file appeared in the working folder: %v", entries)
		}
		if _, err := os.Stat(e.state); err == nil {
			t.Fatal("the unused state folder was created")
		}
		if e.err.Len() != 0 {
			t.Fatalf("printed without debug: %q", e.err.String())
		}
	})
}

// countingFail is a file whose Write fails, and counts the calls.
type countingFail struct {
	err    error
	writes *atomic.Int32
}

func (c countingFail) Write([]byte) (int, error)         { c.writes.Add(1); return 0, c.err }
func (c countingFail) ReadAt([]byte, int64) (int, error) { return 0, io.EOF }
func (c countingFail) Close() error                      { return nil }
func (c countingFail) Stat() (os.FileInfo, error)        { return nil, os.ErrNotExist }

type blockingFile struct{ release chan struct{} }

func (b blockingFile) Write(p []byte) (int, error)       { <-b.release; return len(p), nil }
func (b blockingFile) ReadAt([]byte, int64) (int, error) { return 0, errors.New("eof") }
func (b blockingFile) Close() error                      { return nil }
func (b blockingFile) Stat() (os.FileInfo, error)        { return nil, os.ErrNotExist }

func TestOffSwitch(t *testing.T) {
	for _, value := range []string{"off", "0", "false", "OFF"} {
		t.Run("env "+value, func(t *testing.T) {
			root := project(t)
			e := newEnv(t, root)
			e.env["CICADA_TELEMETRY"] = value
			finishOne(t, e)
			assertNothing(t, root, e.state)
		})
	}
	t.Run("project marker", func(t *testing.T) {
		root := project(t)
		s := projectStore(root)
		e := newEnv(t, root)
		if err := SetOff(s, true); err != nil {
			t.Fatal(err)
		}
		finishOne(t, e)
		if _, err := os.Stat(s.File(RunsFile)); err == nil {
			t.Fatal("wrote although the project store is off")
		}
		if on, reason := s.Status(e.opts); on || reason != ReasonMarker {
			t.Fatalf("status = %v %q", on, reason)
		}
		if err := SetOff(s, false); err != nil {
			t.Fatal(err)
		}
		finishOne(t, e)
		if len(readLines(t, s.File(RunsFile))) != 1 {
			t.Fatal("no line after turning it on")
		}
	})
	t.Run("user marker turns every store off", func(t *testing.T) {
		root := project(t)
		e := newEnv(t, root)
		user, _ := UserStore(e.opts)
		if err := SetOff(user, true); err != nil {
			t.Fatal(err)
		}
		finishOne(t, e)
		if _, err := os.Stat(projectStore(root).Dir); err == nil {
			t.Fatal("the project store was created although the user store is off")
		}
		if on, reason := projectStore(root).Status(e.opts); on || reason != ReasonUserMarker {
			t.Fatalf("status = %v %q", on, reason)
		}
	})
}

func assertNothing(t *testing.T, root, state string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(root, ".cicada")); err == nil {
		t.Fatal(".cicada was created")
	}
	if _, err := os.Stat(state); err == nil {
		t.Fatal("the state folder was created")
	}
}

func TestStoreChoice(t *testing.T) {
	root := project(t)
	sub := filepath.Join(root, "songs", "a")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	loose := t.TempDir()
	t.Run("score under a project", func(t *testing.T) {
		e := newEnv(t, loose) // the working folder is elsewhere
		r := BeginWith(e.opts, []string{"cicada", "check", "x"}, "cli")
		r.SetScore(filepath.Join(sub, "main.cicada"), "abc")
		r.Finish(0)
		s := projectStore(root)
		log := mustRead(t, s)
		if len(log.Entries) != 1 {
			t.Fatalf("project store has %d lines", len(log.Entries))
		}
		l := log.Entries[0].Line
		if l.Score.Path != "songs/a/main.cicada" {
			t.Fatalf("score path %q, want a path relative to the root with slashes", l.Score.Path)
		}
		if _, err := os.Stat(e.state); err == nil {
			t.Fatal("the user store was used")
		}
	})
	t.Run("relative score, working folder in the project", func(t *testing.T) {
		e := newEnv(t, sub)
		r := BeginWith(e.opts, []string{"cicada", "check"}, "cli")
		r.SetScore("main.cicada", "abc")
		r.Finish(0)
		log := mustRead(t, projectStore(root))
		last := log.Entries[len(log.Entries)-1].Line
		if last.Score.Path != "songs/a/main.cicada" || last.Cwd != "songs/a" {
			t.Fatalf("score %q cwd %q", last.Score.Path, last.Cwd)
		}
	})
	t.Run("loose score", func(t *testing.T) {
		e := newEnv(t, root) // the working folder IS a project; the score is not
		r := BeginWith(e.opts, []string{"cicada", "check"}, "cli")
		r.SetScore(filepath.Join(loose, "main.cicada"), "abc")
		r.Finish(0)
		user, _ := UserStore(e.opts)
		log := mustRead(t, user)
		if len(log.Entries) != 1 {
			t.Fatalf("user store has %d lines", len(log.Entries))
		}
		l := log.Entries[0].Line
		if !filepath.IsAbs(l.Cwd) || l.Score.Path != filepath.ToSlash(filepath.Join(loose, "main.cicada")) {
			t.Fatalf("user store paths must be absolute: cwd %q score %q", l.Cwd, l.Score.Path)
		}
		if _, err := os.Stat(filepath.Join(loose, ".cicada")); err == nil {
			t.Fatal("a loose score got a folder beside it")
		}
	})
	t.Run("no score, working folder in a project", func(t *testing.T) {
		e := newEnv(t, sub)
		s, err := ResolveStore(e.opts, "")
		if err != nil || s.Root != root || s.User {
			t.Fatalf("store %+v, %v", s, err)
		}
	})
	t.Run("no score, no project", func(t *testing.T) {
		e := newEnv(t, loose)
		s, err := ResolveStore(e.opts, "")
		if err != nil || !s.User || s.Dir != filepath.Join(e.state, "telemetry") {
			t.Fatalf("store %+v, %v", s, err)
		}
	})
}

func TestFinishTwiceWritesOnce(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	r := BeginWith(e.opts, []string{"cicada", "check"}, "cli")
	r.Finish(0)
	r.Finish(3)
	r.SetErrorCode("late") // setters after Finish do nothing
	lines := readLines(t, projectStore(root).File(RunsFile))
	if len(lines) != 1 || !strings.Contains(string(lines[0]), `"exit":0`) || strings.Contains(string(lines[0]), "late") {
		t.Fatalf("lines: %q", lines)
	}
	var nilRun *Run
	nilRun.Finish(1) // nil is safe
	nilRun.SetCommand("x")
}

func TestLineCaps(t *testing.T) {
	e := newEnv(t, project(t))
	t.Run("args", func(t *testing.T) {
		args := []string{"cicada", "render", strings.Repeat("a", 1000)}
		for i := 0; i < 30; i++ {
			args = append(args, strings.Repeat("b", 200))
		}
		r := BeginWith(e.opts, args, "cli")
		if len(r.line.Args[0]) != MaxArgBytes {
			t.Fatalf("first long argument is %d bytes, want %d", len(r.line.Args[0]), MaxArgBytes)
		}
		total := 0
		for _, a := range r.line.Args {
			total += len(a)
		}
		if total > MaxArgsBytes || !r.line.Truncated || len(r.line.Args) >= 30 {
			t.Fatalf("args total %d, truncated %v, count %d", total, r.line.Truncated, len(r.line.Args))
		}
	})
	t.Run("a character is not split", func(t *testing.T) {
		got, cut := capArgs([]string{strings.Repeat("é", 200)})
		if !cut || len(got[0]) > MaxArgBytes || strings.ContainsRune(got[0], '�') {
			t.Fatalf("got %d bytes, cut %v", len(got[0]), cut)
		}
	})
	t.Run("a line over 16 KiB drops its longest lists", func(t *testing.T) {
		r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
		for i := 0; i < 60; i++ {
			r.AddStage("stage."+strings.Repeat("s", 150), 1, 1, map[string]int64{"frames": 1})
		}
		big := make([]any, 0, 1000)
		for i := 0; i < 1000; i++ {
			big = append(big, strings.Repeat("w", 30))
		}
		r.SetResult("render", bptr(true), map[string]any{"warnings": big, "outputs": 1})
		line := r.line
		data, err := line.encode()
		if err != nil {
			t.Fatal(err)
		}
		if len(data) > MaxLineBytes {
			t.Fatalf("line is %d bytes", len(data))
		}
		if !line.Truncated || line.StagesDropped < 60 {
			t.Fatalf("truncated %v, dropped %d", line.Truncated, line.StagesDropped)
		}
		if line.Result["outputs"] == nil || line.Result["gate"] != "render" {
			t.Fatalf("scalar results must survive: %v", line.Result)
		}
		if _, ok := line.Result["warnings"]; ok {
			t.Fatal("the long list should be dropped")
		}
	})
	t.Run("stage cap", func(t *testing.T) {
		r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
		for i := 0; i < 50; i++ {
			r.AddStage("s", 0, 1, nil)
		}
		if len(r.line.Stages) != MaxStages || r.line.StagesDropped != 2 {
			t.Fatalf("stages %d dropped %d", len(r.line.Stages), r.line.StagesDropped)
		}
	})
	t.Run("lists are never null", func(t *testing.T) {
		r := BeginWith(e.opts, []string{"cicada"}, "cli")
		line := r.line
		line.Args = nil
		line.Stages = nil
		data, _ := line.encode()
		if !strings.Contains(string(data), `"args":[]`) || !strings.Contains(string(data), `"stages":[]`) || !strings.Contains(string(data), `"score":null`) {
			t.Fatalf("line: %s", data)
		}
	})
}

func TestBeginReadsEnvironment(t *testing.T) {
	e := newEnv(t, t.TempDir())
	e.env["CICADA_SESSION"] = "song-42"
	e.env["CICADA_ACTOR"] = "claude"
	r := BeginWith(e.opts, []string{"cicada", "asset", "add", "x.wav"}, "mcp")
	l := r.line
	if l.Session != "song-42" || l.Actor != "claude" || l.Via != "mcp" || l.Command != "asset" {
		t.Fatalf("line %+v", l)
	}
	if l.Binary.Revision != "58f19b05a1c2" || !l.Binary.Modified || l.Binary.SoundRevision != 2 {
		t.Fatalf("binary %+v", l.Binary)
	}
	if len(l.ID) != 16 || r.ID() != l.ID {
		t.Fatalf("id %q", l.ID)
	}
	r.SetCommand("asset add")
	r.SetActor("alice") // CICADA_ACTOR wins
	if r.line.Command != "asset add" || r.line.Actor != "claude" || len(r.line.Args) != 1 || r.line.Args[0] != "x.wav" {
		t.Fatalf("after setters: %+v", r.line)
	}
	delete(e.env, "CICADA_ACTOR")
	r2 := BeginWith(e.opts, []string{"cicada"}, "cli")
	if r2.line.Actor != "cli" {
		t.Fatalf("default actor %q", r2.line.Actor)
	}
	r2.SetActor("alice")
	if r2.line.Actor != "alice" {
		t.Fatal("--author should set the actor")
	}
}

func TestPruneDropsOldLines(t *testing.T) {
	root := project(t)
	s := projectStore(root)
	e := newEnv(t, root) // now = 2026-12-08 14:00
	writeFixture(t, s, RunsFile,
		fixtureLine("aaaaaaaaaaaaaaa1", "2026-10-01T10:00:00.000Z", nil),
		fixtureLine("aaaaaaaaaaaaaaa2", "2026-12-07T10:00:00.000Z", nil),
		`{"schema":"cicada.run.v1","id":"torn`,
	)
	res, err := Prune(e.opts, s, 30)
	if err != nil || res.Kept != 1 || res.Removed != 2 {
		t.Fatalf("prune: %+v %v", res, err)
	}
	log := mustRead(t, s)
	if len(log.Entries) != 1 || log.Entries[0].Line.ID != "aaaaaaaaaaaaaaa2" || log.Skipped != 0 {
		t.Fatalf("after prune: %d entries, skipped %d", len(log.Entries), log.Skipped)
	}
	// A held lock stops it.
	if err := os.WriteFile(s.File(rotateLock), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	now := e.opts.Now()
	os.Chtimes(s.File(rotateLock), now, now)
	if _, err := Prune(e.opts, s, 0); !errors.Is(err, ErrStoreUnreadable) {
		t.Fatalf("held lock: %v", err)
	}
	if len(mustRead(t, s).Entries) != 1 {
		t.Fatal("pruned although the lock was held")
	}
}

func TestErrors(t *testing.T) {
	err := error(&Error{Code: CodeUnknownRun, Message: "no run has id \"x\""})
	if !errors.Is(err, ErrUnknownRun) || errors.Is(err, ErrUnknownSession) {
		t.Fatal("errors.Is must match on code")
	}
	var typed *Error
	if !errors.As(err, &typed) || typed.Exit() != 1 || (&Error{Code: CodeUsage}).Exit() != 2 {
		t.Fatal("exit status")
	}
	// An unreadable segment is store_unreadable.
	dir := t.TempDir()
	s := Store{Dir: dir}
	if err := os.Mkdir(s.File(RunsFile), 0o700); err != nil { // a folder where the file should be
		t.Fatal(err)
	}
	if _, err := Read(s); !errors.Is(err, ErrStoreUnreadable) {
		t.Fatalf("Read: %v", err)
	}
}
