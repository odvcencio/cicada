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
	tracks := []Track{{
		Read:  func(ctx context.Context, at int64, l, r []float32) error { return read(ctx, at, l) },
		Write: func(ctx context.Context, at int64, l, r []float32) error { return write(ctx, at, l) },
	}}
	for _, a := range c.Anchors {
		if a.Source != a.Target {
			return render(ctx, c, tracks, nil, 0, c.TargetFrames)
		}
	}
	return copyTracks(ctx, tracks, 0, c.TargetFrames)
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

func render(ctx context.Context, c Config, tracks []Track, cursor *attackCursor, from, limit int64) error {
	stereo := cursor != nil
	hop := max(32, c.Rate/100)
	grain, maxSearch := 4*hop, hop
	if stereo {
		maxSearch = bassRadius * hop
	}
	samples, weight := make([]float64, 2*grain*len(tracks)), make([]float64, grain)
	window, buf := make([]float64, grain), make([]float32, grain+2*maxSearch)
	bufR := make([]float32, len(buf))
	output, outputR := make([]float32, hop), make([]float32, hop)
	for i := range window {
		s := detmath.Sin(math.Pi * (float64(i) + .5) / float64(grain))
		window[i] = s * s
	}
	anchor := 1
	boundary := Anchor{}
	if stereo {
		var err error
		boundary, err = cursor.seek(ctx, from)
		if err != nil {
			return err
		}
	}
	for at := boundary.Target; at < limit; {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := Anchor{c.SourceFrames, c.TargetFrames}
		if stereo {
			// A compressed hop can cross more than an entire search window.
			// Resolve any attacks in that interval before choosing the grain.
			through := max(cursor.points.Source(at)+cursor.ahead, cursor.points.Source(min(at+int64(hop), limit))+1)
			for {
				var err error
				end, err = cursor.peek(ctx, through)
				if err != nil {
					return err
				}
				if end.Target > at {
					break
				}
				boundary = end
				cursor.held = Anchor{}
				clear(samples)
				clear(weight)
			}
		}
		guide := guideIndex(samples, grain, len(tracks))
		acc := samples[guide*grain*2:][:grain]
		accR := samples[(guide*2+1)*grain:][:grain]
		for anchor < len(c.Anchors)-1 && at >= c.Anchors[anchor].Target {
			anchor++
		}
		a, b := c.Anchors[anchor-1], c.Anchors[anchor]
		expected := a.Source + int64(math.Round(float64(at-a.Target)*float64(b.Source-a.Source)/float64(b.Target-a.Target)))
		if at == boundary.Target {
			expected = boundary.Source
		}
		search := hop
		if stereo && at > boundary.Target && bassOverlap(c.Rate, acc[:grain-hop], accR, weight) {
			search = maxSearch
		}
		// At slow playback rates a search centered on the last few
		// samples can see mostly zero padding for hundreds of output
		// milliseconds. Keep a complete phase search within this note.
		// Always copy its first attack from the original position.
		if at > boundary.Target && b.Target-a.Target > 2*(b.Source-a.Source) {
			low, high := boundary.Source+1+int64(search), end.Source-int64(grain+search)
			if low <= high {
				expected = max(low, min(high, expected))
			}
		}
		cache, cacheR := buf[:grain+2*search], bufR[:grain+2*search]
		base := expected - int64(search)
		clear(cacheR)
		clear(cache)
		lo, hi := max(boundary.Source, base), min(end.Source, base+int64(len(cache)))
		if hi > lo {
			if err := tracks[guide].Read(ctx, lo, cache[lo-base:hi-base], cacheR[lo-base:hi-base]); err != nil {
				return err
			}
		}
		if err := finite(cacheR); err != nil {
			return err
		}
		if err := finite(cache); err != nil {
			return err
		}
		best, bestScore := search, math.Inf(-1)
		minimum := boundary.Source
		if stereo {
			minimum++
		}
		if at > boundary.Target {
			// Normalize once per grain. The last hop of each accumulator is
			// empty after the shift, so it can hold the strided reference
			// without a second buffer. Clear it again before overlap-add.
			ref := prepareReference(acc, accR, weight, hop, stereo)
			scan := func(lo, hi, step int) {
				for start := max(0, lo); start <= min(2*search, hi); start += step {
					if base+int64(start) < minimum || base+int64(start) >= end.Source {
						continue
					}
					if v := ref.score(cache, cacheR, start, search); v > bestScore {
						best, bestScore = start, v
					}
				}
			}
			step := max(1, c.Rate/3000)
			if search > hop {
				// The wider search needs the same number of coarse probes.
				scan(0, 2*search, bassRadius*step)
				scan(best-bassRadius*step, best+bassRadius*step, step)
			} else {
				scan(0, 2*search, step)
			}
			scan(best-step, best+step, 1)
			clear(ref.l)
			clear(ref.r)
		}
		// Only the guide needs a search. Each follower reads exactly
		// the chosen grain with the same zero padding at both ends.
		addGrain(acc, accR, cache[best:], cacheR[best:], window)
		for j, w := range window {
			weight[j] += w
		}
		pos := base + int64(best)
		for i, t := range tracks {
			if i == guide {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			l, r := buf[:grain], bufR[:grain]
			lo, hi := max(boundary.Source, pos), min(end.Source, pos+int64(grain))
			if lo > pos || hi < pos+int64(grain) {
				clear(l)
				clear(r)
			}
			if hi > lo {
				if err := t.Read(ctx, lo, l[lo-pos:hi-pos], r[lo-pos:hi-pos]); err != nil {
					return err
				}
				if err := finite(l); err != nil {
					return err
				}
				if err := finite(r); err != nil {
					return err
				}
			}
			addGrain(samples[i*2*grain:][:grain], samples[(i*2+1)*grain:][:grain], l, r, window)
		}
		n := int(min(int64(hop), end.Target-at, limit-at))
		skip := int(min(int64(n), max(0, from-at)))
		for i, t := range tracks {
			l, r := samples[i*2*grain:][:grain], samples[(i*2+1)*grain:][:grain]
			if skip < n {
				for j := skip; j < n; j++ {
					output[j] = float32(l[j] / weight[j])
					outputR[j] = float32(r[j] / weight[j])
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := t.Write(ctx, at+int64(skip), output[skip:n], outputR[skip:n]); err != nil {
					return err
				}
			}
			copy(l, l[hop:])
			clear(l[grain-hop:])
			copy(r, r[hop:])
			clear(r[grain-hop:])
		}
		at += int64(n)
		copy(weight, weight[hop:])
		clear(weight[grain-hop:])
	}
	return nil
}

func addGrain(acc, accR []float64, l, r []float32, window []float64) {
	for j, w := range window {
		acc[j] += float64(float64(l[j]) * w)
		accR[j] += float64(float64(r[j]) * w)
	}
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

// correlationReference shares the normalized overlap and its energy across
// all candidates. Keep left/right operations in sample order for bit parity.
type correlationReference struct {
	l, r  []float64
	power float64
}

func prepareReference(l, r, weight []float64, hop int, stereo bool) correlationReference {
	overlap := len(weight) - hop
	samples := (overlap + 3) / 4
	ref := correlationReference{l: l[overlap : overlap+samples]}
	if stereo {
		ref.r = r[overlap : overlap+samples]
	}
	for i := 0; i < samples; i++ {
		j := i * 4
		// Every compared sample has at least the previous hop's window.
		x := l[j] / weight[j]
		ref.l[i] = x
		ref.power += float64(x * x)
		if stereo {
			x = r[j] / weight[j]
			ref.r[i] = x
			ref.power += float64(x * x)
		}
	}
	return ref
}

func (ref correlationReference) score(left, right []float32, start, search int) float64 {
	d := math.Abs(float64(start - search))
	if ref.power == 0 {
		return -d / float64(search)
	}
	var dot, y2 float64
	l := left[start:]
	if ref.r == nil {
		for i, x := range ref.l {
			y := float64(l[i*4])
			dot += float64(x * y)
			y2 += float64(y * y)
		}
	} else {
		r := right[start:]
		for i, x := range ref.l {
			y := float64(l[i*4])
			dot += float64(x * y)
			y2 += float64(y * y)
			z := float64(r[i*4])
			dot += float64(ref.r[i] * z)
			y2 += float64(z * z)
		}
	}
	if ref.power*y2 < 1e-18 {
		return -d / float64(search)
	}
	return dot/math.Sqrt(ref.power*y2) - .001*d/float64(search)
}
