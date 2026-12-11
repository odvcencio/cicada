//go:build linux

package runlog

import (
	"bytes"
	"math"
	"syscall"
)

// ownPeakRSS returns the peak resident set of this process image in bytes, as
// /proc/self/status states it (VmHWM). On Linux ru_maxrss also keeps the peak
// of the image this one replaced at exec, so a cicada started by a large parent
// would report the parent's memory. It returns fallback when the file cannot
// be read or has no usable VmHWM line. It reads into a stack buffer, because
// Finish runs under an allocation budget.
func ownPeakRSS(fallback int64) int64 {
	fd, err := syscall.Open("/proc/self/status", syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fallback
	}
	defer syscall.Close(fd)
	var buf [8192]byte
	n := 0
	for n < len(buf) {
		m, err := syscall.Read(fd, buf[n:])
		if err == syscall.EINTR {
			continue
		}
		if err != nil || m <= 0 {
			break
		}
		n += m
	}
	return parseVmHWM(buf[:n], fallback)
}

// parseVmHWM reads the "VmHWM:  <n> kB" line of a /proc/<pid>/status text and
// returns n in bytes, or fallback when the line is missing or malformed.
func parseVmHWM(status []byte, fallback int64) int64 {
	const key = "\nVmHWM:"
	i := bytes.Index(status, []byte(key))
	if i < 0 {
		return fallback
	}
	rest := status[i+len(key):]
	j := 0
	for j < len(rest) && (rest[j] == ' ' || rest[j] == '\t') {
		j++
	}
	var kb int64
	digits := 0
	for ; j < len(rest) && rest[j] >= '0' && rest[j] <= '9'; j++ {
		if kb > (math.MaxInt64/1024)/10 {
			return fallback
		}
		kb = kb*10 + int64(rest[j]-'0')
		digits++
	}
	if digits == 0 || kb <= 0 || !bytes.HasPrefix(rest[j:], []byte(" kB")) {
		return fallback
	}
	return kb * 1024
}
