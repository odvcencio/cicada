package main

import (
	"fmt"
	"os"
	"runtime/pprof"
	"strings"
	"sync"
	"time"

	"m31labs.dev/cicada/internal/runlog"
)

// cpuProfileCommands are the commands that accept --cpuprofile <file>.
var cpuProfileCommands = map[string]bool{"render": true, "stems": true, "apply": true, "check": true, "audition": true, "theory": true, "prove": true}

// stopCPUProfile ends the CPU profile that --cpuprofile started, if any. exitProcess
// calls it, so a command that fails still writes its profile.
var stopCPUProfile = func() {}

// exitLock makes the process end exactly once. The first caller of
// takeExit proceeds; any later caller blocks for good, so a second path (the
// return of main, or a signal) cannot end the process with another status
// while the first path is still closing the run log's line.
var exitLock sync.Mutex

// takeExit claims the process's one exit. It never releases the claim.
func takeExit() { exitLock.Lock() }

// interruptWait is how long a signal's exit waits for the run line.
const interruptWait = 5 * time.Millisecond

// finishRunLine and interruptTimer are seams for tests: the call that writes
// the run line, and the timer that bounds the wait for it.
var (
	finishRunLine  = func(code int) { runlog.Current().Finish(code) }
	interruptTimer = time.After
)

// interruptRunLine writes the run line for a signal's exit, waiting for it at
// most interruptWait (not the library's own bound), and returns.
func interruptRunLine(code int) {
	finished := make(chan struct{})
	go func() {
		finishRunLine(code)
		close(finished)
	}()
	select {
	case <-finished:
	case <-interruptTimer(interruptWait):
	}
}

// interruptPause is a seam for tests: when set, a signal's exit calls it after
// the run line and before it removes the work files, so a test can keep the
// command running while the exit is held.
var interruptPause func()

// exitProcess stops a running CPU profile, ends the run log's line for this
// command, and ends the process with code. Every exit in this package goes
// through it, so every command that records a run writes its line.
func exitProcess(code int) { exitProcessAfter(code, nil) }

// exitProcessAfter is exitProcess with a step that runs after the run log's
// line is written and before the process ends: an interrupt removes its work
// files there, so a render that is still running cannot rename them first and
// the status stays that of the interrupt.
func exitProcessAfter(code int, after func()) {
	takeExit()
	if after == nil {
		printTimingTable()
		stopCPUProfile()
		runlog.Current().Finish(code)
		os.Exit(code)
	}
	// A signal's path gives the run line only interruptWait, so that a slow
	// store does not hold up the exit while the command goes on; the line can
	// be lost then (see docs/manual/telemetry.md).
	interruptRunLine(code)
	if interruptPause != nil {
		interruptPause()
	}
	after()
	stopCPUProfile()
	os.Exit(code)
}

// startCPUProfileFlag looks for --cpuprofile <file> or --cpuprofile=<file>
// after a command that accepts it, starts a Go CPU profile written to that
// file, and returns the arguments without the flag. It returns args unchanged
// when the flag is absent or the command does not accept it.
func startCPUProfileFlag(args []string) ([]string, error) {
	if len(args) < 2 || !cpuProfileCommands[args[1]] {
		return args, nil
	}
	path := ""
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case i >= 2 && (arg == "--cpuprofile" || arg == "-cpuprofile"):
			if i+1 >= len(args) || args[i+1] == "" {
				return args, fmt.Errorf("--cpuprofile needs a file")
			}
			path = args[i+1]
			i++
		case i >= 2 && (strings.HasPrefix(arg, "--cpuprofile=") || strings.HasPrefix(arg, "-cpuprofile=")):
			_, path, _ = strings.Cut(arg, "=")
			if path == "" {
				return args, fmt.Errorf("--cpuprofile needs a file")
			}
		default:
			rest = append(rest, arg)
		}
	}
	if path == "" {
		return args, nil
	}
	file, err := os.Create(path)
	if err != nil {
		return args, fmt.Errorf("--cpuprofile: %w", err)
	}
	if err := pprof.StartCPUProfile(file); err != nil {
		file.Close()
		return args, fmt.Errorf("--cpuprofile: %w", err)
	}
	var once sync.Once
	stopCPUProfile = func() {
		// The signal's path and main's deferred call can both come here.
		once.Do(func() {
			pprof.StopCPUProfile()
			if err := file.Close(); err != nil {
				fmt.Fprintf(os.Stderr, "cicada: --cpuprofile: %v\n", err)
			}
		})
	}
	return rest, nil
}
