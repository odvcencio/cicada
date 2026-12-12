//go:build !tinygo

package pro

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
)

// ClipShape is the curve a clipper cuts with.
type ClipShape uint8

const (
	ClipHard ClipShape = iota // cut flat at the ceiling
	ClipSoft                  // leave the line at the knee and approach the ceiling along a tanh
)

// ClipperParams configures the clipper. CeilingDB is in dB relative to full
// scale at the clipper's input; with oversampling off and Mix 1 the output
// never passes it.
type ClipperParams struct {
	CeilingDB  float64   // -24..12 dB
	Shape      ClipShape // ClipHard or ClipSoft
	KneeDB     float64   // 0..12 dB below the ceiling where a soft clip leaves the line; ignored by a hard clip
	Oversample bool      // run the curve at twice the sample rate; costs ClipperLatencyFrames frames of delay
	Mix        float64   // 0..1, dry to clipped
}

// DefaultClipperParams returns the documented defaults: a hard clip at 0 dB
// with a 3 dB soft knee ready, oversampled, fully clipped.
func DefaultClipperParams() ClipperParams {
	return ClipperParams{CeilingDB: 0, Shape: ClipHard, KneeDB: 3, Oversample: true, Mix: 1}
}

// Validate checks every field against its documented range.
func (p ClipperParams) Validate() error {
	if !finite(p.CeilingDB) || !finite(p.KneeDB) || !finite(p.Mix) {
		return ErrParams
	}
	if p.CeilingDB < ClipperMinCeilingDB || p.CeilingDB > ClipperMaxCeilingDB || p.KneeDB < 0 || p.KneeDB > 12 || p.Mix < 0 || p.Mix > 1 || p.Shape > ClipSoft {
		return ErrParams
	}
	return nil
}

// The range of the ceiling in dB relative to full scale. The top is above 0
// because inserts see peaks above full scale: the float path has no limit
// there, and an export gain of up to 12 dB reaches a master clipper.
const (
	ClipperMinCeilingDB = -24
	ClipperMaxCeilingDB = 12
)

// ClipperLatencyFrames is the delay of an oversampling clipper: the up- and
// down-sampling filters are 63 taps at twice the sample rate, so each delays
// the signal by 31 samples at that rate and the pair by 31 frames.
const ClipperLatencyFrames = (clipperTaps - 1) / 2

// ClipperOvershootDB is how far above the ceiling an oversampling clipper's
// output can go at mix 1: the output is limited to the ceiling times this many
// dB, whatever the input and the shape. It is the largest overshoot of the
// plain construction (clip at twice the rate, filter down) over the fuzz in
// TestClipperOvershootBound, rounded up to a tenth of a dB.
const ClipperOvershootDB = 5.5

const (
	clipperTaps    = 63
	clipperCutoff  = 0.23 // of the doubled rate: 22.08 kHz at 48 kHz
	clipperBeta    = 7.0  // Kaiser window shape
	clipperQuiet   = 32   // frames of exact zero cut after which the down filter holds zero
	clipperUpTaps  = 32   // taps of the even output phase: h[0], h[2], ..., h[62]
	clipperUpTaps1 = 31   // taps of the odd output phase: h[1], h[3], ..., h[61]
)

// clipperKernel returns the 63-tap Kaiser-windowed low-pass kernel, summing to
// 1. It is computed from detmath.SinPi and exact operations only (+, *, /,
// Sqrt), with every product that feeds a sum in an explicit float64(...), so it
// is the same on every architecture. It is computed when a clipper is built,
// not read from a table: a table would need a generator and a test to keep the
// two in step, and the construction is a few hundred operations.
func clipperKernel() [clipperTaps]float64 {
	var h [clipperTaps]float64
	const centre = (clipperTaps - 1) / 2
	denominator := besselI0(clipperBeta)
	sum := 0.0
	for n := range h {
		m := float64(n - centre)
		sinc := 2 * clipperCutoff
		if m != 0 {
			sinc = detmath.SinPi(float64(2*clipperCutoff*m)) / float64(math.Pi*m)
		}
		ratio := m / centre
		window := besselI0(float64(clipperBeta*math.Sqrt(1-float64(ratio*ratio)))) / denominator
		h[n] = float64(sinc * window)
		sum += h[n]
	}
	for n := range h {
		h[n] /= sum
	}
	return h
}

// besselI0 is the modified Bessel function of order 0, by its power series.
func besselI0(x float64) float64 {
	term, sum := 1.0, 1.0
	for k := 1; k <= 30; k++ {
		term = float64(term * float64(x*x/float64(4*float64(k*k))))
		sum += term
	}
	return sum
}

// clipperChannel is the filter state of one channel.
type clipperChannel struct {
	up     [2 * clipperUpTaps]float64 // input history, written twice so a window is contiguous
	upAt   int
	down   [2 * clipperTaps]float64 // history of the cut signal at twice the rate
	downAt int
	quiet  int // frames since the cut was last not zero
}

// Clipper is a deterministic hard or soft clipper. With Oversample on it
// shapes the signal at twice the sample rate and removes the part it cut from
// the dry signal, delayed by ClipperLatencyFrames, instead of passing the whole
// signal through the filters. So a signal that stays under the ceiling, also
// between samples, comes out bit for bit as the input delayed by
// LatencyFrames. The output is limited to the ceiling plus ClipperOvershootDB:
// the filters ring, and content above the filters' cutoff is not cut at all.
type Clipper struct {
	params   ClipperParams
	smooth   float64
	t, a     float64 // ceiling and knee level, gliding to their targets
	tT, tA   float64
	mix      float64
	soft     bool
	over     bool
	reducDB  float64
	fault    bool
	position int
	margin   float64 // 10^(ClipperOvershootDB/20)
	noSkip   bool    // tests: filter even when the cut is silent
	limited  bool    // tests: the output limit acted since the flag was cleared

	h      [clipperTaps]float64
	he, ho [clipperUpTaps]float64 // the kernel's even and odd taps, 2x gain applied
	ch     [2]clipperChannel
	dry    [ClipperLatencyFrames][2]float32
}

// NewClipper constructs a clipper at sampleRate.
func NewClipper(sampleRate int, p ClipperParams) (*Clipper, error) {
	if !validRate(sampleRate) {
		return nil, ErrSampleRate
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	c := &Clipper{smooth: 1 - detmath.Exp(-1/(.005*float64(sampleRate))), margin: detmath.Pow(10, ClipperOvershootDB/20)}
	if p.Oversample {
		c.h = clipperKernel()
		for j := range c.he {
			c.he[j] = float64(2 * c.h[2*j])
			if 2*j+1 < clipperTaps {
				c.ho[j] = float64(2 * c.h[2*j+1])
			}
		}
	}
	c.setTargets(p)
	c.Reset()
	return c, nil
}

func (c *Clipper) setTargets(p ClipperParams) {
	c.params = p
	c.tT = detmath.Pow(10, p.CeilingDB/20)
	c.tA = float64(c.tT * detmath.Pow(10, -p.KneeDB/20))
	c.mix = p.Mix
	c.soft = p.Shape == ClipSoft
	c.over = p.Oversample
}

// SetParams moves the ceiling and the knee level toward the new values along
// the drive's 5 ms one-pole glide, so a live change does not click. The other
// settings change at once. It cannot turn oversampling on or off, which
// changes the latency and the filter storage: build a new clipper for that.
func (c *Clipper) SetParams(p ClipperParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if p.Oversample != c.over {
		return ErrParams
	}
	c.setTargets(p)
	return nil
}

// SetParamsImmediate is SetParams without the glide.
func (c *Clipper) SetParamsImmediate(p ClipperParams) error {
	if err := c.SetParams(p); err != nil {
		return err
	}
	c.t, c.a = c.tT, c.tA
	return nil
}

// Params returns the settings most recently set.
func (c *Clipper) Params() ClipperParams { return c.params }

// shape applies the curve at the current ceiling and knee level.
func (c *Clipper) shape(x float64) float64 {
	ax := math.Abs(x)
	if !c.soft || c.t-c.a <= 0 {
		if ax <= c.t {
			return x
		}
		return math.Copysign(c.t, x)
	}
	if ax <= c.a {
		return x
	}
	span := c.t - c.a
	y := c.a + float64(span*fastmath.Tanh((ax-c.a)/span))
	return math.Copysign(y, x)
}

// below32 returns y as a float32 that does not pass lim in magnitude.
func below32(y, lim float64) float32 {
	f := float32(y)
	if math.Abs(float64(f)) > lim {
		f = math.Float32frombits(math.Float32bits(f) - 1)
	}
	return f
}

// upsample pushes one input sample and returns the two samples of the doubled
// stream: the even phase and the odd phase of the kernel, scaled by 2 so the
// pass band keeps its level.
func (s *clipperChannel) upsample(c *Clipper, x float64) (first, second float64) {
	s.up[s.upAt] = x
	s.up[s.upAt+clipperUpTaps] = x
	base := s.upAt + clipperUpTaps
	for j := 0; j < clipperUpTaps; j++ {
		first += float64(c.he[j] * s.up[base-j])
	}
	for j := 0; j < clipperUpTaps1; j++ {
		second += float64(c.ho[j] * s.up[base-j])
	}
	s.upAt++
	if s.upAt == clipperUpTaps {
		s.upAt = 0
	}
	return first, second
}

func (s *clipperChannel) pushDown(v float64) {
	s.down[s.downAt] = v
	s.down[s.downAt+clipperTaps] = v
	s.downAt++
	if s.downAt == clipperTaps {
		s.downAt = 0
	}
}

// downsample pushes the two cut samples of one frame and returns the filtered
// even-phase output, which is the one that lines up with the dry delay.
func (s *clipperChannel) downsample(c *Clipper, first, second float64) float64 {
	if first == 0 && second == 0 {
		s.quiet++
	} else {
		s.quiet = 0
	}
	s.pushDown(first)
	var out float64
	// After enough silent frames the history holds only zeros, so the filter
	// output is exactly +0 and the multiplies can be skipped.
	if s.quiet < clipperQuiet || c.noSkip {
		base := s.downAt - 1 + clipperTaps
		for i := 0; i < clipperTaps; i++ {
			out += float64(c.h[i] * s.down[base-i])
		}
	}
	s.pushDown(second)
	return out
}

// Process clips one stereo frame.
func (c *Clipper) Process(l, r float32) (float32, float32) {
	if c.fault {
		return 0, 0
	}
	x := [2]float64{float64(l), float64(r)}
	if !finite(x[0]) || !finite(x[1]) {
		c.fault = true
		return 0, 0
	}
	c.t += float64((c.tT - c.t) * c.smooth)
	c.a += float64((c.tA - c.a) * c.smooth)

	c.reducDB = 0
	if peak := math.Max(math.Abs(x[0]), math.Abs(x[1])); peak > c.t {
		c.reducDB = float64(clipperPerDB * fastmath.Log2(peak/c.t))
	}

	if !c.over {
		return c.processDirect(l, r, x)
	}

	// The dry delay is read before it is written.
	slot := c.position
	dry := c.dry[slot]
	c.dry[slot] = [2]float32{l, r}
	c.position++
	if c.position == len(c.dry) {
		c.position = 0
	}
	var cut [2]float64
	for ch := range x {
		s := &c.ch[ch]
		first, second := s.upsample(c, x[ch])
		cut[ch] = s.downsample(c, first-c.shape(first), second-c.shape(second))
	}
	if c.mix == 0 {
		return dry[0], dry[1]
	}
	lim := float64(c.t * c.margin)
	outL, boundedL := c.blendOversampled(dry[0], cut[0], lim)
	outR, boundedR := c.blendOversampled(dry[1], cut[1], lim)
	if !finite(outL) || !finite(outR) || math.Abs(outL) > math.MaxFloat32 || math.Abs(outR) > math.MaxFloat32 {
		c.fault = true
		return 0, 0
	}
	c.limited = c.limited || boundedL || boundedR
	fl, fr := float32(outL), float32(outR)
	if c.mix == 1 {
		// At mix 1 the output is the clipped signal: hold it to the limit, to
		// the last bit. A sample just under the limit can round up to the
		// float32 above it, so this runs whether or not the limit acted.
		fl, fr = below32(outL, lim), below32(outR, lim)
	}
	return fl, fr
}

// processDirect clips without oversampling: no filter, no delay.
func (c *Clipper) processDirect(l, r float32, x [2]float64) (float32, float32) {
	if c.mix == 0 {
		return l, r
	}
	yl, yr := c.shape(x[0]), c.shape(x[1])
	if c.mix == 1 {
		// The output is the clipped sample itself and never passes the ceiling.
		return below32(yl, c.t), below32(yr, c.t)
	}
	return float32(c.blendDirect(x[0], yl)), float32(c.blendDirect(x[1], yr))
}

// blendDirect is dry - mix*(dry - clipped): exactly the dry sample when
// nothing is cut. The conversion keeps the product from fusing with the
// subtraction.
func (c *Clipper) blendDirect(dry, clipped float64) float64 {
	return dry - float64(c.mix*(dry-clipped))
}

// blendOversampled is the delayed dry sample less mix times the filtered cut.
// The clipped signal, dry less the cut, is first held to lim; bounded reports
// that it was.
func (c *Clipper) blendOversampled(dry float32, cut, lim float64) (out float64, bounded bool) {
	d := float64(dry)
	if wet := d - cut; math.Abs(wet) > lim {
		return d - float64(c.mix*(d-math.Copysign(lim, wet))), true
	}
	return d - float64(c.mix*cut), false
}

// ReductionDB is the amount, in dB, by which the current input frame passes
// the ceiling: 20*log10(peak/ceiling) over both channels when the peak is
// over, and 0 otherwise. It reads the input of the frame just processed, so
// with oversampling on it leads the audible cut by LatencyFrames.
func (c *Clipper) ReductionDB() float64 { return c.reducDB }

// Reset clears the filters and the dry delay, and puts the ceiling at its target.
func (c *Clipper) Reset() {
	c.ch = [2]clipperChannel{}
	c.dry = [ClipperLatencyFrames][2]float32{}
	c.position = 0
	c.fault = false
	c.reducDB = 0
	c.t, c.a = c.tT, c.tA
}

func (c *Clipper) Fault() bool { return c.fault }

// LatencyFrames is ClipperLatencyFrames with oversampling on and 0 with it off.
func (c *Clipper) LatencyFrames() int {
	if c.over {
		return ClipperLatencyFrames
	}
	return 0
}

// clipperPerDB converts 20*log2(x) to dB: 20*log10(2).
const clipperPerDB = 6.020599913279624
