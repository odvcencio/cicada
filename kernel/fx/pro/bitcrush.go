//go:build !tinygo

package pro

// BitcrushParams configures the bitcrusher: a sample-and-hold at RateHz that
// rounds each held sample to Bits bits. There is no anti-alias filter, so the
// aliasing is part of the sound.
type BitcrushParams struct {
	Bits   int     // 4..16, whole bits
	RateHz float64 // 2000..48000 Hz, the hold rate
	Mix    float64 // 0..1, dry to crushed
}

// DefaultBitcrushParams returns the documented defaults: 12 bits at 26.04 kHz,
// the sound of a 12-bit sampler, fully crushed.
func DefaultBitcrushParams() BitcrushParams {
	return BitcrushParams{Bits: 12, RateHz: 26040, Mix: 1}
}

// Validate checks every field against its documented range.
func (p BitcrushParams) Validate() error {
	if !finite(p.RateHz) || !finite(p.Mix) {
		return ErrParams
	}
	if p.Bits < 4 || p.Bits > 16 || p.RateHz < 2000 || p.RateHz > 48000 || p.Mix < 0 || p.Mix > 1 {
		return ErrParams
	}
	return nil
}

// Bitcrush is a deterministic bit-depth and sample-rate reducer. The hold
// clock counts in millihertz in uint64, so it has no rounding drift.
type Bitcrush struct {
	full, step, acc uint64 // millihertz: the sample rate, the hold rate, the phase
	q               float32
	mix             float32
	held            [2]float32
	fault           bool
}

// NewBitcrush constructs a bitcrusher at sampleRate.
func NewBitcrush(sampleRate int, p BitcrushParams) (*Bitcrush, error) {
	if !validRate(sampleRate) {
		return nil, ErrSampleRate
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	full := uint64(sampleRate) * 1000
	// Round the rate to the nearest millihertz. The explicit conversion keeps
	// the product from fusing with the addition.
	step := uint64(float64(p.RateHz*1000) + 0.5)
	if step > full {
		step = full // a rate at or above the sample rate holds nothing
	}
	b := &Bitcrush{full: full, step: step, q: float32(int32(1) << uint(p.Bits-1)), mix: float32(p.Mix)}
	b.Reset()
	return b, nil
}

// quantize rounds x to the grid of 2^(bits-1) steps per unit, half away from
// zero, after clamping to the largest and smallest codes.
func (b *Bitcrush) quantize(x float32) float32 {
	v := float32(x * b.q)
	if v < -b.q {
		v = -b.q
	} else if v > b.q-1 {
		v = b.q - 1
	}
	var n int32
	if v >= 0 {
		n = int32(float64(v) + 0.5) // float64 keeps every half-way case exact
	} else {
		n = -int32(0.5 - float64(v))
	}
	return float32(n) / b.q
}

// Process crushes one stereo frame.
func (b *Bitcrush) Process(l, r float32) (float32, float32) {
	if b.fault || !finite(float64(l)) || !finite(float64(r)) {
		b.fault = true
		return 0, 0
	}
	if b.acc >= b.full {
		b.acc -= b.full
		b.held[0], b.held[1] = b.quantize(l), b.quantize(r)
	}
	b.acc += b.step
	// Deviation from the design spec on purpose: at mix 1 the output is exactly
	// the held, clamped sample (l + (held - l) loses held for large l), and at
	// mix 0 it is exactly the input, including -0.
	if b.mix == 1 {
		return b.held[0], b.held[1]
	}
	if b.mix == 0 {
		return l, r
	}
	dl := float32(b.mix * (b.held[0] - l))
	dr := float32(b.mix * (b.held[1] - r))
	return l + dl, r + dr
}

// Reset clears the held samples and restarts the hold clock, so the next frame
// is captured.
func (b *Bitcrush) Reset() {
	b.acc = b.full
	b.held = [2]float32{}
	b.fault = false
}

func (b *Bitcrush) Fault() bool        { return b.fault }
func (b *Bitcrush) LatencyFrames() int { return 0 }

// Silent reports whether the held samples are zero.
func (b *Bitcrush) Silent() bool { return b.held == [2]float32{} }
