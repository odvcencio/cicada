package main

import (
	"math"

	"m31labs.dev/cicada/internal/monitor"
)

// Both sources run on the same clock. Difference halves the subtraction to
// leave room for opposite-polarity transients. Raw mode uses one common
// attenuation when either true peak would otherwise exceed -1 dBTP.
func abGains(pair monitor.Pair, selected string, match bool) [2]float64 {
	db := [2]float64{pair.TrimA, pair.TrimB}
	if !match || pair.MatchedLUFS == nil {
		safety := 0.0
		for _, peak := range []*float64{pair.PeakA, pair.PeakB} {
			if peak != nil {
				safety = min(safety, -1-*peak)
			}
		}
		db = [2]float64{safety, safety}
	}
	a, b := math.Pow(10, db[0]/20), math.Pow(10, db[1]/20)
	switch selected {
	case "b":
		return [2]float64{0, b}
	case "diff":
		return [2]float64{a * .5, -b * .5}
	default:
		return [2]float64{a, 0}
	}
}

// Row-major L/R input coefficients for the two output channels.
// Center the side signal so a single speaker can reproduce it.
func abMatrix(mode string) [4]float64 {
	switch mode {
	case "Mono":
		return [4]float64{.5, .5, .5, .5}
	case "Sides":
		return [4]float64{.5, -.5, .5, -.5}
	default:
		return [4]float64{1, 0, 0, 1}
	}
}
