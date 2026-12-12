//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package main

// peakRSSBytes is nil here: the system gives no peak figure.
func peakRSSBytes() *int64 { return nil }
