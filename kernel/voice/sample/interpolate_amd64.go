//go:build !tinygo && !purego && !race

package sample

import "golang.org/x/sys/cpu"

var stereoAVX = cpu.X86.HasAVX

// interpolateStereo4 reads taps samples from each pointer. The caller
// supplies four contiguous spans and a positive multiple of four taps.
//
//go:noescape
func interpolateStereo4(l, r, row, next *float32, taps int, fraction float64) (left, right float64)
