package elastic

import (
	"context"
	"fmt"

	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/kernel/limits"
)

// Track is one synchronous mono or stereo recording. Read and Write use
// clip-relative frame positions, before track gain or fades. The caller owns
// the readers and writers. Buffers are reused as soon as a call returns.
type Track struct {
	Read  StereoReader
	Write StereoWriter
}

func validateTracks(tracks []Track, output bool) error {
	if len(tracks) == 0 || len(tracks) > limits.NativeMaxTracks {
		return fmt.Errorf("use between 1 and %d aligned tracks", limits.NativeMaxTracks)
	}
	for i, t := range tracks {
		if t.Read == nil || (output && t.Write == nil) {
			return fmt.Errorf("track %d needs a PCM reader and, for rendering, a writer", i+1)
		}
	}
	return nil
}

// WarpGroupWindow renders the same half-open output range for every track.
// The first track guides grain alignment. All microphones share one grain
// offset, one window, and one set of transient boundaries. Only the overlap
// and the input samples depend on the track count.
func WarpGroupWindow(ctx context.Context, rate int, points warp.Map, from, to int64, tracks []Track) error {
	return warpWindow(ctx, rate, points, from, to, tracks, -1)
}

// WarpSoloWindow emits just one member of a phase-locked group. The other
// tracks need readers, but no writers. Detection still spans all inputs.
func WarpSoloWindow(ctx context.Context, rate int, points warp.Map, from, to int64, tracks []Track, solo int) error {
	if solo < 0 {
		return fmt.Errorf("choose a recording in the group")
	}
	return warpWindow(ctx, rate, points, from, to, tracks, solo)
}

func validateOutput(tracks []Track, solo int) error {
	if err := validateTracks(tracks, solo < 0); err != nil {
		return err
	}
	if solo >= 0 && (solo >= len(tracks) || tracks[solo].Write == nil) {
		return fmt.Errorf("choose a recording in the group with a PCM writer")
	}
	return nil
}

func warpWindow(ctx context.Context, rate int, points warp.Map, from, to int64, tracks []Track, solo int) error {
	if err := validateOutput(tracks, solo); err != nil {
		return err
	}
	c, identity, err := warpConfig(rate, points)
	if err != nil {
		return err
	}
	if from < 0 || to <= from || to > c.TargetFrames {
		return fmt.Errorf("choose a preview window inside the warped clip")
	}
	if identity {
		return copyTracks(ctx, tracks, from, to, solo)
	}
	return streamGroup(ctx, c, points, from, to, tracks, solo)
}

func streamGroup(ctx context.Context, c Config, points warp.Map, from, to int64, tracks []Track, solo int) error {
	rate := c.Rate
	// Include the full search on both sides when a high ratio shifts
	// the center away from an edge, plus one detector window for rounding.
	lookahead := int64((2*bassRadius+4)*rate/100 + rate/500 + 2)
	through := min(c.SourceFrames, points.Source(to)+lookahead)
	cursor := attackCursor{detector: newDetector(rate, through, tracks), points: points, ahead: lookahead}
	return render(ctx, c, tracks, &cursor, from, to, solo)
}

func warpConfig(rate int, points warp.Map) (Config, bool, error) {
	if len(points) < 2 || len(points) > warp.MaxPoints {
		return Config{}, false, fmt.Errorf("warp needs a complete map")
	}
	c := Config{Rate: rate, SourceFrames: points[len(points)-1].Source, TargetFrames: points.Duration(), Anchors: make([]Anchor, len(points))}
	identity := true
	for i, p := range points {
		c.Anchors[i] = Anchor(p)
		identity = identity && p.Source == p.Target
	}
	if err := c.validate(); err != nil {
		return Config{}, false, err
	}
	return c, identity, nil
}

func copyTracks(ctx context.Context, tracks []Track, from, to int64, solo int) error {
	if solo >= 0 {
		tracks = tracks[solo : solo+1]
	}
	block := make([]float32, 8192)
	for at := from; at < to; {
		n := min(4096, to-at)
		l, r := block[:n], block[4096:4096+n]
		for _, t := range tracks {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := t.Read(ctx, at, l, r); err != nil {
				return err
			}
			if err := finite(l); err != nil {
				return err
			}
			if err := finite(r); err != nil {
				return err
			}
			if err := t.Write(ctx, at, l, r); err != nil {
				return err
			}
		}
		at += n
	}
	return nil
}

// Keep one future attack. At extreme compression multiple arrivals may map
// to a single output frame. Only the earliest can start a new grain there.
type attackCursor struct {
	plan            *WarpPlan
	next            int
	detector        *detector
	points          warp.Map
	held            Anchor
	previous, ahead int64
}

func (c *attackCursor) peek(ctx context.Context, through int64) (Anchor, error) {
	for c.held.Target == 0 {
		var hit int64
		if c.plan != nil {
			if c.next == len(c.plan.index.hits) {
				return Anchor(c.points[len(c.points)-1]), nil
			}
			hit = c.plan.index.hits[c.next]
			c.next++
		} else {
			var ok bool
			var err error
			hit, ok, err = c.detector.next(ctx, through)
			if err != nil {
				return Anchor{}, err
			}
			if !ok {
				return Anchor(c.points[len(c.points)-1]), nil
			}
		}
		dst := c.points.Frame(hit)
		if dst > c.previous && dst < c.points.Duration() {
			c.previous = dst
			c.held = Anchor{hit, dst}
		}
	}
	return c.held, nil
}

// A seek restarts at the preceding attack. Its accumulators are empty
// there in the full render, so the preview is a bit-exact slice of it.
func (c *attackCursor) seek(ctx context.Context, from int64) (Anchor, error) {
	var boundary Anchor
	if from == 0 {
		return boundary, nil
	}
	if c.plan != nil {
		return c.seekIndex(from), ctx.Err()
	}
	through := c.points.Source(from+1) + 1
	for {
		end, err := c.peek(ctx, through)
		if err != nil || end.Target > from {
			return boundary, err
		}
		boundary = end
		c.held = Anchor{}
	}
}
