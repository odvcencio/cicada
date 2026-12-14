//go:build tinygo && !band

package sample

const sampleShortFilters = false

// ValidFilterTaps in the core TinyGo kernel accepts only the full filter family.
func ValidFilterTaps(taps int) bool { return taps == FilterTapsFull }

func maxFamilyRatio(int) float64 { return 8 }

func prepareFamily(int) {}

func bankIn(_ int, ratio float64) *sincBank { return bankFor(ratio) }
