//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package runlog

import "syscall"

// noFollow makes open fail when the last element of the path is a symbolic
// link. It guards the file only. The store's own folders (.cicada, telemetry
// and crashes) are checked with Lstat in checkFolders, and the parents above
// the project root are not checked at all.
const noFollow = syscall.O_NOFOLLOW
