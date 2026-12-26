//go:build !amd64 || tinygo || purego || race

package elastic

const vectorBlocks = false

func overlap4(*float64, *float32, *float64, int) float64 { panic("vector kernels not built") }
func normalize4(*float64, *float64, *float64, *float32, *float32, int) {
	panic("vector kernels not built")
}
