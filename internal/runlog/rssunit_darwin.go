//go:build darwin

package runlog

// maxRSSUnit converts ru_maxrss to bytes. macOS reports bytes.
const maxRSSUnit = 1
