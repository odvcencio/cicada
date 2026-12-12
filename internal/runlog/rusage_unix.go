//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package runlog

import "syscall"

// processUsage reports the CPU time of this process in milliseconds and the
// largest resident set of its own image in bytes (see ownPeakRSS).
func processUsage() (userMS, sysMS float64, peakRSS int64, ok bool) {
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) != nil {
		return 0, 0, 0, false
	}
	return timevalMS(ru.Utime), timevalMS(ru.Stime), ownPeakRSS(int64(ru.Maxrss) * maxRSSUnit), true
}

// timevalMS converts a Timeval to milliseconds. float64(...) rounds the product
// so the compiler cannot fuse it with the addition (scripts/check-fma.sh).
func timevalMS(tv syscall.Timeval) float64 {
	return float64(float64(tv.Sec)*1e3) + float64(tv.Usec)/1e3
}
