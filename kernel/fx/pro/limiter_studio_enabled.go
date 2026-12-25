//go:build !tinygo

package pro

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// LimiterStudioEnabled reports whether the native-only studio mastering
// limiter extensions are compiled into this binary.
const LimiterStudioEnabled = true

// LimiterMode selects the mastering limiter response and ceiling character.
type LimiterMode uint8

const (
	LimiterLegacy LimiterMode = iota
	LimiterTransparent
	LimiterPunch
	LimiterAnalog
	LimiterModeCount
)

// LimiterModeNames maps each LimiterMode value to its canonical score name.
var LimiterModeNames = [LimiterModeCount]string{"legacy", "transparent", "punch", "analog"}

// ParseLimiterMode parses a limiter mode name.
func ParseLimiterMode(name string) (LimiterMode, bool) {
	for i, candidate := range LimiterModeNames {
		if candidate == name {
			return LimiterMode(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the limiter mode.
func (m LimiterMode) String() string {
	if m < LimiterModeCount {
		return LimiterModeNames[m]
	}
	return "unknown"
}

// LimiterStudioParams configures the native-only studio mastering limiter
// extensions: dual-stage adaptive release (Transparent), pre-ceiling soft-clip
// crest shaving and snappy transient preservation (Punch), warm transformer
// 2nd-harmonic ceiling glue (Analog), continuous pre-ceiling Clip (0..1), and
// stereo detector Link (0..1, default 1). DefaultLimiterStudioParams selects
// the exact legacy brickwall limiter path.
type LimiterStudioParams struct {
	Mode LimiterMode `json:",omitempty"`
	Clip float64     `json:",omitempty"` // 0..1; smooth pre-ceiling soft-clip crest shaving
	Link float64     `json:",omitempty"` // 0..1 (default 1); stereo detector linking
}

// DefaultLimiterStudioParams returns the neutral defaults matching legacy
// limiter behavior.
func DefaultLimiterStudioParams() LimiterStudioParams {
	return LimiterStudioParams{
		Mode: LimiterLegacy,
		Clip: 0,
		Link: 1,
	}
}

// IsLegacy reports whether p selects the exact legacy brickwall limiter path.
func (p LimiterStudioParams) IsLegacy() bool {
	return p == DefaultLimiterStudioParams()
}

// Validate checks bounds and finiteness for all studio limiter controls.
func (p LimiterStudioParams) Validate() error {
	if p.Mode >= LimiterModeCount ||
		!finite(p.Clip) || p.Clip < 0 || p.Clip > 1 ||
		!finite(p.Link) || p.Link < 0 || p.Link > 1 {
		return ErrParams
	}
	return nil
}

const (
	limiterStudioSmoothSec    = 0.012
	limiterAnalogSatDrive     = 0.85
	limiterAnalogSatBias      = 0.52
	limiterAnalogButterQ      = 0.7071067811865476
	limiterAnalogClampCeiling = 3.0
)

// limiterEnv holds an independent lookahead attack envelope for the right
// channel when stereo detector linking is below unity (left reuses Limiter's
// own queues).
type limiterEnv struct {
	mQueue        []peakEntry
	mHead, mCount int
	xQueue        []peakEntry
	xHead, xCount int
	yQueue        []peakEntry
	yHead, yCount int
	avg           []float64
	avgPos        int
	avgSum        float64
	avgComp       float64
	avgSince      int
	avgSeq        int64
}

func (e *limiterEnv) init(mSize, aSize, lookahead int) {
	e.mQueue = make([]peakEntry, mSize)
	e.xQueue = make([]peakEntry, aSize)
	e.yQueue = make([]peakEntry, aSize)
	e.avg = make([]float64, lookahead)
	e.reset(lookahead)
}

func (e *limiterEnv) reset(lookahead int) {
	clear(e.mQueue)
	clear(e.xQueue)
	clear(e.yQueue)
	for i := range e.avg {
		e.avg[i] = 1
	}
	e.xHead, e.xCount = 0, 0
	e.yHead, e.yCount = 0, 0
	for i := 0; i < lookahead; i++ {
		entry := peakEntry{frame: int64(i - lookahead), value: 1}
		pushMax(e.xQueue, &e.xHead, &e.xCount, entry)
		pushMin(e.yQueue, &e.yHead, &e.yCount, entry)
	}
	e.mHead, e.mCount, e.avgPos, e.avgSince = 0, 0, 0, 0
	e.avgSum, e.avgComp, e.avgSeq = float64(lookahead), 0, 0
}

func (e *limiterEnv) copyFromLimiter(l *Limiter) {
	copy(e.mQueue, l.mQueue)
	e.mHead, e.mCount = l.mHead, l.mCount
	copy(e.xQueue, l.xQueue)
	e.xHead, e.xCount = l.xHead, l.xCount
	copy(e.yQueue, l.yQueue)
	e.yHead, e.yCount = l.yHead, l.yCount
	copy(e.avg, l.avg)
	e.avgPos = l.avgPos
	e.avgSum = l.avgSum
	e.avgComp = l.avgComp
	e.avgSince = l.avgSince
	e.avgSeq = l.avgSeq
}

func (e *limiterEnv) mergeIntoLimiter(l *Limiter) {
	w := l.lookahead
	for i := range l.avg {
		if e.avg[i] < l.avg[i] {
			l.avg[i] = e.avg[i]
		}
	}
	sum, comp := 0.0, 0.0
	l.xHead, l.xCount = 0, 0
	l.yHead, l.yCount = 0, 0
	for k := 0; k < w; k++ {
		idx := l.avgPos + k
		if idx >= w {
			idx -= w
		}
		v := l.avg[idx]
		sum, comp = compensatedAdd(sum, comp, v)
		entry := peakEntry{frame: l.avgSeq - int64(w-k), value: v}
		pushMax(l.xQueue, &l.xHead, &l.xCount, entry)
		pushMin(l.yQueue, &l.yHead, &l.yCount, entry)
	}
	l.avgSum, l.avgComp = sum, comp
	minM := 1.0
	hasM := false
	if l.mCount > 0 {
		minM = l.mQueue[l.mHead].value
		hasM = true
	}
	if e.mCount > 0 && (!hasM || e.mQueue[e.mHead].value < minM) {
		minM = e.mQueue[e.mHead].value
		hasM = true
	}
	if hasM {
		l.mHead, l.mCount = 0, 1
		l.mQueue[0] = peakEntry{frame: l.frames - limiterHalf, value: minM}
	}
}

func (e *limiterEnv) target(required float64, centre, out int64, lookahead int) float64 {
	pushMin(e.mQueue, &e.mHead, &e.mCount, peakEntry{frame: centre, value: required})
	expireMin(e.mQueue, &e.mHead, &e.mCount, out-limiterHalf)
	m := e.mQueue[e.mHead].value
	expireMin(e.xQueue, &e.xHead, &e.xCount, e.avgSeq-int64(lookahead))
	expireMin(e.yQueue, &e.yHead, &e.yCount, e.avgSeq-int64(lookahead))
	target := (e.avgSum + e.avgComp) / float64(lookahead)
	if e.xCount > 0 {
		if max := e.xQueue[e.xHead].value; target > max {
			target = max
		}
	}
	if e.yCount > 0 {
		if min := e.yQueue[e.yHead].value; target < min {
			target = min
		}
	}
	if target > 1 {
		target = 1
	}
	if target < 0 {
		target = 0
	}
	e.avgSum, e.avgComp = compensatedAdd(e.avgSum, e.avgComp, m)
	e.avgSum, e.avgComp = compensatedAdd(e.avgSum, e.avgComp, -e.avg[e.avgPos])
	e.avg[e.avgPos] = m
	pushMax(e.xQueue, &e.xHead, &e.xCount, peakEntry{frame: e.avgSeq, value: m})
	pushMin(e.yQueue, &e.yHead, &e.yCount, peakEntry{frame: e.avgSeq, value: m})
	e.avgSeq++
	e.avgPos++
	if e.avgPos == len(e.avg) {
		e.avgPos = 0
	}
	e.avgSince++
	if e.avgSince == lookahead {
		e.avgSince = 0
		sum, comp := 0.0, 0.0
		for _, v := range e.avg {
			sum, comp = compensatedAdd(sum, comp, v)
		}
		e.avgSum, e.avgComp = sum, comp
	}
	return target
}

// limiterBiquad is a deterministic stereo DF2T biquad used to band-limit the
// analog transformer 2nd-harmonic glue side-path so upper-register highs never
// alias at 44.1, 48, or 96 kHz.
type limiterBiquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             [2]float64
}

func designLimiterButterworthLP(rate, freqHz float64) limiterBiquad {
	w := 2 * math.Pi * freqHz / rate
	s, c := detmath.Sincos(w)
	alpha := s / (2 * limiterAnalogButterQ)
	a0 := 1 + alpha
	half := (1 - c) * 0.5
	return limiterBiquad{
		b0: half / a0,
		b1: (1 - c) / a0,
		b2: half / a0,
		a1: (-2 * c) / a0,
		a2: (1 - alpha) / a0,
	}
}

func (f *limiterBiquad) process(x float64, ch int) float64 {
	y := float64(f.b0*x) + f.z1[ch]
	f.z1[ch] = float64(f.b1*x) - float64(f.a1*y) + f.z2[ch]
	f.z2[ch] = float64(f.b2*x) - float64(f.a2*y)
	return y
}

func (f *limiterBiquad) reset() {
	f.z1 = [2]float64{}
	f.z2 = [2]float64{}
}

func (f *limiterBiquad) flush() {
	f.z1[0] = subnormal.Flush64(f.z1[0])
	f.z1[1] = subnormal.Flush64(f.z1[1])
	f.z2[0] = subnormal.Flush64(f.z2[0])
	f.z2[1] = subnormal.Flush64(f.z2[1])
}

func (f *limiterBiquad) silent() bool {
	return f.z1 == [2]float64{} && f.z2 == [2]float64{}
}

type limiterStudio struct {
	active     bool
	params     LimiterStudioParams
	sampleRate float64
	releaseMs  float64
	invCeiling float64
	smooth     float64
	frames     uint32

	// Independent right-channel lookahead envelope for stereo unlinking.
	envR limiterEnv

	// 64-tap Hann-windowed 8-phase sinc detector for studio mode: exact same
	// 64-tap support [c-limiterHalf, c+limiterHalf] and zero extra latency,
	// with a tighter near-Nyquist transition band so soft-clipped highs never
	// overshoot the requested true-peak ceiling.
	hannCoeff [limiterTaps][limiterPhases - 1]float64

	// Dual-stage adaptive release envelopes per channel:
	// fastGain obeys fastGain <= target unconditionally; slowGain integrates
	// sustained load so short transients recover fast while sustained passages
	// release smoothly. Applied gain = min(fastGain, slowGain) <= target.
	fastGain [2]float64
	slowGain [2]float64
	gain     [2]float64

	// Smoothed studio controls (~12 ms one-pole) for click-free automation.
	clipAmt, targetClipAmt     float64
	kneeRatio, targetKneeRatio float64
	capRatio, targetCapRatio   float64
	link, targetLink           float64
	warmK, targetWarmK         float64
	fastRel, targetFastRel     float64
	slowRel, targetSlowRel     float64
	slowAtk, targetSlowAtk     float64

	// Alias-clean analog transformer 2nd-harmonic glue & 15 Hz DC blocker.
	warmT0      float64
	warmInvNorm float64
	satLP       limiterBiquad
	dcCoeff     float64
	dcIn        [2]float64
	dcOut       [2]float64
	prevIn      [2]float64
}

func (l *Limiter) initStudio(sampleRate int, p LimiterParams) {
	sr := float64(sampleRate)
	s := &l.studio
	s.params = DefaultLimiterStudioParams()
	s.sampleRate = sr
	s.releaseMs = p.ReleaseMs
	s.invCeiling = 1.0 / l.ceiling
	s.smooth = 1 - detmath.Exp(-1/(limiterStudioSmoothSec*sr))
	s.envR.init(len(l.mQueue), len(l.xQueue), l.lookahead)
	s.fastGain = [2]float64{1, 1}
	s.slowGain = [2]float64{1, 1}
	s.gain = [2]float64{1, 1}

	s.kneeRatio, s.targetKneeRatio = 0.72, 0.72
	s.capRatio, s.targetCapRatio = 1.02, 1.02
	s.link, s.targetLink = 1, 1
	s.fastRel, s.targetFastRel = l.release, l.release
	s.slowRel, s.targetSlowRel = l.release, l.release
	s.slowAtk, s.targetSlowAtk = 1, 1

	for phase := 0; phase < limiterPhases-1; phase++ {
		fraction := float64(float64(phase+1) / limiterPhases)
		sum := 0.0
		for tap := 0; tap < limiterTaps; tap++ {
			x := float64(tap-(limiterHalf-1)) - fraction
			sinc := 1.0
			if x != 0 {
				sinc = detmath.Sin(float64(math.Pi*x)) / (math.Pi * x)
			}
			position := float64(tap) / (limiterTaps - 1)
			window := 0.5 - float64(0.5*detmath.Cos(float64(2*math.Pi*position)))
			h := float64(sinc * window)
			s.hannCoeff[tap][phase] = h
			sum += h
		}
		for tap := 0; tap < limiterTaps; tap++ {
			s.hannCoeff[tap][phase] /= sum
		}
	}

	t0 := fastmath.Tanh(limiterAnalogSatBias)
	s.warmT0 = t0
	s.warmInvNorm = 1.0 / float64(limiterAnalogSatDrive*(1.0-float64(t0*t0)))
	satLPFreq := math.Min(12000.0, float64(sr*0.15625))
	s.satLP = designLimiterButterworthLP(sr, satLPFreq)
	s.dcCoeff = detmath.Exp(-2 * math.Pi * 15.0 / sr)
}

func (l *Limiter) studioActive() bool {
	return l.studio.active
}

// Studio returns the active studio mastering limiter settings.
func (l *Limiter) Studio() LimiterStudioParams {
	return l.studio.params
}

// SetStudio configures native-only studio mastering limiter extensions.
// Passing DefaultLimiterStudioParams() (where IsLegacy() is true) disables the
// studio path and restores exact legacy brickwall bit-identity.
func (l *Limiter) SetStudio(p LimiterStudioParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	s := &l.studio
	if p.IsLegacy() {
		wasActive := s.active
		s.active = false
		s.params = DefaultLimiterStudioParams()
		if wasActive {
			if l.frames > 0 {
				l.gain = math.Min(s.gain[0], s.gain[1])
				s.envR.mergeIntoLimiter(l)
			}
			l.clearStudioState()
		}
		return nil
	}

	wasActive := s.active
	s.active = true
	s.params = p

	if !wasActive {
		if l.frames == 0 {
			s.envR.reset(l.lookahead)
			s.fastGain = [2]float64{1, 1}
			s.slowGain = [2]float64{1, 1}
			s.gain = [2]float64{1, 1}
			s.satLP.reset()
			s.dcIn = [2]float64{}
			s.dcOut = [2]float64{}
			s.prevIn = [2]float64{}
			s.frames = 0
			l.syncStudioParams(true)
		} else {
			// Live activation while legacy audio is playing: inherit live
			// lookahead envelopes and gain, and glide studio controls smoothly.
			s.envR.copyFromLimiter(l)
			s.fastGain = [2]float64{l.gain, l.gain}
			s.slowGain = [2]float64{l.gain, l.gain}
			s.gain = [2]float64{l.gain, l.gain}
			s.satLP.reset()
			s.dcIn = [2]float64{}
			s.dcOut = [2]float64{}
			s.prevIn = [2]float64{}
			s.clipAmt = 0
			s.link = 1
			s.warmK = 0
			s.fastRel = l.release
			s.slowRel = l.release
			s.slowAtk = 1
			l.syncStudioParams(false)
			// Snap knee/cap while clipAmt starts at 0 so fade-in uses the target knee.
			s.kneeRatio = s.targetKneeRatio
			s.capRatio = s.targetCapRatio
		}
		return nil
	}

	immediate := l.frames == 0
	l.syncStudioParams(immediate)
	return nil
}

func (l *Limiter) syncStudioParams(immediate bool) {
	s := &l.studio
	if !s.active {
		return
	}
	p := s.params
	sr := s.sampleRate
	relMs := s.releaseMs

	var effClip, kneeRatio, capRatio, warmK float64
	var fastRel, slowRel, slowAtk float64

	switch p.Mode {
	case LimiterTransparent:
		effClip = p.Clip
		kneeRatio = 0.74
		capRatio = 1.02
		warmK = 0
		fastMs := math.Max(8.0, math.Min(45.0, float64(relMs*0.24)))
		slowMs := math.Max(140.0, math.Min(1500.0, float64(relMs*2.4)))
		fastRel = 1 - detmath.Exp(-1/(float64(fastMs*0.001)*sr))
		slowRel = 1 - detmath.Exp(-1/(float64(slowMs*0.001)*sr))
		slowAtk = 1 - detmath.Exp(-1/(0.045*sr))

	case LimiterPunch:
		effClip = 0.50 + float64(0.50*p.Clip)
		kneeRatio = 0.68
		capRatio = 1.00
		warmK = 0
		fastMs := math.Max(6.0, math.Min(30.0, float64(relMs*0.16)))
		slowMs := math.Max(85.0, math.Min(800.0, float64(relMs*1.35)))
		fastRel = 1 - detmath.Exp(-1/(float64(fastMs*0.001)*sr))
		slowRel = 1 - detmath.Exp(-1/(float64(slowMs*0.001)*sr))
		slowAtk = 1 - detmath.Exp(-1/(0.065*sr))

	case LimiterAnalog:
		effClip = 0.38 + float64(0.62*p.Clip)
		kneeRatio = 0.56
		capRatio = 1.04
		warmK = 0.45 + float64(0.25*p.Clip)
		fastMs := math.Max(12.0, math.Min(55.0, float64(relMs*0.32)))
		slowMs := math.Max(160.0, math.Min(1400.0, float64(relMs*2.1)))
		fastRel = 1 - detmath.Exp(-1/(float64(fastMs*0.001)*sr))
		slowRel = 1 - detmath.Exp(-1/(float64(slowMs*0.001)*sr))
		slowAtk = 1 - detmath.Exp(-1/(0.038*sr))

	default: // LimiterLegacy with Clip > 0 or Link < 1
		effClip = p.Clip
		kneeRatio = 0.72
		capRatio = 1.02
		warmK = 0
		fastRel = l.release
		slowRel = l.release
		slowAtk = 1.0
	}

	s.targetClipAmt = effClip
	s.targetKneeRatio = kneeRatio
	s.targetCapRatio = capRatio
	s.targetLink = p.Link
	s.targetWarmK = warmK
	s.targetFastRel = fastRel
	s.targetSlowRel = slowRel
	s.targetSlowAtk = slowAtk

	if immediate {
		s.clipAmt = s.targetClipAmt
		s.kneeRatio = s.targetKneeRatio
		s.capRatio = s.targetCapRatio
		s.link = s.targetLink
		s.warmK = s.targetWarmK
		s.fastRel = s.targetFastRel
		s.slowRel = s.targetSlowRel
		s.slowAtk = s.targetSlowAtk
	}
}

func (l *Limiter) clearStudioState() {
	s := &l.studio
	s.envR.reset(l.lookahead)
	s.fastGain = [2]float64{1, 1}
	s.slowGain = [2]float64{1, 1}
	s.gain = [2]float64{1, 1}
	s.satLP.reset()
	s.dcIn = [2]float64{}
	s.dcOut = [2]float64{}
	s.prevIn = [2]float64{}
	s.clipAmt, s.targetClipAmt = 0, 0
	s.kneeRatio, s.targetKneeRatio = 0.72, 0.72
	s.capRatio, s.targetCapRatio = 1.02, 1.02
	s.link, s.targetLink = 1, 1
	s.warmK, s.targetWarmK = 0, 0
	s.fastRel, s.targetFastRel = l.release, l.release
	s.slowRel, s.targetSlowRel = l.release, l.release
	s.slowAtk, s.targetSlowAtk = 1, 1
	s.frames = 0
}

func (l *Limiter) resetStudio() {
	s := &l.studio
	s.envR.reset(l.lookahead)
	s.fastGain = [2]float64{1, 1}
	s.slowGain = [2]float64{1, 1}
	s.gain = [2]float64{1, 1}
	s.satLP.reset()
	s.dcIn = [2]float64{}
	s.dcOut = [2]float64{}
	s.prevIn = [2]float64{}
	s.frames = 0
	if s.active {
		l.syncStudioParams(true)
	} else {
		l.clearStudioState()
	}
}

func (l *Limiter) flushStudioSubnormals() {
	s := &l.studio
	s.satLP.flush()
	s.dcIn[0] = subnormal.Flush64(s.dcIn[0])
	s.dcIn[1] = subnormal.Flush64(s.dcIn[1])
	s.dcOut[0] = subnormal.Flush64(s.dcOut[0])
	s.dcOut[1] = subnormal.Flush64(s.dcOut[1])
	s.prevIn[0] = subnormal.Flush64(s.prevIn[0])
	s.prevIn[1] = subnormal.Flush64(s.prevIn[1])
	s.clipAmt = subnormal.Flush64(s.clipAmt)
	s.kneeRatio = subnormal.Flush64(s.kneeRatio)
	s.capRatio = subnormal.Flush64(s.capRatio)
	s.link = subnormal.Flush64(s.link)
	s.warmK = subnormal.Flush64(s.warmK)
	s.fastRel = subnormal.Flush64(s.fastRel)
	s.slowRel = subnormal.Flush64(s.slowRel)
	s.slowAtk = subnormal.Flush64(s.slowAtk)
	s.fastGain[0] = subnormal.Flush64(s.fastGain[0])
	s.fastGain[1] = subnormal.Flush64(s.fastGain[1])
	s.slowGain[0] = subnormal.Flush64(s.slowGain[0])
	s.slowGain[1] = subnormal.Flush64(s.slowGain[1])
	s.gain[0] = subnormal.Flush64(s.gain[0])
	s.gain[1] = subnormal.Flush64(s.gain[1])
}

// detectorStereo runs the exact same 64-tap 8-phase Blackman-windowed sinc FIR
// as Limiter.detector while returning independent left and right true peaks.
func (l *Limiter) detectorStereo(left, right float64) (float64, float64) {
	index := int(l.frames & (limiterTaps - 1))
	for channel, value := range [2]float64{left, right} {
		if l.ring[channel][index] != 0 {
			l.nonzero--
		}
		if value != 0 {
			l.nonzero++
		}
	}
	l.ring[0][index], l.ring[1][index] = left, right
	l.ring[0][index+limiterTaps], l.ring[1][index+limiterTaps] = left, right
	if l.nonzero == 0 {
		return 0, 0
	}
	center := int((l.frames - limiterHalf) & (limiterTaps - 1))
	peakL := math.Abs(l.ring[0][center])
	peakR := math.Abs(l.ring[1][center])
	start := (index + 1) & (limiterTaps - 1)
	var a0, a1, a2, a3, a4, a5, a6 float64
	var b0, b1, b2, b3, b4, b5, b6 float64
	for tap := 0; tap < limiterTaps; tap++ {
		a, b := l.ring[0][start+tap], l.ring[1][start+tap]
		h := &l.studio.hannCoeff[tap]
		a0 += float64(h[0] * a)
		a1 += float64(h[1] * a)
		a2 += float64(h[2] * a)
		a3 += float64(h[3] * a)
		a4 += float64(h[4] * a)
		a5 += float64(h[5] * a)
		a6 += float64(h[6] * a)
		b0 += float64(h[0] * b)
		b1 += float64(h[1] * b)
		b2 += float64(h[2] * b)
		b3 += float64(h[3] * b)
		b4 += float64(h[4] * b)
		b5 += float64(h[5] * b)
		b6 += float64(h[6] * b)
	}
	for _, value := range [7]float64{a0, a1, a2, a3, a4, a5, a6} {
		peakL = math.Max(peakL, math.Abs(value))
	}
	for _, value := range [7]float64{b0, b1, b2, b3, b4, b5, b6} {
		peakR = math.Max(peakR, math.Abs(value))
	}
	return peakL, peakR
}

func softClipPreCeiling(x, prev, knee, capVal, clipAmt float64) float64 {
	ax := math.Abs(x)
	if ax <= knee {
		return x
	}
	// Local sample coherence coh = |x + prev| / (|x| + |prev|) in [0, 1].
	// Equals 1.0 whenever consecutive samples share sign (all audible drum and
	// mix peaks) and smoothly approaches 0 for alternating ultrasonic
	// near-Nyquist waves so the brickwall catches them without Gibbs folding.
	denom := ax + math.Abs(prev)
	coh := 1.0
	if denom > 0 {
		coh = math.Abs(x+prev) / denom
	}
	effClip := float64(clipAmt * float64(coh*coh))
	span := capVal - knee
	clipped := math.Copysign(knee+float64(span*fastmath.Tanh((ax-knee)/span)), x)
	return x + float64(effClip*(clipped-x))
}

func (l *Limiter) processStudio(left, right float32) (float32, float32) {
	if l.fault || !finite(float64(left)) || !finite(float64(right)) {
		l.fault = true
		return 0, 0
	}
	s := &l.studio

	// Smooth live studio controls (~12 ms one-pole) for click-free automation.
	if s.clipAmt != s.targetClipAmt {
		s.clipAmt += float64((s.targetClipAmt - s.clipAmt) * s.smooth)
	}
	if s.kneeRatio != s.targetKneeRatio {
		s.kneeRatio += float64((s.targetKneeRatio - s.kneeRatio) * s.smooth)
	}
	if s.capRatio != s.targetCapRatio {
		s.capRatio += float64((s.targetCapRatio - s.capRatio) * s.smooth)
	}
	if s.link != s.targetLink {
		s.link += float64((s.targetLink - s.link) * s.smooth)
	}
	if s.warmK != s.targetWarmK {
		s.warmK += float64((s.targetWarmK - s.warmK) * s.smooth)
	}
	if s.fastRel != s.targetFastRel {
		s.fastRel += float64((s.targetFastRel - s.fastRel) * s.smooth)
	}
	if s.slowRel != s.targetSlowRel {
		s.slowRel += float64((s.targetSlowRel - s.slowRel) * s.smooth)
	}
	if s.slowAtk != s.targetSlowAtk {
		s.slowAtk += float64((s.targetSlowAtk - s.slowAtk) * s.smooth)
	}

	sL, sR := float64(left), float64(right)

	// Stage 1a: Pre-ceiling smooth soft-clip crest shaving ahead of the
	// true-peak detector and brickwall (zero latency, zero silence tail, and
	// coherence-gated against ultrasonic near-Nyquist Gibbs folding).
	rawL, rawR := sL, sR
	if s.clipAmt > 0 {
		knee := float64(l.ceiling * s.kneeRatio)
		capVal := float64(l.ceiling * s.capRatio)
		sL = softClipPreCeiling(rawL, s.prevIn[0], knee, capVal, s.clipAmt)
		sR = softClipPreCeiling(rawR, s.prevIn[1], knee, capVal, s.clipAmt)
	}
	s.prevIn[0], s.prevIn[1] = rawL, rawR

	// Stage 1b: Band-limited, level-compensated, DC-blocked 2nd-harmonic
	// transformer glue (Analog mode, upstream of the brickwall detector).
	warmNeeded := s.warmK > 0 || s.targetWarmK > 0 || !s.satLP.silent() ||
		s.dcIn[0] != 0 || s.dcIn[1] != 0 || s.dcOut[0] != 0 || s.dcOut[1] != 0
	if warmNeeded {
		uL := s.satLP.process(sL, 0)
		uR := s.satLP.process(sR, 1)
		var resL, resR float64
		if s.warmK > 0 {
			unL := float64(uL * s.invCeiling)
			if unL > limiterAnalogClampCeiling {
				unL = limiterAnalogClampCeiling
			} else if unL < -limiterAnalogClampCeiling {
				unL = -limiterAnalogClampCeiling
			}
			unR := float64(uR * s.invCeiling)
			if unR > limiterAnalogClampCeiling {
				unR = limiterAnalogClampCeiling
			} else if unR < -limiterAnalogClampCeiling {
				unR = -limiterAnalogClampCeiling
			}
			satL := float64((fastmath.Tanh(float64(unL*limiterAnalogSatDrive)+limiterAnalogSatBias) - s.warmT0) * s.warmInvNorm)
			satR := float64((fastmath.Tanh(float64(unR*limiterAnalogSatDrive)+limiterAnalogSatBias) - s.warmT0) * s.warmInvNorm)
			resL = float64(float64((satL-unL)*l.ceiling) * s.warmK)
			resR = float64(float64((satR-unR)*l.ceiling) * s.warmK)
		}
		dcL := resL - s.dcIn[0] + float64(s.dcCoeff*s.dcOut[0])
		s.dcIn[0], s.dcOut[0] = resL, dcL
		dcR := resR - s.dcIn[1] + float64(s.dcCoeff*s.dcOut[1])
		s.dcIn[1], s.dcOut[1] = resR, dcR
		sL += dcL
		sR += dcR
	}

	if !finite(sL) || !finite(sR) || math.Abs(sL) > math.MaxFloat32 || math.Abs(sR) > math.MaxFloat32 {
		l.fault = true
		return 0, 0
	}

	// Quantize & flush once before writing to audio delay AND detector ring,
	// ensuring the 8-phase true-peak detector sees the exact delayed samples.
	inL32 := subnormal.Flush(float32(sL))
	inR32 := subnormal.Flush(float32(sR))

	// Stage 2: 8-phase true-peak stereo detector + linked/unlinked lookahead
	// brickwall envelopes.
	centre := l.frames - limiterHalf
	out := l.frames - int64(l.delay)
	peakL, peakR := l.detectorStereo(float64(inL32), float64(inR32))

	reqL, reqR := 1.0, 1.0
	if peakL > l.ceiling {
		reqL = l.ceiling / peakL
	}
	if peakR > l.ceiling {
		reqR = l.ceiling / peakR
	}
	reqLinked := math.Min(reqL, reqR)

	var effReqL, effReqR float64
	if s.link >= 1 {
		effReqL, effReqR = reqLinked, reqLinked
	} else if s.link <= 0 {
		effReqL, effReqR = reqL, reqR
	} else {
		// Guaranteed effReq[ch] <= req[ch] for all link in [0, 1].
		effReqL = reqL - float64(s.link*(reqL-reqLinked))
		effReqR = reqR - float64(s.link*(reqR-reqLinked))
	}

	targetL := l.envelopeTarget(effReqL, centre, out)
	targetR := s.envR.target(effReqR, centre, out, l.lookahead)
	targets := [2]float64{targetL, targetR}

	// Stage 3: Dual-stage adaptive release per channel.
	// fastGain drops immediately whenever target < fastGain, so
	// gain = min(fastGain, slowGain) <= fastGain <= target unconditionally.
	for ch := range 2 {
		t := targets[ch]
		if t < s.fastGain[ch] {
			s.fastGain[ch] = t
		} else {
			s.fastGain[ch] += float64((t - s.fastGain[ch]) * s.fastRel)
		}
		if t < s.slowGain[ch] {
			s.slowGain[ch] += float64((t - s.slowGain[ch]) * s.slowAtk)
		} else {
			s.slowGain[ch] += float64((t - s.slowGain[ch]) * s.slowRel)
		}
		s.gain[ch] = math.Min(s.fastGain[ch], s.slowGain[ch])
	}
	l.gain = math.Min(s.gain[0], s.gain[1])

	l.audio[0][l.write], l.audio[1][l.write] = inL32, inR32
	read := l.write + 1
	if read == len(l.audio[0]) {
		read = 0
	}
	outL := subnormal.Flush(float32(float64(l.audio[0][read]) * s.gain[0]))
	outR := subnormal.Flush(float32(float64(l.audio[1][read]) * s.gain[1]))
	l.write = read
	l.frames++

	s.frames++
	if s.frames%subnormal.SweepFrames == 0 {
		l.flushStudioSubnormals()
	}
	return outL, outR
}
