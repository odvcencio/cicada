// Package plugintest keeps plugin test binaries linked like the shipped worker.
package plugintest

import (
	"path/filepath"
	"runtime"
)

func WorkerName() string {
	if runtime.GOOS == "windows" {
		return "cicada-clap-worker.exe"
	}
	return "cicada-clap-worker"
}

func WorkerArgs(root string) []string {
	src := filepath.Join(root, "tools", "clap-freeze", "worker.c")
	switch runtime.GOOS {
	case "darwin":
		return []string{src, "-framework", "CoreFoundation", "-framework", "AudioToolbox"}
	case "windows":
		return []string{src, "-lshell32"}
	default:
		return []string{src, "-ldl", "-lm"}
	}
}
