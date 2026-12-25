//go:build !tinygo

package fx

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
	"m31labs.dev/cicada/kernel/dsp/halfband"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// DriveStudioEnabled reports whether the native-only studio analog drive modes
// are compiled into this binary.
const DriveStudioEnabled = true

// DriveMode selects the analog saturation topology of the studio drive.
type DriveMode uint8

const (
	DriveLegacy DriveMode = iota
	DriveTape
	DriveConsole
	DriveTube
	DriveExciter
	DriveModeCount
)

// DriveModeNames maps each DriveMode value to its canonical score name.
var DriveModeNames = [DriveModeCount]string{"legacy", "tape", "console", "tube", "exciter"}

// ParseDriveMode parses a studio drive mode name.
func ParseDriveMode(name string) (DriveMode, bool) {
	for i, candidate := range DriveModeNames {
		if candidate == name {
			return DriveMode(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the studio drive mode.
func (m DriveMode) String() string {
	if m < DriveModeCount {
		return DriveModeNames[m]
	}
	return "unknown"
}

// DriveStudioParams configures the native-only studio analog drive modes:
// magnetic tape, console transformer, and asymmetric triode tube saturation,
// with optional low-end tape head-bump warmth, asymmetric bias, and analog air.
// DefaultDriveStudioParams selects the exact legacy engine behavior.
type DriveStudioParams struct {
	Mode     DriveMode `json:",omitempty"`
	HeadBump float64   `json:",omitempty"` // 0..1; musical 75-95 Hz tape head-bump warmth
	Bias     float64   `json:",omitempty"` // 0..1; asymmetric DC-blocked 2nd-harmonic bias
	Air      float64   `json:",omitempty"` // 0..1 (default 0.5); analog high-shelf / tape HF rolloff
}

// DefaultDriveStudioParams returns the neutral defaults matching legacy drive
// behavior.
func DefaultDriveStudioParams() DriveStudioParams {
	return DriveStudioParams{
		Mode:     DriveLegacy,
		HeadBump: 0,
		Bias:     0,
		Air:      0.5,
	}
}

// IsLegacy reports whether p selects the exact legacy drive path.
func (p DriveStudioParams) IsLegacy() bool {
	return p == DefaultDriveStudioParams()
}

// Validate checks bounds and finiteness for all studio drive controls.
func (p DriveStudioParams) Validate() error {
	if p.Mode >= DriveModeCount {
		return validationError("drive mode is invalid")
	}
	if !finite(p.HeadBump) || p.HeadBump < 0 || p.HeadBump > 1 ||
		!finite(p.Bias) || p.Bias < 0 || p.Bias > 1 ||
		!finite(p.Air) || p.Air < 0 || p.Air > 1 {
		return validationError("drive studio parameter is invalid or out of range")
	}
	return nil
}

// driveBiquad is a deterministic stereo Direct Form II Transposed biquad whose
// products are rounded before additions to prevent FMA contraction.
type driveBiquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             [2]float64
}

// designHeadBumpBPF builds a constant-0-dB-peak 2nd-order bandpass filter at
// 85 Hz (Q = 1.1), used additively as y = x + g * bpf(x) so DC and highs stay
// strictly unity gain while 75..95 Hz gains musical tape head-bump warmth.
func designHeadBumpBPF(rate float64) driveBiquad {
	const (
		freqHz = 85.0
		q      = 1.1
	)
	w := 2 * math.Pi * freqHz / rate
	s, c := detmath.Sincos(w)
	alpha := s / (2 * q)
	a0 := 1 + alpha
	return driveBiquad{
		b0: alpha / a0,
		b1: 0,
		b2: -alpha / a0,
		a1: (-2 * c) / a0,
		a2: (1 - alpha) / a0,
	}
}

// The exciter isolates the upper band before rectification and rejects
// intermodulation products below the crossover before adding it to dry audio.
func exciterHighpass(rate float64) driveBiquad {
	s, c := detmath.Sincos(2 * math.Pi * 3000 / rate)
	alpha := s / math.Sqrt2
	a0 := 1 + alpha
	b := (1 + c) / (2 * a0)
	return driveBiquad{b0: b, b1: -2 * b, b2: b, a1: -2 * c / a0, a2: (1 - alpha) / a0}
}

func (f *driveBiquad) process(x float64, ch int) float64 {
	y := float64(f.b0*x) + f.z1[ch]
	f.z1[ch] = float64(f.b1*x) - float64(f.a1*y) + f.z2[ch]
	f.z2[ch] = float64(f.b2*x) - float64(f.a2*y)
	return y
}

func (f *driveBiquad) reset() {
	f.z1 = [2]float64{}
	f.z2 = [2]float64{}
}

func (f *driveBiquad) flush() {
	f.z1[0] = subnormal.Flush64(f.z1[0])
	f.z1[1] = subnormal.Flush64(f.z1[1])
	f.z2[0] = subnormal.Flush64(f.z2[0])
	f.z2[1] = subnormal.Flush64(f.z2[1])
}

func (f *driveBiquad) silent() bool {
	return f.z1 == [2]float64{} && f.z2 == [2]float64{}
}

type driveStudio struct {
	active bool
	params DriveStudioParams

	exciteIn, exciteOut driveBiquad

	// Dedicated 2x oversampled downsamplers preserving exact 21-frame latency.
	downLeft, downRight halfband.FIR

	// Precomputed RMS level-compensation tables per studio mode across 0..36 dB.
	table [DriveModeCount][33]float64

	// Smoothed studio controls.
	post, targetPost         float64
	headBump, targetHeadBump float64
	bias, targetBias         float64
	air, targetAir           float64
	sheen, targetSheen       float64

	// Dynamic magnetic tape HF softening envelope and filter state.
	tapeEnvAtk   float64
	tapeEnvRel   float64
	tapeSoftOpen float64 // ~16 kHz one-pole coeff at quiet levels
	tapeSoftHot  float64 // ~4.2 kHz one-pole coeff on hot saturated peaks
	tapeEnv      stereo
	tapeHFState  stereo

	// Post-saturation analog filters: 15 Hz DC blocker, 85 Hz head-bump BPF,
	// 6.5 kHz air high-shelf lowpass splitter, and studio tone filter.
	dcCoeff   float64
	dcIn      stereo
	dcOut     stereo
	bumpBPF   driveBiquad
	airCoeff  float64
	airLP     stereo
	toneState stereo
}

// shapeTape models smooth magnetic tape saturation with a rounded B-H knee.
// At bias == 0 the curve is strictly odd-symmetric (warm 3rd harmonic, zero
// 2nd harmonic); increasing bias introduces DC-blocked asymmetric 2nd harmonic
// while keeping exact unity small-signal slope.
func shapeTape(x, pre, bias float64) float64 {
	u := float64(x * float64(pre*1.25))
	b := float64(bias * 0.42)
	v := u + b
	tv := fastmath.Tanh(v)
	sv := v / math.Sqrt(1.0+float64(0.5*float64(v*v)))
	gv := float64(0.65*tv) + float64(0.35*sv)
	if b == 0 {
		return gv
	}
	tb := fastmath.Tanh(b)
	b2 := float64(1.0 + float64(0.5*float64(b*b)))
	sb := b / math.Sqrt(b2)
	gb := float64(0.65*tb) + float64(0.35*sb)
	deriv := float64(0.65*(1.0-float64(tb*tb))) + 0.35/(b2*math.Sqrt(b2))
	return (gv - gb) / deriv
}

// shapeConsole models a refined Neve/API console input/output transformer:
// subtle low-level even-harmonic warmth with generous headroom and lower THD
// than tape or tube at matching gain.
func shapeConsole(x, pre, bias float64) float64 {
	u := float64(x * float64(pre*0.52))
	b := 0.18 + float64(bias*0.34)
	t0 := fastmath.Tanh(b)
	s0 := 1.0 - float64(t0*t0)
	sat := (fastmath.Tanh(u+b) - t0) / s0
	clean := u / (1.0 + float64(0.16*math.Abs(u)))
	return float64(0.68*sat) + float64(0.32*clean)
}

// shapeTube models an asymmetric Class-A triode stage: rich, warm 2nd harmonic
// from grid-conduction asymmetry (biased near the inflection region where 2nd
// harmonic dominates 3rd) plus smooth asymmetric soft limiting on peaks.
func shapeTube(x, pre, bias float64) float64 {
	u := float64(x * float64(pre*1.05))
	b := 0.48 + float64(bias*0.24)
	t0 := fastmath.Tanh(b)
	s0 := 1.0 - float64(t0*t0)
	return (fastmath.Tanh(u+b) - t0) / s0
}

func shapeStudioSample(mode DriveMode, legacyShape DriveShape, x, pre, bias float64) float64 {
	switch mode {
	case DriveTape:
		return shapeTape(x, pre, bias)
	case DriveConsole:
		return shapeConsole(x, pre, bias)
	case DriveExciter:
		// Soft full-wave rectification makes even harmonics at zero bias.
		// Bias adds a bounded odd component. No gain is applied to the dry path.
		v := float64(x * pre)
		square := float64(v * v)
		even := square / (1 + square)
		return float64(0.2*even) * (1 + float64(bias*float64(v/math.Sqrt(1+square))))
	case DriveTube:
		return shapeTube(x, pre, bias)
	default: // DriveLegacy with analog color controls
		if bias == 0 {
			return shapeSample(legacyShape, float64(x*pre))
		}
		b := float64(bias * 0.35)
		y0 := shapeSample(legacyShape, b)
		return shapeSample(legacyShape, float64(x*pre)+b) - y0
	}
}

func (d *Drive) initStudio(sampleRate int) {
	sr := float64(sampleRate)
	s := &d.studio
	s.params = DefaultDriveStudioParams()
	s.downLeft = halfband.New()
	s.downRight = halfband.New()
	s.tapeEnvAtk = 1 - detmath.Exp(-1/(0.002*sr))
	s.tapeEnvRel = 1 - detmath.Exp(-1/(0.035*sr))
	s.tapeSoftOpen = 1 - detmath.Exp(-2*math.Pi*16_000/sr)
	s.tapeSoftHot = 1 - detmath.Exp(-2*math.Pi*4_200/sr)
	s.dcCoeff = detmath.Exp(-2 * math.Pi * 15 / sr)
	s.bumpBPF = designHeadBumpBPF(sr)
	s.exciteIn = exciterHighpass(sr)
	s.exciteOut = s.exciteIn
	s.airCoeff = 1 - detmath.Exp(-2*math.Pi*6_500/sr)
	d.buildStudioTables()
}

func (d *Drive) buildStudioTables() {
	const amplitude = 0.251188643150958 // -12 dBFS peak reference
	inputRMS := amplitude / math.Sqrt2
	var sine [1024]float64
	for i := range sine {
		sine[i] = float64(amplitude * detmath.Sin(2*math.Pi*float64(i)/1024))
	}
	s := &d.studio
	for mode := DriveTape; mode < DriveExciter; mode++ {
		for idx := range s.table[mode] {
			pre := detmath.Pow(10, float64(idx)*36/(32*20))
			var mean, power float64
			for i := 0; i < 1024; i++ {
				y := shapeStudioSample(mode, Soft, sine[i], pre, 0)
				mean += y
			}
			mean = float64(mean * (1.0 / 1024.0))
			for i := 0; i < 1024; i++ {
				y := float64(shapeStudioSample(mode, Soft, sine[i], pre, 0)) - mean
				power += float64(y * y)
			}
			rms := math.Sqrt(power / 1024)
			if rms > 1e-12 {
				s.table[mode][idx] = inputRMS / rms
			} else {
				s.table[mode][idx] = 1
			}
		}
	}
}

func (d *Drive) studioActive() bool {
	return d.studio.active
}

// Studio returns the configured studio drive parameters.
func (d *Drive) Studio() DriveStudioParams {
	return d.studio.params
}

// SetStudio configures native-only studio analog drive options. Passing
// DefaultDriveStudioParams() (where IsLegacy() is true) disables the studio
// path and restores exact legacy bit-identity.
func (d *Drive) SetStudio(p DriveStudioParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	s := &d.studio
	if p.IsLegacy() {
		wasActive := s.active
		s.active = false
		s.params = DefaultDriveStudioParams()
		if wasActive {
			d.clearStudioState()
		}
		return nil
	}
	wasActive := s.active
	prevMode := s.params.Mode
	s.active = true
	s.params = p
	if prevMode != p.Mode {
		s.exciteIn.reset()
		s.exciteOut.reset()
		s.tapeEnv = stereo{}
		s.tapeHFState = stereo{}
	}
	d.syncStudioParams(!wasActive)
	if !wasActive {
		s.headBump = s.targetHeadBump
		s.bias = s.targetBias
		s.air = s.targetAir
		s.sheen = s.targetSheen
		s.post = s.targetPost
	}
	return nil
}

func (d *Drive) studioPostForGain(mode DriveMode, gainDB float64) float64 {
	// Excitation is an additive return, not a replacement for the input.
	if mode == DriveExciter {
		return 1
	}
	if mode == DriveLegacy {
		return d.targetPost[d.params.Shape]
	}
	position := gainDB * 32 / 36
	index := int(position)
	if index >= 32 {
		index, position = 31, 32
	}
	frac := position - float64(index)
	return float64(d.studio.table[mode][index]*(1-frac)) + float64(d.studio.table[mode][index+1]*frac)
}

func (d *Drive) syncStudioParams(immediate bool) {
	s := &d.studio
	if !s.active {
		return
	}
	sp := s.params
	s.targetHeadBump = sp.HeadBump
	s.targetBias = sp.Bias
	s.targetAir = sp.Air
	if sp.Mode == DriveConsole {
		s.targetSheen = 0.30 // subtle Neve/API transformer HF sheen (~+1.3 dB at 10 kHz)
	} else {
		s.targetSheen = 0
	}
	s.targetPost = d.studioPostForGain(sp.Mode, d.params.GainDB)
	if immediate {
		s.post = s.targetPost
		s.headBump = s.targetHeadBump
		s.bias = s.targetBias
		s.air = s.targetAir
		s.sheen = s.targetSheen
	}
}

func (d *Drive) clearStudioState() {
	s := &d.studio
	s.downLeft.Reset()
	s.downRight.Reset()
	s.tapeEnv = stereo{}
	s.tapeHFState = stereo{}
	s.dcIn = stereo{}
	s.dcOut = stereo{}
	s.bumpBPF.reset()
	s.exciteIn.reset()
	s.exciteOut.reset()
	s.airLP = stereo{}
	s.toneState = stereo{}
	s.headBump, s.targetHeadBump = 0, 0
	s.bias, s.targetBias = 0, 0
	s.air, s.targetAir = 0.5, 0.5
	s.sheen, s.targetSheen = 0, 0
	s.post, s.targetPost = 1, 1
}

func (d *Drive) resetStudio() {
	s := &d.studio
	s.downLeft.Reset()
	s.downRight.Reset()
	s.tapeEnv = stereo{}
	s.tapeHFState = stereo{}
	s.dcIn = stereo{}
	s.dcOut = stereo{}
	s.bumpBPF.reset()
	s.exciteIn.reset()
	s.exciteOut.reset()
	s.airLP = stereo{}
	s.toneState = stereo{}
	if s.active {
		d.syncStudioParams(true)
	} else {
		s.headBump, s.targetHeadBump = 0, 0
		s.bias, s.targetBias = 0, 0
		s.air, s.targetAir = 0.5, 0.5
		s.sheen, s.targetSheen = 0, 0
		s.post, s.targetPost = 1, 1
	}
}

func (d *Drive) studioSilent() bool {
	s := &d.studio
	return !d.fault &&
		d.zeroFrames >= halfband.Taps &&
		s.toneState == (stereo{}) &&
		s.dcIn == (stereo{}) &&
		s.dcOut == (stereo{}) &&
		s.tapeEnv == (stereo{}) &&
		s.tapeHFState == (stereo{}) &&
		s.airLP == (stereo{}) &&
		s.bumpBPF.silent() && s.exciteIn.silent() && s.exciteOut.silent()
}

func (d *Drive) flushStudioSubnormals() {
	s := &d.studio
	s.headBump = subnormal.Flush64(s.headBump)
	s.bias = subnormal.Flush64(s.bias)
	s.air = subnormal.Flush64(s.air)
	s.sheen = subnormal.Flush64(s.sheen)
	s.tapeEnv.left = subnormal.Flush64(s.tapeEnv.left)
	s.tapeEnv.right = subnormal.Flush64(s.tapeEnv.right)
	s.tapeHFState.left = subnormal.Flush64(s.tapeHFState.left)
	s.tapeHFState.right = subnormal.Flush64(s.tapeHFState.right)
	s.dcIn.left = subnormal.Flush64(s.dcIn.left)
	s.dcIn.right = subnormal.Flush64(s.dcIn.right)
	s.dcOut.left = subnormal.Flush64(s.dcOut.left)
	s.dcOut.right = subnormal.Flush64(s.dcOut.right)
	s.bumpBPF.flush()
	s.exciteIn.flush()
	s.exciteOut.flush()
	s.airLP.left = subnormal.Flush64(s.airLP.left)
	s.airLP.right = subnormal.Flush64(s.airLP.right)
	s.toneState.left = subnormal.Flush64(s.toneState.left)
	s.toneState.right = subnormal.Flush64(s.toneState.right)
}

func (d *Drive) processStudio(left, right float32) (float32, float32) {
	s := &d.studio
	x := stereo{float64(left), float64(right)}

	// Smooth base drive parameters.
	d.pre += float64((d.targetPre - d.pre) * d.smooth)
	d.tone += float64((d.targetTone - d.tone) * d.smooth)
	d.mix += float64((d.targetMix - d.mix) * d.smooth)
	for shape := range d.post {
		d.post[shape] += float64((d.targetPost[shape] - d.post[shape]) * d.smooth)
		d.weights[shape] += float64((d.targetWeights[shape] - d.weights[shape]) * d.smooth)
	}

	// Smooth studio analog controls.
	s.post += float64((s.targetPost - s.post) * d.smooth)
	s.headBump += float64((s.targetHeadBump - s.headBump) * d.smooth)
	s.bias += float64((s.targetBias - s.bias) * d.smooth)
	s.air += float64((s.targetAir - s.air) * d.smooth)
	s.sheen += float64((s.targetSheen - s.sheen) * d.smooth)

	d.frames++
	if d.frames%subnormal.SweepFrames == 0 {
		d.flushSubnormals()
		d.flushStudioSubnormals()
	}

	// Advance exact 21-frame dry alignment delay.
	index := d.position
	dry := d.dryDelay[index]
	d.dryDelay[index] = x
	d.position++
	if d.position == DriveLatencyFrames {
		d.position = 0
	}

	excite := s.params.Mode == DriveExciter
	if excite {
		x.left = s.exciteIn.process(x.left, 0)
		x.right = s.exciteIn.process(x.right, 1)
	}
	var sig stereo
	if x == (stereo{}) && d.zeroFrames >= halfband.Taps {
		// FIR histories are provably zero; keep post-saturation filter tails decaying naturally.
		sig = stereo{}
	} else {
		if x == (stereo{}) {
			d.zeroFrames++
		} else {
			d.zeroFrames = 0
		}
		firstL, secondL := d.upLeft.Upsample(x.left)
		firstR, secondR := d.upRight.Upsample(x.right)

		mode := s.params.Mode
		shape := d.params.Shape
		pre := d.pre
		bias := s.bias

		y1L := shapeStudioSample(mode, shape, firstL, pre, bias)
		y2L := shapeStudioSample(mode, shape, secondL, pre, bias)
		y1R := shapeStudioSample(mode, shape, firstR, pre, bias)
		y2R := shapeStudioSample(mode, shape, secondR, pre, bias)

		sig = stereo{
			left:  float64(s.downLeft.Downsample(y1L, y2L) * s.post),
			right: float64(s.downRight.Downsample(y1R, y2R) * s.post),
		}
	}

	if excite {
		sig.left = s.exciteOut.process(sig.left, 0)
		sig.right = s.exciteOut.process(sig.right, 1)
	}
	// 15 Hz DC blocker removes any DC offset from asymmetric bias/triode stages.
	dcL := sig.left - s.dcIn.left + float64(s.dcCoeff*s.dcOut.left)
	s.dcIn.left, s.dcOut.left = sig.left, dcL
	dcR := sig.right - s.dcIn.right + float64(s.dcCoeff*s.dcOut.right)
	s.dcIn.right, s.dcOut.right = sig.right, dcR
	wetL, wetR := dcL, dcR

	// Magnetic tape dynamic HF self-erasure softening on hot peaks.
	if s.params.Mode == DriveTape {
		drivePeakL := math.Abs(float64(x.left * d.pre))
		drivePeakR := math.Abs(float64(x.right * d.pre))
		if drivePeakL > s.tapeEnv.left {
			s.tapeEnv.left += float64((drivePeakL - s.tapeEnv.left) * s.tapeEnvAtk)
		} else {
			s.tapeEnv.left += float64((drivePeakL - s.tapeEnv.left) * s.tapeEnvRel)
		}
		if drivePeakR > s.tapeEnv.right {
			s.tapeEnv.right += float64((drivePeakR - s.tapeEnv.right) * s.tapeEnvAtk)
		} else {
			s.tapeEnv.right += float64((drivePeakR - s.tapeEnv.right) * s.tapeEnvRel)
		}
		// Hot peaks smoothly soften high frequencies from ~16 kHz toward ~4.2 kHz.
		hotL := math.Min(1.0, math.Max(0.0, float64((s.tapeEnv.left-0.35)*0.65)))
		hotR := math.Min(1.0, math.Max(0.0, float64((s.tapeEnv.right-0.35)*0.65)))
		coeffL := s.tapeSoftOpen + float64((s.tapeSoftHot-s.tapeSoftOpen)*hotL)
		coeffR := s.tapeSoftOpen + float64((s.tapeSoftHot-s.tapeSoftOpen)*hotR)
		s.tapeHFState.left += float64((wetL - s.tapeHFState.left) * coeffL)
		s.tapeHFState.right += float64((wetR - s.tapeHFState.right) * coeffR)
		wetL, wetR = s.tapeHFState.left, s.tapeHFState.right
	}

	// Musical 85 Hz tape head-bump warmth (unity gain at DC and highs).
	if s.headBump > 0 || !s.bumpBPF.silent() {
		bumpGain := float64(s.headBump * 0.85) // up to +5.3 dB at 85 Hz
		bL := s.bumpBPF.process(wetL, 0)
		bR := s.bumpBPF.process(wetR, 1)
		wetL += float64(bL * bumpGain)
		wetR += float64(bR * bumpGain)
	}

	// Analog Air high-shelf / tape HF rolloff polish + Console transformer sheen.
	airTilt := s.air - 0.5 // -0.5..+0.5
	var shelfGain float64
	if airTilt >= 0 {
		shelfGain = float64(airTilt*1.5) + s.sheen // up to +0.75 (+4.8 dB) + console sheen
	} else {
		shelfGain = float64(airTilt*1.3) + s.sheen // down to -0.65 (-9 dB HF rolloff)
	}
	if shelfGain != 0 || s.airLP.left != 0 || s.airLP.right != 0 {
		s.airLP.left += float64((wetL - s.airLP.left) * s.airCoeff)
		s.airLP.right += float64((wetR - s.airLP.right) * s.airCoeff)
		wetL += float64((wetL - s.airLP.left) * shelfGain)
		wetR += float64((wetR - s.airLP.right) * shelfGain)
	}

	// Base ToneHz 1-pole lowpass filter.
	s.toneState.left += float64((wetL - s.toneState.left) * d.tone)
	s.toneState.right += float64((wetR - s.toneState.right) * d.tone)

	outL := float64(dry.left*(1-d.mix)) + float64(s.toneState.left*d.mix)
	outR := float64(dry.right*(1-d.mix)) + float64(s.toneState.right*d.mix)
	if excite {
		outL = dry.left + float64(s.toneState.left*d.mix)
		outR = dry.right + float64(s.toneState.right*d.mix)
	}
	if !finite(outL) || !finite(outR) || math.Abs(outL) > math.MaxFloat32 || math.Abs(outR) > math.MaxFloat32 {
		d.fault = true
		return 0, 0
	}
	return subnormal.Flush(float32(outL)), subnormal.Flush(float32(outR))
}
