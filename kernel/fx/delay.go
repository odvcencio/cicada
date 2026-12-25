package fx

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"

	"m31labs.dev/cicada/kernel/dsp/fastmath"
)

// DelayDivision is a musical note duration. FreeDelay uses TimeMs instead.
type DelayDivision uint8

const (
	FreeDelay DelayDivision = iota
	ThirtySecond
	Sixteenth
	SixteenthTriplet
	SixteenthDotted
	Eighth
	EighthTriplet
	EighthDotted
	ThreeSixteenths
	Quarter
	QuarterDotted
	Half
	ThreeEighths
	QuarterTriplet
	HalfDotted
	HalfTriplet
	ThirtySecondTriplet
	ThirtySecondDotted
	lastDelayDivision
)

var delayDivisionNames = [...]string{
	"free", "1/32", "1/16", "1/16T", "1/16.", "1/8", "1/8T", "1/8.", "3/16", "1/4", "1/4.", "1/2",
	"3/8", "1/4T", "1/2.", "1/2T", "1/32T", "1/32.",
}

// delayBeats is the length of each division in quarter-note beats, indexed
// by DelayDivision.
var delayBeats = [...]float64{
	0, .125, .25, 1.0 / 6, .375, .5, 1.0 / 3, .75, .75, 1, 1.5, 2,
	1.5, 2.0 / 3, 3, 4.0 / 3, 1.0 / 12, .1875,
}

// Beats returns the division length in quarter-note beats, or 0 for FreeDelay
// and invalid values.
func (division DelayDivision) Beats() float64 {
	if division >= lastDelayDivision {
		return 0
	}
	return delayBeats[division]
}

func ParseDelayDivision(name string) (DelayDivision, error) {
	for division, spelling := range delayDivisionNames {
		if spelling == name {
			return DelayDivision(division), nil
		}
	}
	return 0, validationError("unknown delay division")
}

func (division DelayDivision) String() string {
	if division >= lastDelayDivision {
		return "invalid"
	}
	return delayDivisionNames[division]
}

type DelayParams struct {
	Division DelayDivision
	TimeMs   float64
	Feedback float64
	DampHz   float64
	PingPong bool // Mono wet input into the left line, then alternating feedback.
	Width    float64
	Mix      float64
	// HighpassHz filters the send and feedback together at the line input:
	// 20 Hz to 2 kHz, or 0 for off. The first repeat passes it once,
	// and each later repeat once more. It is left
	// out of JSON when off, so a delay without it encodes as before.
	HighpassHz float64 `json:",omitempty"`
}

// Echo high-pass range. A cutoff of 0 turns the filter off.
const (
	MinEchoHighpassHz = 20
	MaxEchoHighpassHz = 2_000
)

// ValidEchoHighpass reports whether hz is 0 (off) or a cutoff in range.
func ValidEchoHighpass(hz float64) bool {
	return hz == 0 || finite(hz) && hz >= MinEchoHighpassHz && hz <= MaxEchoHighpassHz
}

func DefaultDelayParams() DelayParams {
	return DelayParams{Division: Eighth, Feedback: .35, DampHz: 6_000, Width: 1, Mix: 1}
}

func (p DelayParams) Validate() error {
	if !EchoHighpassEnabled && p.HighpassHz != 0 {
		return validationError("portable kernel has no echo high-pass")
	}
	if p.Division >= lastDelayDivision || !finite(p.TimeMs) || !finite(p.Feedback) || !finite(p.DampHz) || !finite(p.Width) || !finite(p.Mix) ||
		p.Feedback < 0 || p.Feedback > .95 || p.DampHz < 1_000 || p.DampHz > 16_000 || p.Width < 0 || p.Width > 1 || p.Mix < 0 || p.Mix > 1 || !ValidEchoHighpass(p.HighpassHz) {
		return validationError("delay parameter is invalid or out of range")
	}
	if p.Division == FreeDelay {
		if p.TimeMs < 1 || p.TimeMs > 2_000 {
			return validationError("free delay time must be 1 to 2000 ms")
		}
	} else if p.TimeMs != 0 {
		return validationError("synced delay time cannot also specify milliseconds")
	}
	return nil
}

// ValidateTempo catches synced divisions that cannot fit the portable
// four-second buffer at a project's current BPM.
func (p DelayParams) ValidateTempo(bpmMilli int64) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if bpmMilli < 20_000 || bpmMilli > 300_000 {
		return validationError("delay tempo must be 20 to 300 BPM")
	}
	seconds := p.TimeMs / 1000
	if p.Division != FreeDelay {
		seconds = p.Division.Beats() * 60_000 / float64(bpmMilli)
	}
	if seconds < .001 || seconds > 4 {
		return validationError("delay time exceeds the 4-second buffer or 1 ms minimum")
	}
	return nil
}

type Delay struct {
	sampleRate, bpmMilli     float64
	params                   DelayParams
	buffer                   []stereo
	position                 int
	oldFrames, newFrames     float64
	fade, fadeStep           float64
	feedback, targetFeedback float64
	damp, targetDamp         float64
	ping, targetPing         float64
	width, targetWidth       float64
	mix, targetMix           float64
	smooth                   float64
	feedbackState            stereo
	highpass                 EchoHighpass
	studio                   delayStudio
	fault                    bool
	excited                  bool
	frames                   uint32 // Process calls since New or Reset, for flushControls
}

func NewDelay(sampleRate int, bpmMilli int64) (*Delay, error) {
	if sampleRate != 44_100 && sampleRate != 48_000 && sampleRate != 96_000 || bpmMilli < 20_000 || bpmMilli > 300_000 {
		return nil, validationError("unsupported delay sample rate or tempo")
	}
	d := &Delay{
		sampleRate: float64(sampleRate), bpmMilli: float64(bpmMilli),
		buffer:   make([]stereo, 4*sampleRate+2),
		fadeStep: 1 / (.02 * float64(sampleRate)),
		smooth:   1 - detmath.Exp(-1/(.005*float64(sampleRate))),
	}
	if DelayStudioEnabled {
		d.initStudio(sampleRate)
	}
	if err := d.SetParams(DefaultDelayParams()); err != nil {
		return nil, err
	}
	d.Reset()
	return d, nil
}

func (d *Delay) Params() DelayParams { return d.params }
func (d *Delay) Fault() bool         { return d.fault }
func (d *Delay) LatencyFrames() int  { return 0 }

// Silent proves that no audio has entered the delay since Reset. Feedback and
// damping tails are never discarded based on their size. Continue calling
// Process during silence so time crossfades and parameter ramps advance.
func (d *Delay) Silent() bool { return !d.excited && !d.fault }

// SetTempo changes a synced time by fading between two stationary read heads.
// Free times stay in milliseconds when the song tempo changes.
func (d *Delay) SetTempo(bpmMilli int64) error {
	if bpmMilli < 20_000 || bpmMilli > 300_000 {
		return validationError("delay tempo must be 20 to 300 BPM")
	}
	if d.params.Division == FreeDelay {
		d.bpmMilli = float64(bpmMilli)
		return nil
	}
	frames, err := d.timeFrames(d.params, float64(bpmMilli))
	if err != nil {
		return err
	}
	d.bpmMilli = float64(bpmMilli)
	d.changeTime(frames)
	return nil
}

func (d *Delay) SetParams(p DelayParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	frames, err := d.timeFrames(p, d.bpmMilli)
	if err != nil {
		return err
	}
	d.params = p
	d.changeTime(frames)
	d.targetFeedback = p.Feedback
	d.targetDamp = 1 - detmath.Exp(-2*math.Pi*p.DampHz/d.sampleRate)
	d.targetWidth, d.targetMix = p.Width, p.Mix
	if EchoHighpassEnabled {
		d.highpass.Set(p.HighpassHz, d.sampleRate)
	}
	d.targetPing = 0
	if p.PingPong {
		d.targetPing = 1
	}
	if DelayStudioEnabled && d.studioActive() {
		d.syncStudioParams(false)
	}
	return nil
}

func (d *Delay) timeFrames(p DelayParams, bpmMilli float64) (float64, error) {
	if err := p.ValidateTempo(int64(bpmMilli)); err != nil {
		return 0, err
	}
	var frames float64
	if p.Division == FreeDelay {
		frames = p.TimeMs * d.sampleRate / 1000
	} else {
		frames = p.Division.Beats() * 60_000 * d.sampleRate / bpmMilli
	}
	if frames < d.sampleRate/1000 || frames > 4*d.sampleRate {
		return 0, validationError("delay time exceeds the 4-second buffer or 1 ms minimum")
	}
	return frames, nil
}

func (d *Delay) changeTime(frames float64) {
	if d.newFrames == 0 {
		d.oldFrames, d.newFrames, d.fade = frames, frames, 1
	} else if frames != d.newFrames {
		// A change made before any sample played has not been heard, so a second
		// one (a tempo step and a new division at one scene boundary) moves the
		// target and keeps the fade's origin: one transition from what played.
		if d.fade != 0 {
			d.oldFrames = d.newFrames
		}
		d.newFrames, d.fade = frames, 0
	}
}

func (d *Delay) Reset() {
	clear(d.buffer)
	d.position = 0
	d.feedbackState = stereo{}
	d.fault = false
	d.excited = false
	d.oldFrames, d.fade = d.newFrames, 1
	d.feedback, d.damp, d.ping, d.width, d.mix = d.targetFeedback, d.targetDamp, d.targetPing, d.targetWidth, d.targetMix
	if EchoHighpassEnabled {
		d.highpass.Reset()
	}
	d.frames = 0
	if DelayStudioEnabled {
		d.resetStudio()
	}
}

// flushControls replaces a subnormal smoothed control with a zero of the same
// sign (kernel/dsp/subnormal). Feedback, ping-pong, width and mix can glide to
// a target of exactly zero; there each stalls at a subnormal number, and every
// frame's products with it run slowly from then on. Each reaches the output
// only through sums with normal values and the float32 conversion, which
// absorb it. The damping coefficient's target is never zero.
func (d *Delay) flushControls() {
	if EchoHighpassEnabled {
		d.highpass.Flush()
	}
	d.feedback, d.ping = subnormal.Flush64(d.feedback), subnormal.Flush64(d.ping)
	d.width, d.mix = subnormal.Flush64(d.width), subnormal.Flush64(d.mix)
}

func (d *Delay) read(frames float64) stereo {
	position := float64(d.position) - frames
	if position < 0 {
		position += float64(len(d.buffer))
		// A position a hair below zero rounds up to len(buffer) when wrapped;
		// that is the same instant as index zero.
		if position >= float64(len(d.buffer)) {
			position = 0
		}
	}
	base := int(position)
	frac := position - float64(base)
	next := base + 1
	if next == len(d.buffer) {
		next = 0
	}
	a, b := d.buffer[base], d.buffer[next]
	return stereo{a.left + float64((b.left-a.left)*frac), a.right + float64((b.right-a.right)*frac)}
}

func (d *Delay) Process(left, right float32) (float32, float32) {
	if d.fault {
		return 0, 0
	}
	x := stereo{float64(left), float64(right)}
	if !finite(x.left) || !finite(x.right) {
		d.fault = true
		return 0, 0
	}
	if DelayStudioEnabled && d.studioActive() {
		return d.processStudio(left, right)
	}
	d.feedback += float64((d.targetFeedback - d.feedback) * d.smooth)
	d.damp += float64((d.targetDamp - d.damp) * d.smooth)
	d.ping += float64((d.targetPing - d.ping) * d.smooth)
	d.width += float64((d.targetWidth - d.width) * d.smooth)
	d.mix += float64((d.targetMix - d.mix) * d.smooth)
	if EchoHighpassEnabled {
		d.highpass.Advance(d.smooth)
	}
	d.frames++
	if d.frames%subnormal.SweepFrames == 0 {
		d.flushControls()
	}
	if left == 0 && right == 0 && !d.excited {
		// Both read heads and the feedback filter contain exact zeros.
		if d.fade < 1 {
			d.fade = math.Min(1, d.fade+d.fadeStep)
		}
		d.position++
		if d.position == len(d.buffer) {
			d.position = 0
		}
		return 0, 0
	}
	d.excited = true
	wet := d.read(d.newFrames)
	if d.fade < 1 {
		old := d.read(d.oldFrames)
		wet.left = float64(old.left*(1-d.fade)) + float64(wet.left*d.fade)
		wet.right = float64(old.right*(1-d.fade)) + float64(wet.right*d.fade)
		d.fade += d.fadeStep
		if d.fade > 1 {
			d.fade = 1
		}
	}
	feedbackL := float64(wet.left*(1-d.ping)) + float64(wet.right*d.ping)
	feedbackR := float64(wet.right*(1-d.ping)) + float64(wet.left*d.ping)
	d.feedbackState.left += float64((feedbackL - d.feedbackState.left) * d.damp)
	d.feedbackState.right += float64((feedbackR - d.feedbackState.right) * d.damp)
	// Ping-pong folds only the wet input to mono. Swapping feedback alone
	// leaves centered sources identical in both channels forever. Average
	// L/R rather than summing so a centered source keeps its first-echo peak.
	// The existing smoothed mode coefficient also fades the input routing;
	// stereo delay and the dry path keep their original channel separation.
	mono := float64((x.left + x.right) * .5)
	inputL := x.left + float64((mono-x.left)*d.ping)
	inputR := float64(x.right * (1 - d.ping))
	lineL := inputL + fastmath.Tanh(d.feedbackState.left*d.feedback)
	lineR := inputR + fastmath.Tanh(d.feedbackState.right*d.feedback)
	if EchoHighpassEnabled && d.highpass.Active() {
		// The high-pass filters what enters the line, the send and the
		// feedback together, so the first repeat has passed it once and each
		// later repeat once more; damp filters only the feedback.
		lineL, lineR = d.highpass.Process(lineL, lineR)
	}
	d.buffer[d.position] = stereo{lineL, lineR}
	d.position++
	if d.position == len(d.buffer) {
		d.position = 0
	}
	mid := float64((wet.left + wet.right) * .5)
	side := float64((wet.left - wet.right) * .5 * d.width)
	outL := float64(x.left*(1-d.mix)) + float64((mid+side)*d.mix)
	outR := float64(x.right*(1-d.mix)) + float64((mid-side)*d.mix)
	if !finite(outL) || !finite(outR) || math.Abs(outL) > math.MaxFloat32 || math.Abs(outR) > math.MaxFloat32 {
		d.fault = true
		return 0, 0
	}
	return float32(outL), float32(outR)
}
