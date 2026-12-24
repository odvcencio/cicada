package mastercheck

import (
	"math"

	"m31labs.dev/cicada/kernel/analysis"
)

// Band measures the share of average stereo power from 20 Hz to 20 kHz.
// MonoLossDB is positive for a level drop, with complete nulls at 120 dB.
type Band struct {
	LowHz        int      `json:"low_hz"`
	HighHz       int      `json:"high_hz"`
	SharePercent *float64 `json:"share_percent"`
	MonoLossDB   *float64 `json:"mono_loss_db"`
}

var edgesHz = [...]int{20, 80, 250, 500, 2000, 6000, 20000}

type bandMeter struct {
	rate, n         int
	mid, side       *analysis.Spectrum
	m, d            []float32
	midSum, sideSum [analysis.Bands]float64
}

func newBandMeter(rate int) (*bandMeter, error) {
	mid, err := analysis.NewSpectrum(rate)
	if err != nil {
		return nil, err
	}
	side, err := analysis.NewSpectrum(rate)
	if err != nil {
		return nil, err
	}
	// At quarter-window hops the sum of squared Hann weights is constant.
	// The ring begins with zeros. Finish pads the far edge symmetrically.
	hop := mid.WindowFrames() / 4
	return &bandMeter{rate: rate, mid: mid, side: side, m: make([]float32, hop), d: make([]float32, hop)}, nil
}

func (b *bandMeter) add(l, r float64) {
	b.m[b.n], b.d[b.n] = float32((l+r)*.5), float32((l-r)*.5)
	b.n++
	if b.n == len(b.m) {
		b.window()
	}
}

func (b *bandMeter) window() {
	b.n = 0
	b.mid.Process(b.m, b.m)
	b.side.Process(b.d, b.d)
	var m, d [analysis.Bands]float64
	b.mid.Power(&m)
	b.side.Power(&d)
	for i := range m {
		b.midSum[i] += m[i]
		b.sideSum[i] += d[i]
	}
}

func (b *bandMeter) finish() []Band {
	if b.n != 0 {
		clear(b.m[b.n:])
		clear(b.d[b.n:])
		b.window()
	}
	clear(b.m)
	clear(b.d)
	for range 3 {
		b.window()
	}
	// The spectrum uses logarithmic bands. Split each boundary bin by
	// frequency overlap so power is counted once, including at 44.1 kHz.
	var bins [len(edgesHz) - 1]stats
	var total float64
	for i, m := range b.midSum {
		lo, hi := analysis.BandHz(b.rate, i)
		for j := range bins {
			width := min(hi, float64(edgesHz[j+1])) - max(lo, float64(edgesHz[j]))
			if width <= 0 {
				continue
			}
			fraction := width / (hi - lo)
			bins[j].mid += float64(fraction * m)
			bins[j].side += float64(fraction * b.sideSum[i])
			total += float64(fraction * (m + b.sideSum[i]))
		}
	}
	_, top := analysis.BandHz(b.rate, analysis.Bands-1)
	out := make([]Band, len(bins))
	for i, v := range bins {
		out[i] = Band{LowHz: edgesHz[i], HighHz: min(edgesHz[i+1], int(math.Round(top)))}
		if total > 0 {
			out[i].SharePercent = finite(100 * (v.mid + v.side) / total)
			if v.mid+v.side > total*1e-10 {
				out[i].MonoLossDB = v.monoLoss()
			}
		}
	}
	return out
}
