// Package vocoder implements a mono analysis/synthesis channel vocoder.
// Each voice owns its filter bank, carrier phases and noise generator.
package vocoder

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// Settings uses MIDI for the carrier root, milliseconds for envelope times,
// and percentages for Mix, Brightness (50 is flat) and consonant Clarity.
type Settings struct {
	Root       int `json:"root"`
	Chord      int `json:"chord"` // single, octave, fifth, minor, major, minor 7, major 7
	Wave       int `json:"wave"`  // saw, pulse, ensemble, noise
	Mix        int `json:"mix"`
	Attack     int `json:"attack"`
	Release    int `json:"release"`
	Brightness int `json:"brightness"`
	Clarity    int `json:"clarity"`
}

func Default() Settings {
	return Settings{Root: 48, Chord: 3, Wave: 2, Mix: 100, Attack: 5, Release: 65, Brightness: 50, Clarity: 45}
}

func (s Settings) Valid() bool {
	return s.Root >= 24 && s.Root <= 84 && s.Chord >= 0 && s.Chord < len(chords) &&
		s.Wave >= 0 && s.Wave <= 3 && s.Mix >= 0 && s.Mix <= 100 &&
		s.Attack >= 1 && s.Attack <= 80 && s.Release >= 10 && s.Release <= 600 &&
		s.Brightness >= 0 && s.Brightness <= 100 && s.Clarity >= 0 && s.Clarity <= 100
}

var chords = [...][4]int{
	{}, {0, 12}, {0, 7}, {0, 3, 7}, {0, 4, 7}, {0, 3, 7, 10}, {0, 4, 7, 11},
}

const bands = 22

// A trapezoidal state-variable filter keeps the low bands accurate even
// when a 96 kHz audio device puts the poles close to DC.
type filter struct{ s1, s2 float32 }
type coefficients struct{ g, k, inv float32 }

func tuned(freq, rate, q float32) coefficients {
	g := detmath.TanPi32(freq / rate)
	k := 1 / q
	return coefficients{g, k, 1 / (1 + float32(g*(g+k)))}
}

func (f *filter) band(x float32, c coefficients) float32 {
	bp := float32((f.s1 + float32(c.g*(x-f.s2))) * c.inv)
	lp := f.s2 + float32(c.g*bp)
	f.s1 = bp + (bp - f.s1)
	f.s2 = lp + (lp - f.s2)
	return float32(c.k * bp)
}

type channel struct {
	c                         coefficients
	mod1, mod2, carrier       filter
	env                       float32
	weight, noiseWeight, tilt float32
	hp, low                   float32
}

type controls struct {
	mix, attack, release, clarity, brightness float32
	saw, pulse, ensemble, noise               float32
	step, volume                              [4]float32
}

// Processor holds one stream. Call Init at the start of a take. The zero
// value passes input through until configured.
type Processor struct {
	rate            int
	ch              [bands]channel
	current, target controls
	slew            float32
	settle          int
	phase, detuned  [4]float32
	rng             uint32
	high            filter
	hp              coefficients
	frames          uint32
}

// Init resets all state including carrier phase. Invalid settings fall back
// to the default. Hosts should call Valid before accepting user settings.
func (p *Processor) Init(rate int, s Settings) {
	*p = Processor{}
	if rate < 16000 || rate > 192000 {
		return
	}
	if !s.Valid() {
		s = Default()
	}
	p.rate = rate
	p.rng = 0xd1b54a35
	p.phase = [4]float32{.24, .83, .49, .63}
	p.detuned = [4]float32{.59, .14, .76, .36}
	p.slew = 250 / float32(rate)
	p.hp = tuned(3500, float32(rate), .7071)
	// Equal spacing in log frequency, with a guard band below Nyquist.
	top := min(8500., .41*float64(rate))
	span := detmath.Log2(top / 95)
	for i := range p.ch {
		t := float64(i) / float64(bands-1)
		f := float32(95 * detmath.Exp2(float64(span*t)))
		b := &p.ch[i]
		b.c = tuned(f, float32(rate), 3.75)
		g := float32(.75 * b.c.g)
		b.hp = g / (1 + g)
		// Band energy falls with frequency for a saw and rises for noise.
		// Compensate each before it enters the synthesis filter.
		b.weight = float32(math.Sqrt(float64(f) / 130))
		b.noiseWeight = float32(math.Sqrt(float64(rate) / float64(f)))
		b.tilt = float32(2*t - 1)
	}
	p.Configure(s)
	p.current = p.target
	p.settle = 0
}

// Configure slews live adjustments while preserving the running filters,
// envelopes and oscillator phases. Invalid changes are ignored.
func (p *Processor) Configure(s Settings) {
	if p.rate == 0 || !s.Valid() {
		return
	}
	r := float32(p.rate)
	c := controls{
		mix:        float32(s.Mix) / 100,
		clarity:    float32(s.Clarity) / 100,
		brightness: float32(s.Brightness-50) / 55,
		attack:     1000 / (float32(s.Attack) * r),
		release:    1000 / (float32(s.Release) * r),
	}
	ints := chords[s.Chord]
	count := 1
	for count < len(ints) && ints[count] != 0 {
		count++
	}
	for i, n := range ints {
		c.step[i] = float32(440*detmath.Exp2F32(float32(s.Root+n-69)/12)) / r
		if i < count && s.Wave != 3 {
			c.volume[i] = 1 / float32(math.Sqrt(float64(count)))
		}
	}
	// Allow for the fundamental's effect on harmonic density, bounded
	// to keep speech audible for very high roots.
	gain := float32(1.55 * math.Sqrt(130/max(50., min(350., float64(c.step[0])*float64(r)))))
	switch s.Wave {
	case 0:
		c.saw = gain
	case 1:
		c.pulse = float32(.625 * gain)
	case 2:
		c.saw = float32(.72 * gain)
		c.ensemble = c.saw
	case 3:
		c.noise = .9
	}
	if c != p.target {
		p.target = c
		p.settle = p.rate / 25 // Settle after ten 4 ms time constants.
	}
}

func smooth(x, y, k float32) float32 { return x + float32(k*(y-x)) }

// saw applies a two-sample polynomial BLEP at the wrap discontinuity.
func saw(t, step float32) float32 {
	v := 2*t - 1
	if t < step {
		d := t/step - 1
		return v + float32(d*d)
	}
	if t > 1-step {
		d := (t-1)/step + 1
		return v - float32(d*d)
	}
	return v
}

func advance(t, step float32) float32 {
	t += step
	if t >= 1 {
		t--
	}
	return t
}

func (p *Processor) moveControls() {
	p.settle--
	if p.settle == 0 {
		p.current = p.target
		return
	}
	c, t := &p.current, &p.target
	k := p.slew
	c.mix = smooth(c.mix, t.mix, k)
	c.clarity = smooth(c.clarity, t.clarity, k)
	c.brightness = smooth(c.brightness, t.brightness, k)
	c.attack = smooth(c.attack, t.attack, k)
	c.release = smooth(c.release, t.release, k)
	c.saw = smooth(c.saw, t.saw, k)
	c.pulse = smooth(c.pulse, t.pulse, k)
	c.ensemble = smooth(c.ensemble, t.ensemble, k)
	c.noise = smooth(c.noise, t.noise, k)
	for i := range c.volume {
		c.volume[i] = smooth(c.volume[i], t.volume[i], k)
		c.step[i] = smooth(c.step[i], t.step[i], k)
	}
}

func (p *Processor) source() (float32, float32) {
	if p.settle > 0 {
		p.moveControls()
	}
	c := &p.current
	var signal float32
	for i := range c.volume {
		step := c.step[i]
		ph := p.phase[i]
		delta := float32(step * 1.0058)
		if c.volume[i] > 1e-6 {
			a := saw(ph, step)
			y := float32(a * c.saw)
			if c.pulse > 1e-6 {
				y += float32(c.pulse * (a - saw(advance(ph, .37), step)))
			}
			if c.ensemble > 1e-6 {
				y += float32(c.ensemble * saw(p.detuned[i], delta))
			}
			signal += float32(c.volume[i] * y)
		}
		p.phase[i] = advance(ph, step)
		p.detuned[i] = advance(p.detuned[i], delta)
	}
	x := p.rng
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	p.rng = x
	return signal, float32(float32(int32(x))*(1./2147483648)) * c.noise
}

// Tick uses the input as modulator. Two cascaded bandpasses analyse the
// voice and a matching synthesis filter shapes the independent carrier.
func (p *Processor) Tick(input float32) float32 {
	if !(input >= -4 && input <= 4) {
		input = 0
	}
	if p.rate == 0 {
		return input
	}
	harmonic, noise := p.source()
	c := &p.current
	var wet float32
	for i := range p.ch {
		b := &p.ch[i]
		voice := b.mod2.band(b.mod1.band(input, b.c), b.c)
		if voice < 0 {
			voice = -voice
		}
		k := c.release
		if voice > b.env {
			k = c.attack
		}
		b.env = smooth(b.env, voice, k)
		source := float32(harmonic*b.weight) + float32(noise*b.noiseWeight)
		// A saw's fundamental is much stronger than its high partials.
		// Reject its spill into the upper bands with one more high-pass
		// pole at 3/4 of the prewarped band center.
		diff := b.carrier.band(source, b.c) - b.low
		d := float32(b.hp * diff)
		b.low += 2 * d
		out := float32((diff - d) * b.env)
		wet += float32(out * (1 + float32(c.brightness*b.tilt)))
	}
	// Let a controllable amount of the original fricatives through.
	last := p.high.s2
	bp := p.high.band(input, p.hp)
	hp := input - bp - float32(.5*(last+p.high.s2))
	wet += float32(c.clarity * hp)
	p.frames++
	if p.frames&127 == 0 {
		p.flush()
	}
	if c.mix < 1e-6 {
		return input
	}
	// Soft knee protects the output when several harmonics line up.
	if wet > .78 {
		wet = .78 + (wet-.78)/(1+float32(5*(wet-.78)))
	} else if wet < -.78 {
		wet = -.78 + (wet+.78)/(1-float32(5*(wet+.78)))
	}
	if c.mix == 1 {
		return wet
	}
	return input + float32(c.mix*(wet-input))
}

func (f *filter) flush() {
	f.s1 = subnormal.Flush(f.s1)
	f.s2 = subnormal.Flush(f.s2)
}

func (p *Processor) flush() {
	for i := range p.ch {
		b := &p.ch[i]
		b.mod1.flush()
		b.mod2.flush()
		b.carrier.flush()
		b.env = subnormal.Flush(b.env)
		b.low = subnormal.Flush(b.low)
	}
	p.high.flush()
}

// TickStereo analyzes the center once and keeps the original stereo width
// of the dry part. Use the slewed mix so turning a knob cannot snap to mono.
func (p *Processor) TickStereo(left, right float32) (float32, float32) {
	if !(left >= -4 && left <= 4) {
		left = 0
	}
	if !(right >= -4 && right <= 4) {
		right = 0
	}
	mid := p.Tick(float32((left + right) * .5))
	if p.current.mix < 1e-6 {
		return left, right
	}
	side := float32(float32((left-right)*.5) * (1 - p.current.mix))
	return mid + side, mid - side
}
