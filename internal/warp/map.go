// Package warp defines the clip-relative frame map shared by scores, edits and playback.
package warp

import (
	"fmt"
	"math/bits"
	"strconv"
	"strings"
)

type Point struct{ Source, Target int64 }
type Map []Point

const MaxPoints = 4096

// MaxFrames is the engine clip table's playback length limit. No ratio
// restriction applies between pins, including on very short intervals.
const MaxFrames = 1 << 30

// Parse reads source:target pairs, including the exclusive end. Frame zero
// is implicit. Integer arithmetic keeps validation identical on every host.
func Parse(text string, frames int64) (Map, error) {
	if frames < 1 || frames > 1<<52 || len(text) > MaxPoints*36 {
		return nil, fmt.Errorf("warp needs a positive clip length and at most %d points", MaxPoints)
	}
	if text == "" {
		return Map{{}, {frames, frames}}, nil
	}
	points := make(Map, 1, min(MaxPoints, 2+strings.Count(text, ",")))
	for item := range strings.SplitSeq(text, ",") {
		if len(points) >= MaxPoints {
			return nil, fmt.Errorf("too many warp markers")
		}
		x, y, ok := strings.Cut(strings.TrimSpace(item), ":")
		s, e1 := strconv.ParseInt(x, 10, 64)
		t, e2 := strconv.ParseInt(y, 10, 64)
		prev := points[len(points)-1]
		if !ok || e1 != nil || e2 != nil || s <= prev.Source || t <= prev.Target || s > frames {
			return nil, fmt.Errorf("warp marker %d needs increasing source:target frames inside the clip", len(points))
		}
		if t > MaxFrames {
			return nil, fmt.Errorf("warp marker %d exceeds the playback limit of %d frames", len(points), MaxFrames)
		}
		points = append(points, Point{s, t})
	}
	if points[len(points)-1].Source != frames {
		return nil, fmt.Errorf("last warp marker must start with the clip length %d", frames)
	}
	return points, nil
}

// ordered checks in-memory maps supplied by a caller, including the
// implicit origin. Fitting can compress a long, unwarped source into range.
func (m Map) ordered() bool {
	if len(m) < 2 || len(m) > MaxPoints || m[0] != (Point{}) || m[len(m)-1].Source > 1<<52 {
		return false
	}
	for i := 1; i < len(m); i++ {
		if m[i].Source <= m[i-1].Source || m[i].Target <= m[i-1].Target {
			return false
		}
	}
	return true
}

func (m Map) String() string {
	if len(m) < 2 {
		return ""
	}
	var b strings.Builder
	// The final marker has the widest coordinates. Reserve once, even
	// for a full grid, and append integers without boxing each frame.
	var buf [42]byte
	last := m[len(m)-1]
	width := len(strconv.AppendInt(buf[:0], last.Source, 10)) + len(strconv.AppendInt(buf[:0], last.Target, 10)) + 2
	b.Grow(width * (len(m) - 1))
	for i, p := range m[1:] {
		if i > 0 {
			b.WriteByte(',')
		}
		pair := strconv.AppendInt(buf[:0], p.Source, 10)
		pair = append(pair, ':')
		b.Write(strconv.AppendInt(pair, p.Target, 10))
	}
	return b.String()
}

func (m Map) Duration() int64 { return m[len(m)-1].Target }

// Frame rounds to the nearest output frame.
func (m Map) Frame(source int64) int64 { return m.interpolate(source, false) }

// Source rounds an output position to the nearest source frame.
func (m Map) Source(target int64) int64 { return m.interpolate(target, true) }

func (m Map) interpolate(source int64, inverse bool) int64 {
	point := func(i int) Point {
		p := m[i]
		if inverse {
			return Point{p.Target, p.Source}
		}
		return p
	}
	lo, hi := 0, len(m)-1
	for hi-lo > 1 {
		i := (lo + hi) / 2
		if source < point(i).Source {
			hi = i
		} else {
			lo = i
		}
	}
	a, b := point(lo), point(hi)
	ds, dt := b.Source-a.Source, b.Target-a.Target
	if source <= a.Source {
		return a.Target
	}
	if source >= b.Source {
		return b.Target
	}
	return a.Target + scale(source-a.Source, dt, ds)
}

// scale rounds position * target / length to the nearest frame.
func scale(position, target, length int64) int64 {
	// A long source interval can overflow int64 on multiplication.
	high, low := bits.Mul64(uint64(position), uint64(target))
	low, carry := bits.Add64(low, uint64(length/2), 0)
	delta, _ := bits.Div64(high+carry, low, uint64(length))
	return int64(delta)
}
