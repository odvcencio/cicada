// Package elastic prepares pitch-preserving audio away from the audio callback.
package elastic

import (
	"context"
	"fmt"
	"math"

	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/kernel/dsp/detmath"
)

// Anchor maps a source frame to its destination frame. Successive anchors
// describe constant-rate regions; both coordinates are exclusive at the end.
type Anchor struct{ Source, Target int64 }

type Config struct {
	Rate                       int
	SourceFrames, TargetFrames int64
	Anchors                    []Anchor
}

// Reader and Writer transfer mono PCM in bounded blocks. Render calls Reader
// only inside SourceFrames and writes every destination frame exactly once.
type Reader func(context.Context, int64, []float32) error
type Writer func(context.Context, int64, []float32) error

func (c Config) validate() error {
	if c.Rate < 8000 || c.Rate > 192000 || c.SourceFrames < 1 || c.TargetFrames < 1 || c.SourceFrames > math.MaxInt64/4 || c.TargetFrames > math.MaxInt64/4 || len(c.Anchors) < 2 || len(c.Anchors) > 4096 {
		return fmt.Errorf("elastic audio needs a supported rate, bounded duration and at least two anchors")
	}
	if c.Anchors[0] != (Anchor{}) || c.Anchors[len(c.Anchors)-1] != (Anchor{c.SourceFrames, c.TargetFrames}) {
		return fmt.Errorf("elastic anchors must cover the complete source and destination")
	}
	for i := 1; i < len(c.Anchors); i++ {
		a, b := c.Anchors[i-1], c.Anchors[i]
		if b.Source <= a.Source || b.Target <= a.Target || b.Source > c.SourceFrames || b.Target > c.TargetFrames {
			return fmt.Errorf("elastic anchor %d needs increasing source and playback frames", i)
		}
	}
	return nil
}

// Render uses waveform-similarity overlap/add with a shared musical-time map.
// Source PCM is never resampled: grain alignment changes timing while retaining
// pitch. Its working memory depends on sample rate, not recording duration.
func Render(ctx context.Context, c Config, read Reader, write Writer) error {
	if err := c.validate(); err != nil {
		return err
	}
	if read == nil || write == nil {
		return fmt.Errorf("elastic audio needs PCM readers and writers")
	}
	// Use the same onset and phase decisions for a vocal print as for
	// the same recording placed on a mono track in Studio.
	tracks := []Track{{
		Read: func(ctx context.Context, at int64, l, r []float32) error {
			if err := read(ctx, at, l); err != nil {
				return err
			}
			copy(r, l)
			return nil
		},
		Write: func(ctx context.Context, at int64, l, _ []float32) error { return write(ctx, at, l) },
	}}
	for _, a := range c.Anchors {
		if a.Source != a.Target {
			points := make(warp.Map, len(c.Anchors))
			for i, p := range c.Anchors {
				points[i] = warp.Point(p)
			}
			return streamGroup(ctx, c, points, 0, c.TargetFrames, tracks, -1)
		}
	}
	return copyTracks(ctx, tracks, 0, c.TargetFrames, -1)
}

// Warp uses a single grain position for both channels, preserving the stereo
// image. Attack boundaries restart overlap/add at their mapped sample. Grains
// before a boundary never read the attack early, even under compression.
func Warp(ctx context.Context, rate int, points warp.Map, read StereoReader, write StereoWriter) error {
	if len(points) < 2 {
		return fmt.Errorf("warp needs a complete map")
	}
	return WarpWindow(ctx, rate, points, 0, points.Duration(), read, write)
}

// WarpWindow emits [from,to) at absolute playback offsets. It restarts at the
// preceding attack, where the full render resets its grain accumulators, so a
// preview from the middle matches a slice of the full render.
func WarpWindow(ctx context.Context, rate int, points warp.Map, from, to int64, read StereoReader, write StereoWriter) error {
	return WarpGroupWindow(ctx, rate, points, from, to, []Track{{Read: read, Write: write}})
}

// Leave room for a complete phase search on short sustained notes.
// A pair of 10 ms hops would consume most of a 30 ms bass sample.
func (c Config) hop() int {
	return int(max(int64(c.Rate/500), min(c.SourceFrames/12, int64(c.Rate/100))))
}

// Indexed previews share this read-only window. The phase depends only on
// hop size, so seeking never needs to evaluate the sine table again.
func grainWindow(hop int) []float64 {
	window := make([]float64, 4*hop)
	for i := range window {
		s := detmath.Sin(math.Pi * (float64(i) + .5) / float64(len(window)))
		window[i] = s * s
	}
	return window
}

func render(ctx context.Context, c Config, tracks []Track, cursor *attackCursor, from, limit int64, solo int) error {
	hop, maxSearch := c.hop(), bassRadius*(c.Rate/100)
	grain := 4 * hop
	weight := make([]float64, grain)
	plan := cursor.plan
	var window []float64
	if plan != nil {
		window = plan.window
	} else {
		window = grainWindow(hop)
	}
	buf := make([]float32, grain+2*maxSearch)
	bufR := make([]float32, len(buf))
	output, outputR := make([]float32, hop), make([]float32, hop)
	anchor := 1
	boundary, err := cursor.seek(ctx, from)
	if err != nil {
		return err
	}
	at := boundary.Target
	var resume checkpoint
	var group grainGroup
	var release releaseCurve
	group.init(tracks, window, buf, bufR, solo)
	firstTrack, endTrack := 0, len(tracks)
	if solo >= 0 {
		firstTrack, endTrack = solo, solo+1
	}
	if plan != nil {
		resume = plan.resume(at, from)
		if resume.at > 0 {
			at = resume.at - 3*int64(hop)
		}
	}
	for at < limit {
		if err := ctx.Err(); err != nil {
			return err
		}
		var through int64
		if plan == nil {
			// A compressed hop can cross more than an entire search window.
			// Finish measuring the release before any part of this hop needs
			// it, even when the detector has not reached the last block yet.
			next := cursor.points.Source(min(at+int64(hop), limit))
			through = max(cursor.points.Source(at)+cursor.ahead, next+1)
			if c.SourceFrames-next <= int64(releaseBins*(c.Rate/500))+1 {
				through = c.SourceFrames
			}
		}
		end, err := cursor.peek(ctx, through)
		for err == nil && end.Target <= at {
			boundary = end
			cursor.held = Anchor{}
			group.reset()
			clear(weight)
			end, err = cursor.peek(ctx, through)
		}
		if err != nil {
			return err
		}
		group.first, group.end = boundary.Source, end.Source
		for anchor < len(c.Anchors)-1 && at >= c.Anchors[anchor].Target {
			anchor++
		}
		a, b := c.Anchors[anchor-1], c.Anchors[anchor]
		// Known positions need neither the guide nor its search buffer.
		// On a solo replay we read only the audible microphone. A cache
		// miss can still restore any guide from the three previous hops.
		guide := -1
		var pos int64
		if at < resume.at {
			pos = resume.last[3-(resume.at-at)/int64(hop)]
		} else if at == boundary.Target {
			pos = boundary.Source
		} else if cached, ok := plan.choice(at, int64(hop)); ok {
			pos = cached
		} else {
			var err error
			pos, guide, err = group.align(ctx, c.Rate, at, a, b, boundary, end, weight)
			if err != nil {
				return err
			}
			plan.rememberChoice(at, int64(hop), pos)
		}
		size := group.size(pos)
		for j, w := range group.weights(size) {
			weight[j] += w
		}
		n := int(min(int64(hop), end.Target-at, limit-at))
		skip := int(min(int64(n), max(0, from-at)))
		if skip < n {
			for i := firstTrack; i < endTrack; i++ {
				if i != guide {
					if err := group.restore(ctx, i); err != nil {
						return err
					}
					if err := group.add(ctx, i, pos, size); err != nil {
						return err
					}
				}
			}
			if end.Target == c.TargetFrames && b.Target == end.Target {
				left := end.Target - at
				scale := float64(b.Source-a.Source) / float64(b.Target-a.Target)
				if float64(left-int64(n))*scale < float64(releaseBins*(c.Rate/500)) {
					if !release.checked {
						var peaks *releasePeaks
						if plan != nil {
							peaks = &plan.index.release
						} else {
							peaks = &cursor.detector.release
						}
						release.prepare(peaks, end.Source-max(boundary.Source, a.Source), c.Rate, hop)
					}
					if release.sum != nil {
						release.apply(&group, pos, left, scale, weight[:n])
					}
				}
			}
			for i := firstTrack; i < endTrack; i++ {
				s := &group.sums[i]
				l, r := s.left[grain-hop:], s.right[grain-hop:]
				normalizeHop(l[skip:], r[skip:], weight[skip:], output[skip:n], outputR[skip:n])
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := tracks[i].Write(ctx, at+int64(skip), output[skip:n], outputR[skip:n]); err != nil {
					return err
				}
			}
		}
		at += int64(n)
		if n == hop {
			group.steps++
			group.last[0], group.last[1], group.last[2] = group.last[1], group.last[2], pos
			group.lastSize[0], group.lastSize[1], group.lastSize[2] = group.lastSize[1], group.lastSize[2], size
			if plan != nil && (at-boundary.Target)%plan.interval == 0 {
				plan.remember(at, group.last)
			}
		}
		copy(weight, weight[hop:])
		clear(weight[grain-hop:])
	}
	return nil
}

// align searches the active guide and accumulates its winning grain
// directly from the search buffer, so the source is read only once.
func (group *grainGroup) align(ctx context.Context, rate int, at int64, a, b, boundary, end Anchor, weight []float64) (int64, int, error) {
	grain := len(group.window)
	hop, maxSearch := grain/4, (len(group.l)-grain)/2
	guide, err := group.guide(ctx)
	if err != nil {
		return 0, 0, err
	}
	acc, accR := group.sums[guide].left, group.sums[guide].right
	expected := a.Source + int64(math.Round(float64(at-a.Target)*float64(b.Source-a.Source)/float64(b.Target-a.Target)))
	search := rate / 100
	if bassOverlap(rate, acc[:grain-hop], accR, weight) {
		search = maxSearch
	}
	// At slow playback rates a search centered on the last few
	// samples can see mostly zero padding for hundreds of output
	// milliseconds. Keep a complete phase search within this note.
	if b.Target-a.Target > 2*(b.Source-a.Source) {
		low, high := boundary.Source+1+int64(search), end.Source-int64(grain+search)
		if low <= high {
			expected = max(low, min(high, expected))
		}
	}
	// Keep a hop for the current output and another for the
	// transition to the next grain.
	need := min(int64(2*hop), end.Source-boundary.Source-1)
	latest := end.Source - need
	expected = min(expected, max(boundary.Source+1, latest-int64(search)))
	cache, cacheR := group.l[:grain+2*search], group.r[:grain+2*search]
	base := expected - int64(search)
	clear(cacheR)
	clear(cache)
	lo, hi := max(boundary.Source, base), min(end.Source, base+int64(len(cache)))
	if hi > lo {
		if err := group.tracks[guide].Read(ctx, lo, cache[lo-base:hi-base], cacheR[lo-base:hi-base]); err != nil {
			return 0, 0, err
		}
	}
	if err := finite(cacheR); err != nil {
		return 0, 0, err
	}
	if err := finite(cache); err != nil {
		return 0, 0, err
	}
	best, bestScore := search, math.Inf(-1)
	minimum := boundary.Source + 1
	// The last hop holds the previous output. Reuse it for the
	// normalized reference until overlap emits the next block.
	// Compare the same number of real samples for every candidate.
	// Including the padding biases pitch on short notes.
	available := end.Source - min(latest, base+int64(2*search))
	ref := prepareReference(acc, accR, weight[:min(int64(len(weight)), available)], hop)
	scan := func(lo, hi, step int) {
		start := max(0, lo)
		last := int(min(int64(min(2*search, hi)), max(-1, latest-base)))
		for start <= last && base+int64(start) < minimum {
			start += step
		}
		if ref.power != 0 {
			for start+3*step <= last {
				scores := ref.scores4(cache, cacheR, start, step, search)
				for _, v := range scores {
					if v > bestScore {
						best, bestScore = start, v
					}
					start += step
				}
			}
		}
		for ; start <= last; start += step {
			if v := ref.score(cache, cacheR, start, search); v > bestScore {
				best, bestScore = start, v
			}
		}
	}
	step := max(1, rate/3000)
	if search > rate/100 {
		// The wider search needs the same number of coarse probes.
		scan(0, 2*search, bassRadius*step)
		scan(best-bassRadius*step, best+bassRadius*step, step)
	} else {
		scan(0, 2*search, step)
	}
	scan(best-step, best+step, 1)
	// Only the guide needs a search. Each follower reads exactly
	// the chosen grain with the same zero padding at both ends.
	w := group.weights(group.size(base + int64(best)))
	if !overlap(acc, cache[best:], w) || !overlap(accR, cacheR[best:], w) {
		return 0, 0, fmt.Errorf("elastic source contains non-finite PCM")
	}
	group.sums[guide].done++
	return base + int64(best), guide, nil
}

// At 20 Hz the nearest phase match can be 25 ms away. Give slow waves
// three 10 ms hops on each side, keeping the short search for sharp attacks.
const bassRadius = 3

// Compare the derivative energy with the signal energy in the overlap.
// A sinusoid has an RMS slope of about 2πf times its RMS amplitude. Taking
// adjacent differences, even at sparse positions, avoids aliasing a bright
// sustained tone into the bass range.
func bassOverlap(rate int, left, right, weight []float64) bool {
	var power, slope float64
	for j := 1; j < len(left); j += max(1, rate/6000) {
		if min(weight[j], weight[j-1]) < 1e-6 {
			continue
		}
		l, r := left[j]/weight[j], right[j]/weight[j]
		dl, dr := l-left[j-1]/weight[j-1], r-right[j-1]/weight[j-1]
		power += float64(l*l) + float64(r*r)
		slope += float64(dl*dl) + float64(dr*dr)
	}
	cutoff := 2 * math.Pi * 110 / float64(rate)
	return power > 1e-12 && slope < float64(cutoff*cutoff)*power
}

func finite(values []float32) error {
	for _, v := range values {
		if math.Float32bits(v)&0x7f800000 == 0x7f800000 {
			return fmt.Errorf("elastic source contains non-finite PCM")
		}
	}
	return nil
}
