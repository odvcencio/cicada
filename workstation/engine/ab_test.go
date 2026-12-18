package main

import (
	"math"
	"testing"

	"m31labs.dev/cicada/internal/monitor"
)

func TestMonitorMatrixAndGains(t *testing.T) {
	p, level := 0.5, -16.0
	pair := monitor.Pair{TrimA: -8, TrimB: -2, PeakA: &p, MatchedLUFS: &level}
	a, b, d := abGains(pair, "a", true), abGains(pair, "b", true), abGains(pair, "diff", true)
	if a[1] != 0 || b[0] != 0 || math.Abs(20*math.Log10(a[0]/b[1])+6) > 1e-8 || d[0] != a[0]/2 || d[1] != -b[1]/2 {
		t.Fatal(a, b, d)
	}
	raw := abGains(pair, "diff", false)
	if raw[0]+raw[1] != 0 || raw[0] >= .5 {
		t.Fatal("raw must null identical signals and retain headroom", raw)
	}
	for _, tc := range []struct {
		mode             string
		l, r, outL, outR float64
	}{
		{"Stereo", .2, -.8, .2, -.8}, {"Mono", 1, -1, 0, 0}, {"Mono", 1, 1, 1, 1}, {"Sides", 1, -1, 1, 1}, {"Sides", 1, 1, 0, 0},
	} {
		m := abMatrix(tc.mode)
		if tc.l*m[0]+tc.r*m[1] != tc.outL || tc.l*m[2]+tc.r*m[3] != tc.outR {
			t.Fatal(tc)
		}
	}
}
