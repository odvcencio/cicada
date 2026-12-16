//go:build !amd64 || tinygo || purego || race

package sample

const stereoAVX = false

func interpolateStereo4(l, r, row, next *float32, taps int, fraction float64) (float64, float64) {
	panic("AVX not built")
}
