package sample

import (
	"math"
	"sync"

	"m31labs.dev/cicada/kernel/dsp/detmath"
)

const phases = 1024

// Each bank protects the output Nyquist at its largest admitted ratio. The
// smaller ratios use fewer taps; coefficients are shared by every voice.
type sincBank struct {
	ratio float64
	taps  int
	coeff []float32
	// beta and cutoff shape a bank of a short filter family; the full family
	// (taps 96 and up) keeps the constants below.
	beta, cutoff float64
}

var shortOnce48, shortOnce32 sync.Once

// Filter families. A pack selects one with InstrumentConfig.FilterTaps. Zero
// is the full family, eight banks of 96 to 768 taps. The short families are
// for sources that hold no energy near their Nyquist, such as a 48 kHz bank of
// band instruments, and for bands of many voices: they cost about half and a
// third of the multiplies per output frame at ratio 1. They hold five banks,
// so a note whose playback ratio exceeds 2 is refused when the pack is built.
const (
	FilterTapsFull = 0
	FilterTaps48   = 48
	FilterTaps32   = 32
)

// shortBanks48 and shortBanks32 hold the short families. The cutoff and the
// Kaiser beta were chosen against the full family by cmd/cicada-sample-metrics
// (see docs/sampler/band.md for the measured alias rejection and HF loss).
var shortBanks48 = [...]sincBank{
	{ratio: 1, taps: 48, beta: 9, cutoff: .42},
	{ratio: 1.125, taps: 54, beta: 9, cutoff: .42},
	{ratio: 1.25, taps: 60, beta: 9, cutoff: .42},
	{ratio: 1.5, taps: 72, beta: 9, cutoff: .42},
	{ratio: 2, taps: 96, beta: 9, cutoff: .42},
}

var shortBanks32 = [...]sincBank{
	{ratio: 1, taps: 32, beta: 7, cutoff: .39},
	{ratio: 1.125, taps: 36, beta: 7, cutoff: .39},
	{ratio: 1.25, taps: 40, beta: 7, cutoff: .39},
	{ratio: 1.5, taps: 48, beta: 7, cutoff: .39},
	{ratio: 2, taps: 64, beta: 7, cutoff: .39},
}

// ValidFilterTaps reports whether taps names a filter family.
func ValidFilterTaps(taps int) bool {
	return taps == FilterTapsFull || taps == FilterTaps48 || taps == FilterTaps32
}

// maxFamilyRatio is the largest playback ratio a family admits.
func maxFamilyRatio(taps int) float64 {
	switch taps {
	case FilterTaps48:
		return shortBanks48[len(shortBanks48)-1].ratio
	case FilterTaps32:
		return shortBanks32[len(shortBanks32)-1].ratio
	}
	return 8
}

// prepareFamily builds the tables of a short family. The full family is
// built by prepareBanks. Both run in constructors, never in the callback.
func prepareFamily(taps int) {
	build := func(set []sincBank) {
		for i := range set {
			generateShort(&set[i])
		}
	}
	switch taps {
	case FilterTaps48:
		shortOnce48.Do(func() { build(shortBanks48[:]) })
	case FilterTaps32:
		shortOnce32.Do(func() { build(shortBanks32[:]) })
	}
}

func generateShort(bank *sincBank) {
	normalizer := besselI0(bank.beta)
	bank.coeff = make([]float32, (phases+1)*bank.taps)
	cutoff := bank.cutoff / bank.ratio
	for p := 0; p <= phases; p++ {
		row := bank.coeff[p*bank.taps : (p+1)*bank.taps]
		var sum float64
		for tap := range row {
			x := float64(tap-bank.taps/2+1) - float64(float64(p)/phases)
			u := 2 * x / float64(bank.taps)
			if u*u >= 1 {
				continue
			}
			window := besselI0(bank.beta*math.Sqrt(1-float64(u*u))) / normalizer
			value := 2 * cutoff
			if x != 0 {
				value = detmath.Sin(2*math.Pi*cutoff*x) / (math.Pi * x)
			}
			row[tap] = float32(value * window)
			sum += float64(row[tap])
		}
		for tap := range row {
			row[tap] = float32(float64(row[tap]) / sum)
		}
	}
}

// bankIn picks the bank of a family for a playback ratio.
func bankIn(taps int, ratio float64) *sincBank {
	var set []sincBank
	switch taps {
	case FilterTaps48:
		set = shortBanks48[:]
	case FilterTaps32:
		set = shortBanks32[:]
	default:
		return bankFor(ratio)
	}
	for i := range set {
		if ratio <= set[i].ratio*(1+1e-14) {
			return &set[i]
		}
	}
	return &set[len(set)-1]
}

var banks = [...]sincBank{
	{ratio: 1, taps: 96},
	{ratio: 1.125, taps: 108},
	{ratio: 1.25, taps: 120},
	{ratio: 1.5, taps: 144},
	{ratio: 2, taps: 192},
	{ratio: 3, taps: 288},
	{ratio: 4, taps: 384},
	{ratio: 8, taps: 768},
}

var banksOnce sync.Once

// prepareBanks runs only in validated constructors, before a voice can enter
// the audio callback. Every admitted note can select any of the eight banks.
// Package import and nonsample engines leave their coefficient storage empty.
func prepareBanks() {
	banksOnce.Do(generateBanks)
}

func generateBanks() {
	const beta = 12.0
	normalizer := besselI0(beta)
	for b := range banks {
		bank := &banks[b]
		bank.coeff = make([]float32, (phases+1)*bank.taps)
		cutoff := .45 / bank.ratio
		for p := 0; p <= phases; p++ {
			row := bank.coeff[p*bank.taps : (p+1)*bank.taps]
			var sum float64
			for tap := range row {
				x := float64(tap-bank.taps/2+1) - float64(float64(p)/phases)
				u := 2 * x / float64(bank.taps)
				if u*u >= 1 {
					continue
				}
				window := besselI0(beta*math.Sqrt(1-float64(u*u))) / normalizer
				value := 2 * cutoff
				if x != 0 {
					value = detmath.Sin(2*math.Pi*cutoff*x) / (math.Pi * x)
				}
				row[tap] = float32(value * window)
				sum += float64(row[tap])
			}
			for tap := range row {
				row[tap] = float32(float64(row[tap]) / sum)
			}
		}
	}
}

func besselI0(x float64) float64 {
	sum, term := 1.0, 1.0
	for k := 1; k <= 32; k++ {
		term *= (x * x / 4) / float64(k*k)
		sum += float64(term)
	}
	return sum
}

func bankFor(ratio float64) *sincBank {
	for i := range banks {
		// Pitch exponentiation can put a mathematically exact bank boundary
		// one ULP above it. This tolerance changes only the bank, not phase.
		if ratio <= banks[i].ratio*(1+1e-14) {
			return &banks[i]
		}
	}
	return &banks[len(banks)-1]
}

func (v *Voice) interpolate() (float64, float64) {
	bank := v.bank
	base := int(v.phase)
	position := (v.phase - float64(base)) * phases
	index := int(position)
	fraction := float64(position) - float64(index)
	row := bank.coeff[index*bank.taps : (index+1)*bank.taps]
	next := bank.coeff[(index+1)*bank.taps : (index+2)*bank.taps]
	first := base - bank.taps/2 + 1
	end := first + bank.taps
	plainStart, plainEnd := v.region.Start, v.region.End
	if v.region.Loop {
		// Before the first wrap, the original attack remains contiguous. After
		// wrapping, the overlapped head is skipped. The crossfade tail uses
		// the separate fade path below, even before the first wrap.
		plainEnd = min(plainEnd, v.region.LoopEnd-v.region.Crossfade)
		if v.looped {
			plainStart = max(plainStart, v.region.LoopStart+v.region.Crossfade)
		}
	}
	var left, right float64
	// Explicit float64 conversions round products before addition, preventing
	// native FMA contraction. Taps always accumulate in ascending source order.
	if !v.hasStream() && first >= plainStart && end <= plainEnd {
		l := v.region.Left[first : first+bank.taps]
		// Exact table phases need no row interpolation. This preserves the
		// same tap order and rounding while reducing integer-ratio CPU cost.
		if fraction == 0 {
			if len(v.region.Right) == 0 {
				for i, c := range row {
					left += float64(float64(l[i]) * float64(c))
				}
				return left, left
			}
			r := v.region.Right[first : first+bank.taps]
			for i, c := range row {
				left += float64(float64(l[i]) * float64(c))
				right += float64(float64(r[i]) * float64(c))
			}
			return left, right
		}
		if len(v.region.Right) == 0 {
			for i, a := range row {
				c := float64(a) + float64((float64(next[i])-float64(a))*fraction)
				left += float64(float64(l[i]) * c)
			}
			return left, left
		}
		r := v.region.Right[first : first+bank.taps]
		for i, a := range row {
			c := float64(a) + float64((float64(next[i])-float64(a))*fraction)
			left += float64(float64(l[i]) * c)
			right += float64(float64(r[i]) * c)
		}
		return left, right
	}
	// A window entirely within the fade tail has two contiguous source
	// spans. Read them directly, retaining the original per-frame division
	// and float32 blend rounding before FIR multiplication. This avoids
	// mapping/bounds/channel checks on every tap without prepared PCM copies.
	if v.region.Crossfade > 0 && first >= v.region.LoopEnd-v.region.Crossfade && end <= v.region.LoopEnd {
		offset := first - (v.region.LoopEnd - v.region.Crossfade)
		head := v.region.LoopStart + offset
		tl := v.region.Left[first:end]
		hl := v.region.Left[head : head+bank.taps]
		if len(v.region.Right) == 0 {
			for i, a := range row {
				c := float64(a) + float64((float64(next[i])-float64(a))*fraction)
				blend := float64(offset+i) / float64(v.region.Crossfade)
				l := float32(float64(float64(tl[i])*(1-blend)) + float64(float64(hl[i])*blend))
				left += float64(float64(l) * c)
			}
			return left, left
		}
		tr := v.region.Right[first:end]
		hr := v.region.Right[head : head+bank.taps]
		for i, a := range row {
			c := float64(a) + float64((float64(next[i])-float64(a))*fraction)
			blend := float64(offset+i) / float64(v.region.Crossfade)
			l := float32(float64(float64(tl[i])*(1-blend)) + float64(float64(hl[i])*blend))
			r := float32(float64(float64(tr[i])*(1-blend)) + float64(float64(hr[i])*blend))
			left += float64(float64(l) * c)
			right += float64(float64(r) * c)
		}
		return left, right
	}
	for i, a := range row {
		c := float64(a) + float64((float64(next[i])-float64(a))*fraction)
		l, r := v.frame(first + i)
		left += float64(float64(l) * c)
		right += float64(float64(r) * c)
	}
	return left, right
}

func (v *Voice) frame(index int) (float32, float32) {
	r := &v.region
	if r.Loop && (index >= r.LoopEnd || (v.looped && index < r.LoopStart+r.Crossfade)) {
		length := r.LoopEnd - r.LoopStart - r.Crossfade
		index = (index - r.LoopStart - r.Crossfade) % length
		if index < 0 {
			index += length
		}
		index += r.LoopStart + r.Crossfade
	}
	if index < r.Start || index >= r.End {
		return 0, 0
	}
	if v.hasStream() {
		left, right, ok := v.source.ReadFrame(int64(index))
		v.sourceMissing = v.sourceMissing || !ok
		return left, right
	}
	left := r.Left[index]
	right := left
	if len(r.Right) != 0 {
		right = r.Right[index]
	}
	if r.Crossfade > 0 && index >= r.LoopEnd-r.Crossfade && index < r.LoopEnd {
		head := r.LoopStart + index - (r.LoopEnd - r.Crossfade)
		blend := float64(index-(r.LoopEnd-r.Crossfade)) / float64(r.Crossfade)
		left = float32(float64(float64(left)*(1-blend)) + float64(float64(r.Left[head])*blend))
		h := r.Left[head]
		if len(r.Right) != 0 {
			h = r.Right[head]
		}
		right = float32(float64(float64(right)*(1-blend)) + float64(float64(h)*blend))
	}
	return left, right
}
