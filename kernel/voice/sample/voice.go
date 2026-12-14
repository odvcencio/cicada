// Package sample plays caller-owned mono or stereo PCM with bounded voices.
// One audio owner must call its methods. PCM must remain immutable and alive
// until every voice and its release have finished; no asset I/O is performed.
package sample

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"

	"m31labs.dev/cicada/kernel/expression"
)

type Error string

func (e Error) Error() string { return string(e) }

// Region uses planar PCM and absolute, exclusive frame bounds. An empty Right
// means mono, duplicated into both outputs. Loop bounds are inside Start:End.
type Region struct {
	Left, Right        []float32
	SampleRate         int
	RootKey            uint8
	Start, End         int
	LoopStart, LoopEnd int
	Loop               bool
	// Crossfade is a source-frame overlap at the end of a sustain loop.
	// Wrapping skips the overlapped head so each source frame sounds once.
	Crossfade int
}

func (r Region) Validate() error {
	if r.SampleRate < 8000 || r.SampleRate > 192000 || r.RootKey > 127 {
		return validationError("sample rate or root key is out of range")
	}
	if r.Start < 0 || r.End <= r.Start || r.End > len(r.Left) || r.End > 1<<30 ||
		(len(r.Right) != 0 && len(r.Right) != len(r.Left)) {
		return validationError("sample region bounds or channel lengths are invalid")
	}
	if r.Loop && (r.LoopStart < r.Start || r.LoopEnd > r.End || r.LoopStart >= r.LoopEnd) {
		return validationError("sample loop bounds are invalid")
	}
	if r.Crossfade < 0 || r.Crossfade > 0 && (!r.Loop || r.Crossfade > (r.LoopEnd-r.LoopStart)/2) {
		return validationError("sample loop crossfade is invalid")
	}
	return nil
}

// Params fixes pitch at NoteOn. Use SetGainTarget for live gain smoothing.
type Params struct {
	Gain, FineTuneCents float64
}

func DefaultParams() Params { return Params{Gain: 1} }

func (p Params) Validate() error {
	if math.IsNaN(p.Gain) || math.IsInf(p.Gain, 0) || p.Gain < 0 || p.Gain > 16 ||
		math.IsNaN(p.FineTuneCents) || math.IsInf(p.FineTuneCents, 0) || math.Abs(p.FineTuneCents) > 9600 {
		return validationError("sample gain or fine tune is out of range")
	}
	return nil
}

type Voice struct {
	region                     Region
	source                     *streamSource
	sourceMissing              bool
	params                     Params
	rate, fadeFrames           int
	releaseMS                  float32
	phase, ratio, baseRatio    float64
	expression                 expression.State
	pressureGain               float64
	pressureAlpha              float64
	bank                       *sincBank
	taps                       int // filter family; see FilterTaps48
	velocity, gain, targetGain float64
	gainAlpha                  float64
	gainSteps                  uint32 // smoothing steps since New, for the gain's subnormal sweep
	active, releasing, looped  bool
	expressionActive           bool
	held                       bool
	remaining                  int
	lastL, lastR               float32
	heldL, heldR               float32
	heldFrames                 int
	releaseTotal               int
	ratioClamps                uint64
	tailL, tailR               float32
	tailRemaining              int
}

func New(sampleRate int, region Region) (*Voice, error) {
	if err := validateRate(sampleRate); err != nil {
		return nil, err
	}
	if err := region.Validate(); err != nil {
		return nil, err
	}
	prepareBanks()
	v := &Voice{}
	v.configure(sampleRate, region)
	return v, nil
}

func validateRate(rate int) error {
	if rate != 44100 && rate != 48000 && rate != 96000 {
		return validationError("sample output rate must be 44100, 48000, or 96000")
	}
	return nil
}

func (v *Voice) configure(rate int, region Region) {
	v.rate, v.fadeFrames, v.region, v.params = rate, rate/500, region, DefaultParams()
	if sampleExpressionEnabled {
		v.pressureAlpha = 1 - detmath.Exp(-1/(float64(rate)*.005))
		v.pressureGain = 1
		v.expression.Reset()
	}
}

// SetReleaseMS sets the NoteOff ramp length in milliseconds. Values <= 0
// (the default) keep the fixed 2 ms ramp of fadeFrames. It applies to the
// next NoteOff; a release already in progress keeps its remaining frames.
func (v *Voice) SetReleaseMS(ms float32) { v.releaseMS = ms }

// SetReleaseMS sets the NoteOff ramp length on every pool voice. See Voice.
func (p *Pool) SetReleaseMS(ms float32) {
	for i := 0; i < p.limit; i++ {
		p.voices[i].SetReleaseMS(ms)
	}
}

func (v *Voice) SetParams(p Params) error {
	if err := p.Validate(); err != nil {
		return err
	}
	v.params, v.gainAlpha = p, 0
	v.gain = p.Gain * v.velocity
	v.targetGain = v.gain
	return nil
}

// SetGainTarget smooths gain once per output frame, independent of block size.
// alpha is prepared by the caller, in (0,1]. Fine tune affects the next note.
func (v *Voice) SetGainTarget(gain, alpha float64) error {
	if math.IsNaN(gain) || math.IsInf(gain, 0) || gain < 0 || gain > 16 ||
		math.IsNaN(alpha) || math.IsInf(alpha, 0) || alpha <= 0 || alpha > 1 {
		return validationError("sample gain smoothing is out of range")
	}
	v.params.Gain, v.targetGain, v.gainAlpha = gain, gain*v.velocity, alpha
	return nil
}

func (v *Voice) playbackRatio(note uint8) (float64, error) {
	if note > 127 {
		return 0, validationError("sample note is out of range")
	}
	ratio := float64(v.region.SampleRate) / float64(v.rate)
	if note != v.region.RootKey || v.params.FineTuneCents != 0 {
		ratio *= detmath.Exp2((float64(note)-float64(v.region.RootKey))/12 + v.params.FineTuneCents/1200)
	}
	if ratio < .125 || ratio > 8 {
		return 0, validationError("sample playback ratio must be between 0.125 and 8")
	}
	if sampleShortFilters && ratio > maxFamilyRatio(v.taps)*(1+1e-14) {
		return 0, validationError("sample playback ratio exceeds the short filter family")
	}
	return ratio, nil
}

// NoteOn restarts at Start. Retriggering retains one held-output declick tail;
// repeated steals replace that tail rather than adding unbounded old voices.
func (v *Voice) NoteOn(note, velocity uint8) error {
	ratio, err := v.playbackRatio(note)
	if err != nil {
		return err
	}
	if velocity > 127 {
		return validationError("sample velocity is out of range")
	}
	if v.Active() {
		v.tailL, v.tailR, v.tailRemaining = v.lastL, v.lastR, v.fadeFrames
	}
	if sampleExpressionEnabled {
		v.expression.Reset()
		v.pressureGain = 1
		v.expressionActive = false
	}
	v.phase, v.ratio, v.baseRatio, v.bank = float64(v.region.Start), ratio, ratio, bankIn(v.taps, ratio)
	v.velocity = float64(velocity) / 127
	v.gain, v.targetGain, v.gainAlpha = v.params.Gain*v.velocity, v.params.Gain*v.velocity, 0
	v.active, v.releasing, v.looped, v.held = velocity != 0, false, false, false
	v.looped = v.region.Loop && v.region.Crossfade == 0 && v.region.Start == v.region.LoopStart
	v.remaining = 0
	if v.hasStream() {
		return v.source.SeekFrame(int64(v.phase), 1)
	}
	return nil
}

// NoteOff linearly releases over the SetReleaseMS ramp when one is set,
// otherwise within floor(sampleRate*0.002) frames. Natural one-shot
// completion fades the last output after the exact source frames.
// RatioClampCount reports how many live expression-bend frames had their
// playback ratio clamped to the active filter family's range (for a
// short family, its maximum ratio) instead of silently falling back.
func (v *Voice) RatioClampCount() uint64 { return v.ratioClamps }

func (v *Voice) NoteOff() {
	if v.active && !v.releasing {
		frames := v.fadeFrames
		if v.releaseMS > 0 {
			frames = int(v.releaseMS * float32(v.rate) / 1000)
			if frames < 1 {
				frames = 1
			}
		}
		v.releasing, v.remaining, v.releaseTotal = true, frames, frames
	}
}

func (v *Voice) Active() bool { return v.active || v.tailRemaining > 0 }

// wrapLoopPhase maps a first-pass position that has reached LoopEnd onto
// the crossfade-shortened loop period: later wraps resume at
// LoopStart+Crossfade, so the overlapped head sounds once per pass. It is
// the arithmetic live advancement in NextStereo uses, so seeking and
// playing agree on phase. The caller guarantees phase >= LoopEnd.
func (v *Voice) wrapLoopPhase(phase float64) float64 {
	length := float64(v.region.LoopEnd - v.region.LoopStart - v.region.Crossfade)
	wraps := int((phase - float64(v.region.LoopStart+v.region.Crossfade)) / length)
	return phase - float64(float64(wraps)*length)
}

// SeekFrames positions a started voice without decoding, rendering skipped
// frames, or allocating. The caller supplies elapsed output frames since
// NoteOn, so the position is derived from the start rather than from the
// current phase: seeking backwards also restores the pre-wrap looped
// state (and the zero-crossfade start-of-loop state NoteOn establishes).
func (v *Voice) SeekFrames(frames int64) {
	if frames < 0 {
		return
	}
	raw := float64(v.region.Start) + float64(float64(frames)*v.ratio)
	switch {
	case v.region.Loop && raw >= float64(v.region.LoopEnd):
		v.phase, v.looped = v.wrapLoopPhase(raw), true
	case v.region.Loop:
		v.phase = raw
		v.looped = v.region.Crossfade == 0 && v.region.Start == v.region.LoopStart
	case raw >= float64(v.region.End):
		v.Reset()
	default:
		v.phase = raw
	}
	if v.hasStream() && v.active {
		_ = v.source.SeekFrame(int64(v.phase), 1)
	}
}

// NoteOnAt starts a non-looping region at an output-frame offset. It seeks in
// constant time; the caller does not render or allocate skipped audio.
func (v *Voice) NoteOnAt(note, velocity uint8, outputFrame int64) error {
	if outputFrame < 0 || v.region.Loop {
		return validationError("sample seek needs a nonnegative offset and a non-looping region")
	}
	if err := v.NoteOn(note, velocity); err != nil {
		return err
	}
	phase := float64(v.region.Start) + float64(float64(outputFrame)*v.ratio)
	if phase >= float64(v.region.End) {
		v.Reset()
		return nil
	}
	v.phase = phase
	if v.hasStream() {
		return v.source.SeekFrame(int64(v.phase), 1)
	}
	return nil
}

func (v *Voice) Releasing() bool { return v.releasing || (!v.active && v.tailRemaining > 0) }
func (v *Voice) Ratio() float64  { return v.ratio }

// Retune preserves phase and attack. The region must cover the new note.
func (v *Voice) Retune(note uint8, cents float64) error {
	params := v.params
	params.FineTuneCents = cents
	if err := params.Validate(); err != nil {
		return err
	}
	old := v.params
	v.params = params
	ratio, err := v.playbackRatio(note)
	if err != nil {
		v.params = old
		return err
	}
	v.baseRatio, v.ratio, v.bank = ratio, ratio, bankIn(v.taps, ratio)
	return nil
}

// SetExpression changes a playing sample without restarting its phase. Pressure
// adds up to 6 dB of gain; timbre is not yet mapped to the sampler.
func (v *Voice) SetExpression(params expression.Params) error {
	if err := params.Validate(); err != nil {
		return err
	}
	if params.Set && params.Timbre != .5 {
		return validationError("sample timbre expression is not supported")
	}
	next := v.expression
	next.SetParams(params, float32(v.rate))
	v.expression = next
	v.refreshExpressionActive()
	return nil
}

func (v *Voice) setGroupControls(controls expression.Controls) error {
	if err := controls.Validate(); err != nil {
		return err
	}
	if controls.Timbre != .5 {
		return validationError("sample timbre expression is not supported")
	}
	next := v.expression
	next.SetGroupControls(controls)
	v.expression = next
	v.refreshExpressionActive()
	return nil
}

func (v *Voice) noteExpression(pitch, pressure, timbre float32) error {
	if err := (expression.Controls{PitchCents: pitch, Pressure: pressure, Timbre: timbre}).Validate(); err != nil {
		return err
	}
	if timbre != .5 {
		return validationError("sample timbre expression is not supported")
	}
	next := v.expression
	next.SetControls(pitch, pressure, timbre)
	v.expression = next
	v.refreshExpressionActive()
	return nil
}

func (v *Voice) refreshExpressionActive() {
	v.expressionActive = v.expression.PitchCents != 0 || v.expression.Pressure != 0 || v.expression.VibratoDepthCents != 0 || v.pressureGain != 1
	if !v.expressionActive && v.ratio != v.baseRatio {
		v.ratio, v.bank = v.baseRatio, bankIn(v.taps, v.baseRatio)
	}
}
func (v *Voice) KernelTaps() int {
	if v.ratio == 1 || v.bank == nil {
		return 0
	}
	return v.bank.taps
}

func (v *Voice) Reset() {
	if v.hasStream() {
		v.source.Stop()
	}
	v.active, v.releasing, v.looped, v.held = false, false, false, false
	v.phase, v.remaining, v.releaseTotal, v.tailRemaining = 0, 0, 0, 0
	v.lastL, v.lastR, v.tailL, v.tailR, v.heldL, v.heldR = 0, 0, 0, 0, 0, 0
}

// Render overwrites equally sized planar outputs. A mismatch is a caller bug.
func (v *Voice) Render(left, right []float32) {
	if len(left) != len(right) {
		panic("sample output channel lengths differ")
	}
	for i := range left {
		left[i], right[i] = v.NextStereo()
	}
}

func (v *Voice) NextStereo() (float32, float32) {
	var left, right float32
	if v.active {
		if sampleExpressionEnabled && v.expressionActive {
			ratio := v.baseRatio * v.expression.NextRatio()
			// Keep live bends and vibrato within the resampler's supported range.
			// Saturation avoids stopping the transport when a note reaches an edge.
			// A short filter family admits only ratios up to its maximum (2.0)
			// across live bend and vibrato; clamping here keeps the note on
			// the prepared family bank with no lazy fallback allocation.
			if !sampleBandEnabled && !sampleShortFilters {
				ratio = math.Max(.125, math.Min(8, ratio))
			} else {
				limit := 8.0
				if sampleShortFilters {
					limit = maxFamilyRatio(v.taps)
				}
				if ratio > limit {
					ratio = limit
					v.ratioClamps++
				} else if ratio < .125 {
					ratio = .125
					v.ratioClamps++
				}
			}
			if ratio != v.ratio {
				v.ratio, v.bank = ratio, bankIn(v.taps, ratio)
			}
			pressureTarget := 1 + float64(v.expression.Pressure)
			if v.pressureGain != pressureTarget {
				v.pressureGain += float64((pressureTarget - v.pressureGain) * v.pressureAlpha)
				if math.Abs(v.pressureGain-pressureTarget) < 1e-7 {
					v.pressureGain = pressureTarget
				}
			}
		}
		v.sourceMissing = false
		if v.hasStream() {
			v.source.AdvanceFrame(int64(v.phase))
		}
		if v.gainAlpha != 0 {
			v.gain += float64((v.targetGain - v.gain) * v.gainAlpha)
			// Gain 0 is a legal target; the glide would stall at a subnormal
			// number and slow every frame of a looping note. It is swept
			// every subnormal.SweepFrames smoothing steps, as the other
			// processors sweep their controls. The gain reaches the output only
			// through a product converted to float32, where a subnormal float64
			// is zero.
			v.gainSteps++
			if v.gainSteps%subnormal.SweepFrames == 0 {
				v.gain = subnormal.Flush64(v.gain)
			}
		}
		gain := v.gain
		if sampleExpressionEnabled {
			gain *= v.pressureGain
		}
		if v.releasing {
			total := v.releaseTotal
			if total < 1 {
				total = v.fadeFrames
			}
			gain = float64(gain * (float64(v.remaining) / float64(total)))
		}
		if v.held {
			// Continue from the captured output's release fraction, including
			// when the source ended partway through an explicit NoteOff fade.
			fade := float64(v.remaining) / float64(v.heldFrames)
			left, right = float32(float64(v.heldL)*fade), float32(float64(v.heldR)*fade)
		} else if v.ratio == 1 {
			left, right = v.frame(int(v.phase))
			if gain != 1 {
				left, right = float32(float64(left)*gain), float32(float64(right)*gain)
			}
		} else {
			l, r := v.interpolate()
			left, right = float32(l*gain), float32(r*gain)
		}
		if v.hasStream() && !v.held {
			left, right = v.source.FilterOutput(left, right, !v.sourceMissing, true)
		}
		if !v.held {
			v.phase += v.ratio
			if v.region.Loop && v.phase >= float64(v.region.LoopEnd) {
				v.phase = v.wrapLoopPhase(v.phase)
				v.looped = true
			} else if !v.region.Loop && v.phase >= float64(v.region.End) {
				v.held = true
				v.heldL, v.heldR = left, right
				v.NoteOff()
				v.heldFrames = v.remaining
			}
		}
		if v.releasing {
			v.remaining--
			if v.remaining == 0 {
				v.active, v.releasing = false, false
			}
		}
	}
	if v.tailRemaining > 0 {
		fade := float64(v.tailRemaining) / float64(v.fadeFrames)
		left = float32(float64(left) + float64(float64(v.tailL)*fade))
		right = float32(float64(right) + float64(float64(v.tailR)*fade))
		v.tailRemaining--
	}
	v.lastL, v.lastR = left, right
	return left, right
}

// quietness is a conservative envelope estimate, including a retained steal
// tail. It does not depend on the instantaneous zero crossings of the PCM.
func (v *Voice) quietness() float64 {
	level := v.gain
	if !v.active {
		level = 0
	} else if v.releasing {
		total := v.releaseTotal
		if total < 1 {
			total = v.fadeFrames
		}
		level *= float64(v.remaining) / float64(total)
	}
	if v.tailRemaining > 0 {
		level += max(math.Abs(float64(v.tailL)), math.Abs(float64(v.tailR))) * float64(v.tailRemaining) / float64(v.fadeFrames)
	}
	return level
}
