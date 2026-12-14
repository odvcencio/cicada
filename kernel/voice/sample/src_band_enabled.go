//go:build !tinygo || band

package sample

import (
	"math"
	"sync"

	"m31labs.dev/cicada/kernel/dsp/detmath"
)

const sampleShortFilters = true

type shortBankSpec struct {
	bank   sincBank
	beta   float64
	cutoff float64
}

var shortOnce48, shortOnce32 sync.Once

// shortBanks48 and shortBanks32 hold the short families for band instruments.
var shortBanks48 = [...]shortBankSpec{
	{bank: sincBank{ratio: 1, taps: 48}, beta: 9, cutoff: .42},
	{bank: sincBank{ratio: 1.125, taps: 54}, beta: 9, cutoff: .42},
	{bank: sincBank{ratio: 1.25, taps: 60}, beta: 9, cutoff: .42},
	{bank: sincBank{ratio: 1.5, taps: 72}, beta: 9, cutoff: .42},
	{bank: sincBank{ratio: 2, taps: 96}, beta: 9, cutoff: .42},
}

var shortBanks32 = [...]shortBankSpec{
	{bank: sincBank{ratio: 1, taps: 32}, beta: 7, cutoff: .39},
	{bank: sincBank{ratio: 1.125, taps: 36}, beta: 7, cutoff: .39},
	{bank: sincBank{ratio: 1.25, taps: 40}, beta: 7, cutoff: .39},
	{bank: sincBank{ratio: 1.5, taps: 48}, beta: 7, cutoff: .39},
	{bank: sincBank{ratio: 2, taps: 64}, beta: 7, cutoff: .39},
}

// ValidFilterTaps reports whether taps names a filter family.
func ValidFilterTaps(taps int) bool {
	return taps == FilterTapsFull || taps == FilterTaps48 || taps == FilterTaps32
}

// maxFamilyRatio is the largest playback ratio a family admits.
func maxFamilyRatio(taps int) float64 {
	switch taps {
	case FilterTaps48:
		return shortBanks48[len(shortBanks48)-1].bank.ratio
	case FilterTaps32:
		return shortBanks32[len(shortBanks32)-1].bank.ratio
	}
	return 8
}

// prepareFamily builds the tables of a short family in constructors.
func prepareFamily(taps int) {
	build := func(set []shortBankSpec) {
		for i := range set {
			generateShort(&set[i].bank, set[i].beta, set[i].cutoff)
		}
	}
	switch taps {
	case FilterTaps48:
		shortOnce48.Do(func() { build(shortBanks48[:]) })
	case FilterTaps32:
		shortOnce32.Do(func() { build(shortBanks32[:]) })
	}
}

func generateShort(bank *sincBank, beta, cutoffBase float64) {
	normalizer := besselI0(beta)
	bank.coeff = make([]float32, (phases+1)*bank.taps)
	cutoff := cutoffBase / bank.ratio
	for p := 0; p <= phases; p++ {
		row := bank.coeff[p*bank.taps : (p+1)*bank.taps]
		var sum float64
		for tap := range row {
			x := float64(tap-bank.taps/2+1) - float64(float64(p)/phases)
			u := 2 * x / float64(bank.taps)
			if u*u >= 1 {
				continue
			}
			window := besselI0(beta*math.Sqrt(1-float64(u*u))) / normalizer
			value := 2 * cutoff
			if x != 0 {
				value = detmath.Sin(2*math.Pi*cutoff*x) / (math.Pi * x)
			}
			row[tap] = float32(value * window)
			sum += float64(row[tap])
		}
		for tap := range row {
			row[tap] = float32(float64(row[tap]) / sum)
		}
	}
}

// bankIn picks the bank of a family for a playback ratio. Callers clamp
// live ratios to maxFamilyRatio (and count the clamp) before reaching
// here, so a ratio past the family maximum selects the largest prepared
// bank rather than allocating a fallback mid-note.
func bankIn(taps int, ratio float64) *sincBank {
	var set []shortBankSpec
	switch taps {
	case FilterTaps48:
		set = shortBanks48[:]
	case FilterTaps32:
		set = shortBanks32[:]
	default:
		return bankFor(ratio)
	}
	for i := range set {
		if ratio <= set[i].bank.ratio*(1+1e-14) {
			return &set[i].bank
		}
	}
	return &set[len(set)-1].bank
}
