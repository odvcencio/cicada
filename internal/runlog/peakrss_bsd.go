//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package runlog

// ownPeakRSS returns fallback, the ru_maxrss figure: these systems have no
// /proc/self/status to read the image's own peak from.
func ownPeakRSS(fallback int64) int64 { return fallback }
