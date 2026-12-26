//go:build !tinygo && !purego && !race

package elastic

import "golang.org/x/sys/cpu"

var vectorBlocks = cpu.X86.HasAVX

// overlap4 processes the first hop&^3 columns of four consecutive hops in
// each buffer. Its sum only tests for non-finite input. Each output keeps
// the scalar order of products and sums.
//
//go:noescape
func overlap4(acc *float64, input *float32, window *float64, hop int) (sum float64)

// normalize4 processes a positive multiple of four stereo samples.
//
//go:noescape
func normalize4(l, r, weight *float64, left, right *float32, n int)
