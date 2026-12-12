//go:build !tinygo

package pro

// KeyFilterParams sets the key filter of a keyed compressor. A frequency of 0
// means that filter is off. The filters are second-order Butterworth, 12 dB per
// octave, so the key reaches the compressor's detector with a band of its own
// choosing: a duck that listens only to the kick's low end, or that ignores it.
type KeyFilterParams struct {
	HighpassHz, LowpassHz float64
}

// Key filter limits, in hertz. The gate takes the same ranges.
const (
	KeyHighpassMinHz = 20
	KeyHighpassMaxHz = 2000
	KeyLowpassMinHz  = 200
	KeyLowpassMaxHz  = 20000
)

// butterworthQ is 1/sqrt(2), the Q of a second-order Butterworth section.
const butterworthQ = 0.7071067811865476

// Validate checks each frequency against its range. A high-pass must lie below
// the low-pass, or nothing would reach the detector.
func (p KeyFilterParams) Validate() error {
	if !finite(p.HighpassHz) || !finite(p.LowpassHz) {
		return ErrParams
	}
	if p.HighpassHz != 0 && (p.HighpassHz < KeyHighpassMinHz || p.HighpassHz > KeyHighpassMaxHz) {
		return ErrParams
	}
	if p.LowpassHz != 0 && (p.LowpassHz < KeyLowpassMinHz || p.LowpassHz > KeyLowpassMaxHz) {
		return ErrParams
	}
	if p.HighpassHz != 0 && p.LowpassHz != 0 && p.HighpassHz >= p.LowpassHz {
		return ErrParams
	}
	return nil
}

// Active reports whether any filter is on.
func (p KeyFilterParams) Active() bool { return p.HighpassHz != 0 || p.LowpassHz != 0 }

// KeyFilter filters a stereo key signal. It runs on the key only; the audio
// the compressor reduces never passes through it. Process allocates nothing.
type KeyFilter struct {
	hp, lp     biquad
	hpOn, lpOn bool
}

// NewKeyFilter builds the filter at a supported sample rate. The coefficients
// come from designBand, which takes its trigonometry from detmath and rounds
// every product, so they are the same on every architecture.
func NewKeyFilter(rate int, p KeyFilterParams) (*KeyFilter, error) {
	if !validRate(rate) {
		return nil, ErrSampleRate
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	k := &KeyFilter{}
	if p.HighpassHz != 0 {
		k.hp, k.hpOn = designBand(rate, Band{Enabled: true, Type: Highpass, FrequencyHz: p.HighpassHz, Q: butterworthQ}), true
	}
	if p.LowpassHz != 0 {
		k.lp, k.lpOn = designBand(rate, Band{Enabled: true, Type: Lowpass, FrequencyHz: p.LowpassHz, Q: butterworthQ}), true
	}
	return k, nil
}

// Process filters one stereo key frame.
func (k *KeyFilter) Process(l, r float32) (float32, float32) {
	x, y := float64(l), float64(r)
	if k.hpOn {
		x, y = k.hp.process(x, 0), k.hp.process(y, 1)
	}
	if k.lpOn {
		x, y = k.lp.process(x, 0), k.lp.process(y, 1)
	}
	return float32(x), float32(y)
}

// Reset clears the filter state.
func (k *KeyFilter) Reset() {
	k.hp.z1, k.hp.z2 = [2]float64{}, [2]float64{}
	k.lp.z1, k.lp.z2 = [2]float64{}, [2]float64{}
}
