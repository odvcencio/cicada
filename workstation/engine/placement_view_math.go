package main

import (
	"math"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/seq"
)

// The arrangement ruler and the native transport use the saved song's meter.
func arrangementMeter(signature string) seq.MeterMap {
	beatsText, unitText, _ := strings.Cut(signature, "/")
	beats, _ := strconv.ParseInt(beatsText, 10, 64)
	unit, _ := strconv.ParseInt(unitText, 10, 64)
	m, _ := seq.NewMeterMap([]seq.MeterChange{{Meter: seq.Meter{Beats: beats, Unit: unit}}})
	return m
}

func placementPlayheadFraction(tick, total float64) float64 {
	if total <= 0 {
		return 0
	}
	return math.Min(1, math.Max(0, tick/total))
}

// Choose the most detailed available view that keeps the entire clip in the
// visible time area. A little space on both sides leaves its edges editable.
func placementClipZoom(clipBars, songBars, width float64) string {
	available := width - 32
	for _, px := range []int{384, 192, 96, 48} {
		if float64(px)*clipBars <= available && float64(px)*songBars >= width {
			return strconv.Itoa(px)
		}
	}
	return "fit"
}

func nextPlacementZoom(current string, fit float64, in bool) string {
	levels := []struct {
		name  string
		width float64
	}{{"fit", fit}, {"48", 48}, {"96", 96}, {"192", 192}, {"384", 384}}
	width := fit
	if current != "fit" {
		width, _ = strconv.ParseFloat(current, 64)
	}
	best, distance := current, math.Inf(1)
	for _, level := range levels {
		diff := level.width - width
		if (in && diff > 0.000001 || !in && diff < -0.000001) && math.Abs(diff) < distance {
			best, distance = level.name, math.Abs(diff)
		}
	}
	return best
}
