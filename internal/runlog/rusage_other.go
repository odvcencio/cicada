//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package runlog

// processUsage has no data where there is no getrusage: the fields are left
// out of the line.
func processUsage() (userMS, sysMS float64, peakRSS int64, ok bool) { return 0, 0, 0, false }
