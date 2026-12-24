//go:build !tinygo || band

package spatial

import (
	"errors"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// FieldView selects the listener position model for a FieldBus.
type FieldView int //v

const (
	// FieldViewNearStand is a listener close to a stand: bright direct sound,
	// strong discrete stand returns and a comparatively dry, short late field.
	FieldViewNearStand FieldView = iota
	// FieldViewField is a listener out in the field: darker, quieter direct
	// sound, weaker discrete returns and a longer, darker diffuse late field.
	FieldViewField
	// FieldViewConcertHall is a listener in a symphonic concert hall: warm
	// shoebox early reflections and a long, lush diffuse late field.
	FieldViewConcertHall
)

// FieldConfig describes the distance acoustics of a FieldBus. Zero-valued
// numeric fields select the per-view defaults (see DefaultFieldConfig), so a
// zero FieldConfig is a usable near-stand bus; SetConfig and NewFieldBus
// clamp out-of-range values rather than failing.
type FieldConfig struct {
	View            FieldView
	DistanceMeters  float64
	StandReturnGain float64 // scale of the discrete stand-return taps (0: default)
	LateDecaySec    float64 // late FDN decay, clamped to [0.7, 1.6] seconds ([0.7, 3.0] for FieldViewConcertHall; 0: default)
	LateDampHz      float64 // late FDN damping lowpass, clamped to [400, 16000] Hz (0: default)
	Width           float64 // stereo width of the wet returns, clamped to [0, 1.5] (0: default 1)
}

// FieldEarlyTapCount is the number of discrete stand-return taps per channel.
const FieldEarlyTapCount = 6

// Fixed stand-return tap delays in milliseconds. The left and right delays
// are deliberately asymmetric (a stand is not centred on the listener), all
// lie in [35, 110] ms, and every weight is positive so a mono fold-down sums
// the returns constructively instead of cancelling them.
var (
	FieldEarlyTapMsL = [FieldEarlyTapCount]float64{35, 49, 66, 81, 95, 109}
	FieldEarlyTapMsR = [FieldEarlyTapCount]float64{41, 56, 72, 87, 99, 110}
	fieldEarlyGainL  = [FieldEarlyTapCount]float32{0.38, 0.24, 0.28, 0.16, 0.16, 0.10}
	fieldEarlyGainR  = [FieldEarlyTapCount]float32{0.26, 0.34, 0.18, 0.24, 0.12, 0.14}
	// Warm shoebox concert-hall early reflections, used for
	// FieldViewConcertHall in place of the stadium stand returns. An extra
	// 2 ms of travel separates the low drum attack from its first return.
	fieldConcertTapMsL = [FieldEarlyTapCount]float64{18, 25, 33, 43, 54, 66}
	fieldConcertTapMsR = [FieldEarlyTapCount]float64{21, 29, 38, 48, 59, 70}
)

// fieldFarTapCount is the number of far stadium-bowl return taps per
// channel (FieldViewField only), arriving after the 35-110 ms near-stand
// returns. The right taps lead the left by a genuine 8 ms at every step
// and carry ~1.1 dB more gain: brass sits predominantly stage-left/
// centre, so the angled opposite wall answers stage-right first before
// wrapping across to the left. Combined with the strong opposing
// cross-feed in processWetSplit this gives a distinct directional
// far-wall reply, while every tap stays <= 336 ms.
const fieldFarTapCount = 8

var (
	fieldFarTapMsL = [fieldFarTapCount]float64{182, 203, 224, 246, 268, 290, 312, 336}
	fieldFarTapMsR = [fieldFarTapCount]float64{174, 195, 216, 238, 260, 282, 304, 328}
	fieldFarGainL  = [fieldFarTapCount]float32{0.42, 0.39, 0.36, 0.31, 0.27, 0.22, 0.18, 0.14}
	fieldFarGainR  = [fieldFarTapCount]float32{0.48, 0.44, 0.40, 0.36, 0.31, 0.26, 0.21, 0.17}
)

// DefaultFieldConfig returns the usable default configuration for a view.
func DefaultFieldConfig(view FieldView) FieldConfig {
	if view == FieldViewConcertHall {
		return DefaultConcertHallConfig()
	}
	if view == FieldViewField {
		return FieldConfig{View: FieldViewField, DistanceMeters: 30, StandReturnGain: 0.40,
			LateDecaySec: 1.45, LateDampHz: 3600, Width: 1.15}
	}
	return FieldConfig{View: FieldViewNearStand, DistanceMeters: 3, StandReturnGain: 0.55,
		LateDecaySec: 1.0, LateDampHz: 6200, Width: 1.15}
}

// DefaultConcertHallConfig returns the symphonic concert-hall defaults: a
// listener near the stage in a warm shoebox hall, with a lush 2.65 s late
// field.
func DefaultConcertHallConfig() FieldConfig {
	return FieldConfig{View: FieldViewConcertHall, DistanceMeters: 2.4, StandReturnGain: 1.25,
		LateDecaySec: 2.65, LateDampHz: 3400, Width: 1.42} // decay 2.35->2.65 s, damp 2950->3400 Hz
}

func clampField(x, lo, hi, def float64) float64 {
	if x != x { // NaN
		return def
	}
	if x == 0 {
		return def
	}
	if x < lo {
		return lo
	}
	if x > hi {
		return hi
	}
	return x
}

func normalizeFieldConfig(cfg FieldConfig) FieldConfig {
	def := DefaultFieldConfig(cfg.View)
	out := FieldConfig{View: def.View}
	out.DistanceMeters = clampField(cfg.DistanceMeters, 0.25, 500, def.DistanceMeters)
	out.StandReturnGain = clampField(cfg.StandReturnGain, 0, 1.5, def.StandReturnGain)
	lateDecayHi := 1.6
	if out.View == FieldViewConcertHall {
		lateDecayHi = 3.0
	}
	out.LateDecaySec = clampField(cfg.LateDecaySec, 0.7, lateDecayHi, def.LateDecaySec)
	out.LateDampHz = clampField(cfg.LateDampHz, 400, 16000, def.LateDampHz)
	out.Width = clampField(cfg.Width, 0, 1.5, def.Width)
	return out
}

// fieldLineBaseLengths are the late FDN line lengths in frames at 48 kHz
// (the same settled lengths as the fx reverb network), scaled by sample rate.
var fieldLineBaseLengths = [8]int{1237, 1381, 1607, 1753, 1871, 2053, 2237, 2411}

// Concert Hall common-FDN readout signs (v27): sum to +2 across all 8 delay
// lines (verified max |R-L| <= 2.2 dB across 200-1500 Hz) with scale 0.28 so
// Concert Hall preserves strong uniform-mode hall sustain while combining all
// 8 lines into one pitch-balanced cloud before asymmetric allpass diffusion.
var fieldConcertReadoutSigns = [8]float32{1, 1, -1, 1, -1, 1, 1, -1}

const fieldConcertReadoutScale = 0.28

const fieldHadamardScale = 0.176776695 // 0.5 / sqrt(8), preserves exact per-channel RMS norm^2

// FieldBus renders listener-distance acoustics for one stereo dry pair: the
// direct sound passes with no predelay (only the distance gain and the
// one-pole air-absorption rolloff), discrete asymmetric stand returns arrive
// on a 35-110 ms delay line, and a separately damped eight-line feedback
// delay network supplies the late stadium field. All storage is allocated by
// NewFieldBus; ProcessSample, SetConfig and Reset do not allocate. A
// zero-value FieldBus passes its input through unchanged.
type FieldBus struct {
	sampleRate int
	cfg        FieldConfig

	distGain  float32
	airAlpha  float32 // one-pole air-absorption coefficient for the direct/feed path
	lateAlpha float32 // one-pole damping coefficient inside the FDN loops
	lateGain  float32 // late field output scale (view factor times stand gain)
	width     float32

	hallLow      [2]float32 // warm low-mid diffuse body (concert hall only)
	hallLowAlpha float32    // one-pole coefficient for hallLow (~900 Hz)

	hallMono      [2]float32 // <180 Hz component of (early+late) wet, concert only
	hallMonoAlpha float32    // one-pole coefficient for hallMono (~180 Hz)
	hallMidHP     [2]float32 // 180 Hz LR2 HP state on concert mid (quadrature match)
	hallMidLP     [2]float32 // 180 Hz LR2 LP state on concert mid (quadrature match)

	hallFdnLow     [8]float32 // <155 Hz state inside concert FDN feedback
	hallFdnHPAlpha float32    // one-pole coefficient for hallFdnLow (~155 Hz)

	// Asymmetric 2-stage Schroeder allpass diffuser (g=0.52) on the concert
	// late FDN output only: L/R delays differ (131/201 vs 138/212 frames) so
	// the two paths spread the upper partials while keeping their phase
	// separation small through the low strings and horns. Longer offsets
	// (24/44 frames) put a deep null in the mono sum around F sharp 4.
	hallAP0L  [131]float32
	hallAP0R  [138]float32
	hallAP1L  [201]float32
	hallAP1R  [212]float32
	hallAPIdx [4]int // 0:L stage0, 1:R stage0, 2:L stage1, 3:R stage1

	earlyLow   [2]float32 // stand-return lowpass state (warms the early taps)
	earlyAlpha float32    // one-pole coefficient for earlyLow (per-view cutoff)

	farLow   [2]float32 // far-bowl return lowpass state (FieldViewField only)
	farAlpha float32    // one-pole coefficient for farLow (farCut capped 2050 Hz)

	fieldLowMono      [2]float32 // cascaded 240 Hz HPF stages on (early+late) side, FieldViewField only
	fieldLowMonoAlpha float32    // one-pole coefficient for fieldLowMono (~240 Hz)
	fieldLateLowMono  [2]float32 // retained late-only <240 Hz state, FieldViewField only (reset; v26 side HPF supersedes)

	farHP      [2]float32     // far-bowl sub-bass highpass state (FieldViewField only)
	farHPAlpha float32        // one-pole coefficient for farHP (~220 Hz)
	farAP0     [2][43]float32 // far-bowl Schroeder allpass diffuser, stage 0
	farAP1     [2][73]float32 // far-bowl Schroeder allpass diffuser, stage 1
	farAPIdx0  [2]int         // far allpass stage-0 write indices
	farAPIdx1  [2]int         // far allpass stage-1 write indices

	earlyBuf   [2][]float32
	farBuf     [2][]float32 // brass-dominated far-bowl ring (FieldViewField)
	earlyHead  int
	tapFramesL [FieldEarlyTapCount]int
	tapFramesR [FieldEarlyTapCount]int
	tapGainL   [FieldEarlyTapCount]float32
	tapGainR   [FieldEarlyTapCount]float32

	farTapFramesL [fieldFarTapCount]int
	farTapFramesR [fieldFarTapCount]int
	farTapGainL   [fieldFarTapCount]float32
	farTapGainR   [fieldFarTapCount]float32

	airLow [2]float32

	battAirLow [2]float32 // battery air-path state for split wet (FieldViewField)

	fdnBuf  [8][]float32
	fdnIdx  [8]int
	fdnGain [8]float32
	fdnLow  [8]float32
}

func fieldSampleRate(sampleRate int) int {
	if sampleRate < 8000 || sampleRate > 192000 {
		return 48000
	}
	return sampleRate
}

// NewFieldBus allocates all delay storage for sampleRate and applies cfg.
func NewFieldBus(sampleRate int, cfg FieldConfig) *FieldBus {
	sr := fieldSampleRate(sampleRate)
	b := &FieldBus{sampleRate: sr}
	earlyLen := int(0.350*float64(sr)) + 2
	for ch := range b.earlyBuf {
		b.earlyBuf[ch] = make([]float32, earlyLen)
	}
	for ch := range b.farBuf {
		b.farBuf[ch] = make([]float32, earlyLen)
	}
	for line, base := range fieldLineBaseLengths {
		frames := int(float64(base) * float64(sr) / 48000)
		if frames < 16 {
			frames = 16
		}
		b.fdnBuf[line] = make([]float32, frames)
	}
	b.SetConfig(cfg)
	b.Reset()
	return b
}

// Config returns the effective (normalised) configuration in use.
func (b *FieldBus) Config() FieldConfig { return b.cfg }

// SampleRate returns the sample rate the bus was built for (48000 for a
// zero-value bus).
func (b *FieldBus) SampleRate() int {
	if b.sampleRate == 0 {
		return 48000
	}
	return b.sampleRate
}

// SetConfig applies cfg immediately, recomputing tap positions, gains and
// filter coefficients. It does not allocate and does not clear the delay
// lines, so it is safe between samples.
func (b *FieldBus) SetConfig(cfg FieldConfig) {
	b.cfg = normalizeFieldConfig(cfg)
	sr := float64(b.SampleRate())
	d := b.cfg.DistanceMeters
	if d < 1 {
		d = 1
	}
	// Inverse-distance scaling beyond one metre, as in Coefficients.
	b.distGain = float32(1 / d)
	// Air absorption: the one-pole cutoff falls as the listener recedes.
	cutoff := 20000 / (1 + float64(0.45*(d-1)))
	if cutoff < 700 {
		cutoff = 700
	}
	b.airAlpha = float32(1 - detmath.Exp(-6.283185307179586*cutoff/sr))
	b.lateAlpha = float32(1 - detmath.Exp(-6.283185307179586*b.cfg.LateDampHz/sr))
	stand := float32(b.cfg.StandReturnGain)
	lateFactor := float32(0.5)
	if b.cfg.View == FieldViewField {
		lateFactor = 1.56
	}
	if b.cfg.View == FieldViewConcertHall {
		lateFactor = 1.38 // concert lateFactor raised 1.25 -> 1.38
	}
	b.lateGain = stand * lateFactor
	b.width = float32(b.cfg.Width)
	b.hallLowAlpha = float32(1 - detmath.Exp(-6.283185307179586*900/sr))
	b.hallMonoAlpha = float32(1 - detmath.Exp(-6.283185307179586*180/sr))
	b.hallFdnHPAlpha = float32(1 - detmath.Exp(-6.283185307179586*155/sr))
	b.fieldLowMonoAlpha = float32(1 - detmath.Exp(-6.283185307179586*240/sr))
	earlyCut := 2900.0
	if b.cfg.View == FieldViewNearStand {
		earlyCut = 12000.0
	}
	if b.cfg.View == FieldViewConcertHall {
		earlyCut = 6500.0
	}
	b.earlyAlpha = float32(1 - detmath.Exp(-6.283185307179586*earlyCut/sr))
	farCut := 2050.0
	if b.cfg.LateDampHz < farCut {
		farCut = b.cfg.LateDampHz
	}
	b.farAlpha = float32(1 - detmath.Exp(-6.283185307179586*farCut/sr))
	b.farHPAlpha = float32(1 - detmath.Exp(-6.283185307179586*220/sr))
	for i := range b.tapFramesL {
		tapL := FieldEarlyTapMsL[i]
		tapR := FieldEarlyTapMsR[i]
		if b.cfg.View == FieldViewConcertHall {
			tapL = fieldConcertTapMsL[i]
			tapR = fieldConcertTapMsR[i]
		}
		b.tapFramesL[i] = int(tapL * 0.001 * sr)
		b.tapFramesR[i] = int(tapR * 0.001 * sr)
		b.tapGainL[i] = fieldEarlyGainL[i] * stand
		b.tapGainR[i] = fieldEarlyGainR[i] * stand
	}
	for i := range b.farTapFramesL {
		b.farTapFramesL[i] = int(fieldFarTapMsL[i] * 0.001 * sr)
		b.farTapFramesR[i] = int(fieldFarTapMsR[i] * 0.001 * sr)
		b.farTapGainL[i] = fieldFarGainL[i] * stand
		b.farTapGainR[i] = fieldFarGainR[i] * stand
	}
	for line, base := range fieldLineBaseLengths {
		frames := float64(base) * sr / 48000
		if frames < 16 {
			frames = 16
		}
		b.fdnGain[line] = float32(detmath.Pow(10, -3*frames/(b.cfg.LateDecaySec*sr)))
	}
}

// Reset clears every delay line and filter state.
func (b *FieldBus) Reset() {
	for ch := range b.earlyBuf {
		clear(b.earlyBuf[ch])
		b.airLow[ch] = 0
	}
	for ch := range b.farBuf {
		clear(b.farBuf[ch])
		b.battAirLow[ch] = 0
	}
	for line := range b.fdnBuf {
		clear(b.fdnBuf[line])
		b.fdnIdx[line] = 0
		b.fdnLow[line] = 0
	}
	b.hallLow = [2]float32{}
	b.hallMono = [2]float32{}
	b.hallMidHP = [2]float32{}
	b.hallMidLP = [2]float32{}
	b.hallFdnLow = [8]float32{} // <155 Hz concert FDN feedback state
	b.hallAP0L = [131]float32{}
	b.hallAP0R = [138]float32{}
	b.hallAP1L = [201]float32{}
	b.hallAP1R = [212]float32{}
	b.hallAPIdx = [4]int{}
	b.fieldLowMono = [2]float32{}
	b.fieldLateLowMono = [2]float32{}
	b.earlyLow = [2]float32{}
	b.farLow = [2]float32{}
	b.farHP = [2]float32{}
	b.farAP0 = [2][43]float32{}
	b.farAP1 = [2][73]float32{}
	b.farAPIdx0 = [2]int{}
	b.farAPIdx1 = [2]int{}
	b.earlyHead = 0
}

// ProcessSample renders one frame. The direct path has zero predelay: the
// first output sample already carries the direct transient (distance gain and
// air rolloff only). The same air-filtered feed drives the stand-return taps
// and, through the Householder-mixed FDN, the separately damped late field,
// whose lowpass darkens the tail while the discrete returns stay crisp.
func (b *FieldBus) ProcessSample(dryL, dryR float32) (float32, float32) {
	if b.sampleRate == 0 || len(b.earlyBuf[0]) == 0 {
		return dryL, dryR
	}
	in := [2]float32{dryL, dryR}
	var feed [2]float32
	for ch := 0; ch < 2; ch++ {
		b.airLow[ch] = subnormal.Flush(b.airLow[ch] + float32((in[ch]-b.airLow[ch])*b.airAlpha))
		feed[ch] = float32(b.airLow[ch] * b.distGain)
	}
	wetL, wetR := b.processWet(feed[0], feed[1])
	outL := float32(feed[0] + wetL)
	outR := float32(feed[1] + wetR)
	return outL, outR
}

// processWet renders the wet stadium field (discrete stand returns plus the
// late FDN, width-processed) for one air-filtered, distance-gained feed
// frame. It writes the feed into the early ring and the FDN exactly as
// ProcessSample does; callers add the feed themselves if they want the
// direct path. It does not allocate.
func (b *FieldBus) processWet(feedL, feedR float32) (wetL, wetR float32) {
	return b.processWetSplit(feedL, feedR, 0, 0)
}

// processWetSplit is processWet with separate brass and battery feeds:
// both keep the 35-110 ms near-stand reflections (earlyBuf), but in
// FieldViewField only brass (plus 0.06*battery for a tiny continuous
// presence) drives the discrete 174-336 ms far bowl (farBuf), so battery
// keeps no discrete rimshot echo while brass gains the full diffused bowl.
// It does not allocate.
func (b *FieldBus) processWetSplit(brassL, brassR, battL, battR float32) (wetL, wetR float32) {
	if b.sampleRate == 0 || len(b.earlyBuf[0]) == 0 {
		return 0, 0
	}
	brass := [2]float32{brassL, brassR}
	batt := [2]float32{battL, battR}
	feed := [2]float32{brassL + battL, brassR + battR}
	head := b.earlyHead
	earlyLen := len(b.earlyBuf[0])
	farLen := earlyLen
	if len(b.farBuf[0]) > 0 {
		farLen = len(b.farBuf[0])
	}
	b.earlyBuf[0][head] = feed[0]
	b.earlyBuf[1][head] = feed[1]
	if len(b.farBuf[0]) > 0 {
		b.farBuf[0][head] = brass[0] + float32(0.16*batt[0])
		b.farBuf[1][head] = brass[1] + float32(0.16*batt[1])
	}
	var earlyL, earlyR float32
	for i := 0; i < FieldEarlyTapCount; i++ {
		atL := head - b.tapFramesL[i]
		if atL < 0 {
			atL += earlyLen
		}
		atR := head - b.tapFramesR[i]
		if atR < 0 {
			atR += earlyLen
		}
		earlyL += float32(b.earlyBuf[0][atL] * b.tapGainL[i])
		earlyR += float32(b.earlyBuf[1][atR] * b.tapGainR[i])
	}
	if b.earlyAlpha > 0 && b.earlyAlpha < 0.999 {
		b.earlyLow[0] = subnormal.Flush(float32(float64(b.earlyLow[0]) + float64(float64(b.earlyAlpha)*(float64(earlyL)-float64(b.earlyLow[0])))))
		earlyL = b.earlyLow[0]
		b.earlyLow[1] = subnormal.Flush(float32(float64(b.earlyLow[1]) + float64(float64(b.earlyAlpha)*(float64(earlyR)-float64(b.earlyLow[1])))))
		earlyR = b.earlyLow[1]
	}
	// Far stadium-bowl returns (174-336 ms), FieldViewField only: read the
	// brass-dominated far ring at the far taps before head advances,
	// cross-feeding the opposite channel strongly (0.38*same +
	// 0.62*opposite) so the far side of the bowl answers a one-sided
	// source, then darken them through their own farCut one-pole so they
	// sit audibly behind the brighter 35-110 ms near-stand returns. The
	// right taps lead by 8 ms with ~1.1 dB more gain (see fieldFarTapMsR):
	// brass sits predominantly stage-left/centre, so the angled opposite
	// wall answers stage-right first before wrapping across the left.
	var farL, farR float32
	if b.cfg.View == FieldViewField {
		for i := 0; i < fieldFarTapCount; i++ {
			atL := head - b.farTapFramesL[i]
			if atL < 0 {
				atL += farLen
			}
			atR := head - b.farTapFramesR[i]
			if atR < 0 {
				atR += farLen
			}
			if len(b.farBuf[0]) > 0 {
				farL += float32((float32(0.38*b.farBuf[0][atL]) + float32(0.62*b.farBuf[1][atL])) * b.farTapGainL[i])
				farR += float32((float32(0.38*b.farBuf[1][atR]) + float32(0.62*b.farBuf[0][atR])) * b.farTapGainR[i])
			} else {
				farL += float32((float32(0.38*b.earlyBuf[0][atL]) + float32(0.62*b.earlyBuf[1][atL])) * b.farTapGainL[i])
				farR += float32((float32(0.38*b.earlyBuf[1][atR]) + float32(0.62*b.earlyBuf[0][atR])) * b.farTapGainR[i])
			}
		}
		if b.farAlpha > 0 && b.farAlpha < 0.999 {
			b.farLow[0] = subnormal.Flush(float32(float64(b.farLow[0]) + float64(float64(b.farAlpha)*(float64(farL)-float64(b.farLow[0])))))
			farL = b.farLow[0]
			b.farLow[1] = subnormal.Flush(float32(float64(b.farLow[1]) + float64(float64(b.farAlpha)*(float64(farR)-float64(b.farLow[1])))))
			farR = b.farLow[1]
		}
		// 220 Hz one-pole highpass strips sub-bass from the far bowl so the
		// distant return does not muddy <120 Hz fundamentals in mono.
		if b.farHPAlpha > 0 && b.farHPAlpha < 0.999 {
			b.farHP[0] = subnormal.Flush(b.farHP[0] + float32((farL-b.farHP[0])*b.farHPAlpha))
			farL -= b.farHP[0]
			b.farHP[1] = subnormal.Flush(b.farHP[1] + float32((farR-b.farHP[1])*b.farHPAlpha))
			farR -= b.farHP[1]
		}
		// Two-stage Schroeder allpass diffuser (g=0.58, delays 43 and 73)
		// smears the sharp rimshot copies; blending 15% of the raw far signal
		// back preserves positive leading-tap polarity for mono fold.
		{
			raw := [2]float32{farL, farR}
			var diff [2]float32
			for ch := 0; ch < 2; ch++ {
				v := raw[ch]
				d0 := b.farAP0[ch][b.farAPIdx0[ch]]
				y0 := float32(float32(-0.58*v) + d0)
				b.farAP0[ch][b.farAPIdx0[ch]] = subnormal.Flush(v + float32(0.58*y0))
				b.farAPIdx0[ch]++
				if b.farAPIdx0[ch] == len(b.farAP0[ch]) {
					b.farAPIdx0[ch] = 0
				}
				d1 := b.farAP1[ch][b.farAPIdx1[ch]]
				y1 := float32(float32(-0.58*y0) + d1)
				b.farAP1[ch][b.farAPIdx1[ch]] = subnormal.Flush(y0 + float32(0.58*y1))
				b.farAPIdx1[ch]++
				if b.farAPIdx1[ch] == len(b.farAP1[ch]) {
					b.farAPIdx1[ch] = 0
				}
				diff[ch] = y1
			}
			farL = subnormal.Flush(float32(float32(0.15*raw[0]) + float32(0.85*diff[0])))
			farR = subnormal.Flush(float32(float32(0.15*raw[1]) + float32(0.85*diff[1])))
		}
	}
	far := [2]float32{farL, farR}
	early := [2]float32{earlyL, earlyR}
	head++
	if head == earlyLen {
		head = 0
	}
	b.earlyHead = head

	// Late field: read all taps first, then write the damped, mixed feedback
	// plus a quarter of the feed (even lines left, odd lines right). In the
	// concert hall both the direct feed and the shoebox early reflections
	// drive the FDN, so the hall blooms behind the dry signal and lingers
	// after cutoff.
	var taps [8]float32
	var sum float32
	for line := 0; line < 8; line++ {
		taps[line] = b.fdnBuf[line][b.fdnIdx[line]]
		sum += taps[line]
	}
	feedMono := float32(0.5 * (feed[0] + feed[1]))
	earlyMono := float32(0.5 * (early[0] + early[1]))
	farMono := float32(0.5 * (far[0] + far[1]))
	var lateL, lateR, lateSum float32
	for line := 0; line < 8; line++ {
		feedback := float32(taps[line] - float32(0.25*sum))
		if b.cfg.View == FieldViewConcertHall && b.hallFdnHPAlpha > 0 && b.hallFdnHPAlpha < 0.999 {
			// Gently strip <155 Hz inside the concert feedback loop so
			// 87/131 Hz bass residue clears while the 350 Hz-2.4 kHz
			// hall bloom (well above the one-pole) keeps recirculating.
			b.hallFdnLow[line] = subnormal.Flush(b.hallFdnLow[line] + float32((feedback-b.hallFdnLow[line])*b.hallFdnHPAlpha))
			feedback -= float32(0.10 * b.hallFdnLow[line])
		}
		b.fdnLow[line] = subnormal.Flush(b.fdnLow[line] + float32((feedback-b.fdnLow[line])*b.lateAlpha))
		inject := float32(feed[line&1] * 0.25)
		if b.cfg.View == FieldViewField {
			farFeed := float32(float32(0.52*farMono) + float32(0.48*far[line&1]))
			inject = float32(0.26 * (float32(0.88*brass[line&1]) + float32(0.26*batt[line&1]) + float32(0.44*early[line&1]) + float32(0.68*farFeed)))
		}
		if b.cfg.View == FieldViewConcertHall {
			inject = float32(0.24 * (feedMono + float32(0.55*earlyMono)))
		}
		b.fdnBuf[line][b.fdnIdx[line]] = float32(inject + float32(b.fdnLow[line]*b.fdnGain[line]))
		b.fdnIdx[line]++
		if b.fdnIdx[line] == len(b.fdnBuf[line]) {
			b.fdnIdx[line] = 0
		}
		if b.cfg.View == FieldViewConcertHall {
			lateSum += float32(fieldConcertReadoutSigns[line] * taps[line])
		} else if line&1 == 0 {
			lateL += taps[line]
		} else {
			lateR += taps[line]
		}
	}
	if b.cfg.View == FieldViewConcertHall {
		lateCommon := float32(float32(lateSum*fieldConcertReadoutScale) * b.lateGain)
		lateL, lateR = lateCommon, lateCommon
	} else {
		lateL = float32(float32(lateL*0.25) * b.lateGain)
		lateR = float32(float32(lateR*0.25) * b.lateGain)
	}

	if b.cfg.View == FieldViewConcertHall {
		// Two-stage Schroeder allpass diffuser (g=0.52) on the late FDN
		// output only. Each allpass has flat magnitude, so
		// late energy/decay are preserved; <180 Hz side is stripped by the
		// hallMono cascaded HPF below, keeping the opening mono core intact.
		{
			d0 := b.hallAP0L[b.hallAPIdx[0]]
			y0 := float32(float32(-0.52*lateL) + d0)
			b.hallAP0L[b.hallAPIdx[0]] = subnormal.Flush(lateL + float32(0.52*y0))
			b.hallAPIdx[0]++
			if b.hallAPIdx[0] == len(b.hallAP0L) {
				b.hallAPIdx[0] = 0
			}
			d1 := b.hallAP1L[b.hallAPIdx[2]]
			y1 := float32(float32(-0.52*y0) + d1)
			b.hallAP1L[b.hallAPIdx[2]] = subnormal.Flush(y0 + float32(0.52*y1))
			b.hallAPIdx[2]++
			if b.hallAPIdx[2] == len(b.hallAP1L) {
				b.hallAPIdx[2] = 0
			}
			lateL = subnormal.Flush(y1)
		}
		{
			d0 := b.hallAP0R[b.hallAPIdx[1]]
			y0 := float32(float32(-0.52*lateR) + d0)
			b.hallAP0R[b.hallAPIdx[1]] = subnormal.Flush(lateR + float32(0.52*y0))
			b.hallAPIdx[1]++
			if b.hallAPIdx[1] == len(b.hallAP0R) {
				b.hallAPIdx[1] = 0
			}
			d1 := b.hallAP1R[b.hallAPIdx[3]]
			y1 := float32(float32(-0.52*y0) + d1)
			b.hallAP1R[b.hallAPIdx[3]] = subnormal.Flush(y0 + float32(0.52*y1))
			b.hallAPIdx[3]++
			if b.hallAPIdx[3] == len(b.hallAP1R) {
				b.hallAPIdx[3] = 0
			}
			lateR = subnormal.Flush(y1)
		}
	}

	if b.cfg.View == FieldViewField {
		// Field view: keep full directional width on near-stand reflections,
		// wide lateral width on far-bowl returns (0.92), and restored
		// width on the late FDN (0.42). Apply the 240 Hz 2-pole HPF to
		// eSide (stand-tap 196 Hz phase opposition on Quad 4) while letting
		// lSide keep late stereo width on pitched ensemble tails.
		farWidth := b.width
		if farWidth > 0.86 {
			farWidth = 0.86
		}
		lateWidth := b.width
		if lateWidth > 0.42 {
			lateWidth = 0.42
		}
		eMid := float32((earlyL + earlyR) * 0.5)
		eSide := float32(float32((earlyL-earlyR)*0.5) * b.width)
		fMid := float32((farL + farR) * 0.5)
		fSide := float32(float32((farL-farR)*0.5) * farWidth)
		lMid := float32((lateL + lateR) * 0.5)
		lSide := float32(float32((lateL-lateR)*0.5) * lateWidth)
		eSideHP := eSide
		if b.fieldLowMonoAlpha > 0 && b.fieldLowMonoAlpha < 0.999 {
			b.fieldLowMono[0] = subnormal.Flush(b.fieldLowMono[0] + float32((eSide-b.fieldLowMono[0])*b.fieldLowMonoAlpha))
			s1 := eSide - b.fieldLowMono[0]
			b.fieldLowMono[1] = subnormal.Flush(b.fieldLowMono[1] + float32((s1-b.fieldLowMono[1])*b.fieldLowMonoAlpha))
			eSideHP = s1 - b.fieldLowMono[1]
		}
		sideEL := float32(float64(eSideHP) + float64(0.85*float64(lSide)))
		return float32(eMid + fMid + lMid + sideEL + fSide), float32(eMid + fMid + lMid - sideEL - fSide)
	}

	wetL = float32(earlyL + farL + lateL)
	wetR = float32(earlyR + farR + lateR)
	mid := float32((wetL + wetR) * 0.5)
	side := float32(float32((wetL-wetR)*0.5) * b.width)
	// Phase-matched 180 Hz 2-pole LR2 crossover on Concert Hall mid and side
	// (v27): both s2 = HP2(rawSide) and mid_ap = HP2(mid) - LP2(mid) have
	// identical phase at every frequency, keeping the asymmetric AP-diffused
	// mid and side in exact 90 degree quadrature (no L/R pitch tilt) while
	// <180 Hz timpani stay mono-coherent.
	if b.cfg.View == FieldViewConcertHall {
		if b.hallMonoAlpha > 0 && b.hallMonoAlpha < 0.999 {
			rawSide := float32((wetL - wetR) * 0.5)
			b.hallMono[0] = subnormal.Flush(b.hallMono[0] + float32((rawSide-b.hallMono[0])*b.hallMonoAlpha))
			s1 := rawSide - b.hallMono[0]
			b.hallMono[1] = subnormal.Flush(b.hallMono[1] + float32((s1-b.hallMono[1])*b.hallMonoAlpha))
			s2 := s1 - b.hallMono[1]

			b.hallMidHP[0] = subnormal.Flush(b.hallMidHP[0] + float32((mid-b.hallMidHP[0])*b.hallMonoAlpha))
			m1 := mid - b.hallMidHP[0]
			b.hallMidHP[1] = subnormal.Flush(b.hallMidHP[1] + float32((m1-b.hallMidHP[1])*b.hallMonoAlpha))
			mHP := m1 - b.hallMidHP[1]

			b.hallMidLP[0] = subnormal.Flush(b.hallMidLP[0] + float32((mid-b.hallMidLP[0])*b.hallMonoAlpha))
			b.hallMidLP[1] = subnormal.Flush(b.hallMidLP[1] + float32((b.hallMidLP[0]-b.hallMidLP[1])*b.hallMonoAlpha))
			mLP := b.hallMidLP[1]

			mid = mHP - mLP
			side = float32(float64(s2) * float64(b.width) * 0.62)
		}
	}
	return float32(mid + side), float32(mid - side)
}

// RankGroup identifies a placement rank (section row) on the stage.
type RankGroup int

var (
	errInvalidSectionSampleRate   = errors.New("invalid section stage sample rate")
	errInvalidSectionDriveLatency = errors.New("invalid section stage drive latency")
	errInvalidSectionSeatGroup    = errors.New("invalid section stage seat group")
)

const (
	RankLead RankGroup = iota
	RankInner
	RankLow
	RankBattery
	RankGroupCount = 4
)

// SeatConfig describes one rank's placement. Zero-valued DistanceMeters and
// EarlyGain select per-rank defaults (zero-as-default parameters), so a zero
// SeatConfig is a usable, unmuted seat. ExplicitMute is the exception: it is
// a bool precisely because no numeric zero can express an explicit mute.
// Pan is clamped to [-1, 1] (0 = centre), BellAngleDeg to [0, 90] degrees
// (0 = on axis) and HighShelfDB to [-12, 12] dB (0 = no shelf).
type SeatConfig struct {
	Group          RankGroup
	DistanceMeters float64
	Pan            float64
	BellAngleDeg   float64
	ExplicitMute   bool
	EarlyGain      float64
	HighShelfDB    float64
}

// DefaultBandFieldConfig returns the stadium field configuration for a
// marching-band stage: a listener in the field (FieldViewField) at band
// distance, with stand returns and a damped 1.58 s late field
// carrying genuine distance bite-loss and sparse open-air echoes.
func DefaultBandFieldConfig() FieldConfig {
	return FieldConfig{View: FieldViewField, DistanceMeters: 14.0, StandReturnGain: 0.94, LateDecaySec: 1.58, LateDampHz: 2350, Width: 1.46}
}

// DefaultBandSeats returns the populated marching-band seat placement: the
// four ranks spread across the stage (non-centre pans), at increasing
// distances with per-rank bell angle, high shelf and early gain, so no
// rank sits dead-centre mono.
func DefaultBandSeats() [RankGroupCount]SeatConfig {
	return [RankGroupCount]SeatConfig{
		{Group: RankLead, DistanceMeters: 3.2, Pan: -0.58, BellAngleDeg: 6, HighShelfDB: 1.0, EarlyGain: 0.95},
		{Group: RankInner, DistanceMeters: 4.8, Pan: 0.56, BellAngleDeg: 22, HighShelfDB: -0.5, EarlyGain: 1.05},
		{Group: RankLow, DistanceMeters: 6.4, Pan: -0.34, BellAngleDeg: 28, HighShelfDB: -1.5, EarlyGain: 1.10},
		{Group: RankBattery, DistanceMeters: 8.5, Pan: 0.44, BellAngleDeg: 14, HighShelfDB: 0.2, EarlyGain: 1.20},
	}
}

// DefaultOrchestraSeats returns canonical symphonic seating: violins
// (Lead) left and near, violas (Inner) right, low brass/basses (Low)
// right-centre and further back, percussion/timpani (Battery) left-centre
// at the back. Bell/shelf/early defaults keep every seat usable and
// unmuted.
func DefaultOrchestraSeats() [RankGroupCount]SeatConfig {
	return [RankGroupCount]SeatConfig{
		{Group: RankLead, DistanceMeters: 2.5, Pan: -0.52, BellAngleDeg: 8, HighShelfDB: 0.0, EarlyGain: 1.0},
		{Group: RankInner, DistanceMeters: 3.5, Pan: 0.44, BellAngleDeg: 18, HighShelfDB: 0.0, EarlyGain: 1.0},
		{Group: RankLow, DistanceMeters: 5.5, Pan: 0.22, BellAngleDeg: 20, HighShelfDB: -0.8, EarlyGain: 0.95},
		{Group: RankBattery, DistanceMeters: 7.0, Pan: -0.28, BellAngleDeg: 14, HighShelfDB: 0.5, EarlyGain: 1.05},
	}
}

// maxEarlyFrames is the fixed length of the shared early ring. At 48 kHz it
// spans far more than the 22 ms ground-row tap range; at the highest sample
// rates taps beyond the ring are dropped rather than the ring growing.
const maxEarlyFrames = 4096

// sectionGroundTapMs / sectionGroundTapGain are the per-rank ground/row tap
// delays (relative to that rank's direct arrival) and gains. Delays are
// distinct per rank so each rank adds lateral high-band width by path
// length, never by inverting a channel. Gains are positive and the cross
// factor (sectionTapCross) is attenuated.
var (
	sectionGroundTapMs = [RankGroupCount][3]float64{
		{4, 9, 15},
		{6, 12, 19},
		{5, 11, 17},
		{8, 14, 22},
	}
	sectionGroundTapGain = [RankGroupCount][3]float32{
		{0.14, 0.10, 0.07},
		{0.13, 0.09, 0.06},
		{0.11, 0.08, 0.06},
		{0.10, 0.07, 0.05},
	}
)

const (
	sectionTapCross        = 0.35
	sectionWetScale        = 0.72 // shared FieldBus wet scale (stadium views)
	sectionWetScaleConcert = 0.82 // shared FieldBus wet scale (concert hall)
	sectionLowHz           = 140.0
	sectionLowHzConcert    = 185.0 // concert hall centres <185 Hz (opening timpani)
	sectionShelfHz         = 4500.0
	sectionSoundSpeed      = 343.0 // metres per second, for distance -> delay
	sectionMaxRelMs        = 10.0
	sectionSqrt2           = 1.4142135623730951
)

var sectionDefaultDistance = [RankGroupCount]float64{2, 3, 4.5, 6}

type sectionSeatState struct {
	delayFrames  int // total: drive latency + relative arrival delay
	panL, panR   float32
	shelfCoeff   float32
	earlyGain    float32
	muted        bool
	tapFrames    [3]int
	tapGain      [3]float32
	directScale  float32 // front-to-back stage depth: direct high-band scale
	wetSend      float32 // front-to-back stage depth: shared-field feed scale
	seatAirAlpha float32 // gentle per-rank air-absorption one-pole coefficient
}

// sectionDepth derives directScale and wetSend from a rank's distance:
// front rows (<=2 m) stay direct and crisp, middle ranks sit behind them,
// and rear ranks (>=8.5 m) sit physically deeper with a much higher wet
// send. Piecewise-linear between the anchors (2 m), (3.5 m), (6 m) and
// (8.5 m); values outside the anchor range clamp to the ends.
func sectionDepth(distance float64) (directScale, wetSend float64) {
	if distance <= 3.5 {
		t := 0.0
		if distance > 2 {
			t = (distance - 2) / 1.5
		}
		return 1 - float64(0.14*t), 0.56 + float64(0.58*t)
	}
	if distance <= 6 {
		t := (distance - 3.5) / 2.5
		return 0.86 - float64(0.20*t), 1.14 + float64(0.66*t)
	}
	t := (distance - 6) / 2.5
	if t > 1 {
		t = 1
	}
	return 0.66 - float64(0.12*t), 1.80 + float64(0.45*t)
}

// SectionStage places four rank groups on a stage in front of one shared
// stadium field. Each rank has a fixed arrival-delay ring (the shared drive
// latency plus a 0-10 ms delay derived from its distance relative to the
// nearest unmuted rank), a centred-below-140-Hz (<185 Hz in the concert
// hall) / constant-power-panned high
// band with a bell-angle high-shelf, and distinct 4-22 ms ground/row taps
// read from one shared stereo early ring. The summed high band also feeds
// one shared FieldBus, whose 35-110 ms stand returns and single late FDN
// supply the stand-return / late tail for every rank; there are no
// per-rank rear FDNs. Low fundamentals stay centred, width comes from
// distinct positive tap path lengths, and no channel is ever inverted.
// All storage is allocated by NewSectionStage; ProcessRanks,
// ProcessRanksBlock, SetSeat, SetFieldConfig and Reset do not allocate.
type SectionStage struct {
	sampleRate   int
	driveLatency int
	busCfg       FieldConfig
	field        *FieldBus

	seats [RankGroupCount]SeatConfig
	state [RankGroupCount]sectionSeatState

	arrivalBuf   [RankGroupCount][2][]float32
	arrivalHead  int
	maxRelFrames int

	earlyBuf  [2][]float32
	earlyHead int

	lowAlpha   float32 // 140 Hz (185 Hz concert hall) one-pole low/high split
	shelfAlpha float32 // shelf-band one-pole on the high component
	lowState   [RankGroupCount][2]float32
	shelfLow   [RankGroupCount][2]float32
	seatAirLow [RankGroupCount][2]float32 // per-rank air-absorption state
}

func normalizeSeatConfig(index int, cfg SeatConfig) SeatConfig {
	out := cfg
	if index >= 0 && index < RankGroupCount {
		out.Group = RankGroup(index)
	}
	defDist := 3.0
	if index >= 0 && index < RankGroupCount {
		defDist = sectionDefaultDistance[index]
	}
	out.DistanceMeters = clampField(cfg.DistanceMeters, 0.25, 500, defDist)
	out.Pan = cfg.Pan
	if out.Pan != out.Pan {
		out.Pan = 0
	}
	if out.Pan < -1 {
		out.Pan = -1
	}
	if out.Pan > 1 {
		out.Pan = 1
	}
	out.BellAngleDeg = cfg.BellAngleDeg
	if out.BellAngleDeg != out.BellAngleDeg {
		out.BellAngleDeg = 0
	}
	if out.BellAngleDeg < 0 {
		out.BellAngleDeg = 0
	}
	if out.BellAngleDeg > 90 {
		out.BellAngleDeg = 90
	}
	out.EarlyGain = cfg.EarlyGain
	if out.EarlyGain != out.EarlyGain || out.EarlyGain == 0 {
		out.EarlyGain = 1
	}
	if out.EarlyGain < 0 {
		out.EarlyGain = 0
	}
	if out.EarlyGain > 2 {
		out.EarlyGain = 2
	}
	out.HighShelfDB = cfg.HighShelfDB
	if out.HighShelfDB != out.HighShelfDB {
		out.HighShelfDB = 0
	}
	if out.HighShelfDB < -12 {
		out.HighShelfDB = -12
	}
	if out.HighShelfDB > 12 {
		out.HighShelfDB = 12
	}
	return out
}

// NewSectionStage allocates the arrival rings, the shared early ring and
// one shared FieldBus. seats is indexed by RankGroup. It returns an error
// for an out-of-range sample rate, a negative or oversized drive latency,
// or a seat whose Group is out of range.
func NewSectionStage(sampleRate int, seats [RankGroupCount]SeatConfig, busCfg FieldConfig, driveLatencyFrames int) (*SectionStage, error) {
	if sampleRate < 8000 || sampleRate > 192000 {
		return nil, errInvalidSectionSampleRate
	}
	if driveLatencyFrames < 0 || driveLatencyFrames > 4*sampleRate {
		return nil, errInvalidSectionDriveLatency
	}
	for _, seat := range seats {
		if seat.Group < RankLead || seat.Group >= RankGroupCount {
			return nil, errInvalidSectionSeatGroup
		}
	}
	sr := float64(sampleRate)
	s := &SectionStage{
		sampleRate:   sampleRate,
		driveLatency: driveLatencyFrames,
		busCfg:       normalizeFieldConfig(busCfg),
		field:        NewFieldBus(sampleRate, busCfg),
	}
	for i := range seats {
		s.seats[i] = normalizeSeatConfig(i, seats[i])
	}
	s.maxRelFrames = int(float64(sectionMaxRelMs*0.001*sr) + 0.5)
	ringLen := driveLatencyFrames + s.maxRelFrames + 2
	for g := range s.arrivalBuf {
		for ch := range s.arrivalBuf[g] {
			s.arrivalBuf[g][ch] = make([]float32, ringLen)
		}
	}
	for ch := range s.earlyBuf {
		s.earlyBuf[ch] = make([]float32, maxEarlyFrames)
	}
	s.lowAlpha = float32(1 - detmath.Exp(-6.283185307179586*sectionLowHz/sr))
	if s.busCfg.View == FieldViewConcertHall {
		s.lowAlpha = float32(1 - detmath.Exp(-6.283185307179586*sectionLowHzConcert/sr))
	}
	s.shelfAlpha = float32(1 - detmath.Exp(-6.283185307179586*sectionShelfHz/sr))
	s.recomputeSeats()
	s.Reset()
	return s, nil
}

// recomputeSeats derives delay, pan, shelf and tap state from the stored
// normalised seats. It does not allocate.
func (s *SectionStage) recomputeSeats() {
	sr := float64(s.SampleRate())
	// View-appropriate low/high split: the concert hall centres <185 Hz
	// so opening timpani fundamentals (87/131 Hz) stay mono-coherent;
	// stadium views centre <140 Hz. Re-derived here so a SetFieldConfig
	// view toggle takes effect immediately.
	lowHz := sectionLowHz
	if s.busCfg.View == FieldViewConcertHall {
		lowHz = sectionLowHzConcert
	}
	s.lowAlpha = float32(1 - detmath.Exp(-6.283185307179586*lowHz/sr))
	minDist := 0.0
	hasUnmuted := false
	for i := range s.seats {
		if !s.seats[i].ExplicitMute && (!hasUnmuted || s.seats[i].DistanceMeters < minDist) {
			minDist = s.seats[i].DistanceMeters
			hasUnmuted = true
		}
	}
	if s.maxRelFrames == 0 {
		s.maxRelFrames = int(float64(sectionMaxRelMs*0.001*sr) + 0.5)
	}
	for i := range s.seats {
		seat := s.seats[i]
		st := &s.state[i]
		relFrames := 0
		if hasUnmuted {
			relMs := (seat.DistanceMeters - minDist) / sectionSoundSpeed * 1000
			if relMs < 0 {
				relMs = 0
			}
			if relMs > sectionMaxRelMs {
				relMs = sectionMaxRelMs
			}
			relFrames = int(float64(relMs*0.001*sr) + 0.5)
			if relFrames > s.maxRelFrames {
				relFrames = s.maxRelFrames
			}
		}
		st.delayFrames = s.driveLatency + relFrames
		st.muted = seat.ExplicitMute
		st.earlyGain = float32(seat.EarlyGain)
		// Constant-power pan, scaled by sqrt(2) so a centred mono source
		// keeps unity gain in each channel (hard pan: sqrt(2) / 0).
		angle := (seat.Pan + 1) * 0.7853981633974483 // (pan+1)*pi/4
		st.panL = float32(sectionSqrt2 * detmath.Cos(angle))
		st.panR = float32(sectionSqrt2 * detmath.Sin(angle))
		// Bell-angle directivity: on axis (0 deg) the shelf applies in
		// full, at 90 deg it vanishes. Shelf is a one-pole blend:
		// out = high + coeff*(high - lowpass4500(high)).
		factor := detmath.Cos(seat.BellAngleDeg * 0.017453292519943295)
		if factor < 0 {
			factor = 0
		}
		effDB := seat.HighShelfDB * factor
		st.shelfCoeff = float32(detmath.Pow(10, effDB/20) - 1)
		for k := range st.tapFrames {
			st.tapFrames[k] = int(float64(sectionGroundTapMs[i][k]*0.001*sr) + 0.5)
			st.tapGain[k] = sectionGroundTapGain[i][k] * st.earlyGain
		}
		directScale, wetSend := sectionDepth(seat.DistanceMeters)
		st.directScale = float32(directScale)
		st.wetSend = float32(wetSend)
		// Field view only (V22/V23): keep battery echo-free in the
		// stadium field — scale its shared-field send by 0.76 (it no
		// longer slams the discrete far bowl, which is brass-fed via
		// farBuf at 0.06*battery) so it keeps healthy near-stand +
		// diffuse open-air FDN without any discrete 180-290 ms slap.
		// ConcertHall and NearStand are untouched.
		if s.busCfg.View == FieldViewField && i == int(RankBattery) {
			st.wetSend *= 0.76
		}
		// Gentle distance air absorption, as on the FieldBus direct path:
		// the cutoff falls with rank distance so rear ranks lose top-end
		// bite. Derived here (from NewSectionStage via recomputeSeats) so
		// SetSeat updates depth exactly like delay/pan/shelf.
		d := seat.DistanceMeters
		if d < 1 {
			d = 1
		}
		cutoff := 20000 / (1 + float64(0.45*(d-1)))
		if cutoff < 700 {
			cutoff = 700
		}
		st.seatAirAlpha = float32(1 - detmath.Exp(-6.283185307179586*cutoff/sr))
	}
}

// SampleRate returns the sample rate the stage was built for (48000 for a
// zero-value stage).
func (s *SectionStage) SampleRate() int {
	if s == nil || s.sampleRate == 0 {
		return 48000
	}
	return s.sampleRate
}

// DelayFrames returns the total arrival delay for group in frames: the
// drive latency plus the group's 0-10 ms relative delay (the nearest
// unmuted rank has a zero relative delay). An out-of-range group returns 0.
func (s *SectionStage) DelayFrames(group RankGroup) int {
	if s == nil || group < RankLead || group >= RankGroupCount {
		return 0
	}
	return s.state[group].delayFrames
}

// SetSeat replaces one rank's placement and recomputes its derived state.
// It does not allocate or clear the rings.
func (s *SectionStage) SetSeat(group RankGroup, cfg SeatConfig) {
	if s == nil || group < RankLead || group >= RankGroupCount {
		return
	}
	s.seats[group] = normalizeSeatConfig(int(group), cfg)
	s.recomputeSeats()
}

// SetFieldConfig applies cfg to the shared FieldBus tail. It does not
// allocate.
func (s *SectionStage) SetFieldConfig(cfg FieldConfig) {
	if s == nil {
		return
	}
	s.busCfg = normalizeFieldConfig(cfg)
	if s.field != nil {
		s.field.SetConfig(cfg)
	}
	// Re-derive seat state so the Field-view battery wet scaling (and
	// any view-dependent depth) follows a config toggle immediately.
	s.recomputeSeats()
}

// Reset clears every ring and filter state, including the shared FieldBus.
// It does not allocate.
func (s *SectionStage) Reset() {
	if s == nil {
		return
	}
	for g := range s.arrivalBuf {
		for ch := range s.arrivalBuf[g] {
			clear(s.arrivalBuf[g][ch])
		}
	}
	for ch := range s.earlyBuf {
		clear(s.earlyBuf[ch])
	}
	s.arrivalHead = 0
	s.earlyHead = 0
	for g := range s.lowState {
		s.lowState[g] = [2]float32{}
		s.shelfLow[g] = [2]float32{}
		s.seatAirLow[g] = [2]float32{}
	}
	if s.field != nil {
		s.field.Reset()
	}
}

// ProcessRanks renders one frame from the four rank pairs. Low (<140 Hz, <185 Hz concert)
// components are centred in both outputs; high components carry the
// constant-power pan and bell shelf. Ground/row taps (4-22 ms, positive,
// cross-attenuated) and the shared stand-return/late field are added from
// the high band only, so low fundamentals keep a clean direct path. It
// does not allocate.
func (s *SectionStage) ProcessRanks(in [RankGroupCount][2]float32) (float32, float32) {
	if s == nil || len(s.earlyBuf[0]) == 0 || len(s.arrivalBuf[0][0]) == 0 {
		var l, r float32
		for g := range in {
			if s != nil && g < len(s.state) && !s.state[g].muted {
				l += in[g][0]
				r += in[g][1]
			} else if s == nil {
				l += in[g][0]
				r += in[g][1]
			}
		}
		return l, r
	}
	return s.processRanksFrame(in)
}

func (s *SectionStage) processRanksFrame(in [RankGroupCount][2]float32) (float32, float32) {
	arrHead := s.arrivalHead
	arrLen := len(s.arrivalBuf[0][0])
	var lowCenter float32
	var highL, highR float32
	var wetFeedL, wetFeedR float32
	var brassWet, battWet [2]float32
	for g := RankGroupCount - 1; g >= 0; g-- {
		st := &s.state[g]
		var wL, wR float32
		if !st.muted {
			wL, wR = in[g][0], in[g][1]
		}
		s.arrivalBuf[g][0][arrHead] = wL
		s.arrivalBuf[g][1][arrHead] = wR
		readAt := arrHead - st.delayFrames
		if readAt < 0 {
			readAt += arrLen
		}
		d := [2]float32{s.arrivalBuf[g][0][readAt], s.arrivalBuf[g][1][readAt]}
		var high [2]float32
		for ch := 0; ch < 2; ch++ {
			s.lowState[g][ch] += float32((d[ch] - s.lowState[g][ch]) * s.lowAlpha)
			low := s.lowState[g][ch]
			h := d[ch] - low
			s.shelfLow[g][ch] += float32((h - s.shelfLow[g][ch]) * s.shelfAlpha)
			hf := h - s.shelfLow[g][ch]
			high[ch] = h + float32(st.shelfCoeff*hf)
		}
		if st.muted {
			continue
		}
		lowCenter += float32((s.lowState[g][0] + s.lowState[g][1]) * 0.5)
		var airHigh [2]float32
		for ch := 0; ch < 2; ch++ {
			if st.seatAirAlpha > 0 && st.seatAirAlpha < 0.999 {
				s.seatAirLow[g][ch] = subnormal.Flush(s.seatAirLow[g][ch] + float32((high[ch]-s.seatAirLow[g][ch])*st.seatAirAlpha))
				airHigh[ch] = s.seatAirLow[g][ch]
			} else {
				airHigh[ch] = high[ch]
			}
		}
		highL += float32(airHigh[0] * st.panL * st.directScale)
		highR += float32(airHigh[1] * st.panR * st.directScale)
		wetFeedL += float32(airHigh[0] * st.panL * st.wetSend)
		wetFeedR += float32(airHigh[1] * st.panR * st.wetSend)
		if g == int(RankBattery) {
			battWet[0] += float32(airHigh[0] * st.panL * st.wetSend)
			battWet[1] += float32(airHigh[1] * st.panR * st.wetSend)
		} else {
			brassWet[0] += float32(airHigh[0] * st.panL * st.wetSend)
			brassWet[1] += float32(airHigh[1] * st.panR * st.wetSend)
		}
	}
	arrHead++
	if arrHead == arrLen {
		arrHead = 0
	}
	s.arrivalHead = arrHead

	// Shared early ring: store the summed high band, then read each rank's
	// distinct ground/row taps (positive gains, attenuated cross-feed).
	earlyHead := s.earlyHead
	earlyLen := len(s.earlyBuf[0])
	s.earlyBuf[0][earlyHead] = highL
	s.earlyBuf[1][earlyHead] = highR
	var tapL, tapR float32
	for g := 0; g < RankGroupCount; g++ {
		st := &s.state[g]
		if st.muted {
			continue
		}
		for k := 0; k < 3; k++ {
			frames := st.tapFrames[k]
			if frames <= 0 || frames >= earlyLen {
				continue
			}
			at := earlyHead - frames
			if at < 0 {
				at += earlyLen
			}
			srcL := s.earlyBuf[0][at]
			srcR := s.earlyBuf[1][at]
			gain := st.tapGain[k]
			cross := float32(sectionTapCross) * gain
			tapL += float32(float32(gain*srcL) + float32(cross*srcR))
			tapR += float32(float32(cross*srcL) + float32(gain*srcR))
		}
	}
	earlyHead++
	if earlyHead == earlyLen {
		earlyHead = 0
	}
	s.earlyHead = earlyHead

	// One shared stand-return / late field for all ranks. Drive the
	// field's air path directly (without its distGain: the rank direct
	// signals above are not distance-attenuated either, so attenuating
	// only the wet feed would bury the returns) and take only the wet
	// return: ProcessSample would add the direct feed a second time on
	// top of the high band added below.
	var wetL, wetR float32
	wetScale := float32(sectionWetScale)
	if s.field != nil {
		if s.busCfg.View == FieldViewField {
			// Brass (lead/inner/low) and battery feed the shared field
			// separately: brass drives the discrete far bowl, battery
			// only at 0.06 (inside processWetSplit), each through its
			// own air-absorption state.
			s.field.airLow[0] = subnormal.Flush(s.field.airLow[0] + float32((brassWet[0]-s.field.airLow[0])*s.field.airAlpha))
			s.field.airLow[1] = subnormal.Flush(s.field.airLow[1] + float32((brassWet[1]-s.field.airLow[1])*s.field.airAlpha))
			s.field.battAirLow[0] = subnormal.Flush(s.field.battAirLow[0] + float32((battWet[0]-s.field.battAirLow[0])*s.field.airAlpha))
			s.field.battAirLow[1] = subnormal.Flush(s.field.battAirLow[1] + float32((battWet[1]-s.field.battAirLow[1])*s.field.airAlpha))
			wetL, wetR = s.field.processWetSplit(s.field.airLow[0], s.field.airLow[1], s.field.battAirLow[0], s.field.battAirLow[1])
		} else {
			s.field.airLow[0] = subnormal.Flush(s.field.airLow[0] + float32((wetFeedL-s.field.airLow[0])*s.field.airAlpha))
			s.field.airLow[1] = subnormal.Flush(s.field.airLow[1] + float32((wetFeedR-s.field.airLow[1])*s.field.airAlpha))
			feedL := s.field.airLow[0]
			feedR := s.field.airLow[1]
			if s.busCfg.View == FieldViewConcertHall {
				wetScale = float32(sectionWetScaleConcert)
			}
			wetL, wetR = s.field.processWet(feedL, feedR)
		}
	}
	outL := lowCenter + highL + tapL + float32(wetScale*wetL)
	outR := lowCenter + highR + tapR + float32(wetScale*wetR)
	return outL, outR
}

// ProcessRanksBlock renders the block frame by frame, treating missing
// input frames as silence and writing at most to the shorter output slice.
// It does not allocate.
func (s *SectionStage) ProcessRanksBlock(in [RankGroupCount][2][]float32, outL, outR []float32) {
	if s == nil {
		return
	}
	n := len(outL)
	if len(outR) < n {
		n = len(outR)
	}
	for i := 0; i < n; i++ {
		var frame [RankGroupCount][2]float32
		for g := 0; g < RankGroupCount; g++ {
			if i < len(in[g][0]) {
				frame[g][0] = in[g][0][i]
			}
			if i < len(in[g][1]) {
				frame[g][1] = in[g][1][i]
			}
		}
		outL[i], outR[i] = s.ProcessRanks(frame)
	}
	for i := n; i < len(outL); i++ {
		outL[i] = 0
	}
	for i := n; i < len(outR); i++ {
		outR[i] = 0
	}
}
