//go:build !tinygo

package fx

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
	"m31labs.dev/cicada/kernel/modulate"
)

// DelayStudioEnabled reports whether the native-only studio delay modes are
// compiled into this binary.
const DelayStudioEnabled = true

// DelayMode selects the character DSP topology of the studio delay.
type DelayMode uint8

const (
	DelayLegacy DelayMode = iota
	DelayTape
	DelayBBD
	DelayDuck
	DelayShimmer
	DelayModeCount
)

// DelayModeNames maps each DelayMode value to its canonical score name.
var DelayModeNames = [DelayModeCount]string{"legacy", "tape", "bbd", "duck", "shimmer"}

// ParseDelayMode parses a studio delay mode name.
func ParseDelayMode(name string) (DelayMode, bool) {
	for i, candidate := range DelayModeNames {
		if candidate == name {
			return DelayMode(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the studio delay mode.
func (m DelayMode) String() string {
	if m < DelayModeCount {
		return DelayModeNames[m]
	}
	return "unknown"
}

// DelayStudioParams configures the native-only studio delay extensions:
// magnetic tape, bucket-brigade analog (BBD), dynamic dry-triggered ducking,
// and dual-grain +12 st shimmer echoes, with stereo modulation, feedback
// saturation, and stereo spread. DefaultDelayStudioParams selects the exact
// legacy engine behavior.
type DelayStudioParams struct {
	Mode  DelayMode `json:",omitempty"`
	Mod   float64   `json:",omitempty"` // 0..1, stereo wow/flutter/chorus modulation
	Duck  float64   `json:",omitempty"` // 0..1, dry-triggered dynamic ducking of wet echoes
	Drive float64   `json:",omitempty"` // 0..1, warm analog feedback saturation
	Width float64   `json:",omitempty"` // 0..1 (default 0.7), stereo offset / ping-pong spread
}

// DefaultDelayStudioParams returns the neutral defaults matching legacy delay
// behavior.
func DefaultDelayStudioParams() DelayStudioParams {
	return DelayStudioParams{
		Mode:  DelayLegacy,
		Mod:   0,
		Duck:  0,
		Drive: 0,
		Width: 0.7,
	}
}

// IsLegacy reports whether p selects the exact legacy delay path.
func (p DelayStudioParams) IsLegacy() bool {
	return p == DefaultDelayStudioParams()
}

// Validate checks bounds and finiteness for all studio delay controls.
func (p DelayStudioParams) Validate() error {
	if p.Mode >= DelayModeCount {
		return validationError("delay mode is invalid")
	}
	if !finite(p.Mod) || p.Mod < 0 || p.Mod > 1 ||
		!finite(p.Duck) || p.Duck < 0 || p.Duck > 1 ||
		!finite(p.Drive) || p.Drive < 0 || p.Drive > 1 ||
		!finite(p.Width) || p.Width < 0 || p.Width > 1 {
		return validationError("delay studio parameter is invalid or out of range")
	}
	return nil
}

const (
	delayButterworthQ  = 0.7071067811865476
	delayShimHannSize  = 1024
	delayShimGrainSec  = 0.068
	delayBlendRest     = 1e-9
	delayDuckModeFloor = 0.55
)

var (
	delayWowHz     = [2]float64{0.41, 1.13}
	delayFlutterHz = [2]float64{6.7, 10.9}
)

// delayBiquad is a deterministic stereo Direct Form II Transposed biquad with
// explicit float64 product rounding to prevent FMA contraction.
type delayBiquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             [2]float64
}

func designDelayButterworthLP(rate, hz float64) delayBiquad {
	w := 2 * math.Pi * hz / rate
	s, c := detmath.Sincos(w)
	alpha := s / (2 * delayButterworthQ)
	a0 := 1 + alpha
	return delayBiquad{
		b0: ((1 - c) * 0.5) / a0,
		b1: (1 - c) / a0,
		b2: ((1 - c) * 0.5) / a0,
		a1: (-2 * c) / a0,
		a2: (1 - alpha) / a0,
	}
}

// designDelayHeadBumpBPF builds a constant-0-dB-peak 2nd-order bandpass filter
// at 90 Hz (Q = 1.15) used additively on the tape wet output so DC and highs
// stay strictly unity gain while 90 Hz gets warm magnetic head-bump body.
func designDelayHeadBumpBPF(rate float64) delayBiquad {
	const (
		freqHz = 90.0
		q      = 1.15
	)
	w := 2 * math.Pi * freqHz / rate
	s, c := detmath.Sincos(w)
	alpha := s / (2 * q)
	a0 := 1 + alpha
	return delayBiquad{
		b0: alpha / a0,
		b1: 0,
		b2: -alpha / a0,
		a1: (-2 * c) / a0,
		a2: (1 - alpha) / a0,
	}
}

func (f *delayBiquad) process(x float64, ch int) float64 {
	y := float64(f.b0*x) + f.z1[ch]
	f.z1[ch] = float64(f.b1*x) - float64(f.a1*y) + f.z2[ch]
	f.z2[ch] = float64(f.b2*x) - float64(f.a2*y)
	return y
}

func (f *delayBiquad) reset() {
	f.z1 = [2]float64{}
	f.z2 = [2]float64{}
}

func (f *delayBiquad) flush() {
	f.z1[0] = subnormal.Flush64(f.z1[0])
	f.z1[1] = subnormal.Flush64(f.z1[1])
	f.z2[0] = subnormal.Flush64(f.z2[0])
	f.z2[1] = subnormal.Flush64(f.z2[1])
}

func (f *delayBiquad) silent() bool {
	return f.z1 == [2]float64{} && f.z2 == [2]float64{}
}

// delaySat applies level-compensated, strictly passive soft analog saturation:
// delaySat(0, drv, bias) == 0 and 0 < d/du delaySat <= 1 everywhere, so adding
// saturation inside a delay feedback loop can never cause runaway oscillation.
func delaySat(u, drv, bias float64) float64 {
	if bias == 0 {
		return fastmath.Tanh(float64(u*drv)) / drv
	}
	t0 := fastmath.Tanh(float64(bias * drv))
	return (fastmath.Tanh(float64((u+bias)*drv)) - t0) / drv
}

type delayStudio struct {
	active bool
	params DelayStudioParams

	// Smoothed user & mode-derived controls.
	width, targetWidth             float64
	duck, targetDuck               float64
	effDrive, targetEffDrive       float64
	effBias, targetEffBias         float64
	modDepth, targetModDepth       float64 // peak wow/chorus excursion in frames
	flutDepth, targetFlutDepth     float64 // peak flutter excursion in frames
	bumpGain, targetBumpGain       float64 // 90 Hz tape head-bump additive gain
	tapeDampMix, targetTapeDampMix float64 // extra tape HF head-gap rolloff blend
	bbdMix, targetBBDMix           float64 // 2-pole ~3.8 kHz BBD anti-image LPF blend
	shimMix, targetShimMix         float64 // +12 st shimmer feedback/sheen blend

	// Dual-rate wow + flutter oscillators (Q32 phases).
	wowPhase     [2]uint32
	wowStep      [2]uint32
	flutterPhase [2]uint32
	flutterStep  [2]uint32

	// Dynamic dry-triggered ducking envelope (8 ms attack, 180 ms release).
	duckAtk float64
	duckRel float64
	duckEnv float64

	// Analog character filters.
	bumpBPF       delayBiquad // 90 Hz tape head-bump
	bbdLP         delayBiquad // 2-pole ~3.8 kHz Butterworth anti-image LPF
	targetBBDLP   delayBiquad
	tapeHeadCoeff float64 // gentle progressive tape head-gap HF rolloff
	tapeLP        stereo
	dcCoeff       float64 // 20 Hz feedback DC blocker
	dcIn          stereo
	dcOut         stereo
	outDCIn       stereo
	outDCOut      stereo

	// Dual-grain Hann-windowed +12 st stereo pitch shifter for DelayShimmer.
	shimBuf      [2][]float64
	shimWrite    int
	shimGrain    int
	shimPhase    float64
	shimStep     float64
	shimLP       [2]float64
	shimHPIn     [2]float64
	shimHPOut    [2]float64
	shimLPCoeff  float64
	shimTargetLP float64
	shimHPCoeff  float64
	hann         [delayShimHannSize + 1]float64
}

func (d *Delay) initStudio(sampleRate int) {
	sr := float64(sampleRate)
	s := &d.studio
	s.params = DefaultDelayStudioParams()
	s.width, s.targetWidth = 0.7, 0.7

	for i := range delayWowHz {
		s.wowStep[i] = uint32(float64(delayWowHz[i]*(4294967296/sr)) + 0.5)
		s.flutterStep[i] = uint32(float64(delayFlutterHz[i]*(4294967296/sr)) + 0.5)
	}

	s.duckAtk = 1 - detmath.Exp(-1/(0.008*sr))
	s.duckRel = 1 - detmath.Exp(-1/(0.180*sr))
	s.bumpBPF = designDelayHeadBumpBPF(sr)
	s.bbdLP = designDelayButterworthLP(sr, 3_800)
	s.targetBBDLP = s.bbdLP
	s.tapeHeadCoeff = 1 - detmath.Exp(-2*math.Pi*6_200/sr)
	s.dcCoeff = detmath.Exp(-2 * math.Pi * 20 / sr)

	grain := max(64, int(math.Round(delayShimGrainSec*sr)))
	s.shimGrain = grain
	s.shimStep = 1.0 / float64(grain)
	for ch := range s.shimBuf {
		s.shimBuf[ch] = make([]float64, grain*2+16)
	}
	for i := 0; i <= delayShimHannSize; i++ {
		s.hann[i] = float64(0.5 * (1 - detmath.Cos(2*math.Pi*float64(i)/float64(delayShimHannSize))))
	}
	s.shimHPCoeff = detmath.Exp(-2 * math.Pi * 300 / sr)
	s.shimLPCoeff = 1 - detmath.Exp(-2*math.Pi*6_000/sr)
	s.shimTargetLP = s.shimLPCoeff
}

func (d *Delay) studioActive() bool {
	return d.studio.active
}

// Studio returns the configured studio delay parameters.
func (d *Delay) Studio() DelayStudioParams {
	return d.studio.params
}

// SetStudio configures native-only studio delay options. Passing
// DefaultDelayStudioParams() (where IsLegacy() is true) disables the studio
// path and restores exact legacy bit-identity.
func (d *Delay) SetStudio(p DelayStudioParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	s := &d.studio
	if p.IsLegacy() {
		wasActive := s.active
		s.active = false
		s.params = DefaultDelayStudioParams()
		if wasActive {
			d.clearStudioState()
		}
		return nil
	}
	wasActive := s.active
	s.active = true
	s.params = p
	if !wasActive && d.excited {
		// Entering studio live while audio is playing: start from neutral
		// legacy equivalents and glide smoothly over d.smooth to avoid clicks.
		s.width = 1.0
		s.duck = 0
		s.effDrive = 0
		s.effBias = 0
		s.modDepth = 0
		s.flutDepth = 0
		s.bumpGain = 0
		s.tapeDampMix = 0
		s.bbdMix = 0
		s.shimMix = 0
		d.syncStudioParams(false)
		// Snap filter coefficients (not gains) so newly enabled filters start
		// at their target cutoff instead of sweeping from a stale cutoff.
		s.bbdLP.b0, s.bbdLP.b1, s.bbdLP.b2 = s.targetBBDLP.b0, s.targetBBDLP.b1, s.targetBBDLP.b2
		s.bbdLP.a1, s.bbdLP.a2 = s.targetBBDLP.a1, s.targetBBDLP.a2
		s.shimLPCoeff = s.shimTargetLP
		return nil
	}
	d.syncStudioParams(!wasActive)
	return nil
}

func (d *Delay) syncStudioParams(immediate bool) {
	s := &d.studio
	if !s.active {
		return
	}
	sp := s.params
	sr := d.sampleRate
	msToFrames := sr / 1000.0

	s.targetWidth = sp.Width

	effDuck := sp.Duck
	if sp.Mode == DelayDuck && effDuck < delayDuckModeFloor {
		effDuck = delayDuckModeFloor
	}
	s.targetDuck = effDuck

	var wowMs, flutMs, effDrive, effBias, bumpGain, tapeDampMix, bbdMix, shimMix float64
	switch sp.Mode {
	case DelayTape:
		wowMs = float64((0.24 + float64(0.76*sp.Mod)) * 2.6)
		flutMs = float64((0.20 + float64(0.80*sp.Mod)) * 0.28)
		effDrive = 0.28 + float64(0.72*sp.Drive)
		effBias = 0.25 + float64(0.75*sp.Drive)
		bumpGain = 0.44 // ~+3.2 dB at 90 Hz head-bump
		tapeDampMix = 0.85
	case DelayBBD:
		wowMs = float64((0.14 + float64(0.86*sp.Mod)) * 2.2)
		flutMs = 0
		effDrive = 0.22 + float64(0.78*sp.Drive)
		effBias = 0.15 + float64(0.85*sp.Drive)
		bbdMix = 1.0
	case DelayDuck:
		wowMs = float64(sp.Mod * 2.0)
		flutMs = 0
		effDrive = sp.Drive
		effBias = float64(sp.Drive * 0.4)
	case DelayShimmer:
		wowMs = float64((0.25 + float64(0.75*sp.Mod)) * 2.4)
		flutMs = 0
		effDrive = 0.12 + float64(0.88*sp.Drive)
		effBias = float64(sp.Drive * 0.35)
		shimMix = 1.0
	default: // DelayLegacy with non-default studio options
		wowMs = float64(sp.Mod * 2.0)
		flutMs = 0
		effDrive = sp.Drive
		effBias = float64(sp.Drive * 0.4)
	}

	s.targetModDepth = float64(wowMs * msToFrames)
	s.targetFlutDepth = float64(flutMs * msToFrames)
	s.targetEffDrive = effDrive
	s.targetEffBias = effBias
	s.targetBumpGain = bumpGain
	s.targetTapeDampMix = tapeDampMix
	s.targetBBDMix = bbdMix
	s.targetShimMix = shimMix

	bbdCutoff := math.Min(3_800.0, d.params.DampHz)
	s.targetBBDLP = designDelayButterworthLP(sr, bbdCutoff)
	if s.bbdMix == 0 {
		s.bbdLP.b0, s.bbdLP.b1, s.bbdLP.b2 = s.targetBBDLP.b0, s.targetBBDLP.b1, s.targetBBDLP.b2
		s.bbdLP.a1, s.bbdLP.a2 = s.targetBBDLP.a1, s.targetBBDLP.a2
	}

	shimCutoff := math.Min(6_200.0, d.params.DampHz)
	s.shimTargetLP = 1 - detmath.Exp(-2*math.Pi*shimCutoff/sr)

	if immediate {
		s.width = s.targetWidth
		s.duck = s.targetDuck
		s.effDrive = s.targetEffDrive
		s.effBias = s.targetEffBias
		s.modDepth = s.targetModDepth
		s.flutDepth = s.targetFlutDepth
		s.bumpGain = s.targetBumpGain
		s.tapeDampMix = s.targetTapeDampMix
		s.bbdMix = s.targetBBDMix
		s.shimMix = s.targetShimMix
		s.bbdLP.b0, s.bbdLP.b1, s.bbdLP.b2 = s.targetBBDLP.b0, s.targetBBDLP.b1, s.targetBBDLP.b2
		s.bbdLP.a1, s.bbdLP.a2 = s.targetBBDLP.a1, s.targetBBDLP.a2
		s.shimLPCoeff = s.shimTargetLP
	}
}

func (d *Delay) clearStudioState() {
	s := &d.studio
	s.width, s.targetWidth = 0.7, 0.7
	s.duck, s.targetDuck = 0, 0
	s.effDrive, s.targetEffDrive = 0, 0
	s.effBias, s.targetEffBias = 0, 0
	s.modDepth, s.targetModDepth = 0, 0
	s.flutDepth, s.targetFlutDepth = 0, 0
	s.bumpGain, s.targetBumpGain = 0, 0
	s.tapeDampMix, s.targetTapeDampMix = 0, 0
	s.bbdMix, s.targetBBDMix = 0, 0
	s.shimMix, s.targetShimMix = 0, 0
	s.wowPhase = [2]uint32{}
	s.flutterPhase = [2]uint32{}
	s.duckEnv = 0
	s.bumpBPF.reset()
	s.bbdLP.reset()
	s.tapeLP = stereo{}
	s.dcIn = stereo{}
	s.dcOut = stereo{}
	s.outDCIn = stereo{}
	s.outDCOut = stereo{}
	for ch := range s.shimBuf {
		clear(s.shimBuf[ch])
		s.shimLP[ch], s.shimHPIn[ch], s.shimHPOut[ch] = 0, 0, 0
	}
	s.shimWrite = 0
	s.shimPhase = 0
}

func (d *Delay) resetStudio() {
	s := &d.studio
	s.wowPhase = [2]uint32{}
	s.flutterPhase = [2]uint32{}
	s.duckEnv = 0
	s.bumpBPF.reset()
	s.bbdLP.reset()
	s.tapeLP = stereo{}
	s.dcIn = stereo{}
	s.dcOut = stereo{}
	s.outDCIn = stereo{}
	s.outDCOut = stereo{}
	for ch := range s.shimBuf {
		clear(s.shimBuf[ch])
		s.shimLP[ch], s.shimHPIn[ch], s.shimHPOut[ch] = 0, 0, 0
	}
	s.shimWrite = 0
	s.shimPhase = 0
	if s.active {
		d.syncStudioParams(true)
	} else {
		d.clearStudioState()
	}
}

func (d *Delay) flushStudioSubnormals() {
	s := &d.studio
	s.width = subnormal.Flush64(s.width)
	s.duck = subnormal.Flush64(s.duck)
	s.effDrive = subnormal.Flush64(s.effDrive)
	s.effBias = subnormal.Flush64(s.effBias)
	s.modDepth = subnormal.Flush64(s.modDepth)
	s.flutDepth = subnormal.Flush64(s.flutDepth)
	s.bumpGain = subnormal.Flush64(s.bumpGain)
	s.tapeDampMix = subnormal.Flush64(s.tapeDampMix)
	s.bbdMix = subnormal.Flush64(s.bbdMix)
	s.shimMix = subnormal.Flush64(s.shimMix)
	s.duckEnv = subnormal.Flush64(s.duckEnv)
	d.feedbackState.left = subnormal.Flush64(d.feedbackState.left)
	d.feedbackState.right = subnormal.Flush64(d.feedbackState.right)
	s.bumpBPF.flush()
	s.bbdLP.flush()
	s.tapeLP.left = subnormal.Flush64(s.tapeLP.left)
	s.tapeLP.right = subnormal.Flush64(s.tapeLP.right)
	s.dcIn.left = subnormal.Flush64(s.dcIn.left)
	s.dcIn.right = subnormal.Flush64(s.dcIn.right)
	s.dcOut.left = subnormal.Flush64(s.dcOut.left)
	s.dcOut.right = subnormal.Flush64(s.dcOut.right)
	s.outDCIn.left = subnormal.Flush64(s.outDCIn.left)
	s.outDCIn.right = subnormal.Flush64(s.outDCIn.right)
	s.outDCOut.left = subnormal.Flush64(s.outDCOut.left)
	s.outDCOut.right = subnormal.Flush64(s.outDCOut.right)

	// Sweep the slots written to the main delay ring since the last sweep.
	n := len(d.buffer)
	count := subnormal.SweepFrames
	if count > n {
		count = n
	}
	idx := d.position
	for range count {
		idx--
		if idx < 0 {
			idx += n
		}
		d.buffer[idx].left = subnormal.Flush64(d.buffer[idx].left)
		d.buffer[idx].right = subnormal.Flush64(d.buffer[idx].right)
	}

	// Sweep shimmer filter state and recently written shimmer ring slots.
	for ch := range s.shimBuf {
		s.shimLP[ch] = subnormal.Flush64(s.shimLP[ch])
		s.shimHPIn[ch] = subnormal.Flush64(s.shimHPIn[ch])
		s.shimHPOut[ch] = subnormal.Flush64(s.shimHPOut[ch])
		buf := s.shimBuf[ch]
		sn := len(buf)
		sc := subnormal.SweepFrames
		if sc > sn {
			sc = sn
		}
		si := s.shimWrite
		for range sc {
			si--
			if si < 0 {
				si += sn
			}
			buf[si] = subnormal.Flush64(buf[si])
		}
	}
}

func (d *Delay) clampStudioDelay(frames float64) float64 {
	maxDelay := float64(len(d.buffer) - 4)
	if frames < 3 {
		return 3
	}
	if frames > maxDelay {
		return maxDelay
	}
	return frames
}

// readStudioCh reads a single channel from d.buffer with 4-point Catmull-Rom
// cubic interpolation so modulated tape/BBD/shimmer taps stay smooth with no
// linear-interpolation HF modulation artifacts.
func (d *Delay) readStudioCh(frames float64, right bool) float64 {
	n := len(d.buffer)
	pos := float64(d.position) - frames
	if pos < 0 {
		pos += float64(n)
		if pos >= float64(n) {
			pos = 0
		}
	}
	i1 := int(pos)
	t := pos - float64(i1)
	i0 := i1 - 1
	if i0 < 0 {
		i0 += n
	}
	i2 := i1 + 1
	if i2 >= n {
		i2 = 0
	}
	i3 := i2 + 1
	if i3 >= n {
		i3 = 0
	}
	var y0, y1, y2, y3 float64
	if right {
		y0, y1, y2, y3 = d.buffer[i0].right, d.buffer[i1].right, d.buffer[i2].right, d.buffer[i3].right
	} else {
		y0, y1, y2, y3 = d.buffer[i0].left, d.buffer[i1].left, d.buffer[i2].left, d.buffer[i3].left
	}
	c0 := y1
	c1 := float64(0.5 * (y2 - y0))
	c2 := y0 - float64(2.5*y1) + float64(2.0*y2) - float64(0.5*y3)
	c3 := float64(0.5*(y3-y0)) + float64(1.5*(y1-y2))
	return c0 + float64(t*(c1+float64(t*(c2+float64(t*c3)))))
}

func (s *delayStudio) hannWeight(phase float64) float64 {
	x := float64(phase * delayShimHannSize)
	idx := int(x)
	if idx < 0 {
		idx = 0
	} else if idx >= delayShimHannSize {
		idx = delayShimHannSize - 1
	}
	frac := x - float64(idx)
	return s.hann[idx] + float64((s.hann[idx+1]-s.hann[idx])*frac)
}

func (s *delayStudio) readShimmer(ch int, delay float64) float64 {
	buf := s.shimBuf[ch]
	n := len(buf)
	pos := float64(s.shimWrite) - delay
	if pos < 0 {
		pos += float64(n)
	}
	base := int(pos)
	if base >= n {
		base -= n
	}
	frac := pos - float64(base)
	next := base + 1
	if next >= n {
		next = 0
	}
	return buf[base] + float64((buf[next]-buf[base])*frac)
}

func (d *Delay) processStudio(left, right float32) (float32, float32) {
	s := &d.studio
	x := stereo{float64(left), float64(right)}

	// Smooth base delay controls.
	d.feedback += float64((d.targetFeedback - d.feedback) * d.smooth)
	d.damp += float64((d.targetDamp - d.damp) * d.smooth)
	d.ping += float64((d.targetPing - d.ping) * d.smooth)
	d.width += float64((d.targetWidth - d.width) * d.smooth)
	d.mix += float64((d.targetMix - d.mix) * d.smooth)
	if EchoHighpassEnabled {
		d.highpass.Advance(d.smooth)
	}

	// Smooth studio controls.
	s.width += float64((s.targetWidth - s.width) * d.smooth)
	s.duck += float64((s.targetDuck - s.duck) * d.smooth)
	s.effDrive += float64((s.targetEffDrive - s.effDrive) * d.smooth)
	s.effBias += float64((s.targetEffBias - s.effBias) * d.smooth)
	s.modDepth += float64((s.targetModDepth - s.modDepth) * d.smooth)
	s.flutDepth += float64((s.targetFlutDepth - s.flutDepth) * d.smooth)
	s.bumpGain += float64((s.targetBumpGain - s.bumpGain) * d.smooth)
	s.tapeDampMix += float64((s.targetTapeDampMix - s.tapeDampMix) * d.smooth)
	s.bbdMix += float64((s.targetBBDMix - s.bbdMix) * d.smooth)
	s.shimMix += float64((s.targetShimMix - s.shimMix) * d.smooth)
	s.shimLPCoeff += float64((s.shimTargetLP - s.shimLPCoeff) * d.smooth)

	d.frames++

	// Advance dual-rate wow+flutter LFOs.
	var wowL, wowR, flutL, flutR float64
	if s.modDepth > 0 || s.flutDepth > 0 {
		w0L := float64(modulate.Sin(s.wowPhase[0])) / modulate.One
		w1L := float64(modulate.Sin(s.wowPhase[1])) / modulate.One
		w0R := float64(modulate.Sin(s.wowPhase[0]+0x40000000)) / modulate.One
		w1R := float64(modulate.Sin(s.wowPhase[1]+0x80000000)) / modulate.One
		wowMono := float64(0.65*w0L) + float64(0.35*w1L)
		wowSpread := float64(0.65*w0R) + float64(0.35*w1R)
		wowL = wowMono
		wowR = float64(wowMono*(1-s.width)) + float64(wowSpread*s.width)

		if s.flutDepth > 0 {
			f0L := float64(modulate.Sin(s.flutterPhase[0])) / modulate.One
			f1L := float64(modulate.Sin(s.flutterPhase[1])) / modulate.One
			f0R := float64(modulate.Sin(s.flutterPhase[0]+0x40000000)) / modulate.One
			f1R := float64(modulate.Sin(s.flutterPhase[1]+0x80000000)) / modulate.One
			flutMono := float64(0.60*f0L) + float64(0.40*f1L)
			flutSpread := float64(0.60*f0R) + float64(0.40*f1R)
			flutL = flutMono
			flutR = float64(flutMono*(1-s.width)) + float64(flutSpread*s.width)
		}
	}
	for i := range s.wowPhase {
		s.wowPhase[i] += s.wowStep[i]
		s.flutterPhase[i] += s.flutterStep[i]
	}

	// Idle fast path before any audio has entered the delay since Reset.
	if left == 0 && right == 0 && !d.excited {
		if d.fade < 1 {
			d.fade = math.Min(1, d.fade+d.fadeStep)
		}
		d.position++
		if d.position == len(d.buffer) {
			d.position = 0
		}
		s.shimPhase += s.shimStep
		if s.shimPhase >= 1 {
			s.shimPhase -= 1
		}
		s.shimWrite++
		if s.shimWrite == len(s.shimBuf[0]) {
			s.shimWrite = 0
		}
		if d.frames%subnormal.SweepFrames == 0 {
			d.flushControls()
			d.flushStudioSubnormals()
		}
		return 0, 0
	}
	d.excited = true

	// Compute stereo tap offset (centered on beat; fades out under PingPong)
	// and delay-proportional modulation scaling so short slapbacks stay clean.
	baseNew := d.newFrames
	maxOffNew := math.Min(float64(baseNew*0.06), float64(0.009*d.sampleRate))
	stereoOffNew := float64(float64(maxOffNew*s.width) * (1 - d.ping))
	modScaleNew := math.Min(1.0, baseNew/float64(0.012*d.sampleRate))
	modLNew := float64((float64(s.modDepth*wowL) + float64(s.flutDepth*flutL)) * modScaleNew)
	modRNew := float64((float64(s.modDepth*wowR) + float64(s.flutDepth*flutR)) * modScaleNew)

	delayL := d.clampStudioDelay(baseNew - float64(0.5*stereoOffNew) + modLNew)
	delayR := d.clampStudioDelay(baseNew + float64(0.5*stereoOffNew) + modRNew)
	wet := stereo{
		left:  d.readStudioCh(delayL, false),
		right: d.readStudioCh(delayR, true),
	}
	if d.fade < 1 {
		baseOld := d.oldFrames
		maxOffOld := math.Min(float64(baseOld*0.06), float64(0.009*d.sampleRate))
		stereoOffOld := float64(float64(maxOffOld*s.width) * (1 - d.ping))
		modScaleOld := math.Min(1.0, baseOld/float64(0.012*d.sampleRate))
		modLOld := float64((float64(s.modDepth*wowL) + float64(s.flutDepth*flutL)) * modScaleOld)
		modROld := float64((float64(s.modDepth*wowR) + float64(s.flutDepth*flutR)) * modScaleOld)
		oldL := d.readStudioCh(d.clampStudioDelay(baseOld-float64(0.5*stereoOffOld)+modLOld), false)
		oldR := d.readStudioCh(d.clampStudioDelay(baseOld+float64(0.5*stereoOffOld)+modROld), true)
		wet.left = float64(oldL*(1-d.fade)) + float64(wet.left*d.fade)
		wet.right = float64(oldR*(1-d.fade)) + float64(wet.right*d.fade)
		d.fade += d.fadeStep
		if d.fade > 1 {
			d.fade = 1
		}
	}

	// BBD 2-pole ~3.8 kHz Butterworth anti-image lowpass filter.
	if s.bbdMix > 0 || s.targetBBDMix > 0 {
		s.bbdLP.b0 += float64((s.targetBBDLP.b0 - s.bbdLP.b0) * d.smooth)
		s.bbdLP.b1 += float64((s.targetBBDLP.b1 - s.bbdLP.b1) * d.smooth)
		s.bbdLP.b2 += float64((s.targetBBDLP.b2 - s.bbdLP.b2) * d.smooth)
		s.bbdLP.a1 += float64((s.targetBBDLP.a1 - s.bbdLP.a1) * d.smooth)
		s.bbdLP.a2 += float64((s.targetBBDLP.a2 - s.bbdLP.a2) * d.smooth)
		bbdL := s.bbdLP.process(wet.left, 0)
		bbdR := s.bbdLP.process(wet.right, 1)
		wet.left = float64(wet.left*(1-s.bbdMix)) + float64(bbdL*s.bbdMix)
		wet.right = float64(wet.right*(1-s.bbdMix)) + float64(bbdR*s.bbdMix)
		if s.targetBBDMix == 0 && s.bbdMix < delayBlendRest {
			s.bbdMix = 0
			s.bbdLP.reset()
		}
	}

	// Dual-grain Hann-windowed +12 st stereo pitch shifter for DelayShimmer.
	var shL, shR float64
	if s.shimMix > 1e-6 || s.targetShimMix > 1e-6 {
		s.shimBuf[0][s.shimWrite] = fastmath.Tanh(wet.left)
		s.shimBuf[1][s.shimWrite] = fastmath.Tanh(wet.right)

		ph0 := s.shimPhase
		ph1 := ph0 + 0.5
		if ph1 >= 1 {
			ph1 -= 1
		}

		g := float64(s.shimGrain)
		w0 := s.hannWeight(ph0)
		w1 := s.hannWeight(ph1)
		dL0 := float64((1-ph0)*g) + 4.0
		dL1 := float64((1-ph1)*g) + 4.0
		// Subtle width-scaled stereo Haas offset on right shimmer keeps Width=0
		// strictly phase-coherent (zero mono cancellation) while giving Width>0
		// a wide ethereal stereo shimmer cloud.
		rOff := float64(float64(0.0045*d.sampleRate) * s.width)
		dR0 := dL0 + rOff
		dR1 := dL1 + rOff

		rawL := float64(s.readShimmer(0, dL0)*w0) + float64(s.readShimmer(0, dL1)*w1)
		rawR := float64(s.readShimmer(1, dR0)*w0) + float64(s.readShimmer(1, dR1)*w1)

		// Warm shimmer HF damping + 300 Hz HPF so upper octaves stay silky.
		s.shimLP[0] += float64((rawL - s.shimLP[0]) * s.shimLPCoeff)
		s.shimLP[1] += float64((rawR - s.shimLP[1]) * s.shimLPCoeff)
		hpL := float64(s.shimHPCoeff * (s.shimHPOut[0] + s.shimLP[0] - s.shimHPIn[0]))
		hpR := float64(s.shimHPCoeff * (s.shimHPOut[1] + s.shimLP[1] - s.shimHPIn[1]))
		s.shimHPIn[0], s.shimHPOut[0] = s.shimLP[0], hpL
		s.shimHPIn[1], s.shimHPOut[1] = s.shimLP[1], hpR

		// Stereo shimmer spread controlled by Width.
		spread := float64(0.35 * s.width)
		shL = float64(hpL*(1-spread)) + float64(hpR*spread)
		shR = float64(hpR*(1-spread)) + float64(hpL*spread)

		s.shimPhase += s.shimStep
		if s.shimPhase >= 1 {
			s.shimPhase -= 1
		}
		s.shimWrite++
		if s.shimWrite == len(s.shimBuf[0]) {
			s.shimWrite = 0
		}
		if s.targetShimMix == 0 && s.shimMix < delayBlendRest {
			s.shimMix = 0
			for ch := range s.shimBuf {
				clear(s.shimBuf[ch])
				s.shimLP[ch], s.shimHPIn[ch], s.shimHPOut[ch] = 0, 0, 0
			}
		}
	}

	// Feedback cross-routing (ping-pong) and shimmer injection.
	fbInL := float64(wet.left*(1-d.ping)) + float64(wet.right*d.ping)
	fbInR := float64(wet.right*(1-d.ping)) + float64(wet.left*d.ping)
	if s.shimMix > 1e-6 {
		baseKeep := 1.0 - float64(0.48*s.shimMix)
		shimAdd := float64(0.46 * s.shimMix)
		fbInL = float64(fbInL*baseKeep) + float64(shL*shimAdd)
		fbInR = float64(fbInR*baseKeep) + float64(shR*shimAdd)
	}

	// Base damping LPF + gentle progressive tape head-gap HF rolloff.
	d.feedbackState.left += float64((fbInL - d.feedbackState.left) * d.damp)
	d.feedbackState.right += float64((fbInR - d.feedbackState.right) * d.damp)
	fbL, fbR := d.feedbackState.left, d.feedbackState.right
	if s.tapeDampMix > 0 || s.targetTapeDampMix > 0 {
		s.tapeLP.left += float64((fbL - s.tapeLP.left) * s.tapeHeadCoeff)
		s.tapeLP.right += float64((fbR - s.tapeLP.right) * s.tapeHeadCoeff)
		fbL = float64(fbL*(1-s.tapeDampMix)) + float64(s.tapeLP.left*s.tapeDampMix)
		fbR = float64(fbR*(1-s.tapeDampMix)) + float64(s.tapeLP.right*s.tapeDampMix)
		if s.targetTapeDampMix == 0 && s.tapeDampMix < delayBlendRest {
			s.tapeDampMix = 0
			s.tapeLP = stereo{}
		}
	}

	// Warm analog feedback saturation (strictly passive, level-compensated)
	// plus 20 Hz DC blocker in the feedback return.
	fbDrv := 1.0 + float64(2.0*s.effDrive)
	fbBias := float64(0.10 * s.effBias)
	satFbL := delaySat(float64(fbL*d.feedback), fbDrv, fbBias)
	satFbR := delaySat(float64(fbR*d.feedback), fbDrv, fbBias)
	dcFbL := satFbL - s.dcIn.left + float64(s.dcCoeff*s.dcOut.left)
	s.dcIn.left, s.dcOut.left = satFbL, dcFbL
	dcFbR := satFbR - s.dcIn.right + float64(s.dcCoeff*s.dcOut.right)
	s.dcIn.right, s.dcOut.right = satFbR, dcFbR

	// Ping-pong mono wet fold + optional warm record-head saturation on input.
	mono := float64((x.left + x.right) * 0.5)
	inputL := x.left + float64((mono-x.left)*d.ping)
	inputR := float64(x.right * (1 - d.ping))
	if s.effDrive > 0 {
		inDrv := 1.0 + float64(1.2*s.effDrive)
		inSatL := delaySat(inputL, inDrv, fbBias)
		inSatR := delaySat(inputR, inDrv, fbBias)
		inputL = float64(inputL*(1-s.effDrive)) + float64(inSatL*s.effDrive)
		inputR = float64(inputR*(1-s.effDrive)) + float64(inSatR*s.effDrive)
	}

	lineL := inputL + dcFbL
	lineR := inputR + dcFbR
	if EchoHighpassEnabled && d.highpass.Active() {
		lineL, lineR = d.highpass.Process(lineL, lineR)
	}
	d.buffer[d.position] = stereo{lineL, lineR}
	d.position++
	if d.position == len(d.buffer) {
		d.position = 0
	}

	// Wet output polish: level compensation for saturation, direct shimmer
	// sheen, warm 90 Hz tape head-bump, and wet DC blocker when biased.
	wetComp := 1.0 + float64(0.16*s.effDrive)
	wetOutL := float64(wet.left * wetComp)
	wetOutR := float64(wet.right * wetComp)
	if s.shimMix > 1e-6 {
		sheen := float64(0.32 * s.shimMix)
		wetOutL += float64(shL * sheen)
		wetOutR += float64(shR * sheen)
	}
	if s.bumpGain > 0 || !s.bumpBPF.silent() {
		bL := s.bumpBPF.process(wetOutL, 0)
		bR := s.bumpBPF.process(wetOutR, 1)
		wetOutL += float64(bL * s.bumpGain)
		wetOutR += float64(bR * s.bumpGain)
	}
	if s.effBias > 0 || s.outDCIn.left != 0 || s.outDCIn.right != 0 || s.outDCOut.left != 0 || s.outDCOut.right != 0 {
		odL := wetOutL - s.outDCIn.left + float64(s.dcCoeff*s.outDCOut.left)
		s.outDCIn.left, s.outDCOut.left = wetOutL, odL
		wetOutL = odL
		odR := wetOutR - s.outDCIn.right + float64(s.dcCoeff*s.outDCOut.right)
		s.outDCIn.right, s.outDCOut.right = wetOutR, odR
		wetOutR = odR
	}

	// Dynamic dry-triggered sidechain ducking of wet echoes (8 ms attack, 180 ms release).
	if s.duck > 0 || s.targetDuck > 0 || s.duckEnv != 0 {
		dryLevel := math.Max(math.Abs(x.left), math.Abs(x.right))
		if dryLevel > s.duckEnv {
			s.duckEnv += float64((dryLevel - s.duckEnv) * s.duckAtk)
		} else {
			s.duckEnv += float64((dryLevel - s.duckEnv) * s.duckRel)
		}
		if s.duck > 0 {
			over := math.Max(0, s.duckEnv-0.04)
			duckGain := 1.0 / (1.0 + float64(s.duck*float64(over*14.0)))
			wetOutL = float64(wetOutL * duckGain)
			wetOutR = float64(wetOutR * duckGain)
		}
	}

	effWidth := float64(d.width * s.width)
	mid := float64((wetOutL + wetOutR) * 0.5)
	side := float64(float64((wetOutL-wetOutR)*0.5) * effWidth)
	outL := float64(x.left*(1-d.mix)) + float64((mid+side)*d.mix)
	outR := float64(x.right*(1-d.mix)) + float64((mid-side)*d.mix)
	if !finite(outL) || !finite(outR) || math.Abs(outL) > math.MaxFloat32 || math.Abs(outR) > math.MaxFloat32 {
		d.fault = true
		return 0, 0
	}
	if d.frames%subnormal.SweepFrames == 0 {
		d.flushControls()
		d.flushStudioSubnormals()
	}
	return subnormal.Flush(float32(outL)), subnormal.Flush(float32(outR))
}
