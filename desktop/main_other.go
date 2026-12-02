//go:build !windows && !darwin && !linux

package main

import (
	"fmt"
	"os"
	"os/exec"
)

// The desktop host runs on Windows and macOS (main_desktop.go) and Linux
// (host_linux.go). Elsewhere, run `cicada studio` and open the printed address
// in a browser.
func main() {
	fmt.Fprintln(os.Stderr, "Cicada Studio desktop currently runs on Windows, macOS, and Linux; run `cicada studio <score.cicada>` instead.")
	os.Exit(1)
}

func hideConsole(*exec.Cmd) {}
