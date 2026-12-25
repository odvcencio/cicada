package pro

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
)

const (
	limiterTaps   = 64
	limiterPhases = 8
	limiterHalf   = limiterTaps / 2
	// The detector has finite interpolation and finite phase spacing. Leave
	// 0.8 dB below the requested ceiling rather than claiming exact brickwall
	// reconstruction from an eight-phase estimate.
	limiterMarginDB = .8
	// A detected peak at centre c constrains the gain of every output frame
	// in [c-limiterHalf, c+limiterHalf]: those are the samples the detector
	// FIR and its reconstruction neighbours draw on. The gain envelope below
	// reaches the required attenuation by c-limiterHalf at the latest, so
	// the whole interpolation neighbourhood is already attenuated.
)

type LimiterParams struct {
	CeilingDBTP float64 // -12..0
	LookaheadMs float64 // 1..10; total latency adds 64 interpolation frames
	ReleaseMs   float64 // 20..1000
}

func DefaultLimiterParams() LimiterParams {
	return LimiterParams{CeilingDBTP: -1, LookaheadMs: 3, ReleaseMs: 100}
}

type peakEntry struct {
	frame int64
	value float64
}

// pushMin inserts entry into a monotonic sliding-window-minimum ring.
// queue lengths are powers of two, so ring indices mask instead of dividing.
func pushMin(queue []peakEntry, head, count *int, entry peakEntry) {
	mask := len(queue) - 1
	for *count > 0 {
		last := (*head + *count - 1) & mask
		if queue[last].value < entry.value {
			break
		}
		*count--
	}
	queue[(*head+*count)&mask] = entry
	*count++
}

func expireMin(queue []peakEntry, head, count *int, oldest int64) {
	mask := len(queue) - 1
	for *count > 0 && queue[*head].frame < oldest {
		*head = (*head + 1) & mask
		*count--
	}
}

// pushMax inserts entry into a monotonic sliding-window-maximum ring,
// dropping entries from the back that the new entry dominates.
func pushMax(queue []peakEntry, head, count *int, entry peakEntry) {
	mask := len(queue) - 1
	for *count > 0 {
		last := (*head + *count - 1) & mask
		if queue[last].value > entry.value {
			break
		}
		*count--
	}
	queue[(*head+*count)&mask] = entry
	*count++
}

// compensatedAdd adds x to a Neumaier-compensated running sum
// (sum, comp) using only additions and comparisons.
func compensatedAdd(sum, comp, x float64) (float64, float64) {
	t := sum + x
	if math.Abs(sum) >= math.Abs(x) {
		comp += (sum - t) + x
	} else {
		comp += (x - t) + sum
	}
	return t, comp
}

// Limiter is a linked stereo lookahead limiter with an eight-phase windowed
// sinc detector. It smooths gain instead of clipping samples. For each
// detector centre the required gain is ceiling/peak. The applied gain
// follows a fixed-length attack envelope (see envelopeTarget): an
// isolated requirement first attenuates exactly one lookahead of
// frames before it is fully applied, whatever its depth, and every
// gain is at or below every requirement within the detector's
// constrained window, however hot the input.
// The 0.8 dB safety margin covers the tested reconstruction fixtures; it is
// not an analytic guarantee for every possible out-of-band or adversarial
// input. Hosts should measure the delivered programme, including boundaries,
// after processing.
type Limiter struct {
	coeff         [limiterTaps][limiterPhases - 1]float64
	ring          [2][2 * limiterTaps]float64
	nonzero       int // ring entries (both channels, one copy) that are not zero
	audio         [2][]float32
	mQueue        []peakEntry // monotonic deque for the extended minima m[o]
	mHead, mCount int
	xQueue        []peakEntry // monotonic deque for the largest entry in avg
	xHead, xCount int
	yQueue        []peakEntry // monotonic deque for the smallest entry in avg
	yHead, yCount int
	avg           []float64 // ring of the last W minima, initially unity
	avgPos        int       // next slot to replace (the oldest minimum)
	avgSum        float64   // Neumaier-compensated running sum of avg:
	avgComp       float64   // the sum's value is avgSum+avgComp, rebuilt every W frames
	avgSince      int       // frames since the compensated sum was rebuilt
	avgSeq        int64     // sequence number of the next minimum entering avg (initial unity entries are -W..-1)
	write         int
	frames        int64
	delay         int
	ceiling       float64
	lookahead     int // W = L, the fixed attack length in frames
	release       float64
	gain          float64
	studio        limiterStudio
	fault         bool
	// GainReductionDB's value for the gain whose bits are reductionBits.
	reductionBits  uint64
	reduction      float64
	reductionValid bool
}

func NewLimiter(sampleRate int, p LimiterParams) (*Limiter, error) {
	if !validRate(sampleRate) {
		return nil, ErrSampleRate
	}
	if !finite(p.CeilingDBTP) || !finite(p.LookaheadMs) || !finite(p.ReleaseMs) ||
		p.CeilingDBTP < -12 || p.CeilingDBTP > 0 || p.LookaheadMs < 1 || p.LookaheadMs > 10 || p.ReleaseMs < 20 || p.ReleaseMs > 1000 {
		return nil, ErrParams
	}
	lookahead := int(math.Ceil(p.LookaheadMs * float64(sampleRate) / 1000))
	// m[o] spans lookahead+65 centres; pushing the newest centre before
	// expiring out-of-window entries needs 66 more than the lookahead,
	// rounded up to a power of two for mask indexing.
	mSize := 1
	for mSize < lookahead+66 {
		mSize <<= 1
	}
	// The ring-maximum and ring-minimum deques each hold at most W+1
	// entries between calls (the newest minimum is pushed after the
	// target is read and the oldest expires at the next call), so
	// both need the next power of two at or above W+1.
	aSize := 1
	for aSize < lookahead+1 {
		aSize <<= 1
	}
	l := &Limiter{
		delay:     lookahead + 2*limiterHalf,
		ceiling:   dbGain(p.CeilingDBTP - limiterMarginDB),
		lookahead: lookahead,
		release:   1 - detmath.Exp(-1/(p.ReleaseMs*.001*float64(sampleRate))),
		gain:      1,
		mQueue:    make([]peakEntry, mSize),
		xQueue:    make([]peakEntry, aSize),
		yQueue:    make([]peakEntry, aSize),
		avg:       make([]float64, lookahead),
		avgSum:    float64(lookahead),
	}
	for i := range l.avg {
		l.avg[i] = 1 // minima before the first output frame require no gain
	}
	l.seedAvgQueues()
	for channel := range l.audio {
		l.audio[channel] = make([]float32, l.delay+1)
	}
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
			window := .42 - float64(.5*detmath.Cos(float64(2*math.Pi*position))) + float64(.08*detmath.Cos(float64(4*math.Pi*position)))
			l.coeff[tap][phase] = float64(sinc * window)
			sum += float64(sinc * window)
		}
		for tap := 0; tap < limiterTaps; tap++ {
			l.coeff[tap][phase] /= sum
		}
	}
	if LimiterStudioEnabled {
		l.initStudio(sampleRate, p)
	}
	return l, nil
}

// seedAvgQueues fills the ring-maximum and ring-minimum deques with
// the initial unity entries of avg, sequenced -W..-1 so each expires
// exactly when the ring slot it represents is replaced.
func (l *Limiter) seedAvgQueues() {
	l.xHead, l.xCount = 0, 0
	l.yHead, l.yCount = 0, 0
	for i := 0; i < l.lookahead; i++ {
		entry := peakEntry{frame: int64(i - l.lookahead), value: 1}
		pushMax(l.xQueue, &l.xHead, &l.xCount, entry)
		pushMin(l.yQueue, &l.yHead, &l.yCount, entry)
	}
}

func (l *Limiter) detector(left, right float64) float64 {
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
	// Mirror the ring so every FIR window is contiguous. The seven phases
	// reuse each stereo input load rather than wrapping/indexing it seven times.
	l.ring[0][index+limiterTaps], l.ring[1][index+limiterTaps] = left, right
	if l.nonzero == 0 {
		// Every input in the window is a zero, so every FIR product is a zero,
		// every sum stays +0 and the peak below is exactly 0: skip the
		// filter, as silence after the music needs no peak search.
		return 0
	}
	center := int((l.frames - limiterHalf) & (limiterTaps - 1))
	peak := math.Max(math.Abs(l.ring[0][center]), math.Abs(l.ring[1][center]))
	start := (index + 1) & (limiterTaps - 1)
	var a0, a1, a2, a3, a4, a5, a6 float64
	var b0, b1, b2, b3, b4, b5, b6 float64
	for tap := 0; tap < limiterTaps; tap++ {
		a, b := l.ring[0][start+tap], l.ring[1][start+tap]
		h := &l.coeff[tap]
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
	for _, value := range [14]float64{a0, a1, a2, a3, a4, a5, a6, b0, b1, b2, b3, b4, b5, b6} {
		peak = math.Max(peak, math.Abs(value))
	}
	return peak
}

// envelopeTarget advances the fixed-length attack envelope by one
// detector centre and returns its target for output frame out. Let
// r[c] be the required gain at centre c (capped at unity; centres
// before the first detected frame count as unity) and W the lookahead
// in frames. The extended running minimum is
//
//	m[o] = min r[c] over c in [o-H, o+H+W]
//
// and the target is the mean a[o] of the W previous minima
// m[o-W]..m[o-1], excluding the newest. Every one of those minima
// covers the whole constrained window [o-H, o+H], so a[o] is at or
// below every requirement there (in exact arithmetic); the applied
// gain, which follows a falling target at once and only approaches a
// rising one, therefore also meets the deadline. An isolated
// requirement at centre c first attenuates output c-H-W+1 and is
// fully applied at c-H: exactly W steps whatever the depth (a
// constant-slope ramp would finish a shallow reduction in a fraction
// of that time). Consecutive means differ by (m[o]-m[o-W])/W, so no
// downward step exceeds 1/W. The running sum is kept with Neumaier
// compensation and rebuilt from the ring the same way every W
// frames, so its error stays bounded over arbitrarily long runs
// instead of accumulating; the target is also clamped to the
// largest entry in the averaging ring, which is at or below every
// requirement in the deadline window, so the bound holds exactly
// whatever the remaining rounding. It is likewise clamped from
// below to the smallest entry in the ring: the true average is
// never below that minimum, so the floor never raises the target
// above the true average, but it stops the target reaching exactly
// 0 (or far below the smallest ring entry) when the compensated
// sum of a deep requirement rounds away. The entering minimum m
// and the leaving entry are added to the compensated sum as two
// separate adds, so a deep m replacing a unity entry is not lost
// in a plain m-old difference before compensation can keep it.
func (l *Limiter) envelopeTarget(required float64, centre, out int64) float64 {
	pushMin(l.mQueue, &l.mHead, &l.mCount, peakEntry{frame: centre, value: required})
	expireMin(l.mQueue, &l.mHead, &l.mCount, out-limiterHalf)
	m := l.mQueue[l.mHead].value
	// Drop ring maxima whose slot has been replaced: the ring read
	// below holds sequence numbers avgSeq-W..avgSeq-1.
	expireMin(l.xQueue, &l.xHead, &l.xCount, l.avgSeq-int64(l.lookahead))
	expireMin(l.yQueue, &l.yHead, &l.yCount, l.avgSeq-int64(l.lookahead))
	target := (l.avgSum + l.avgComp) / float64(l.lookahead)
	if l.xCount > 0 {
		if max := l.xQueue[l.xHead].value; target > max {
			target = max
		}
	}
	if l.yCount > 0 {
		if min := l.yQueue[l.yHead].value; target < min {
			target = min
		}
	}
	if target > 1 {
		target = 1
	}
	if target < 0 {
		target = 0
	}
	l.avgSum, l.avgComp = compensatedAdd(l.avgSum, l.avgComp, m)
	l.avgSum, l.avgComp = compensatedAdd(l.avgSum, l.avgComp, -l.avg[l.avgPos])
	l.avg[l.avgPos] = m
	pushMax(l.xQueue, &l.xHead, &l.xCount, peakEntry{frame: l.avgSeq, value: m})
	pushMin(l.yQueue, &l.yHead, &l.yCount, peakEntry{frame: l.avgSeq, value: m})
	l.avgSeq++
	l.avgPos++
	if l.avgPos == len(l.avg) {
		l.avgPos = 0
	}
	l.avgSince++
	if l.avgSince == l.lookahead {
		l.avgSince = 0
		sum, comp := 0.0, 0.0
		for _, v := range l.avg {
			sum, comp = compensatedAdd(sum, comp, v)
		}
		l.avgSum, l.avgComp = sum, comp
	}
	return target
}

func (l *Limiter) Process(left, right float32) (float32, float32) {
	if LimiterStudioEnabled && l.studioActive() {
		return l.processStudio(left, right)
	}
	if l.fault || !finite(float64(left)) || !finite(float64(right)) {
		l.fault = true
		return 0, 0
	}
	// Detector centre for this frame, and the output frame this call's
	// gain applies to (delayed by the lookahead plus interpolation).
	// The newest centre available here is out+limiterHalf+lookahead,
	// exactly the far end of the extended minimum's window.
	centre := l.frames - limiterHalf
	out := l.frames - int64(l.delay)
	required := 1.0
	if peak := l.detector(float64(left), float64(right)); peak > l.ceiling {
		required = l.ceiling / peak
	}
	target := l.envelopeTarget(required, centre, out)
	if target < l.gain {
		l.gain = target
	} else {
		l.gain += float64((target - l.gain) * l.release)
	}
	l.audio[0][l.write], l.audio[1][l.write] = left, right
	read := l.write + 1
	if read == len(l.audio[0]) {
		read = 0
	}
	outL, outR := float32(float64(l.audio[0][read])*l.gain), float32(float64(l.audio[1][read])*l.gain)
	l.write = read
	l.frames++
	return outL, outR
}

func (l *Limiter) Reset() {
	l.ring = [2][2 * limiterTaps]float64{}
	l.nonzero = 0
	for channel := range l.audio {
		clear(l.audio[channel])
	}
	clear(l.mQueue)
	clear(l.xQueue)
	clear(l.yQueue)
	for i := range l.avg {
		l.avg[i] = 1
	}
	l.seedAvgQueues()
	l.mHead, l.mCount, l.avgPos, l.avgSince, l.write, l.frames = 0, 0, 0, 0, 0, 0
	l.avgSum, l.avgComp, l.avgSeq = float64(l.lookahead), 0, 0
	l.gain, l.fault = 1, false
	if LimiterStudioEnabled {
		l.resetStudio()
	}
}

func (l *Limiter) LatencyFrames() int { return l.delay }
func (l *Limiter) Fault() bool        { return l.fault }

// GainReductionDB reports the current gain reduction in dB. The chain reads it
// every frame and the gain holds still while the limiter is not reducing, so
// the value is kept for the last gain's exact bits (same input, same result).
// A gain of exactly 0 reports the reduction of the smallest nonzero
// float64 gain: a requirement from finite input is never 0, but the
// running average can round to 0 at extreme attenuation, and this
// fallback keeps the reported value finite even then: that is
// about 6466 dB, rather than +Inf from Log10(0), so the value stays finite and
// downstream JSON encoding of the export report cannot reject it.
func (l *Limiter) GainReductionDB() float64 {
	if bits := math.Float64bits(l.gain); !l.reductionValid || bits != l.reductionBits {
		reduction := -20 * detmath.Log10(l.gain)
		if l.gain == 0 {
			reduction = -20 * detmath.Log10(math.SmallestNonzeroFloat64)
		}
		l.reductionBits, l.reduction, l.reductionValid = bits, reduction, true
	}
	return l.reduction
}
