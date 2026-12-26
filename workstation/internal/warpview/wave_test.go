package warpview

import (
	"slices"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/kernel/seq"
)

func TestWarpViewRetainsPinsAndReachesLateHits(t *testing.T) {
	m, err := warp.Parse("40000:60000,99000:109000,100000:110000", 100000)
	if err != nil {
		t.Fatal(err)
	}
	hits := make([]int64, 1000)
	for i := range hits {
		hits[i] = int64(100 * i)
	}
	full := View(m.Duration(), 90000, 0)
	if full != (Window{0, 110000}) {
		t.Fatal(full)
	}
	got := full.Handles(m, hits)
	if len(got) != MaxHandles || !slices.Equal(got[MaxHandles-2:], []int64{40000, 99000}) || got[0] != 100 {
		t.Fatalf("overview %v", got)
	}
	// At the right edge retain the requested width, in target frames.
	end := View(m.Duration(), 109990, 500)
	if end != (Window{109500, 110000}) || end.Fraction(109750) != .5 {
		t.Fatal(end)
	}
	if got := end.Handles(m, hits); !slices.Equal(got, []int64{99500, 99600, 99700, 99800, 99900}) {
		t.Fatal(got)
	}
	w := View(m.Duration(), 59900, 200)
	if got := w.Handles(m, hits); !slices.Equal(got, []int64{40000, 40100}) {
		t.Fatal(got)
	}
	if w := View(m.Duration(), -100, 100); w.Start != 0 || w.End != 100 {
		t.Fatal(w)
	}
}

func TestWarpViewProjectsPeaks(t *testing.T) {
	m, err := warp.Parse("2000:1000,4000:4000", 4000)
	if err != nil {
		t.Fatal(err)
	}
	peaks := make([]float32, 4000)
	peaks[1501] = 1
	wave := warp.Peaks(peaks)
	// A one-frame spike at 1501 compresses into a single column near 750.
	left := View(m.Duration(), 0, 1000).Path(wave, m)
	right := View(m.Duration(), 1000, 1000).Path(wave, m)
	if strings.Count(left, "M") != 512 || !strings.Contains(left, "M750.00 13v74") || strings.Contains(right, "13v74") {
		t.Fatal("lost or duplicated short attack")
	}
	if got := View(m.Duration(), 0, 1).Path(wave, m); got != "M0.00 50v1" {
		t.Fatal(got)
	}
}

func TestWarpViewOriginalUsesSeconds(t *testing.T) {
	peaks := warp.Peaks([]float32{.25, .5, 1})
	if path := View(6, 0, 6).Original(peaks, 3); path != "M0.00 40v20M166.67 29v42M333.33 13v74" {
		t.Fatal(path)
	}
	if path := View(6, 3, 3).Original(peaks, 3); path != "" {
		t.Fatal("dry trace repeated after end", path)
	}
	if Decimal(0) != "0" || Decimal(2.5) != "2.5" || Decimal(.0000001) != "0.0000001" {
		t.Fatal("unreadable frame precision")
	}
}

func TestWarpViewBoundedCutMenu(t *testing.T) {
	// Exercise the full detector limit without allocating an hour of audio.
	const n = 1 << 17
	hits := make([]int64, n)
	for i := range hits {
		hits[i] = int64(2400*i) + 1180
	}
	g := warp.Grid{Clocks: []seq.Clock{{BPMMilli: 120000, SampleRate: 48000}}, Meter: seq.Meter{Beats: 4, Unit: 4}, EndTick: n * 96, FirstCut: 1200, LastCut: n*2400 - 1}
	m, _ := warp.Parse("", n*2400)
	cuts := View(m.Duration(), 0, 0).Cuts(g, m, hits)
	if len(cuts) != MaxHandles || cuts[0].Source != hits[1] {
		t.Fatal("initial cuts", len(cuts))
	}
	tail := View(m.Duration(), m.Duration()-2400, 2400)
	last := tail.Cuts(g, m, hits)
	if len(last) != 1 || last[0].Source != hits[n-1] || last[0].Tick != 96*(n-1)+47 || !strings.Contains(last[0].Label, "5 frames before hit") {
		t.Fatal(last)
	}
	// The last hit is five frames after a tick. The tick itself may
	// start a fade, but it must never restart one that's already playing.
	g.LastCut = hits[n-1] - 5
	if options := tail.Cuts(g, m, hits); len(options) != 1 {
		t.Fatal("cut at fade boundary missing", options)
	}
	g.LastCut--
	if options := tail.Cuts(g, m, hits); len(options) != 0 {
		t.Fatal("cut would restart fade-out", options)
	}
	g.LastCut = m.Duration() - 1
	g.EndTick = last[0].Tick
	if options := tail.Cuts(g, m, hits); len(options) != 0 {
		t.Fatal("cut past placement end", options)
	}
}

func TestWarpViewLargeRegion(t *testing.T) {
	peaks := strings.Repeat("0", 1<<17-1) + "U"
	m := warp.Map{{}, {Source: 1 << 52, Target: warp.MaxFrames}}
	path := View(warp.MaxFrames, warp.MaxFrames-1, 1).Path(peaks, m)
	if path != "M0.00 13v74" {
		t.Fatal("final peak lost", path)
	}
}
