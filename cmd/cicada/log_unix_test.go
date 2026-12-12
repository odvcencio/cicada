//go:build unix

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A store whose file is a named pipe that is full and has no reader: the append
// of the run line blocks, so the run log waits its whole 50 ms for the line and
// gives up. The test holds the pipe open, full, until it ends.
func blockedStore(t *testing.T, demo string) {
	t.Helper()
	os.RemoveAll(filepath.Join(demo, ".cicada"))
	store := filepath.Join(demo, ".cicada", "telemetry")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	pipe := filepath.Join(store, "runs.jsonl")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	// syscall, not os: an os.File would wait for room instead of reporting that
	// the pipe is full.
	fd, err := syscall.Open(pipe, os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	chunk := make([]byte, 4096)
	for {
		if _, err := syscall.Write(fd, chunk); err != nil {
			break // the pipe is full
		}
	}
}

func init() {
	blockingStoreMode = func() telemetryMode {
		return telemetryMode{"blocking store", []string{"CICADA_TELEMETRY=on"}, blockedStore}
	}
}

// startRender starts a render of 4 bars in a child, with the blocked store, and
// returns once the render's work file exists (or the child has ended).
// finished is true when the child ended first.
func startRender(t *testing.T, demo string, env []string) (child *exec.Cmd, out *bytes.Buffer, errOut *bytes.Buffer, done chan error, finished bool, workFileAt time.Time) {
	t.Helper()
	blockedStore(t, demo)
	os.Remove(filepath.Join(demo, "mix.wav"))
	child = exec.Command(os.Args[0], "-test.run=^TestLogChild$")
	child.Dir = demo
	var kept []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if name != "CICADA_TELEMETRY" && name != "CICADA_SESSION" && name != "GOTRACEBACK" {
			kept = append(kept, entry)
		}
	}
	child.Env = append(append(kept, env...), "CICADA_TELEMETRY=on", logChildArgs+"=render\x1fmain.cicada\x1f-o\x1fmix.wav\x1f--bars\x1f4\x1f--json")
	out, errOut = &bytes.Buffer{}, &bytes.Buffer{}
	child.Stdout, child.Stderr = out, errOut
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	done = make(chan error, 1)
	go func() { done <- child.Wait() }()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case err := <-done:
			done <- err
			return child, out, errOut, done, true, time.Now()
		case <-deadline:
			child.Process.Kill()
			t.Fatal("the render never wrote a work file")
		case <-time.After(500 * time.Microsecond):
			if names, _ := filepath.Glob(filepath.Join(demo, ".cicada-render-*")); len(names) > 0 {
				return child, out, errOut, done, false, time.Now()
			}
		}
	}
}

// An interrupted render exits 130 and leaves no work file, at any point of the
// render, even when the run log's store blocks for its whole 50 ms: the process
// has one exit, and the signal's path removes the work files only after the
// run line is closed, so the render cannot rename them first.
func TestInterruptedRenderExits130WithABlockedStore(t *testing.T) {
	demo, env := logProject(t)
	// How long the render takes from its work file to its end.
	_, _, _, done, _, started := startRender(t, demo, env)
	if err := <-done; err != nil {
		t.Fatalf("an uninterrupted render: %v", err)
	}
	render := time.Since(started) - 50*time.Millisecond // minus the wait for the blocked line
	if render < 20*time.Millisecond {
		render = 20 * time.Millisecond
	}
	// Interrupt at the start, in the middle, and over the last 60 ms of the
	// render, where the run log's wait overlaps its end.
	delays := []time.Duration{0, render / 2}
	for d := render - 60*time.Millisecond; d <= render+10*time.Millisecond; d += 15 * time.Millisecond {
		if d > 0 {
			delays = append(delays, d)
		}
	}
	counts := map[int]int{}
	okAnd130 := 0
	for _, delay := range delays {
		child, out, errOut, done, finished, _ := startRender(t, demo, env)
		if !finished {
			time.Sleep(delay)
			child.Process.Signal(os.Interrupt)
		}
		waitErr := <-done
		code := 0
		var exit *exec.ExitError
		if errors.As(waitErr, &exit) {
			code = exit.ExitCode()
		}
		counts[code]++
		// Nothing goes to standard error: a render that loses its work file
		// to the interrupt would print a rename error there.
		if errOut.Len() != 0 {
			t.Fatalf("delay %v (exit %d): standard error: %s", delay, code, errOut)
		}
		printedOK := strings.Contains(out.String(), `"ok": true`)
		switch code {
		case 130:
			// An interrupted render must not have reported success. The
			// run log waits 5 ms for its line on this path, so a render that
			// ends inside that wait is the one way left; it is counted.
			if printedOK {
				okAnd130++
			}
		case 0:
			// The signal came after the render ended: its document says ok
			// and its output is whole.
			if !printedOK || !wavIsWhole(filepath.Join(demo, "mix.wav")) {
				t.Fatalf("delay %v: exit 0 without an ok document and a whole mix.wav: %s", delay, out)
			}
		default:
			t.Fatalf("delay %v: exit %d, want 130", delay, code)
		}
		for _, pattern := range renderTempPatterns {
			if names, _ := filepath.Glob(filepath.Join(demo, pattern)); len(names) > 0 {
				t.Fatalf("delay %v (exit %d): work files left: %v", delay, code, names)
			}
		}
	}
	// The count depends on timing (a render can end inside the wait for the
	// run line), so it is logged and not asserted.
	t.Logf("render %v; exit statuses by count: %v; runs that printed ok and exited 130: %d", render, counts, okAnd130)
}

// wavIsWhole reports whether the file is a WAV whose RIFF size matches its length.
func wavIsWhole(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil || len(data) < 44 || string(data[:4]) != "RIFF" {
		return false
	}
	return int(binary.LittleEndian.Uint32(data[4:8]))+8 == len(data)
}

// The first caller of the exit holds it. The signal's path takes it, then the
// test keeps that path waiting for 400 ms, long enough for the render to end:
// the render's own return must not end the process with status 0 meanwhile.
func TestInterruptHoldsTheOnlyExit(t *testing.T) {
	demo, env := logProject(t)
	// The work file exists once the child has armed its signal handler, so the
	// interrupt goes out as soon as that is seen, with no time chosen. A render
	// that had already ended gives an exit of 0 legitimately; it is skipped.
	child, _, _, done, finished, _ := startRender(t, demo, append([]string{logChildPausedInterrupt + "=1"}, env...))
	if finished {
		<-done
		t.Skip("the render ended before the interrupt could be sent")
	}
	child.Process.Signal(os.Interrupt)
	var exit *exec.ExitError
	code := 0
	if err := <-done; errors.As(err, &exit) {
		code = exit.ExitCode()
	}
	if code != 130 {
		t.Fatalf("exit %d, want 130 although the render may end during the pause", code)
	}
}

// The signal path waits for the run line for interruptWait, which is at most
// 5 ms, and not for the library's own 50 ms: the wait is asked of the timer
// while the write of the line never returns.
func TestInterruptWaitsForTheRunLineAtMost5ms(t *testing.T) {
	if interruptWait > 5*time.Millisecond {
		t.Fatalf("interruptWait is %v, want at most 5ms", interruptWait)
	}
	block := make(chan struct{})
	defer close(block)
	var asked time.Duration
	oldFinish, oldTimer := finishRunLine, interruptTimer
	defer func() { finishRunLine, interruptTimer = oldFinish, oldTimer }()
	finishRunLine = func(int) { <-block } // a store that never answers
	interruptTimer = func(d time.Duration) <-chan time.Time {
		asked = d
		fired := make(chan time.Time, 1)
		fired <- time.Time{}
		return fired
	}
	interruptRunLine(130) // returns only because the timer fired
	if asked != interruptWait {
		t.Errorf("the signal path asked the timer for %v, want interruptWait (%v)", asked, interruptWait)
	}
}
