// Package warpview projects a clip envelope onto the current timing map.
package warpview

import (
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/warp"
)

// The waveform stays compact in both server HTML and the WASM draft editor.
func Peaks(peaks []float32) string {
	out := make([]byte, len(peaks))
	for i, p := range peaks {
		out[i] = byte(48 + int(min(37, max(0, p*41))+.5))
	}
	return string(out)
}

func Path(peaks string, m warp.Map) string {
	if len(peaks) == 0 || len(m) < 2 {
		return ""
	}
	var out strings.Builder
	out.Grow(len(peaks) * 15)
	for i := range len(peaks) {
		h := int(peaks[i]) - 48
		x := float64(m.Frame(int64(i)*m[len(m)-1].Source/int64(len(peaks)))) * 1000 / float64(m.Duration())
		out.WriteByte('M')
		out.WriteString(strconv.FormatFloat(x, 'f', 2, 64))
		out.WriteByte(' ')
		out.WriteString(strconv.Itoa(50 - h))
		out.WriteByte('v')
		out.WriteString(strconv.Itoa(max(1, h*2)))
	}
	return out.String()
}

// Ruler draws the same subdivisions used by the agent and Studio snap.
func Ruler(g warp.Grid, duration int64, division string) string {
	var out strings.Builder
	for _, f := range g.Lines(duration, division) {
		out.WriteByte('M')
		out.WriteString(strconv.FormatFloat(1000*float64(f)/float64(duration), 'f', 2, 64))
		out.WriteString(" 0v100")
	}
	return out.String()
}
