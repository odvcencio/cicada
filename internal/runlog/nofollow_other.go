//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package runlog

// noFollow is 0 where the platform has no O_NOFOLLOW: a link as the last
// path element is not refused there. The folder check still applies.
const noFollow = 0
