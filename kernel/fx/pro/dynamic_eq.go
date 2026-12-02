//go:build !tinygo

package pro

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

// DynamicBand configures one static/dynamic EQ band. When DynRangeDB is 0,
// the band behaves as an exact static biquad filter.
type DynamicBand struct {
	Band
	DynThreshDB float64
	DynRangeDB  float64
}

// DefaultDynamicBand returns a neutral, enabled peak band at 1 kHz.
func DefaultDynamicBand() DynamicBand {
	return DynamicBand{
		Band: Band{
			Enabled:     true,
			Type:        Peak,
			FrequencyHz: 1000,
			Q:           1,
			GainDB:      0,
		},
		DynThreshDB: -24,
		DynRangeDB:  0,
	}
}

// ValidateDynamicBand validates static and dynamic parameters for one band.
func ValidateDynamicBand(sampleRate int, band DynamicBand) error {
	if err := validateBand(sampleRate, band.Band); err != nil {
		return err
	}
	if !finite(band.DynThreshDB) || !finite(band.DynRangeDB) ||
		band.DynThreshDB < -60 || band.DynThreshDB > 0 ||
		band.DynRangeDB < -24 || band.DynRangeDB > 24 {
		return ErrParams
	}
	if band.DynRangeDB != 0 && band.Type > HighShelf {
		return ErrParams
	}
	return nil
}

type dynamicBandState struct {
	active       bool
	isDyn        bool
	kind         EQType
	sinW, cosW   float64
	alpha        float64
	staticGainDB float64
	dynThreshDB  float64
	dynRangeDB   float64
	curGainDB    float64
	att, rel     float64
	env          float64
	det          biquad
	filter       biquad
}

// DynamicEQ is a deterministic 4-band parametric EQ with optional per-band
// dynamic threshold/range and external sidechain key support.
// Process, ProcessSidechain, and Reset allocate no memory.
type DynamicEQ struct {
	sampleRate int
	bands      [4]dynamicBandState
	fault      bool
}

// NewDynamicEQ constructs a 4-band dynamic EQ at sampleRate.
func NewDynamicEQ(sampleRate int, bands [4]DynamicBand) (*DynamicEQ, error) {
	if !validRate(sampleRate) {
		return nil, ErrSampleRate
	}
	d := &DynamicEQ{sampleRate: sampleRate}
	att := detmath.Exp(-1.0 / (0.005 * float64(sampleRate)))
	rel := detmath.Exp(-1.0 / (0.080 * float64(sampleRate)))

	for i, band := range bands {
		if !band.Enabled {
			continue
		}
		if err := ValidateDynamicBand(sampleRate, band); err != nil {
			return nil, err
		}
		if band.GainDB == 0 && band.DynRangeDB == 0 && band.Type <= HighShelf {
			continue
		}
		w := 2 * math.Pi * band.FrequencyHz / float64(sampleRate)
		sinW, cosW := detmath.Sincos(w)
		alpha := sinW / (2 * band.Q)
		st := dynamicBandState{
			active:       true,
			isDyn:        band.DynRangeDB != 0,
			kind:         band.Type,
			sinW:         sinW,
			cosW:         cosW,
			alpha:        alpha,
			staticGainDB: band.GainDB,
			dynThreshDB:  band.DynThreshDB,
			dynRangeDB:   band.DynRangeDB,
			curGainDB:    band.GainDB,
			att:          att,
			rel:          rel,
		}
		st.filter = designBandFromTrig(band.Type, sinW, cosW, alpha, band.GainDB)
		if st.isDyn {
			st.det = designDetectorBand(band.Type, sinW, cosW, band.Q)
		}
		d.bands[i] = st
	}
	return d, nil
}

func designDetectorBand(kind EQType, sinW, cosW, q float64) biquad {
	var b0, b1, b2, a0, a1, a2 float64
	switch kind {
	case LowShelf:
		// 2nd-order lowpass detector at shelf frequency.
		alpha := sinW / (2 * 0.7071067811865476)
		b0, b1, b2 = (1-cosW)/2, 1-cosW, (1-cosW)/2
		a0, a1, a2 = 1+alpha, -2*cosW, 1-alpha
	case HighShelf:
		// 2nd-order highpass detector at shelf frequency.
		alpha := sinW / (2 * 0.7071067811865476)
		b0, b1, b2 = (1+cosW)/2, -(1 + cosW), (1+cosW)/2
		a0, a1, a2 = 1+alpha, -2*cosW, 1-alpha
	default:
		// 0-dB peak bandpass detector centered at the band's frequency and Q.
		alpha := sinW / (2 * q)
		b0, b1, b2 = alpha, 0, -alpha
		a0, a1, a2 = 1+alpha, -2*cosW, 1-alpha
	}
	return biquad{b0: b0 / a0, b1: b1 / a0, b2: b2 / a0, a1: a1 / a0, a2: a2 / a0}
}

func designBandFromTrig(kind EQType, s, c, alpha, gainDB float64) biquad {
	a := dbGain(gainDB / 2)
	var b0, b1, b2, a0, a1, a2 float64
	switch kind {
	case Peak:
		b0, b1, b2 = 1+float64(alpha*a), -2*c, 1-float64(alpha*a)
		a0, a1, a2 = 1+alpha/a, -2*c, 1-alpha/a
	case LowShelf, HighShelf:
		beta := float64(math.Sqrt(2*a) * s)
		if kind == LowShelf {
			b0 = a * ((a + 1) - float64((a-1)*c) + beta)
			b1 = 2 * a * ((a - 1) - float64((a+1)*c))
			b2 = a * ((a + 1) - float64((a-1)*c) - beta)
			a0 = (a + 1) + float64((a-1)*c) + beta
			a1 = -2 * ((a - 1) + float64((a+1)*c))
			a2 = (a + 1) + float64((a-1)*c) - beta
		} else {
			b0 = a * ((a + 1) + float64((a-1)*c) + beta)
			b1 = -2 * a * ((a - 1) + float64((a+1)*c))
			b2 = a * ((a + 1) + float64((a-1)*c) - beta)
			a0 = (a + 1) - float64((a-1)*c) + beta
			a1 = 2 * ((a - 1) - float64((a+1)*c))
			a2 = (a + 1) - float64((a-1)*c) - beta
		}
	case Highpass:
		b0, b1, b2 = (1+c)/2, -(1 + c), (1+c)/2
		a0, a1, a2 = 1+alpha, -2*c, 1-alpha
	case Lowpass:
		b0, b1, b2 = (1-c)/2, 1-c, (1-c)/2
		a0, a1, a2 = 1+alpha, -2*c, 1-alpha
	}
	return biquad{b0: b0 / a0, b1: b1 / a0, b2: b2 / a0, a1: a1 / a0, a2: a2 / a0}
}

func (d *DynamicEQ) Process(left, right float32) (float32, float32) {
	return d.ProcessSidechain(left, right, left, right)
}

func (d *DynamicEQ) ProcessSidechain(left, right, scL, scR float32) (float32, float32) {
	if d.fault || !finite(float64(left)) || !finite(float64(right)) || !finite(float64(scL)) || !finite(float64(scR)) {
		d.fault = true
		return 0, 0
	}
	if left == 0 && right == 0 && scL == 0 && scR == 0 && d.Silent() {
		return 0, 0
	}
	l, r := float64(left), float64(right)
	kl, kr := float64(scL), float64(scR)
	for i := range d.bands {
		b := &d.bands[i]
		if !b.active {
			continue
		}
		if b.isDyn {
			detL := b.det.process(kl, 0)
			detR := b.det.process(kr, 1)
			peak := math.Max(math.Abs(detL), math.Abs(detR))
			if peak > b.env {
				b.env = clean(float64(b.att*b.env) + float64((1-b.att)*peak))
			} else {
				b.env = clean(float64(b.rel*b.env) + float64((1-b.rel)*peak))
			}
			dynGainDB := 0.0
			if b.env > 1e-12 {
				levelDB := float64(20 * detmath.Log10(b.env))
				overDB := levelDB - b.dynThreshDB
				if overDB > 0 {
					// 4:1 dynamic transfer slope above threshold, bounded by |dynRangeDB|.
					mag := math.Min(float64(overDB*0.75), math.Abs(b.dynRangeDB))
					if b.dynRangeDB < 0 {
						dynGainDB = -mag
					} else {
						dynGainDB = mag
					}
				}
			}
			targetGainDB := b.staticGainDB + dynGainDB
			if targetGainDB < -24 {
				targetGainDB = -24
			} else if targetGainDB > 24 {
				targetGainDB = 24
			}
			if targetGainDB != b.curGainDB {
				z1, z2 := b.filter.z1, b.filter.z2
				b.filter = designBandFromTrig(b.kind, b.sinW, b.cosW, b.alpha, targetGainDB)
				b.filter.z1, b.filter.z2 = z1, z2
				b.curGainDB = targetGainDB
			}
		}
		l = b.filter.process(l, 0)
		r = b.filter.process(r, 1)
	}
	if !finite(l) || !finite(r) || math.Abs(l) > math.MaxFloat32 || math.Abs(r) > math.MaxFloat32 {
		d.fault = true
		return 0, 0
	}
	return subnormal.Flush(float32(l)), subnormal.Flush(float32(r))
}

func (d *DynamicEQ) Reset() {
	for i := range d.bands {
		b := &d.bands[i]
		b.filter.z1, b.filter.z2 = [2]float64{}, [2]float64{}
		b.det.z1, b.det.z2 = [2]float64{}, [2]float64{}
		b.env = 0
		if b.active && b.curGainDB != b.staticGainDB {
			b.filter = designBandFromTrig(b.kind, b.sinW, b.cosW, b.alpha, b.staticGainDB)
			b.curGainDB = b.staticGainDB
		}
	}
	d.fault = false
}

func (d *DynamicEQ) Fault() bool        { return d.fault }
func (d *DynamicEQ) LatencyFrames() int { return 0 }

func (d *DynamicEQ) Silent() bool {
	for i := range d.bands {
		b := &d.bands[i]
		if b.active && (b.filter.z1 != [2]float64{} || b.filter.z2 != [2]float64{} ||
			(b.isDyn && (b.env != 0 || b.det.z1 != [2]float64{} || b.det.z2 != [2]float64{}))) {
			return false
		}
	}
	return true
}
