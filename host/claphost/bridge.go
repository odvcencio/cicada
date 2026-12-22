package claphost

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Windows hosting under WSL is opt-in. Select a process per stage, so a
// Windows instrument can feed a native insert and vice versa. The project
// always refers to and hashes the original path on the Linux side.
func windowsWorker() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	return strings.TrimSpace(os.Getenv("CICADA_WINDOWS_WORKER"))
}

func workerForPlugin(native, plugin string) (string, bool, error) {
	if runtime.GOOS != "linux" {
		return native, false, nil
	}
	f, err := os.Open(plugin)
	if err != nil {
		return "", false, err
	}
	var magic [2]byte
	_, err = io.ReadFull(f, magic[:])
	f.Close()
	if err != nil || string(magic[:]) != "MZ" {
		return native, false, nil
	}
	exe := windowsWorker()
	if exe == "" {
		return "", false, fmt.Errorf("Windows plugin %s needs a Windows worker under WSL. Set CICADA_WINDOWS_WORKER to its absolute Linux path", plugin)
	}
	if !filepath.IsAbs(exe) {
		return "", false, fmt.Errorf("CICADA_WINDOWS_WORKER must be an absolute Linux path")
	}
	if st, err := os.Stat(exe); err != nil || !st.Mode().IsRegular() {
		return "", false, fmt.Errorf("cannot find the Windows plugin worker at %s", exe)
	}
	return exe, true, nil
}

func windowsPath(ctx context.Context, path string) (string, error) {
	if path == "-" {
		return path, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	out, err := exec.CommandContext(ctx, "wslpath", "-w", abs).Output()
	value := strings.TrimSuffix(string(out), "\n")
	if err != nil || value == "" {
		return "", fmt.Errorf("cannot translate %q to a Windows path with wslpath", abs)
	}
	return value, nil
}

// StreamWorker returns the executable and the path to put in the OPEN
// message. Only startup needs to perform path translation.
func StreamWorker(ctx context.Context, native, plugin string) (string, string, error) {
	worker, bridge, err := workerForPlugin(native, plugin)
	if err != nil || !bridge {
		return worker, plugin, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	path, err := windowsPath(ctx, plugin)
	return worker, path, err
}

func workerCommand(ctx context.Context, native, plugin string, args ...string) (*exec.Cmd, error) {
	worker, bridge, err := workerForPlugin(native, plugin)
	if err != nil {
		return nil, err
	}
	if bridge {
		if err := mapWorkerPaths(args, func(path string) (string, error) { return windowsPath(ctx, path) }); err != nil {
			return nil, err
		}
	}
	return exec.CommandContext(ctx, worker, args...), nil
}

// These are the worker protocol's path operands. An ID or parameter name
// may also look like a path or flag. Never rewrite one of those.
func mapWorkerPaths(args []string, translate func(string) (string, error)) error {
	rewrite := func(i int) error {
		path, err := translate(args[i])
		if err == nil {
			args[i] = path
		}
		return err
	}
	start := 1
	switch args[0] {
	case "--list", "-params":
		return rewrite(1)
	case "-effect":
	default:
		for _, i := range []int{0, 2, 3, 4, 5} {
			if err := rewrite(i); err != nil {
				return err
			}
		}
		start = 6
	}
	for i := start; i+1 < len(args); i += 2 {
		switch args[i] {
		case "-plugin", "-in", "-out", "-state", "-state-out", "-automation", "-transport":
			if err := rewrite(i + 1); err != nil {
				return err
			}
		}
	}
	return nil
}
