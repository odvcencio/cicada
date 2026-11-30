package main

import "testing"

func TestPlacementPlayheadFraction(t *testing.T) {
	// Bar 2 of a five-bar 3/4 scene song: 2880 of 14400 ticks.
	if got := placementPlayheadFraction(2880, 5*2880); got != .2 {
		t.Fatalf("3/4 scene song: got %v, want .2", got)
	}
	// Bar 2 of four 4/4 bars in the placement editor.
	if got := placementPlayheadFraction(3840, 4*3840); got != .25 {
		t.Fatalf("placement grid: got %v, want .25", got)
	}
	if got := placementPlayheadFraction(100, 0); got != 0 {
		t.Fatalf("no length: got %v", got)
	}
	if got := placementPlayheadFraction(9000, 3840); got != 1 {
		t.Fatalf("past the end: got %v", got)
	}
}

func TestNextPlacementZoomOrdersFitByWidth(t *testing.T) {
	for _, tc := range []struct {
		current string
		fit     float64
		in      bool
		want    string
	}{
		{"fit", 150, true, "192"}, {"fit", 150, false, "96"}, {"96", 150, true, "fit"}, {"48", 30, false, "fit"},
	} {
		if got := nextPlacementZoom(tc.current, tc.fit, tc.in); got != tc.want {
			t.Errorf("%+v: got %s", tc, got)
		}
	}
}

func TestPlacementClipZoomAndRulerMeter(t *testing.T) {
	for _, test := range []struct {
		length, bars, width float64
		want                string
	}{
		{4, 64, 1000, "192"}, {1, 64, 1000, "384"}, {64, 64, 1000, "fit"},
		{4, 64, 280, "48"}, {20, 24, 280, "fit"}, {1, 1, 1200, "fit"},
	} {
		if got := placementClipZoom(test.length, test.bars, test.width); got != test.want {
			t.Errorf("clip %g bars of %g at %g px: got %s, want %s", test.length, test.bars, test.width, got, test.want)
		}
	}
	for signature, ticks := range map[string]int64{"3/4": 2880, "7/8": 3360, "4/4": 3840, "": 3840} {
		if got := arrangementMeter(signature).BarStart(1); got != ticks {
			t.Errorf("%q bar 2 at %d, want %d", signature, got, ticks)
		}
	}
}
