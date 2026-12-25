package pro

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
)

const phaserMaxStages = 8

// PhaserParams configures a deterministic 4/6/8-stage stereo all-pass phaser.
type PhaserParams struct {
	Enabled  bool
	RateHz   float64 // 0.05..10 Hz
	Depth    float64 // 0..1
	CenterHz float64 // 100..6000 Hz
	Feedback float64 // -0.9..0.9
	Stages   int     // 4, 6, or 8
	Stereo   float64 // 0..1
	Mix      float64 // 0..1
}

// DefaultPhaserParams returns classic 6-stage stereo phaser defaults with
// Enabled false so zero-value Pro chains keep unity bypass.
func DefaultPhaserParams() PhaserParams {
	return PhaserParams{
		RateHz:   0.4,
		Depth:    0.75,
		CenterHz: 1000,
		Feedback: 0.4,
		Stages:   6,
		Stereo:   0.5,
		Mix:      0.5,
	}
}

// Validate checks PhaserParams bounds.
func (p PhaserParams) Validate() error {
	for _, v := range [...]float64{p.RateHz, p.Depth, p.CenterHz, p.Feedback, p.Stereo, p.Mix} {
		if !finite(v) {
			return ErrParams
		}
	}
	if p.RateHz < 0.05 || p.RateHz > 10 ||
		p.Depth < 0 || p.Depth > 1 ||
		p.CenterHz < 100 || p.CenterHz > 6000 ||
		p.Feedback < -0.9 || p.Feedback > 0.9 ||
		(p.Stages != 4 && p.Stages != 6 && p.Stages != 8) ||
		p.Stereo < 0 || p.Stereo > 1 ||
		p.Mix < 0 || p.Mix > 1 {
		return ErrParams
	}
	return nil
}

// Phaser is a deterministic 4/6/8-stage stereo all-pass phaser.
// All filter state lives inside fixed arrays; Process and Reset do not allocate.
type Phaser struct {
	enabled  bool
	stages   int
	invRate  float64
	maxFreq  float64
	phaseInc float64
	phase    float64
	octaves  float64
	center   float64
	feedback float64
	stereo   float64
	mix      float64
	z1       [2][phaserMaxStages]float64
	fbState  [2]float64
	studio   phaserStudio
	fault    bool
}

// NewPhaser constructs a deterministic stereo all-pass phaser at sampleRate.
func NewPhaser(sampleRate int, p PhaserParams) (*Phaser, error) {
	if !validRate(sampleRate) {
		return nil, ErrSampleRate
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	rate := float64(sampleRate)
	ph := &Phaser{
		enabled:  p.Enabled,
		stages:   p.Stages,
		invRate:  1 / rate,
		maxFreq:  float64(0.42 * rate),
		phaseInc: p.RateHz / rate,
		octaves:  float64(2.0 * p.Depth),
		center:   p.CenterHz,
		feedback: p.Feedback,
		stereo:   p.Stereo,
		mix:      p.Mix,
	}
	if PhaserStudioEnabled {
		ph.initStudio(sampleRate, p)
	}
	return ph, nil
}

func (p *Phaser) coeffAtPhase(phase float64) float64 {
	lfo := detmath.Sin(2 * math.Pi * phase)
	freq := float64(p.center * fastmath.Exp2(float64(lfo*p.octaves)))
	if freq < 20 {
		freq = 20
	} else if freq > p.maxFreq {
		freq = p.maxFreq
	}
	s, c := detmath.Sincos(float64(math.Pi*freq) * p.invRate)
	return (s - c) / (s + c)
}

func (p *Phaser) Process(left, right float32) (float32, float32) {
	if PhaserStudioEnabled && p.studioActive() {
		return p.processStudio(left, right)
	}
	if p.fault || !finite(float64(left)) || !finite(float64(right)) {
		p.fault = true
		return 0, 0
	}
	if !p.enabled {
		return left, right
	}
	phaseL := p.phase
	p.phase += p.phaseInc
	if p.phase >= 1 {
		p.phase -= 1
	}
	if p.mix == 0 {
		return left, right
	}
	if left == 0 && right == 0 && p.Silent() {
		return 0, 0
	}

	phaseR := phaseL + float64(0.25*p.stereo)
	if phaseR >= 1 {
		phaseR -= 1
	}
	coeffL := p.coeffAtPhase(phaseL)
	coeffR := coeffL
	if p.stereo > 0 {
		coeffR = p.coeffAtPhase(phaseR)
	}
	coeffs := [2]float64{coeffL, coeffR}

	inL, inR := float64(left), float64(right)
	ins := [2]float64{inL, inR}
	var wet [2]float64
	for ch := range 2 {
		in := ins[ch]
		x := in + float64(p.feedback*p.fbState[ch])
		a := coeffs[ch]
		for s := range p.stages {
			y := clean(float64(a*x) + p.z1[ch][s])
			p.z1[ch][s] = clean(x - float64(a*y))
			x = y
		}
		p.fbState[ch] = clean(x)
		wet[ch] = float64(0.5 * (in + x))
	}
	if !finite(wet[0]) || !finite(wet[1]) {
		p.fault = true
		return 0, 0
	}
	outL := float64((1-p.mix)*inL) + float64(p.mix*wet[0])
	outR := float64((1-p.mix)*inR) + float64(p.mix*wet[1])
	return float32(outL), float32(outR)
}

func (p *Phaser) Reset() {
	p.phase = 0
	p.z1 = [2][phaserMaxStages]float64{}
	p.fbState = [2]float64{}
	p.fault = false
	if PhaserStudioEnabled {
		p.resetStudio()
	}
}

func (p *Phaser) Fault() bool        { return p.fault }
func (p *Phaser) LatencyFrames() int { return 0 }

func (p *Phaser) Silent() bool {
	if PhaserStudioEnabled && p.studioActive() {
		return p.studioSilent()
	}
	if p.fbState != [2]float64{} {
		return false
	}
	for ch := range 2 {
		for s := range p.stages {
			if p.z1[ch][s] != 0 {
				return false
			}
		}
	}
	return true
}
