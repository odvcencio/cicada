package main

import (
	"strconv"

	"m31labs.dev/cicada/project"
)

// meterNotice returns a notice when the song's meter is not supported by
// Studio's timeline and gestures. Since time-signatures phase 5, Studio draws
// bars, grid, snapping, vocal ruler, automation curves, and live recording in
// the song's meter, so valid meters require no warning.
func meterNotice(m *project.Meter) (string, bool) {
	return "", false
}

// meterName writes a project meter as N/D.
func meterName(m *project.Meter) string {
	if m == nil {
		return "4/4"
	}
	return strconv.Itoa(m.Numerator) + "/" + strconv.Itoa(m.Denominator)
}
