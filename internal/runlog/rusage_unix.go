//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package runlog

import "syscall"

// processUsage reports the CPU time of this process in milliseconds and its
// largest resident set in bytes.
func processUsage() (userMS, sysMS float64, peakRSS int64, ok bool) {
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) != nil {
		return 0, 0, 0, false
	}
	userMS = float64(ru.Utime.Sec)*1e3 + float64(ru.Utime.Usec)/1e3
	sysMS = float64(ru.Stime.Sec)*1e3 + float64(ru.Stime.Usec)/1e3
	return userMS, sysMS, int64(ru.Maxrss) * maxRSSUnit, true
}
