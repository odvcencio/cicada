// Package warpview projects a clip envelope onto the current timing map.
package warpview

import (
	"cmp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/warp"
)

const MaxHandles = 256

// Window is a range in playback frames. Keep its width at the right edge.
type Window struct{ Start, End int64 }

func View(duration, start, width int64) Window {
	if width <= 0 || width >= duration {
		return Window{0, duration}
	}
	start = max(0, min(start, duration-width))
	return Window{start, start + width}
}

func (w Window) Span() int64 { return w.End - w.Start }

func (w Window) Fraction(at int64) float64 {
	return float64(at-w.Start) / float64(w.Span())
}

// Handles merges sorted attacks and manual pins without scanning the take
// on every drag. Prefer existing pins when the overview is crowded.
func (w Window) Handles(m warp.Map, hits []int64) []int64 {
	var out []int64
	pins := m[1 : len(m)-1]
	first := sort.Search(len(pins), func(i int) bool { return pins[i].Target >= w.Start })
	for _, p := range pins[first:] {
		if p.Target > w.End || len(out) == MaxHandles {
			break
		}
		out = append(out, p.Source)
	}
	lo := sort.Search(len(hits), func(i int) bool { return m.Frame(hits[i]) >= w.Start })
	for _, src := range hits[lo:] {
		if len(out) == MaxHandles || m.Frame(src) > w.End {
			break
		}
		if src <= 0 {
			continue
		}
		_, pinned := slices.BinarySearchFunc(pins, src, func(p warp.Point, n int64) int { return cmp.Compare(p.Source, n) })
		if !pinned {
			out = append(out, src)
		}
	}
	slices.Sort(out)
	return out
}

// The waveform stays compact in both server HTML and the WASM draft editor.
func Peaks(peaks []float32) string {
	out := make([]byte, len(peaks))
	for i, p := range peaks {
		out[i] = byte(48 + int(min(37, max(0, p*41))+.5))
	}
	return string(out)
}

// Path reads at most the visible peaks and draws 512 columns. Each column
// spans its own interval in the inverse map so narrow attacks stay visible
// even where a warp compresses a long source region.
func (w Window) Path(peaks string, m warp.Map) string {
	if len(peaks) == 0 || len(m) < 2 || w.Span() <= 0 {
		return ""
	}
	var out strings.Builder
	frames := m[len(m)-1].Source
	columns := min(w.Span(), 512)
	out.Grow(int(columns) * len("M999.99 13v74"))
	bin := func(i int64) int64 {
		pos := m.Source(w.Start + i*w.Span()/columns)
		return pos * int64(len(peaks)) / frames
	}
	a := bin(0)
	for i := range columns {
		if w.Start+i*w.Span()/columns >= m.Duration() {
			break
		}
		b := bin(i + 1)
		var peak byte
		for j := min(a, int64(len(peaks)-1)); j < max(b, a+1) && j < int64(len(peaks)); j++ {
			peak = max(peak, peaks[j])
		}
		a = b
		h := int(peak) - 48
		out.WriteByte('M')
		out.WriteString(strconv.FormatFloat(float64(i)*1000/float64(columns), 'f', 2, 64))
		out.WriteByte(' ')
		out.WriteString(strconv.Itoa(50 - h))
		out.WriteByte('v')
		out.WriteString(strconv.Itoa(max(1, h*2)))
	}
	return out.String()
}

// Original shares the playback time axis with the draft. A longer draft
// leaves the right edge of this trace empty after the source runs out.
func (w Window) Original(peaks string, frames int64) string {
	return w.Path(peaks, warp.Map{{}, {Source: frames, Target: frames}})
}

// Decimal retains enough precision for a single frame at 192 kHz.
func Decimal(n float64) string {
	return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(n, 'f', 7, 64), "0"), ".")
}

func (w Window) Ruler(g warp.Grid, division string) string {
	var out strings.Builder
	for _, f := range g.Lines(w.Start, w.End, division) {
		out.WriteByte('M')
		out.WriteString(strconv.FormatFloat(w.Fraction(f)*1000, 'f', 2, 64))
		out.WriteString(" 0v100")
	}
	return out.String()
}
