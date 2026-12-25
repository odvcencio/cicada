package fx

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// ReverbParams describes the bounded eight-line feedback delay network.
// Mix is normally one for a mixer return.
type ReverbParams struct {
	Size       float64
	DecaySec   float64
	DampHz     float64
	HighpassHz float64
	PredelayMs float64
	Mix        float64
	Studio     *ReverbStudioParams `json:",omitempty"`
}

func DefaultReverbParams() ReverbParams {
	return ReverbParams{Size: 1, DecaySec: 2.4, DampHz: 8_000, HighpassHz: 120, Mix: 1}
}

func (p ReverbParams) Validate() error {
	if !finite(p.Size) || !finite(p.DecaySec) || !finite(p.DampHz) || !finite(p.HighpassHz) || !finite(p.PredelayMs) || !finite(p.Mix) ||
		p.Size < .5 || p.Size > 1.5 || p.DecaySec < .3 || p.DecaySec > 12 || p.DampHz < 2_000 || p.DampHz > 16_000 ||
		p.HighpassHz < 40 || p.HighpassHz > 400 || p.PredelayMs < 0 || p.PredelayMs > 200 || p.Mix < 0 || p.Mix > 1 {
		return validationError("reverb parameter is invalid or out of range")
	}
	if reverbStudioEnabled && p.Studio != nil {
		if err := p.Studio.Validate(); err != nil {
			return err
		}
	}
	return nil
}

type allpass struct {
	buffer []float64
	index  int
}

func (a *allpass) process(input float64) float64 {
	delayed := a.buffer[a.index]
	// Round feedback products before addition, matching native amd64 and WASM.
	output := delayed - float64(.7*input)
	a.buffer[a.index] = input + float64(.7*output)
	a.index++
	if a.index == len(a.buffer) {
		a.index = 0
	}
	return output
}

type reverbLine struct {
	buffer []float64
	index  int
	low    float64
	high   float64
}

func (l *reverbLine) read(frames float64) float64 {
	position := float64(l.index) - frames
	for position < 0 {
		position += float64(len(l.buffer))
	}
	base := int(position)
	frac := position - float64(base)
	next := base + 1
	if next == len(l.buffer) {
		next = 0
	}
	return l.buffer[base] + float64((l.buffer[next]-l.buffer[base])*frac)
}

var reverbLineLengths = [...]float64{1237, 1381, 1607, 1753, 1871, 2053, 2237, 2411}
var reverbDiffuserLengths = [...]int{142, 107, 379, 277}

// ReverbBufferBytes returns the retained float64 backing storage allocated by
// NewReverb. It excludes the processor struct and allocator overhead.
func ReverbBufferBytes(sampleRate int) uint64 {
	var frames uint64
	for _, length := range reverbDiffuserLengths {
		frames += 2 * uint64(math.Round(float64(length)*float64(sampleRate)/48_000))
	}
	frames += 2 * uint64(sampleRate/5+2)
	for _, base := range reverbLineLengths {
		frames += uint64(math.Ceil(base*1.5*float64(sampleRate)/48_000)) + 8
	}
	return frames * 8
}

// Reverb owns all storage before the render callback starts. SetParams and
// Process do not allocate; length changes fade between stationary read heads.
type Reverb struct {
	sampleRate float64
	params     ReverbParams
	input      [2][4]allpass
	predelay   [2][]float64
	preIndex   int
	lines      [8]reverbLine
	oldLength  [8]float64
	newLength  [8]float64
	lengthFade float64
	oldPre     float64
	newPre     float64
	preFade    float64
	fadeStep   float64
	smooth     float64
	damp       float64
	targetDamp float64
	highpass   float64
	targetHP   float64
	gain       [8]float64
	targetGain [8]float64
	mix        float64
	targetMix  float64
	phase      float64
	phaseStep  float64
	fault      bool
	excited    bool
	quiet      uint32    // consecutive excited frames of silent input on both channels, for flushSubnormals
	quietIn    [2]uint32 // excited frames of silent input on each channel, for flushSubnormals
	studio     reverbStudio
}

func NewReverb(sampleRate int) (*Reverb, error) {
	if sampleRate != 44_100 && sampleRate != 48_000 && sampleRate != 96_000 {
		return nil, validationError("unsupported reverb sample rate")
	}
	r := &Reverb{
		sampleRate: float64(sampleRate),
		fadeStep:   1 / (.005 * float64(sampleRate)),
		smooth:     1 - detmath.Exp(-1/(.005*float64(sampleRate))),
		phaseStep:  2 * .3 / float64(sampleRate), // half turns per frame: a 0.3 Hz modulation
	}
	for channel := range r.input {
		for stage, length := range reverbDiffuserLengths {
			frames := int(math.Round(float64(length) * float64(sampleRate) / 48_000))
			r.input[channel][stage].buffer = make([]float64, frames)
		}
		r.predelay[channel] = make([]float64, sampleRate/5+2)
	}
	for line, base := range reverbLineLengths {
		capacity := int(math.Ceil(base*1.5*float64(sampleRate)/48_000)) + 8
		r.lines[line].buffer = make([]float64, capacity)
	}
	if reverbStudioEnabled {
		r.initStudio(sampleRate)
	}
	if err := r.SetParams(DefaultReverbParams()); err != nil {
		return nil, err
	}
	r.Reset()
	return r, nil
}

func (r *Reverb) Params() ReverbParams { return r.params }
func (r *Reverb) Fault() bool          { return r.fault }
func (r *Reverb) LatencyFrames() int   { return 0 }

// Silent proves that all audio storage is zero after construction or Reset.
// Once excited, the complete network continues rendering its tail; no level
// threshold shortens it. Process also advances modulation and parameter ramps
// on zero input, preserving the sound and timing of later notes.
func (r *Reverb) Silent() bool { return !r.excited && !r.fault }

func (r *Reverb) SetParams(p ReverbParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if reverbStudioEnabled && p.Studio != nil && !p.Studio.IsDefault() {
		r.params = p
		r.setStudioParams(p)
		return nil
	}
	if reverbStudioEnabled && r.studioActive() {
		r.disableStudio()
		r.newLength = [8]float64{}
	}
	initial := r.newLength[0] == 0
	lengthFade := r.lengthFade
	changedSize := false
	r.params = p
	for line, base := range reverbLineLengths {
		frames := base * p.Size * r.sampleRate / 48_000
		if initial {
			r.oldLength[line] = frames
		} else if r.newLength[line] != frames {
			r.oldLength[line] = float64(r.oldLength[line]*(1-lengthFade)) + float64(r.newLength[line]*lengthFade)
			changedSize = true
		}
		r.newLength[line] = frames
		r.targetGain[line] = detmath.Pow(10, -3*frames/(p.DecaySec*r.sampleRate))
	}
	if initial {
		r.lengthFade = 1
	} else if changedSize {
		r.lengthFade = 0
	}
	pre := p.PredelayMs * r.sampleRate / 1000
	if r.newPre != pre {
		r.oldPre = float64(r.oldPre*(1-r.preFade)) + float64(r.newPre*r.preFade)
		r.newPre, r.preFade = pre, 0
	}
	r.targetDamp = 1 - detmath.Exp(-2*math.Pi*p.DampHz/r.sampleRate)
	r.targetHP = detmath.Exp(-2 * math.Pi * p.HighpassHz / r.sampleRate)
	r.targetMix = p.Mix
	return nil
}

func (r *Reverb) Reset() {
	for channel := range r.input {
		for stage := range r.input[channel] {
			clear(r.input[channel][stage].buffer)
			r.input[channel][stage].index = 0
		}
		clear(r.predelay[channel])
	}
	for line := range r.lines {
		clear(r.lines[line].buffer)
		r.lines[line].index, r.lines[line].low, r.lines[line].high = 0, 0, 0
		r.gain[line] = r.targetGain[line]
		r.oldLength[line] = r.newLength[line]
	}
	r.preIndex, r.phase = 0, 0
	r.oldPre, r.lengthFade, r.preFade = r.newPre, 1, 1
	r.damp, r.highpass, r.mix = r.targetDamp, r.targetHP, r.targetMix
	r.fault = false
	r.excited = false
	r.quiet, r.quietIn = 0, [2]uint32{}
	if reverbStudioEnabled {
		r.resetStudio()
	}
}

func (r *Reverb) preRead(channel int, frames float64, input float64) float64 {
	if frames == 0 {
		return input
	}
	buffer := r.predelay[channel]
	if frames < 1 {
		previous := r.preIndex - 1
		if previous < 0 {
			previous = len(buffer) - 1
		}
		return float64(input*(1-frames)) + float64(buffer[previous]*frames)
	}
	position := float64(r.preIndex) - frames
	if position < 0 {
		position += float64(len(buffer))
	}
	base := int(position)
	frac := position - float64(base)
	next := base + 1
	if next == len(buffer) {
		next = 0
	}
	return buffer[base] + float64((buffer[next]-buffer[base])*frac)
}

func (r *Reverb) Process(left, right float32) (float32, float32) {
	if r.fault {
		return 0, 0
	}
	input := [2]float64{float64(left), float64(right)}
	if !finite(input[0]) || !finite(input[1]) {
		r.fault = true
		return 0, 0
	}
	if reverbStudioEnabled && r.studioActive() {
		return r.processStudio(left, right)
	}
	r.damp += float64((r.targetDamp - r.damp) * r.smooth)
	r.highpass += float64((r.targetHP - r.highpass) * r.smooth)
	r.mix += float64((r.targetMix - r.mix) * r.smooth)
	// A tail reaches float64 subnormal numbers only after seconds of silent
	// input, so it is swept for them only then (flushSubnormals). The delay
	// lines mix both channels and are swept every reverbFlushFrames frames of
	// a run of silence on both. Each channel's input diffusers see only that
	// channel, and a hard-panned send feeds one channel an exact zero while
	// the other plays, so they are swept every reverbFlushFrames of their own
	// channel's silent frames, counted across interruptions: sparse input
	// (one sample in 200) leaves subnormal values in a diffuser too. While both
	// channels have input the per-frame path does no flushing at all.
	var sweep uint8
	if left == 0 || right == 0 {
		if left == 0 && right == 0 {
			if !r.excited {
				r.advanceSilent()
				return 0, 0
			}
			r.quiet++
			if r.quiet%reverbFlushFrames == 0 {
				sweep = sweepLines
			}
		} else {
			r.quiet = 0
		}
		if left == 0 {
			r.quietIn[0]++
			if r.quietIn[0]%reverbFlushFrames == 0 {
				sweep |= sweepLeftInput
			}
		}
		if right == 0 {
			r.quietIn[1]++
			if r.quietIn[1]%reverbFlushFrames == 0 {
				sweep |= sweepRightInput
			}
		}
	} else {
		r.quiet = 0
	}
	r.excited = true
	for channel := range input {
		pre := r.preRead(channel, r.newPre, input[channel])
		if r.preFade < 1 {
			old := r.preRead(channel, r.oldPre, input[channel])
			pre = float64(old*(1-r.preFade)) + float64(pre*r.preFade)
		}
		r.predelay[channel][r.preIndex] = input[channel]
		for stage := range r.input[channel] {
			pre = r.input[channel][stage].process(pre)
		}
		input[channel] = pre
	}
	r.preIndex++
	if r.preIndex == len(r.predelay[0]) {
		r.preIndex = 0
		r.mix = subnormal.Flush64(r.mix)
	}
	if r.preFade < 1 {
		r.preFade = math.Min(1, r.preFade+r.fadeStep)
	}
	// The phase is in half turns, so the modulation is sin(pi*phase), once per
	// frame on the audio path: the second tier (detmath package comment).
	modulation := float64(3 * detmath.SinPiNear(r.phase))
	r.phase += r.phaseStep
	if r.phase >= 2 {
		r.phase -= 2
	}
	var taps [8]float64
	var sum float64
	for line := range r.lines {
		length := r.newLength[line]
		if line == 1 || line == 4 {
			length += modulation
		}
		value := r.lines[line].read(length)
		if r.lengthFade < 1 {
			oldLength := r.oldLength[line]
			if line == 1 || line == 4 {
				oldLength += modulation
			}
			old := r.lines[line].read(oldLength)
			value = float64(old*(1-r.lengthFade)) + float64(value*r.lengthFade)
		}
		taps[line] = value
		sum += value
	}
	if r.lengthFade < 1 {
		r.lengthFade = math.Min(1, r.lengthFade+r.fadeStep)
	}
	var wetL, wetR float64
	for line := range r.lines {
		l := &r.lines[line]
		// I - 2vvᵀ for v=(1,...,1)/sqrt(8) is orthogonal.
		feedback := taps[line] - float64(.25*sum)
		l.low += float64((feedback - l.low) * r.damp)
		l.high += float64((l.low - l.high) * (1 - r.highpass))
		high := l.low - l.high
		r.gain[line] += float64((r.targetGain[line] - r.gain[line]) * r.smooth)
		in := float64(input[line&1] * .25)
		l.buffer[l.index] = in + float64(high*r.gain[line])
		l.index++
		if l.index == len(l.buffer) {
			l.index = 0
		}
		if line&1 == 0 {
			wetL += taps[line]
		} else {
			wetR += taps[line]
		}
	}
	wetL *= .25
	wetR *= .25
	outL := float64(float64(left)*(1-r.mix)) + float64(wetL*r.mix)
	outR := float64(float64(right)*(1-r.mix)) + float64(wetR*r.mix)
	if !finite(outL) || !finite(outR) || math.Abs(outL) > math.MaxFloat32 || math.Abs(outR) > math.MaxFloat32 {
		r.fault = true
		return 0, 0
	}
	if sweep != 0 {
		r.flushSubnormals(sweep)
	}
	return float32(outL), float32(outR)
}

// reverbFlushFrames is how often, in frames of silent input, flushSubnormals
// runs. A value stays subnormal for at most this many silent frames.
const reverbFlushFrames = 256

// The parts of the network flushSubnormals sweeps.
const (
	sweepLeftInput  = 1 << iota // the left channel's input diffusers
	sweepRightInput             // the right channel's input diffusers
	sweepLines                  // the delay lines and their damping filters
)

// flushSubnormals replaces subnormal values with zeros of the same sign
// (kernel/dsp/subnormal) in the parts of the network that parts names: the
// damping filters, and every buffer slot written since the previous sweep,
// the last reverbFlushFrames slots of each diffuser or delay line (the whole
// buffer when it is shorter). A delay line's slot is read at least 560 frames
// after it is written, so it is flushed before it is read. Flushing at every
// store instead cost 10% to 15% of a fed reverb (it also stopped the diffuser
// step from inlining), with nothing to gain while there is input: the state
// cannot decay to 2^-1022 while the input keeps it near the input's level. The
// decision depends only on the input samples and their positions, so it is
// the same on every target and at every block size.
//
// The mix is not swept here. It is a smoothed control value: when automation
// takes it to zero it would stall at a subnormal number and slow every frame's
// wet product, with input or without. Process and advanceSilent flush it at
// each turn of the predelay buffer (every 0.2 s), a branch the per-frame path
// already takes; once zero it stays zero until its target changes. It reaches
// the output only through dry*(1-mix) + wet*mix, which absorbs it.
func (r *Reverb) flushSubnormals(parts uint8) {
	for channel := range r.input {
		if parts&(sweepLeftInput<<channel) == 0 {
			continue
		}
		for stage := range r.input[channel] {
			a := &r.input[channel][stage]
			flushRecent(a.buffer, a.index)
		}
	}
	if parts&sweepLines == 0 {
		return
	}
	for line := range r.lines {
		l := &r.lines[line]
		l.low, l.high = subnormal.Flush64(l.low), subnormal.Flush64(l.high)
		flushRecent(l.buffer, l.index)
	}
}

// flushRecent flushes the reverbFlushFrames slots of a circular buffer that
// were written last, the slots just before index (all of them when the buffer
// is shorter).
func flushRecent(buffer []float64, index int) {
	n := min(len(buffer), reverbFlushFrames)
	if index >= n {
		flushAll(buffer[index-n : index])
		return
	}
	flushAll(buffer[:index])
	flushAll(buffer[len(buffer)-(n-index):])
}

func flushAll(values []float64) {
	for i, v := range values {
		values[i] = subnormal.Flush64(v)
	}
}

// advanceSilent performs the exact timeline operations of Process without
// reading/filtering/mixing zero network samples. In particular the LFO uses
// the same repeated additions rather than a block approximation.
func (r *Reverb) advanceSilent() {
	for channel := range r.input {
		for stage := range r.input[channel] {
			a := &r.input[channel][stage]
			a.index++
			if a.index == len(a.buffer) {
				a.index = 0
			}
		}
	}
	r.preIndex++
	if r.preIndex == len(r.predelay[0]) {
		r.preIndex = 0
		r.mix = subnormal.Flush64(r.mix)
	}
	if r.preFade < 1 {
		r.preFade = math.Min(1, r.preFade+r.fadeStep)
	}
	r.phase += r.phaseStep
	if r.phase >= 2 {
		r.phase -= 2
	}
	if r.lengthFade < 1 {
		r.lengthFade = math.Min(1, r.lengthFade+r.fadeStep)
	}
	for line := range r.lines {
		r.gain[line] += float64((r.targetGain[line] - r.gain[line]) * r.smooth)
		l := &r.lines[line]
		l.index++
		if l.index == len(l.buffer) {
			l.index = 0
		}
	}
}
