package pro

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/fastmath"
)

const (
	multibandNoiseFloorDB = -80.0
	multibandNoiseFadeDB  = -68.0
	multibandMaxBoostDB   = 24.0
)

// MultibandParams configures a 3-band Linkwitz-Riley 4th-order (LR4)
// downward + upward (OTT) dynamics processor.
type MultibandParams struct {
	Enabled    bool
	LowXover   float64 // 40..800 Hz
	HighXover  float64 // 800..12000 Hz
	LowThresh  float64 // -48..0 dB
	MidThresh  float64 // -48..0 dB
	HighThresh float64 // -48..0 dB
	Ratio      float64 // 1..20
	Upward     float64 // 0..1
	LowGain    float64 // -24..24 dB
	MidGain    float64 // -24..24 dB
	HighGain   float64 // -24..24 dB
	AttackMs   float64 // 0.5..100 ms
	ReleaseMs  float64 // 10..1000 ms
	Mix        float64 // 0..1
}

// DefaultMultibandParams returns OTT-style 3-band dynamics defaults with
// Enabled false so zero-value Pro chains keep unity bypass.
func DefaultMultibandParams() MultibandParams {
	return MultibandParams{
		LowXover:   180,
		HighXover:  2800,
		LowThresh:  -24,
		MidThresh:  -22,
		HighThresh: -24,
		Ratio:      4,
		Upward:     0.5,
		LowGain:    0,
		MidGain:    0,
		HighGain:   0,
		AttackMs:   5,
		ReleaseMs:  100,
		Mix:        1,
	}
}

// Validate checks MultibandParams bounds.
func (p MultibandParams) Validate() error {
	for _, v := range [...]float64{
		p.LowXover, p.HighXover, p.LowThresh, p.MidThresh, p.HighThresh,
		p.Ratio, p.Upward, p.LowGain, p.MidGain, p.HighGain, p.AttackMs, p.ReleaseMs, p.Mix,
	} {
		if !finite(v) {
			return ErrParams
		}
	}
	if p.LowXover < 40 || p.LowXover > 800 ||
		p.HighXover < 800 || p.HighXover > 12000 ||
		p.LowXover >= p.HighXover ||
		p.LowThresh < -48 || p.LowThresh > 0 ||
		p.MidThresh < -48 || p.MidThresh > 0 ||
		p.HighThresh < -48 || p.HighThresh > 0 ||
		p.Ratio < 1 || p.Ratio > 20 ||
		p.Upward < 0 || p.Upward > 1 ||
		p.LowGain < -24 || p.LowGain > 24 ||
		p.MidGain < -24 || p.MidGain > 24 ||
		p.HighGain < -24 || p.HighGain > 24 ||
		p.AttackMs < 0.5 || p.AttackMs > 100 ||
		p.ReleaseMs < 10 || p.ReleaseMs > 1000 ||
		p.Mix < 0 || p.Mix > 1 {
		return ErrParams
	}
	return nil
}

// Multiband is a deterministic stereo 3-band LR4 downward + upward compressor.
// All filter and envelope storage is fixed inside the struct.
type Multiband struct {
	enabled         bool
	lpLow, hpLow    [2]biquad
	lpHigh, hpHigh  [2]biquad
	apHigh          biquad
	thresh          [3]float64
	bandGainDB      [3]float64
	bandStaticGain  [3]float64
	ratio, slope    float64
	upward, mix     float64
	attack, release float64
	env             [3]float64
	lastEnv         [3]float64
	lastGain        [3]float64
	fault           bool
}

func designAllpass(rate int, freq, q float64) biquad {
	w := 2 * math.Pi * freq / float64(rate)
	s, c := detmath.Sincos(w)
	alpha := s / (2 * q)
	b0 := 1 - alpha
	b1 := -2 * c
	b2 := 1 + alpha
	a0 := 1 + alpha
	a1 := -2 * c
	a2 := 1 - alpha
	return biquad{b0: b0 / a0, b1: b1 / a0, b2: b2 / a0, a1: a1 / a0, a2: a2 / a0}
}

// NewMultiband constructs a 3-band LR4 compressor at sampleRate.
func NewMultiband(sampleRate int, p MultibandParams) (*Multiband, error) {
	if !validRate(sampleRate) {
		return nil, ErrSampleRate
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	butterworthQ := 1 / math.Sqrt2
	rate := float64(sampleRate)
	m := &Multiband{
		enabled:    p.Enabled,
		lpLow:      [2]biquad{designBand(sampleRate, Band{Type: Lowpass, FrequencyHz: p.LowXover, Q: butterworthQ}), designBand(sampleRate, Band{Type: Lowpass, FrequencyHz: p.LowXover, Q: butterworthQ})},
		hpLow:      [2]biquad{designBand(sampleRate, Band{Type: Highpass, FrequencyHz: p.LowXover, Q: butterworthQ}), designBand(sampleRate, Band{Type: Highpass, FrequencyHz: p.LowXover, Q: butterworthQ})},
		lpHigh:     [2]biquad{designBand(sampleRate, Band{Type: Lowpass, FrequencyHz: p.HighXover, Q: butterworthQ}), designBand(sampleRate, Band{Type: Lowpass, FrequencyHz: p.HighXover, Q: butterworthQ})},
		hpHigh:     [2]biquad{designBand(sampleRate, Band{Type: Highpass, FrequencyHz: p.HighXover, Q: butterworthQ}), designBand(sampleRate, Band{Type: Highpass, FrequencyHz: p.HighXover, Q: butterworthQ})},
		apHigh:     designAllpass(sampleRate, p.HighXover, butterworthQ),
		thresh:     [3]float64{p.LowThresh, p.MidThresh, p.HighThresh},
		bandGainDB: [3]float64{p.LowGain, p.MidGain, p.HighGain},
		ratio:      p.Ratio,
		slope:      1 - 1/p.Ratio,
		upward:     p.Upward,
		mix:        p.Mix,
		attack:     1 - detmath.Exp(-1/(p.AttackMs*.001*rate)),
		release:    1 - detmath.Exp(-1/(p.ReleaseMs*.001*rate)),
	}
	for b := range 3 {
		m.bandStaticGain[b] = dbGain(m.bandGainDB[b])
	}
	m.Reset()
	return m, nil
}

func (m *Multiband) Process(left, right float32) (float32, float32) {
	if m.fault || !finite(float64(left)) || !finite(float64(right)) {
		m.fault = true
		return 0, 0
	}
	if !m.enabled {
		return left, right
	}
	if left == 0 && right == 0 && m.Silent() {
		return 0, 0
	}
	inL, inR := float64(left), float64(right)
	var bandL, bandR [3]float64
	for ch, x := range [2]float64{inL, inR} {
		low := m.apHigh.process(m.lpLow[1].process(m.lpLow[0].process(x, ch), ch), ch)
		midHigh := m.hpLow[1].process(m.hpLow[0].process(x, ch), ch)
		mid := m.lpHigh[1].process(m.lpHigh[0].process(midHigh, ch), ch)
		high := m.hpHigh[1].process(m.hpHigh[0].process(midHigh, ch), ch)
		if ch == 0 {
			bandL = [3]float64{low, mid, high}
		} else {
			bandR = [3]float64{low, mid, high}
		}
	}
	var gain [3]float64
	for b := range 3 {
		level := math.Max(math.Abs(bandL[b]), math.Abs(bandR[b]))
		coeff := m.release
		if level > m.env[b] {
			coeff = m.attack
		}
		m.env[b] = clean(m.env[b] + float64((level-m.env[b])*coeff))
		gain[b] = m.bandGain(b)
	}
	if m.mix == 0 {
		return left, right
	}
	wetL := float64(bandL[0]*gain[0]) + float64(bandL[1]*gain[1]) + float64(bandL[2]*gain[2])
	wetR := float64(bandR[0]*gain[0]) + float64(bandR[1]*gain[1]) + float64(bandR[2]*gain[2])
	if !finite(wetL) || !finite(wetR) {
		m.fault = true
		return 0, 0
	}
	outL := float64((1-m.mix)*inL) + float64(m.mix*wetL)
	outR := float64((1-m.mix)*inR) + float64(m.mix*wetR)
	return float32(outL), float32(outR)
}

func (m *Multiband) bandGain(b int) float64 {
	env := m.env[b]
	if env <= 1e-12 {
		return m.bandStaticGain[b]
	}
	if env == m.lastEnv[b] {
		return m.lastGain[b]
	}
	envDB := float64((20 / (math.Log2E * math.Ln10)) * fastmath.Log2(env))
	thresh := m.thresh[b]
	dynDB := 0.0
	if envDB > thresh {
		dynDB = float64((thresh - envDB) * m.slope)
	} else if m.upward > 0 && envDB > multibandNoiseFloorDB {
		boost := math.Min(multibandMaxBoostDB, float64(float64((thresh-envDB)*m.slope)*m.upward))
		if envDB < multibandNoiseFadeDB {
			fade := (envDB - multibandNoiseFloorDB) / (multibandNoiseFadeDB - multibandNoiseFloorDB)
			boost = float64(boost * fade)
		}
		dynDB = boost
	}
	totalDB := dynDB + m.bandGainDB[b]
	g := fastmath.Exp2(float64(totalDB * (math.Log2E * math.Ln10 / 20)))
	m.lastEnv[b], m.lastGain[b] = env, g
	return g
}

func (m *Multiband) Reset() {
	for i := range 2 {
		m.lpLow[i].z1, m.lpLow[i].z2 = [2]float64{}, [2]float64{}
		m.hpLow[i].z1, m.hpLow[i].z2 = [2]float64{}, [2]float64{}
		m.lpHigh[i].z1, m.lpHigh[i].z2 = [2]float64{}, [2]float64{}
		m.hpHigh[i].z1, m.hpHigh[i].z2 = [2]float64{}, [2]float64{}
	}
	m.apHigh.z1, m.apHigh.z2 = [2]float64{}, [2]float64{}
	m.env = [3]float64{}
	m.lastEnv = [3]float64{math.NaN(), math.NaN(), math.NaN()}
	for b := range 3 {
		m.lastGain[b] = m.bandStaticGain[b]
	}
	m.fault = false
}

func (m *Multiband) Fault() bool        { return m.fault }
func (m *Multiband) LatencyFrames() int { return 0 }

func (m *Multiband) Silent() bool {
	if m.env != [3]float64{} {
		return false
	}
	for i := range 2 {
		if m.lpLow[i].z1 != [2]float64{} || m.lpLow[i].z2 != [2]float64{} ||
			m.hpLow[i].z1 != [2]float64{} || m.hpLow[i].z2 != [2]float64{} ||
			m.lpHigh[i].z1 != [2]float64{} || m.lpHigh[i].z2 != [2]float64{} ||
			m.hpHigh[i].z1 != [2]float64{} || m.hpHigh[i].z2 != [2]float64{} {
			return false
		}
	}
	return m.apHigh.z1 == [2]float64{} && m.apHigh.z2 == [2]float64{}
}
