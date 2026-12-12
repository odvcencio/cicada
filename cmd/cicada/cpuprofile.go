package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// extractCPUProfileFlag looks for --cpuprofile <file> or --cpuprofile=<file>
// after a command that accepts it, and returns the arguments without the
// flag together with the profile destination. Extraction is pure: it opens
// nothing, so the caller can validate the command's paths against the
// destination (see validateCPUProfileDestination) before any file is
// created. It returns args unchanged and an empty destination when the flag
// is absent or the command does not accept it.
func extractCPUProfileFlag(args []string) ([]string, string, error) {
	if len(args) < 2 || !cpuProfileCommands[args[1]] {
		return args, "", nil
	}
	path := ""
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case i >= 2 && (arg == "--cpuprofile" || arg == "-cpuprofile"):
			if i+1 >= len(args) || args[i+1] == "" {
				return args, "", fmt.Errorf("--cpuprofile needs a file")
			}
			path = args[i+1]
			i++
		case i >= 2 && (strings.HasPrefix(arg, "--cpuprofile=") || strings.HasPrefix(arg, "-cpuprofile=")):
			_, path, _ = strings.Cut(arg, "=")
			if path == "" {
				return args, "", fmt.Errorf("--cpuprofile needs a file")
			}
		default:
			rest = append(rest, arg)
		}
	}
	return rest, path, nil
}

// cpuProfileCandidates returns the paths a command names: every argument
// after the command, plus the value of any --flag=value form. Treating every
// value as a candidate may refuse a destination that happens to spell a
// non-path value, but it cannot miss an input or output path.
func cpuProfileCandidates(args []string) []string {
	var candidates []string
	if len(args) < 3 {
		return candidates
	}
	for _, arg := range args[2:] {
		if arg == "" {
			continue
		}
		candidates = append(candidates, arg)
		if _, value, ok := strings.Cut(arg, "="); ok && value != "" {
			candidates = append(candidates, value)
		}
	}
	return candidates
}

// validateCPUProfileDestination refuses a profile destination that aliases
// any of the command's paths (by spelling, by resolved path, or by file
// identity, so hard links count) or that already exists. It touches no
// file: a refusal here leaves every named byte untouched, unlike the
// truncating create it replaces.
func validateCPUProfileDestination(profile string, candidates []string) error {
	resolvedProfile := resolveProfilePath(profile)
	alias := func(candidate string) error {
		return fmt.Errorf("--cpuprofile: %s aliases %s, a command input or output; choose a different destination", profile, candidate)
	}
	profileInfo, profileErr := os.Stat(profile)
	for _, candidate := range candidates {
		if candidate == profile || resolveProfilePath(candidate) == resolvedProfile {
			return alias(candidate)
		}
		if profileErr == nil {
			if candidateInfo, err := os.Stat(candidate); err == nil && os.SameFile(profileInfo, candidateInfo) {
				return alias(candidate)
			}
		}
	}
	if _, err := os.Lstat(profile); err == nil {
		return fmt.Errorf("--cpuprofile: %s already exists; choose a fresh destination (profile files are never overwritten)", profile)
	}
	return nil
}

// resolveProfilePath spells p as the absolute path it names on disk,
// resolving symbolic links in every component that exists (including a
// dangling final link when the runtime reports its target).
func resolveProfilePath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, _ := filepath.EvalSymlinks(abs); resolved != "" {
		return resolved
	}
	var rest []string
	dir := abs
	for {
		rest = append(rest, filepath.Base(dir))
		parent := filepath.Dir(dir)
		if parent == dir {
			return abs
		}
		dir = parent
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			parts := []string{resolved}
			for i := len(rest) - 1; i >= 0; i-- {
				if rest[i] != "." && rest[i] != string(filepath.Separator) {
					parts = append(parts, rest[i])
				}
			}
			return filepath.Join(parts...)
		}
	}
}

// startCPUProfile opens profile exclusively (a destination created between
// validation and here still refuses rather than truncates) and starts
// profiling into it. A start that fails removes the file it just created.
func startCPUProfile(profile string) error {
	file, err := os.OpenFile(profile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("--cpuprofile: %s already exists; choose a fresh destination (profile files are never overwritten)", profile)
		}
		return fmt.Errorf("--cpuprofile: %w", err)
	}
	if err := pprof.StartCPUProfile(file); err != nil {
		file.Close()
		_ = os.Remove(profile)
		return fmt.Errorf("--cpuprofile: %w", err)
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
	return nil
}

// startCPUProfileFlag is extractCPUProfileFlag followed by destination
// validation and startCPUProfile: the one-step form. main separates the
// steps so that --help and the command's own paths are settled before the
// destination is opened.
func startCPUProfileFlag(args []string) ([]string, error) {
	rest, profile, err := extractCPUProfileFlag(args)
	if err != nil {
		return args, err
	}
	if profile == "" {
		return args, nil
	}
	if err := validateCPUProfileDestination(profile, cpuProfileCandidates(rest)); err != nil {
		return args, err
	}
	if err := startCPUProfile(profile); err != nil {
		return args, err
	}
	return rest, nil
}
