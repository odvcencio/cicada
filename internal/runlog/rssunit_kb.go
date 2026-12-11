//go:build linux || freebsd || netbsd || openbsd || dragonfly

package runlog

// maxRSSUnit converts ru_maxrss to bytes. These systems report kilobytes.
const maxRSSUnit = 1024
