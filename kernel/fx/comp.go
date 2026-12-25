package fx

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"

	"m31labs.dev/cicada/kernel/dsp/fastmath"
)

type CompDetector uint8

const (
	PeakDetector CompDetector = iota
	RMSDetector
)

type CompParams struct {
	Detect     CompDetector
	Threshold  float64 // dBFS
	Ratio      float64
	Knee       float64 // dB
	AttackMs   float64
	ReleaseMs  float64
	MakeupAuto bool
	MakeupDB   float64
	Mix        float64
}

func DefaultCompParams() CompParams {
	return CompParams{Detect: PeakDetector, Threshold: -18, Ratio: 4, Knee: 6, AttackMs: 10, ReleaseMs: 100, MakeupAuto: true, Mix: 1}
}

func (p CompParams) Validate() error {
	if p.Detect > RMSDetector || !finite(p.Threshold) || !finite(p.Ratio) || !finite(p.Knee) || !finite(p.AttackMs) ||
		!finite(p.ReleaseMs) || !finite(p.MakeupDB) || !finite(p.Mix) || p.Threshold < compThresholdMin || p.Threshold > 0 ||
		p.Ratio < 1 || p.Ratio > compRatioMax || p.Knee < 0 || p.Knee > 12 || p.AttackMs < compAttackMinMs || p.AttackMs > 100 ||
		p.ReleaseMs < 10 || p.ReleaseMs > 1_000 || p.Mix < 0 || p.Mix > 1 || !p.MakeupAuto && (p.MakeupDB < -24 || p.MakeupDB > 24) {
		return validationError("compressor parameter is invalid or out of range")
	}
	return nil
}

// Compressor is a linked stereo feed-forward compressor. External detector
// inputs use an 80 Hz sidechain highpass. All storage is fixed at construction.
type Compressor struct {
	params                      CompParams
	targetParams                CompParams
	sampleRate                  float64
	rms                         []float64
	rmsIndex                    int
	rmsSum                      float64
	peak                        float64
	peakHold                    int
	holdFrames                  int
	sideLP                      stereo
	sideAlpha                   float64
	attack, release             float64
	targetAttack, targetRelease float64
	kneeFloor                   float64
	targetKneeFloor             float64
	makeup, targetMakeup        float64
	mix, targetMix              float64
	smooth                      float64
	reduction                   float64
	lastLevel, lastTarget       float64
	fault                       bool
	studio                      compStudio
	frames                      uint32 // process calls since New or Reset, for flushControls
}

func NewCompressor(sampleRate int) (*Compressor, error) {
	if sampleRate != 44_100 && sampleRate != 48_000 && sampleRate != 96_000 {
		return nil, validationError("unsupported compressor sample rate")
	}
	c := &Compressor{
		sampleRate: float64(sampleRate),
		rms:        make([]float64, sampleRate/100),
		holdFrames: int(math.Round(float64(sampleRate) / 1000)),
		sideAlpha:  1 - detmath.Exp(-2*math.Pi*80/float64(sampleRate)),
		smooth:     1 - detmath.Exp(-1/(.005*float64(sampleRate))),
	}
	if CompStudioEnabled {
		c.initStudio(sampleRate)
	}
	if err := c.SetParams(DefaultCompParams()); err != nil {
		return nil, err
	}
	c.Reset()
	return c, nil
}

func (c *Compressor) Params() CompParams       { return c.targetParams }
func (c *Compressor) Fault() bool              { return c.fault }
func (c *Compressor) LatencyFrames() int       { return 0 }
func (c *Compressor) GainReductionDB() float64 { return c.reduction }

func (c *Compressor) SetParams(p CompParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	c.targetParams = p
	c.targetAttack = 1 - detmath.Exp(-1/(p.AttackMs*.001*c.sampleRate))
	c.targetRelease = 1 - detmath.Exp(-1/(p.ReleaseMs*.001*c.sampleRate))
	c.targetKneeFloor = detmath.Pow(10, (p.Threshold-float64(p.Knee/2))/20)
	c.lastLevel = math.NaN()
	c.targetMakeup = p.MakeupDB
	if p.MakeupAuto {
		c.targetMakeup = capAutoMakeup(-(p.Threshold * (1 - 1/p.Ratio)) / 2)
	}
	c.targetMix = p.Mix
	if CompStudioEnabled && c.studioActive() {
		c.syncStudioParams()
	}
	return nil
}

func (c *Compressor) Reset() {
	clear(c.rms)
	c.rmsIndex, c.rmsSum, c.peak, c.peakHold = 0, 0, 0, 0
	c.sideLP = stereo{}
	c.params = c.targetParams
	c.attack, c.release, c.kneeFloor = c.targetAttack, c.targetRelease, c.targetKneeFloor
	c.makeup, c.mix, c.reduction, c.fault = c.targetMakeup, c.targetMix, 0, false
	c.lastLevel, c.lastTarget = math.NaN(), 0
	c.frames = 0
	if CompStudioEnabled {
		c.resetStudio()
	}
}

// flushControls replaces a subnormal value with a zero of the same sign
// (kernel/dsp/subnormal) in the compressor's smoothed values that can glide
// to exactly zero: the threshold and knee (0 dB and a hard knee are legal
// targets), the mix, and the external sidechain's 80 Hz follower, which
// decays toward zero in silence. Each stalls at a subnormal number without it
// and slows every frame; a stalled threshold or knee also keeps the per-frame
// parameter path and the level recomputation running. Each reaches the
// output only through sums with normal values, which absorb it. (A threshold
// at a subnormal number against one at 0 dB changes the gain only when the
// detector level is exactly 1.0 and the knee is 0; see below.)
//
// The gain reduction and the makeup are not flushed, although they stall the
// same way (the reduction after every release below the threshold, the
// makeup when it glides to 0 dB). Both feed fastmath.Exp2, which returns
// exactly 1 for an argument of 0 but 1.0000000755 for any tiny nonzero one,
// so a flush would change the gain by 2^-23.7 and the 24-bit output of a
// sidechain breakdown. That fix belongs in the consumer, with a stated output
// change.
func (c *Compressor) flushControls() {
	c.params.Threshold, c.params.Knee = subnormal.Flush64(c.params.Threshold), subnormal.Flush64(c.params.Knee)
	c.mix = subnormal.Flush64(c.mix)
	c.sideLP.left, c.sideLP.right = subnormal.Flush64(c.sideLP.left), subnormal.Flush64(c.sideLP.right)
}

func (c *Compressor) reductionDB(level float64) float64 {
	return reductionDBFor(level, c.targetParams.Threshold, c.targetParams.Ratio, c.targetParams.Knee, c.targetKneeFloor)
}

func (c *Compressor) reductionDBActive(level float64) float64 {
	return reductionDBFor(level, c.params.Threshold, c.params.Ratio, c.params.Knee, c.kneeFloor)
}

func reductionDBFor(level, threshold, ratio, knee, kneeFloor float64) float64 {
	if level <= kneeFloor || ratio == 1 {
		return 0
	}
	over := float64((20/(math.Log2E*math.Ln10))*fastmath.Log2(level)) - threshold
	slope := 1 - 1/ratio
	if knee == 0 || over >= knee/2 {
		return math.Max(0, over) * slope
	}
	if over <= -knee/2 {
		return 0
	}
	x := over + float64(knee/2)
	return slope * x * x / (2 * knee)
}

func (c *Compressor) process(left, right, detectL, detectR float32, external bool) (float32, float32) {
	if c.fault {
		return 0, 0
	}
	l, r := float64(left), float64(right)
	dl, dr := float64(detectL), float64(detectR)
	if !compressorFinite(l) || !compressorFinite(r) || !compressorFinite(dl) || !compressorFinite(dr) {
		c.fault = true
		return 0, 0
	}
	if CompStudioEnabled && c.studioActive() {
		return c.processStudio(left, right, detectL, detectR, external)
	}
	changed := false
	if c.params.Threshold != c.targetParams.Threshold {
		c.params.Threshold += float64((c.targetParams.Threshold - c.params.Threshold) * c.smooth)
		c.kneeFloor += float64((c.targetKneeFloor - c.kneeFloor) * c.smooth)
		changed = true
	}
	if c.params.Ratio != c.targetParams.Ratio {
		c.params.Ratio += float64((c.targetParams.Ratio - c.params.Ratio) * c.smooth)
		changed = true
	}
	if c.params.Knee != c.targetParams.Knee {
		c.params.Knee += float64((c.targetParams.Knee - c.params.Knee) * c.smooth)
		changed = true
	}
	if c.attack != c.targetAttack {
		c.attack += float64((c.targetAttack - c.attack) * c.smooth)
		changed = true
	}
	if c.release != c.targetRelease {
		c.release += float64((c.targetRelease - c.release) * c.smooth)
		changed = true
	}
	if changed {
		c.lastLevel = math.NaN()
	}
	if external {
		c.sideLP.left += float64((dl - c.sideLP.left) * c.sideAlpha)
		c.sideLP.right += float64((dr - c.sideLP.right) * c.sideAlpha)
		dl -= c.sideLP.left
		dr -= c.sideLP.right
	}
	var level float64
	if c.params.Detect == RMSDetector {
		energy := float64((float64(dl*dl) + float64(dr*dr)) * .5)
		c.rmsSum += energy - c.rms[c.rmsIndex]
		c.rms[c.rmsIndex] = energy
		c.rmsIndex++
		if c.rmsIndex == len(c.rms) {
			c.rmsIndex = 0
		}
		level = math.Sqrt(math.Max(0, c.rmsSum/float64(len(c.rms))))
	} else {
		instant := math.Max(math.Abs(dl), math.Abs(dr))
		if instant >= c.peak || c.peakHold == 0 {
			c.peak, c.peakHold = instant, c.holdFrames
		} else {
			c.peakHold--
		}
		level = c.peak
	}
	target := c.lastTarget
	if level != c.lastLevel {
		target = c.reductionDBActive(level)
		c.lastLevel, c.lastTarget = level, target
	}
	coefficient := c.release
	if target > c.reduction {
		coefficient = c.attack
	}
	c.reduction += float64((target - c.reduction) * coefficient)
	c.makeup += float64((c.targetMakeup - c.makeup) * c.smooth)
	c.mix += float64((c.targetMix - c.mix) * c.smooth)
	c.frames++
	if c.frames%subnormal.SweepFrames == 0 {
		c.flushControls()
	}
	// The detector, gain reduction and automation have advanced above. With
	// zero audio the output is exactly zero for any finite gain; avoid the
	// exponentiation without freezing an external sidechain or release.
	if left == 0 && right == 0 {
		return 0, 0
	}
	gain := fastmath.Exp2((c.makeup - c.reduction) * (math.Log2E * math.Ln10 / 20))
	outL := float64(l*(1-c.mix)) + float64(l*gain*c.mix)
	outR := float64(r*(1-c.mix)) + float64(r*gain*c.mix)
	if !compressorFinite(outL) || !compressorFinite(outR) || math.Abs(outL) > math.MaxFloat32 || math.Abs(outR) > math.MaxFloat32 {
		c.fault = true
		return 0, 0
	}
	return float32(outL), float32(outR)
}

// An all-ones IEEE 754 exponent denotes exactly infinity or NaN. The integer
// test retains signed zeros and every finite normal/subnormal value while
// avoiding multiple floating comparisons in each linked detector/output check.
func compressorFinite(value float64) bool {
	return math.Float64bits(value)&0x7ff0000000000000 != 0x7ff0000000000000
}

func (c *Compressor) Process(left, right float32) (float32, float32) {
	return c.process(left, right, left, right, false)
}

func (c *Compressor) ProcessSidechain(left, right, sideL, sideR float32) (float32, float32) {
	return c.process(left, right, sideL, sideR, true)
}
